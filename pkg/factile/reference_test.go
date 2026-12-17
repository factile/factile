package factile

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func referenceFile(t *testing.T, dir, name, data string) {
	t.Helper()
	filename := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(filename), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filename, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func referenceFixture(t *testing.T, name, id string) (string, *LocalWorkspace) {
	dir := t.TempDir()
	referenceFile(t, dir, "factile.toml", "version = 2\n[workspace]\nroot = \"docs\"\n")
	manifest := "version = 2\n[bundle]\nname = \"" + name + "\"\n"
	if id != "" {
		manifest += "id = \"" + id + "\"\n"
	}
	referenceFile(t, dir, "docs/factile.toml", manifest)
	referenceFile(t, dir, "docs/design/login.md", "---\ntype: Guide\n---\n# Login\n\n## Step one\n")
	return dir, NewWorkspace(WorkspaceOptions{Workspace: dir})
}

func TestReferences(t *testing.T) {
	ctx := context.Background()
	t.Setenv("FACTILE_CONFIG_DIR", t.TempDir())
	dir, ws := referenceFixture(t, "HUP Admin", "7KT4M2P9X6QS")
	links, err := ws.Links(ctx, "/design/login.md", "step-one")
	if err != nil || links.URL != "https://factile.com/r/#HUP%20Admin/design/login?id=7KT4M2P9X6QS&section=step-one" || links.Permalink != "" {
		t.Fatal(links, err)
	}
	outer, parent := referenceFixture(t, "HUP Admin", "")
	referenceFile(t, outer, "docs/other.mount.toml", "source = \""+filepath.ToSlash(filepath.Join(dir, "docs"))+"\"\nwritable = false\n")
	for _, raw := range []string{links.URL, "#renamed/design/login?id=7KT4M2P9X6QS&section=step-one", "factile-open://HUP%20Admin/design/login?id=7KT4M2P9X6QS&section=step-one"} {
		got, err := parent.ResolveReference(ctx, raw, false)
		if err != nil || got.Path != "/other/design/login" || got.Section != "step-one" {
			t.Fatal(got, err)
		}
	}
	again, err := parent.Links(ctx, "/other/design/login", "step-one")
	if err != nil || links.URL != again.URL {
		t.Fatal(again, err)
	}
	if _, err := parent.ResolveReference(ctx, "#HUP%20Admin/design/login", false); ErrorCode(err) != ErrAmbiguousTarget {
		t.Fatal(err)
	}
	if _, err := parent.ResolveReference(ctx, "#HUP%20Admin/other/design/login?id=invalidID", false); err == nil {
		t.Fatal("accepted wrong identity")
	}
	if err := ws.Remember(); err != nil {
		t.Fatal(err)
	}
	outside := NewWorkspace(WorkspaceOptions{WorkDir: t.TempDir()})
	if _, err := outside.ResolveReference(ctx, links.URL, false); err == nil {
		t.Fatal("registry used without opt-in")
	}
	if got, err := outside.ResolveReference(ctx, links.URL, true); err != nil || got.Path != "/design/login" {
		t.Fatal(got, err)
	}
	if err := os.Remove(filepath.Join(dir, "factile.toml")); err != nil {
		t.Fatal(err)
	}
	if _, err := outside.ResolveReference(ctx, links.URL, true); err == nil {
		t.Fatal("stale registry entry resolved")
	}
}

func TestReferenceValidation(t *testing.T) {
	if ref, err := ParseReference("#guide/doc.md"); err != nil || ref.Path != "/doc" {
		t.Fatal(ref, err)
	}
	for _, raw := range []string{"#a/...md", "#a/.git.md", "#a/.md", "#a/..md.md"} {
		if _, err := ParseReference(raw); err == nil {
			t.Error(raw)
		}
	}
	for _, raw := range []string{"https://attacker.test/r/#guide", "https://factile.com/r/?x=1#guide", "factile://a/b", "#", "#../x", "#x/%2e%2e", "#x/foo%2fbar", "#x/%5c", "#x/%00", "#x//b", "#x/.git/config", "#x?git=file:///home/user", "#x?git=foo@github.com/a/b", "#x?cloud=../secret", "#x?ref=a&rev=b", "#x?ref=--evil", "#x?section=a&section=b", "#x?foo=bar", "#x?section=%0a", "#x/%zz"} {
		if _, err := ParseReference(raw); err == nil {
			t.Error(raw)
		}
	}
	for _, s := range []string{"https://token:secret@github.com/hup/admin.git?key=secret", "git@github.com:hup/admin.git", "ssh://git@github.com/hup/admin.git"} {
		if got := repositoryLocation(s); got != "github.com/hup/admin" {
			t.Error(got)
		}
	}
}

func TestReferenceGitPin(t *testing.T) {
	ctx := context.Background()
	dir, ws := referenceFixture(t, "hup", "")
	git := func(args ...string) string {
		command := exec.Command("git", append([]string{"-c", "user.name=Local", "-c", "user.email=local@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
		command.Dir = dir
		data, err := command.CombinedOutput()
		if err != nil {
			t.Fatal(string(data), err)
		}
		return strings.TrimSpace(string(data))
	}
	git("init", "-b", "main")
	git("add", "docs", "factile.toml")
	git("commit", "-m", "original")
	git("tag", "v1")
	git("remote", "add", "origin", "git@github.com:acme/handbook.git")
	links, err := ws.Links(ctx, "/design/login", "")
	if err != nil || !strings.HasSuffix(links.Permalink, "?rev="+git("rev-parse", "HEAD")) || !strings.HasSuffix(links.WithSource, "?git=github.com/acme/handbook") {
		t.Fatal(links, err)
	}
	outer, parent := referenceFixture(t, "hup", "")
	referenceFile(t, outer, "docs/other.mount.toml", "source = \""+filepath.ToSlash(filepath.Join(dir, "docs"))+"\"\nwritable = false\n")
	if target, err := parent.ResolveReference(ctx, links.WithSource, false); err != nil || target.Path != "/other/design/login" {
		t.Fatal(target, err)
	}
	if _, err := ws.ResolveReference(ctx, "#hup/design/login?git=github.com/acme/different", false); ErrorCode(err) != ErrMountNotFound {
		t.Fatal("matched repository with conflicting origin", err)
	}
	referenceFile(t, dir, "docs/design/login.md", "---\ntype: Guide\n---\nChanged\n")
	dirty, err := ws.Links(ctx, "/design/login", "")
	if err != nil || dirty.Permalink != "" {
		t.Fatal(dirty, err)
	}
	git("commit", "-am", "second")
	for _, raw := range []string{links.Permalink, "#hup/design/login?ref=v1"} {
		target, err := ws.ResolveReference(ctx, raw, false)
		if err != nil {
			t.Fatal(err)
		}
		document, err := target.Workspace.Read(ctx, target.Path, ReadOptions{})
		target.Close()
		if err != nil || !strings.Contains(document.Concept.Markdown, "Step one") {
			t.Fatal(document, err)
		}
	}
	if git("branch", "--show-current") != "main" || git("status", "--porcelain") != "" {
		t.Fatal("working copy changed")
	}
	if _, err := ws.ResolveReference(ctx, "#hup/design/login?rev=deadbeef", false); ErrorCode(err) != ErrRevisionNotAvailable {
		t.Fatal(err)
	}
}
