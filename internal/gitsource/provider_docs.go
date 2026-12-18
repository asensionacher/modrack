package gitsource

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/asensionacher/tfplatform/internal/provider"
)

// ProviderDocs reads Markdown from a single cached Git commit without a checkout.
func (c *Cache) ProviderDocs(ctx context.Context, repository, commit, directory string) (map[string]string, error) {
	if !sha.MatchString(commit) || !provider.ValidDocumentationDir(directory) {
		return nil, ErrFetch
	}
	if directory == "" {
		directory = "docs"
	}
	unlock, err := c.lock(ctx, repository)
	if err != nil {
		return nil, err
	}
	defer unlock()
	dir, env, err := c.resolver.environment(repository)
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	repo := c.mirror(repository)
	if snapshot, err := c.SnapshotPath(repository, commit); err == nil {
		repo = snapshot
	}
	if _, err := os.Stat(repo); err != nil {
		return nil, ErrNotCached
	}
	ctx, cancel := context.WithTimeout(ctx, 24*time.Second)
	defer cancel()
	run := func(args ...string) ([]byte, error) { return runGit(ctx, env, nil, args...) }
	args := []string{"--git-dir=" + repo, "ls-tree", "-r", "-z", commit}
	if directory != "." {
		args = append(args, "--", ":(literal)"+directory, ":(literal)README.md", ":(literal)README.markdown")
	}
	listing, err := run(args...)
	if err != nil {
		return nil, err
	}
	docs := map[string]string{}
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
		lower := strings.ToLower(name)
		isReadme := lower == "readme.md" || lower == "readme.markdown"
		inDirectory := directory == "." || strings.HasPrefix(name, directory+"/")
		if len(fields) != 3 || (fields[0] != "100644" && fields[0] != "100755") ||
			fields[1] != "blob" || !sha.MatchString(fields[2]) || len(name) > 240 ||
			strings.ContainsAny(name, "\\\r\n\t") ||
			!(isReadme || (inDirectory && strings.HasSuffix(lower, ".md"))) {
			continue
		}
		if len(docs) >= 128 {
			return nil, ErrFetch
		}
		rawSize, err := run("--git-dir="+repo, "cat-file", "-s", fields[2])
		var size int
		if err != nil {
			return nil, err
		}
		if _, err := fmt.Sscanf(string(rawSize), "%d", &size); err != nil || size < 0 || size > 1<<20 || total+size > 4<<20 {
			return nil, ErrFetch
		}
		content, err := run("--git-dir="+repo, "cat-file", "blob", fields[2])
		if err != nil || len(content) != size {
			return nil, ErrFetch
		}
		key := name
		if !isReadme {
			relative := name
			if directory != "." {
				relative = strings.TrimPrefix(name, directory+"/")
			}
			key = "docs/" + relative
		}
		docs[key] = string(content)
		total += size
	}
	return docs, nil
}
