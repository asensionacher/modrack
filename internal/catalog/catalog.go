package catalog

import (
	"context"
	"errors"
	"net/url"
	"path"
	"regexp"
	"strings"

	"golang.org/x/mod/semver"
)

var (
	ErrNotFound = errors.New("module not found")
	ErrConflict = errors.New("module version already exists")
	ErrInvalid  = errors.New("invalid module")
	identifier  = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9_-]{0,62}[a-z0-9])?$`)
	commitHash  = regexp.MustCompile(`^[a-f0-9]{40}$`)
)

type Version struct {
	Namespace    string `json:"namespace"`
	Name         string `json:"name"`
	Provider     string `json:"provider"`
	Version      string `json:"version"`
	Description  string `json:"description"`
	Repository   string `json:"repository"`
	Commit       string `json:"commit"`
	Subdirectory string `json:"subdirectory,omitempty"`
	CreatedAt    string `json:"created_at,omitempty"`
}

type Module struct {
	Namespace  string    `json:"namespace"`
	Name       string    `json:"name"`
	Provider   string    `json:"provider"`
	Repository string    `json:"repository"`
	Versions   []Version `json:"versions"`
	Downloads  int64     `json:"downloads"`
}

type DownloadStats struct {
	Week  int64 `json:"week"`
	Month int64 `json:"month"`
	Year  int64 `json:"year"`
	Total int64 `json:"total"`
}

type Tag struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Commit  string `json:"commit"`
	Enabled bool   `json:"enabled"`
	Moved   bool   `json:"moved"`
	Missing bool   `json:"missing"`
}

type Selection struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Commit  string `json:"commit"`
}

type Store interface {
	Modules(context.Context) ([]Module, error)
	Register(context.Context, Module) error
	Delete(context.Context, string, string, string) error
	Module(context.Context, string, string, string) (Module, error)
	Selections(context.Context, string, string, string) ([]Tag, error)
	Select(context.Context, Module, []Selection) error
	Versions(context.Context, string, string, string) ([]Version, error)
	Get(context.Context, string, string, string, string) (Version, error)
	RecordDownload(context.Context, string, string, string, string) (Version, error)
	DownloadStats(context.Context, string, string, string, string) (DownloadStats, error)
}

func ValidateModule(m Module) error {
	if !identifier.MatchString(m.Namespace) || !identifier.MatchString(m.Name) || !identifier.MatchString(m.Provider) {
		return ErrInvalid
	}
	u, err := url.Parse(m.Repository)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" ||
		u.Fragment != "" || u.Opaque != "" || u.Path == "" || strings.HasSuffix(u.Path, "/") ||
		strings.ContainsAny(m.Repository, "\r\n\t ") {
		return ErrInvalid
	}
	return nil
}

func ValidVersion(version string) bool {
	core := strings.SplitN(strings.SplitN(version, "-", 2)[0], "+", 2)[0]
	return semver.IsValid("v"+version) && strings.Count(core, ".") == 2
}

func Validate(v Version) error {
	if !identifier.MatchString(v.Namespace) || !identifier.MatchString(v.Name) || !identifier.MatchString(v.Provider) {
		return ErrInvalid
	}
	if !ValidVersion(v.Version) || !commitHash.MatchString(v.Commit) {
		return ErrInvalid
	}
	u, err := url.Parse(v.Repository)
	if err != nil || u.Hostname() == "" || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" ||
		(u.Scheme != "https" && u.Scheme != "ssh") || u.Path == "" || strings.HasSuffix(u.Path, "/") ||
		strings.ContainsAny(v.Repository, "\r\n\t ") {
		return ErrInvalid
	}
	if u.User != nil {
		_, hasPassword := u.User.Password()
		if u.Scheme != "ssh" || u.User.Username() != "git" || hasPassword {
			return ErrInvalid
		}
	}
	if v.Subdirectory != "" && (strings.HasPrefix(v.Subdirectory, "/") ||
		path.Clean(v.Subdirectory) != v.Subdirectory || v.Subdirectory == "." ||
		strings.HasPrefix(v.Subdirectory, "../") || strings.ContainsAny(v.Subdirectory, "?#\\\r\n\t ")) {
		return ErrInvalid
	}
	if len(v.Description) > 500 {
		return ErrInvalid
	}
	return nil
}

func GitSource(v Version) string {
	source := "git::" + v.Repository
	if v.Subdirectory != "" {
		source += "//" + v.Subdirectory
	}
	return source + "?ref=" + v.Commit
}
