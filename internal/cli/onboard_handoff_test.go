package cli

import (
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/factile/factile/pkg/factile"
	"github.com/factile/factile/pkg/remotesource"
	"github.com/factile/factile/pkg/vfs"
)

// Inspect the first downloaded snapshot while the next required check is in flight.
type observePin struct {
	http.RoundTripper
	check func()
}

func (o observePin) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Path == "/api/v1/sources/resolve" && r.URL.Query().Get("revision") == "pin1" {
		o.check()
	}
	return o.RoundTripper.RoundTrip(r)
}

func TestProjectJoinStaging(t *testing.T) {
	for _, workspace := range []string{"new", "existing"} {
		for _, failure := range []string{"pin-denied", "binding-changed"} {
			t.Run(workspace+"/"+failure, func(t *testing.T) {
				dir := t.TempDir()
				if workspace == "existing" {
					dir = patchWorkspace(t)
				}
				// Both CLI callers pass a canonical checkout to connectVerifiedProject.
				dir, err := filepath.Abs(dir)
				if err != nil {
					t.Fatal(err)
				}
				dir, err = filepath.EvalSymlinks(dir)
				if err != nil {
					t.Fatal(err)
				}
				fixture := newProjectFixture(t)
				fixture.mode.Store(failure)
				client, err := remotesource.NewDefaultClient()
				if err != nil {
					t.Fatal(err)
				}
				session, detail, err := client.Project(t.Context(), vfs.ProjectReference{Name: projectName, ID: "project_123"})
				if err != nil {
					t.Fatal(err)
				}
				temp := t.TempDir()
				for _, key := range []string{"TMPDIR", "TEMP", "TMP"} {
					t.Setenv(key, temp)
				}
				observed := false
				binding := filepath.Join(dir, vfs.ProjectFilename)
				const other = "[project]\nname = \"acme/forecast\"\nid = \"project_other\"\n"
				session.Auth.HTTPClient.Transport = observePin{session.Auth.HTTPClient.Transport, func() {
					observed = true
					if entries, err := filepath.Glob(filepath.Join(dir, ".factile-connect-*")); err != nil || len(entries) > 0 {
						t.Error("staged project data inside the checkout")
					}
					if entries, err := os.ReadDir(temp); err != nil || len(entries) != 1 {
						t.Error("expected one temporary workspace")
					} else if info, err := entries[0].Info(); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
						t.Error("staged data must be private")
					}
					files, err := filepath.Glob(filepath.Join(temp, ".factile-connect-*", ".factile/cache/remote/*/*/guide.md"))
					if err != nil || len(files) != 1 {
						t.Error("expected one staged snapshot in the private temp directory")
					} else if doc, err := os.ReadFile(files[0]); err != nil || !strings.Contains(string(doc), "Confidential watermark rev1") {
						t.Error("expected the first private source")
					}
					if failure == "binding-changed" {
						writeCLITestFile(t, binding, other)
					}
				}}
				_, _, err = connectVerifiedProject(t.Context(), dir, session, detail)
				want := "project_incomplete"
				if failure == "binding-changed" {
					want = factile.ErrInvalidWorkspace
				}
				if !observed || factile.ErrorCode(err) != want {
					t.Fatalf("expected %s after the first private download, got %v", want, err)
				}
				if entries, err := os.ReadDir(temp); err != nil || len(entries) != 0 {
					t.Fatal("temporary snapshots survived a failed join")
				}
				if _, err := os.Stat(filepath.Join(dir, vfs.StateDirname)); !os.IsNotExist(err) {
					t.Error("failed join created cache state")
				}
				if workspace == "new" {
					if _, err := os.Stat(vfs.ManifestPath(dir)); !os.IsNotExist(err) {
						t.Error("failed join initialized the checkout")
					}
				}
				if data, err := os.ReadFile(binding); (failure == "binding-changed" && string(data) != other) ||
					(failure == "pin-denied" && !os.IsNotExist(err)) {
					t.Fatal("failed join changed the binding")
				}
			})
		}
	}
}

func TestProjectJoinRejectsCheckoutTemp(t *testing.T) {
	workspace := patchWorkspace(t)
	fixture := newProjectFixture(t)
	check := func(temp string) {
		t.Helper()
		for _, key := range []string{"TMPDIR", "TEMP", "TMP"} {
			t.Setenv(key, temp)
		}
		projectError(t, workspace, "invalid_workspace", "connect", projectName, "--quiet")
		if fixture.fetches.Load() != 0 {
			t.Fatal("downloaded into an unsafe temporary directory")
		}
	}
	link := filepath.Join(t.TempDir(), "alias")
	check(workspace)
	if err := os.Symlink(workspace, link); err != nil {
		t.Skip(err)
	}
	check(link)
}

func TestProjectJoinTempGitMarkers(t *testing.T) {
	for _, kind := range []string{"empty directory", "empty file", "git directory", "git file"} {
		t.Run(kind, func(t *testing.T) {
			parent := t.TempDir()
			temp := filepath.Join(parent, "tmp")
			if err := os.Mkdir(temp, 0700); err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "empty directory":
				if err := os.Mkdir(filepath.Join(parent, ".git"), 0700); err != nil {
					t.Fatal(err)
				}
			case "empty file":
				writeCLITestFile(t, filepath.Join(parent, ".git"), "")
			case "git directory":
				cliGitRun(t, parent, "init")
			case "git file":
				cliGitRun(t, parent, "init", "--separate-git-dir", filepath.Join(t.TempDir(), "metadata"))
			}
			workspace := patchWorkspace(t)
			fixture := newProjectFixture(t)
			for _, key := range []string{"TMPDIR", "TEMP", "TMP"} {
				t.Setenv(key, temp)
			}
			if strings.HasPrefix(kind, "empty") {
				runCLIJSON[remotesource.ProjectDetail](t, "--workspace", workspace, "connect", projectName, "--quiet", "--json")
				return
			}
			// A nearer empty marker must not hide the enclosing worktree.
			writeCLITestFile(t, filepath.Join(temp, ".git"), "")
			projectError(t, workspace, "invalid_workspace", "connect", projectName, "--quiet")
			if fixture.fetches.Load() != 0 {
				t.Fatal("downloaded into a Git worktree")
			}
		})
	}
}

func TestOnboardingHandoff(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	setup := runCLIJSON[setupResult](t, "setup", "codex", "--offline", "--json")
	ref, err := os.ReadFile(filepath.Join(filepath.Dir(setup.SkillPath), "references", "connection.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, block, ok := strings.Cut(string(ref), "```toml\n")
	preview, _, closed := strings.Cut(block, "```")
	if !ok || !closed {
		t.Fatal("missing binding preview in the installed handoff")
	}

	t.Run("reviewed binding", func(t *testing.T) {
		fixture := newProjectFixture(t)
		t.Chdir(patchWorkspace(t))
		read := func(path string) factile.Concept {
			return runCLIJSON[factile.ConceptResult](t, "--workspace", ".", "read", path, "--json").Concept
		}
		local := read("/guide")
		projectError(t, ".", "concept_not_found", "read", rulePath)
		writeCLITestFile(t, vfs.ProjectFilename, preview)

		t.Run("exact root", func(t *testing.T) {
			if err := os.Mkdir("child", 0700); err != nil {
				t.Fatal(err)
			}
			t.Chdir("child")
			projectError(t, ".", "invalid_workspace", "connect", "--quiet")
			if files, err := os.ReadDir("."); err != nil || len(files) != 0 {
				t.Fatal("attempted to inherit the parent binding")
			}
		})
		fixture.mode.Store("wrong-id")
		projectError(t, ".", "permission_denied", "connect", "--quiet")
		fixture.mode.Store("pin-denied")
		projectError(t, ".", "project_incomplete", "connect", "--quiet")
		if binding, err := os.ReadFile(vfs.ProjectFilename); err != nil || string(binding) != preview {
			t.Fatal("failed join changed the reviewed binding")
		}
		if _, err := os.Stat(".factile/cache/remote"); !os.IsNotExist(err) {
			t.Error("failed first join retained remote data")
		}

		fixture.mode.Store("")
		runCLIJSON[remotesource.ProjectDetail](t, "--workspace", ".", "connect", "--quiet", "--json")
		status := runCLIJSON[factile.SummaryResult](t, "--workspace", ".", "status", "--json")
		if status.Project == nil || status.Project.Project.ID != "project_123" || len(status.Project.Sources) != 2 ||
			status.ProjectCheck == nil || status.ProjectCheck.RequiredAccess != "passed" {
			t.Fatal("status did not confirm the expected project and sources")
		}
		if read("/guide").Revision != local.Revision || read(rulePath).Origin["revision"] != "rev1" {
			t.Fatal("expected unchanged local evidence and the selected source revision")
		}
		pin := read(gitPath).Origin
		if pin["policy"] != "pin" || pin["revision"] != "pin1" || pin["git_commit"] != "abc123" || pin["bundle_link_id"] != "git-link" {
			t.Fatal("missing pin provenance", pin)
		}
		t.Setenv("FACTILE_TOKEN", "")
		physical := runCLIJSON[factile.ConceptResult](t, "--okf-bundle", ".", "read", "/guide", "--json")
		if physical.Concept.Revision != local.Revision || physical.ProjectCheck != nil || physical.Concept.Origin["project"] != "" {
			t.Fatal("physical read depended on the signed-out project")
		}
		projectError(t, ".", "auth_required", "read", rulePath)
	})

	t.Run("private link", func(t *testing.T) {
		dir := patchWorkspace(t)
		f := terminalFixture(t)
		seed := terminalRun(t, newForecast, "", "", "")
		terminalRun(t, newForecast, seed.Approval, "", "")
		f.mode = "member"
		t.Chdir(dir)
		plan := terminalRun(t, selectForecast, "", ".", "")
		if plan.Status != "preview" || plan.Action != "select" || plan.Approval == "" || plan.Change != nil ||
			plan.Requested.ProjectID != "project_123" || plan.Checkout == nil || plan.Checkout.Binding != nil {
			t.Fatal("expected a selection-only preview")
		}

		// Another project takes the reviewed slug between preview and apply.
		project := f.detail["project"].(map[string]any)
		project["project_id"] = "project_other"
		terminalRun(t, selectForecast, plan.Approval, ".", "ambiguous_source")
		if _, err := os.Stat(vfs.ProjectFilename); !os.IsNotExist(err) || f.writes != 1 {
			t.Fatal("project mismatch wrote a binding or changed the catalog")
		}
		project["project_id"] = "project_123"
		plan = terminalRun(t, selectForecast, "", ".", "")
		got := terminalRun(t, selectForecast, plan.Approval, ".", "")
		binding, err := os.ReadFile(vfs.ProjectFilename)
		if err != nil || string(binding) != preview || got.Status != "selected" || f.writes != 1 ||
			got.Verified == nil || got.Verified.Project.ID != "project_123" {
			t.Fatal("the member did not join the reviewed project without catalog changes")
		}
	})

	t.Run("denied before binding", func(t *testing.T) {
		fixture := newProjectFixture(t)
		t.Chdir(patchWorkspace(t))
		const sentinel = ".factile/cache/remote/existing"
		writeCLITestFile(t, sentinel, "keep")
		fixture.mode.Store("pin-denied")
		projectError(t, ".", "project_incomplete", "connect", projectName, "--quiet")
		if _, err := os.Stat(vfs.ProjectFilename); !os.IsNotExist(err) || fixture.fetches.Load() != 1 {
			t.Fatal("expected one successful download before the required pin failed")
		}
		files, err := os.ReadDir(".factile/cache/remote")
		if err != nil || len(files) != 1 || files[0].Name() != "existing" {
			t.Fatal("first connection left a partial project cache")
		}
		if leftover, err := filepath.Glob(".factile-connect-*"); err != nil || len(leftover) != 0 {
			t.Fatal("failed join left staging files")
		}
		fixture.mode.Store("")
		runCLIJSON[remotesource.ProjectDetail](t, "--workspace", ".", "connect", projectName, "--quiet", "--json")
		runCLIJSON[factile.SummaryResult](t, "--workspace", ".", "status", "--json")
		if fixture.fetches.Load() != 3 {
			t.Fatal("retry did not reuse the two verified snapshots")
		}
		if data, err := os.ReadFile(sentinel); err != nil || string(data) != "keep" {
			t.Fatal("pre-existing cache changed")
		}
	})
}
