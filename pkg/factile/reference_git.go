package factile

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/factile/factile/pkg/gitsource"
	"github.com/factile/factile/pkg/vfs"
)

var commitID = regexp.MustCompile(`^[a-fA-F0-9]{40}$`)

// Strip transport, login and query data. Local paths are never portable hints.
func repositoryLocation(raw string) string {
	raw = strings.TrimPrefix(raw, "git+")
	var location string
	if u, err := url.Parse(raw); err == nil && (u.Scheme == "https" || u.Scheme == "http" || u.Scheme == "ssh" || u.Scheme == "git") {
		location = u.Hostname() + u.Path
	} else if strings.HasPrefix(raw, "git@") {
		location = strings.Replace(strings.TrimPrefix(raw, "git@"), ":", "/", 1)
	}
	location = strings.TrimSuffix(strings.TrimSuffix(location, "/"), ".git")
	if gitLocation.MatchString(location) {
		return location
	}
	return ""
}

func referenceLocation(ctx context.Context, m vfs.Mount) (git, cloud string) {
	switch m.Kind {
	case vfs.SourceKindGit:
		git = repositoryLocation(m.Source)
	case vfs.SourceKindFactile:
		if hint := strings.TrimPrefix(m.Source, "factile://"); cloudLocation.MatchString(hint) {
			cloud = hint
		}
	case vfs.SourceKindLocal:
		runner := gitsource.NewRunner()
		runner.Timeout = 3 * time.Second
		if data, err := runner.Run(ctx, m.SourcePath, "config", "--local", "--get", "remote.origin.url"); err == nil {
			git = repositoryLocation(strings.TrimSpace(string(data)))
		}
	}
	return
}

func referenceSource(ctx context.Context, t vfs.Target) (git, cloud, rev string) {
	m := t.Mount
	git, cloud = referenceLocation(ctx, m)
	if m.SourceStatus != nil {
		if selectorText.MatchString(m.SourceStatus.SelectedRevision) && !strings.Contains(m.SourceStatus.SelectedRevision, "..") {
			rev = m.SourceStatus.SelectedRevision
		}
		return
	}
	if m.Kind != vfs.SourceKindLocal {
		return
	}
	runner := gitsource.NewRunner()
	runner.Timeout = 3 * time.Second
	head, err := runner.Run(ctx, m.SourcePath, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return
	}
	sha := strings.TrimSpace(string(head))
	if !commitID.MatchString(sha) {
		return
	}
	// Check the actual bytes, including unstaged edits, before offering a permalink.
	if t.Kind == vfs.TargetConcept {
		store, err := storeForMount(m)
		if err != nil {
			return
		}
		data, _, err := store.ReadConcept(t.ConceptID)
		if err != nil || !sameGitFile(ctx, runner, m.SourcePath, sha, t.RelPath, data) {
			return
		}
	} else {
		status, err := runner.Run(ctx, m.SourcePath, "--no-optional-locks", "--literal-pathspecs", "status", "--porcelain", "--untracked-files=all", "--", filepath.Join(".", t.RelPath))
		if err != nil || len(status) != 0 {
			return
		}
	}
	manifest, err := os.ReadFile(vfs.ManifestPath(m.SourcePath))
	if err == nil && sameGitFile(ctx, runner, m.SourcePath, sha, vfs.ManifestFilename, manifest) {
		rev = sha
	}
	return
}

func sameGitFile(ctx context.Context, runner gitsource.Runner, dir, sha, name string, data []byte) bool {
	blob, err := runner.Run(ctx, dir, "cat-file", "blob", sha+":./"+name)
	return err == nil && bytes.Equal(data, blob)
}

// Resolve only local commits and named branches/tags. Never switch the checkout,
// process a revision expression from the URL, or load historic mount descriptors.
func gitReferenceSnapshot(ctx context.Context, dir string, ref Reference) (string, string, error) {
	unavailable := NewError(ErrRevisionNotAvailable, "This Git revision is not available in the local bundle.")
	runner := gitsource.NewRunner()
	sha := strings.ToLower(ref.Revision)
	if ref.Ref != "" {
		for _, prefix := range []string{"refs/heads/", "refs/tags/"} {
			out, err := runner.Run(ctx, dir, "rev-parse", "--verify", "--end-of-options", prefix+ref.Ref+"^{commit}")
			if err != nil {
				continue
			}
			resolved := strings.TrimSpace(string(out))
			if sha != "" && sha != resolved {
				return "", "", NewError(ErrAmbiguousTarget, "Both a tag and branch match. Use an exact revision.")
			}
			sha = resolved
		}
	}
	if !commitID.MatchString(sha) {
		return "", "", unavailable
	}
	data, err := runner.Run(ctx, dir, "archive", "--format=tar", sha, "--", "*.md", vfs.ManifestFilename)
	if err != nil {
		return "", "", unavailable
	}
	root, err := os.MkdirTemp("", "factile-reference-*")
	if err != nil {
		return "", "", err
	}
	if err := extractReference(root, data); err != nil {
		os.RemoveAll(root)
		return "", "", unavailable
	}
	return root, sha, nil
}

func extractReference(dir string, data []byte) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	r := tar.NewReader(bytes.NewReader(data))
	for {
		header, err := r.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if header.Typeflag != tar.TypeReg {
			continue
		}
		name, err := filepath.Localize(header.Name)
		if err != nil || !filepath.IsLocal(name) {
			return os.ErrInvalid
		}
		if err := root.MkdirAll(filepath.Dir(name), 0700); err != nil {
			return err
		}
		contents, err := io.ReadAll(r)
		if err != nil {
			return err
		}
		if err := root.WriteFile(name, contents, 0600); err != nil {
			return err
		}
	}
}
