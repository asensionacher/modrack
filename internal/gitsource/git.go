package gitsource

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/asensionacher/tfplatform/internal/catalog"
	"golang.org/x/mod/semver"
)

var ErrFetch = errors.New("could not read Git tags")
var ErrHost = errors.New("Git host is not allowed")
var ErrAmbiguous = errors.New("multiple Git tags map to the same version")
var sha = regexp.MustCompile(`^[0-9a-f]{40}$`)
var allowedHost = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9.-]*[a-z0-9])?(?::[0-9]{1,5})?$`)

type Credential struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type Resolver struct {
	allowed     map[string]bool
	credentials map[string]Credential
	fileSlots   chan struct{}
}

func New(hosts, raw string) (*Resolver, error) {
	r := &Resolver{allowed: map[string]bool{}, credentials: map[string]Credential{}, fileSlots: make(chan struct{}, 4)}
	for _, host := range strings.Split(hosts, ",") {
		host = strings.ToLower(strings.TrimSpace(host))
		if host != "" && !allowedHost.MatchString(host) {
			return nil, errors.New("invalid Git host allowlist")
		}
		if host != "" {
			r.allowed[host] = true
		}
	}
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &r.credentials); err != nil {
			return nil, errors.New("invalid GIT_CREDENTIALS JSON")
		}
		for host, credential := range r.credentials {
			if host != strings.ToLower(host) || !r.allowed[host] || credential.Username == "" ||
				strings.ContainsAny(credential.Username, ":\r\n") || strings.ContainsAny(credential.Password, "\r\n") || credential.Password == "" {
				return nil, errors.New("invalid Git credential configuration")
			}
		}
	}
	return r, nil
}

type boundedBuffer struct{ bytes.Buffer }

func (b *boundedBuffer) Write(p []byte) (int, error) {
	if b.Len()+len(p) > 4<<20 {
		return 0, errors.New("Git response too large")
	}
	return b.Buffer.Write(p)
}

func (r *Resolver) Tags(ctx context.Context, repository string) ([]catalog.Tag, error) {
	dir, env, err := r.environment(repository)
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-c", "protocol.allow=never", "-c", "protocol.https.allow=always",
		"-c", "http.followRedirects=false", "-c", "credential.helper=", "ls-remote", "--tags", "--", repository)
	cmd.Env = env
	var output boundedBuffer
	cmd.Stdout = &output
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		return nil, ErrFetch
	}
	return parseTags(output.String())
}

func (r *Resolver) environment(repository string) (string, []string, error) {
	u, err := url.Parse(repository)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" {
		return "", nil, ErrFetch
	}
	host := strings.ToLower(u.Host)
	if !r.allowed[host] {
		return "", nil, ErrHost
	}
	dir, err := os.MkdirTemp("", "tfplatform-git-")
	if err != nil {
		return "", nil, ErrFetch
	}
	config := filepath.Join(dir, "config")
	content := ""
	if credential, ok := r.credentials[host]; ok {
		encoded := base64.StdEncoding.EncodeToString([]byte(credential.Username + ":" + credential.Password))
		content = fmt.Sprintf("[http \"https://%s/\"]\n\textraHeader = Authorization: Basic %s\n", host, encoded)
	}
	if err := os.WriteFile(config, []byte(content), 0600); err != nil {
		os.RemoveAll(dir)
		return "", nil, ErrFetch
	}
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + config, "GIT_TERMINAL_PROMPT=0"}
	if caFile := os.Getenv("GIT_SSL_CAINFO"); caFile != "" {
		env = append(env, "GIT_SSL_CAINFO="+caFile)
	}
	return dir, env, nil
}

// Files reads only root Terraform files and a README from the exact commit, without checking out or executing repository content.
func (r *Resolver) Files(ctx context.Context, repository, commit, subdirectory string) (map[string][]byte, error) {
	if !sha.MatchString(commit) || !validSubdirectory(subdirectory) {
		return nil, ErrFetch
	}
	dir, env, err := r.environment(repository)
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(ctx, 24*time.Second)
	defer cancel()
	select {
	case r.fileSlots <- struct{}{}:
		defer func() { <-r.fileSlots }()
	case <-ctx.Done():
		return nil, ErrFetch
	}
	repo := filepath.Join(dir, "repo")
	template := filepath.Join(dir, "template")
	if err := os.Mkdir(template, 0700); err != nil {
		return nil, ErrFetch
	}
	run := func(args ...string) ([]byte, error) {
		gitArgs := append([]string{"-c", "protocol.allow=never", "-c", "protocol.https.allow=always", "-c", "http.followRedirects=false", "-c", "credential.helper="}, args...)
		cmd := exec.CommandContext(ctx, "sh", append([]string{"-c", `ulimit -f 131072 || exit 1; exec git "$@"`, "sh"}, gitArgs...)...)
		cmd.Env = env
		var output boundedBuffer
		cmd.Stdout, cmd.Stderr = &output, io.Discard
		if err := cmd.Run(); err != nil {
			return nil, ErrFetch
		}
		return output.Bytes(), nil
	}
	if _, err := run("init", "--bare", "--template="+template, repo); err != nil {
		return nil, err
	}
	if _, err := run("--git-dir="+repo, "remote", "add", "origin", repository); err != nil {
		return nil, err
	}
	if _, err := run("--git-dir="+repo, "fetch", "--no-tags", "--filter=blob:none", "--depth=1", "--no-recurse-submodules", "origin", commit); err != nil {
		return nil, err
	}
	return readFiles(repo, commit, subdirectory, run)
}

func validSubdirectory(subdirectory string) bool {
	return subdirectory == "" || (path.Clean(subdirectory) == subdirectory && subdirectory != "." &&
		!strings.HasPrefix(subdirectory, "/") && !strings.HasPrefix(subdirectory, "../") &&
		!strings.ContainsAny(subdirectory, ":\\\r\n"))
}

func readFiles(repo, commit, subdirectory string, run func(...string) ([]byte, error)) (map[string][]byte, error) {
	tree := commit
	if subdirectory != "" {
		tree += ":" + subdirectory
	}
	listing, err := run("--git-dir="+repo, "ls-tree", "-z", tree)
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{}
	total := 0
	for _, entry := range bytes.Split(listing, []byte{0}) {
		if len(entry) == 0 {
			continue
		}
		parts := bytes.SplitN(entry, []byte{'\t'}, 2)
		if len(parts) != 2 {
			return nil, ErrFetch
		}
		fields := strings.Fields(string(parts[0]))
		name := string(parts[1])
		if len(fields) != 3 || (fields[0] != "100644" && fields[0] != "100755") || fields[1] != "blob" || !sha.MatchString(fields[2]) || strings.ContainsAny(name, "/\\\r\n") {
			continue
		}
		lower := strings.ToLower(name)
		if !strings.HasSuffix(lower, ".tf") && !strings.HasSuffix(lower, ".tf.json") && lower != "readme.md" && lower != "readme.markdown" && lower != "readme" {
			continue
		}
		if len(files) >= 128 {
			return nil, ErrFetch
		}
		sizeBytes, err := run("--git-dir="+repo, "cat-file", "-s", fields[2])
		if err != nil {
			return nil, err
		}
		var size int
		if _, err := fmt.Sscanf(string(sizeBytes), "%d", &size); err != nil || size < 0 || size > 1<<20 || total+size > 4<<20 {
			return nil, ErrFetch
		}
		content, err := run("--git-dir="+repo, "cat-file", "blob", fields[2])
		if err != nil || len(content) != size {
			return nil, ErrFetch
		}
		files[name] = content
		total += size
	}
	return files, nil
}

func parseTags(raw string) ([]catalog.Tag, error) {
	type ref struct {
		object string
		peeled string
	}
	refs := map[string]ref{}
	for _, line := range strings.Split(raw, "\n") {
		parts := strings.Fields(line)
		if len(parts) != 2 || !sha.MatchString(parts[0]) || !strings.HasPrefix(parts[1], "refs/tags/") {
			continue
		}
		name := strings.TrimPrefix(parts[1], "refs/tags/")
		peeled := strings.HasSuffix(name, "^{}")
		name = strings.TrimSuffix(name, "^{}")
		version := strings.TrimPrefix(name, "v")
		if !catalog.ValidVersion(version) {
			continue
		}
		item := refs[name]
		if peeled {
			item.peeled = parts[0]
		} else {
			item.object = parts[0]
		}
		refs[name] = item
	}
	result := make([]catalog.Tag, 0, len(refs))
	seen := map[string]bool{}
	for name, item := range refs {
		version := strings.TrimPrefix(name, "v")
		if seen[version] {
			return nil, ErrAmbiguous
		}
		seen[version] = true
		commit := item.object
		if item.peeled != "" {
			commit = item.peeled
		}
		if commit != "" {
			result = append(result, catalog.Tag{Name: name, Version: version, Commit: commit})
		}
	}
	sort.Slice(result, func(i, j int) bool { return semver.Compare("v"+result[i].Version, "v"+result[j].Version) > 0 })
	return result, nil
}
