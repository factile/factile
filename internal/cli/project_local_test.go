package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/factile/factile/pkg/factile"
	"github.com/factile/factile/pkg/remotesource"
	"github.com/factile/factile/pkg/vfs"
)

func TestProjectLocalInspection(t *testing.T) {
	for _, tc := range []struct{ mode, code string }{
		{"signed-out", "auth_required"},
		{"outage", "remote_source_unavailable"},
		{"revoked", "permission_denied"},
		{"membership-lost", "project_not_found"},
		{"wrong-id", "permission_denied"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			fixture := newProjectFixture(t)
			dir := patchWorkspace(t)
			sibling := patchWorkspace(t)
			writeCLITestFile(t, filepath.Join(dir, "local.mount.toml"), "source = \""+filepath.ToSlash(sibling)+"\"\nwritable = false\n")
			run := func(args ...string) map[string]any {
				t.Helper()
				return runCLIJSON[map[string]any](t, append([]string{"--workspace", dir, "--json"}, args...)...)
			}
			before := run("read", "/guide")["concept"].(map[string]any)
			if run("validate", "/")["valid"] != true || len(run("status")["sources"].([]any)) != 1 {
				t.Fatal("unexpected local baseline")
			}
			run("connect", projectName)
			run("read", rulePath)
			switch tc.mode {
			case "signed-out":
				t.Setenv("FACTILE_TOKEN", "")
			case "outage":
				offline := httptest.NewServer(http.NotFoundHandler())
				offline.Close()
				t.Setenv("FACTILE_SERVER", offline.URL)
			default:
				fixture.mode.Store(tc.mode)
			}
			for _, args := range [][]string{{"read", "/guide"}, {"read", "/local/guide"}, {"validate", "/"}, {"status"}, {"mounts"}} {
				result := run(args...)
				check, ok := result["project_check"].(map[string]any)
				if !ok || check["scope"] != "local" || check["required_access"] != "unknown" || check["code"] != tc.code || result["project"] != nil {
					t.Fatalf("%v: expected local result with unknown requirements: %v", args, result)
				}
				switch args[0] {
				case "read":
					if result["concept"].(map[string]any)["revision"] != before["revision"] {
						t.Fatal("local revision changed")
					}
				case "validate":
					if result["valid"] != true {
						t.Fatal(result)
					}
				case "status":
					if len(result["sources"].([]any)) != 1 {
						t.Fatal(result)
					}
				}
				for _, hidden := range []string{"Confidential watermark", "rules-link", "factile://acme", ruleMount, "pin1", projectToken} {
					if strings.Contains(fmtJSON(result), hidden) {
						t.Fatalf("%v disclosed %s", args, hidden)
					}
				}
				var out, stderr bytes.Buffer
				if exit := Run(t.Context(), append([]string{"--workspace", dir}, args...), nil, &out, &stderr); exit != 0 || !strings.Contains(out.String(), "Local only") {
					t.Fatalf("%v exit=%d %s %s", args, exit, out.String(), stderr.String())
				}
				if args[0] == "status" {
					header, _, _ := strings.Cut(out.String(), "Knowledge:")
					if !strings.Contains(header, "Scope: local") || !strings.Contains(header, "Required access: unknown") {
						t.Fatalf("missing local scope or access in status header: %s", header)
					}
				}
			}
			for _, args := range [][]string{{"read", rulePath}, {"read", "#rules/guide"}, {"link", rulePath}, {"context", "/", "watermark", "--passages"}, {"search", "/", "watermark"}, {"refresh", ruleMount}, {"write", "/guide", "--rev", before["revision"].(string), "--body", "-"}} {
				projectError(t, dir, tc.code, args...)
			}
			// A locally added file must never replace the previously authorized source.
			writeCLITestFile(t, filepath.Join(dir, "library/rules/guide.md"), "---\ntype: Guide\n---\nImpostor.\n")
			projectError(t, dir, tc.code, "read", rulePath)
		})
	}
}

func TestProjectUnavailableViewAndRoot(t *testing.T) {
	for _, kind := range []string{"file", "mount"} {
		t.Run(kind, func(t *testing.T) {
			fixture := newProjectFixture(t)
			dir := patchWorkspace(t)
			runCLIJSON[remotesource.ProjectDetail](t, "--workspace", dir, "connect", projectName, "--json")
			writeCLITestFile(t, filepath.Join(dir, "factile.views.toml"), `[[views]]
id = "local"
paths = ["/guide"]
[[views]]
id = "mixed"
paths = ["/guide", "/library"]
`)
			writeCLITestFile(t, filepath.Join(dir, "library/notes.md"), "---\ntype: Guide\n---\nLocal.\n")
			code := "permission_denied"
			if kind == "file" {
				t.Setenv("FACTILE_TOKEN", "")
				code = "auth_required"
			} else {
				fixture.mode.Store("revoked")
			}
			// Even with no collision, the local parent omits selected project evidence.
			projectError(t, dir, code, "validate", "/", "--view", "mixed")
			if kind == "file" {
				writeCLITestFile(t, filepath.Join(dir, "library/rules/guide.md"), "---\ntype: Guide\n---\nImpostor.\n")
			} else {
				writeCLITestFile(t, filepath.Join(dir, "library/rules.mount.toml"), "source = \""+filepath.ToSlash(patchWorkspace(t))+"\"\nwritable = false\n")
			}
			for _, args := range [][]string{{"validate", "/"}, {"status"}, {"mounts"}, {"validate", "/", "--view", "mixed"}} {
				projectError(t, dir, code, args...)
			}
			runCLIJSON[factile.ConceptResult](t, "--workspace", dir, "read", "/guide", "--json")
			result := runCLIJSON[factile.ValidationResult](t, "--workspace", dir, "validate", "/", "--view", "local", "--json")
			if !result.Valid || result.ProjectCheck == nil || result.ProjectCheck.Scope != "local" {
				t.Fatalf("local view: %+v", result)
			}
		})
	}
}

func TestProjectScopedCoverage(t *testing.T) {
	fixture := newProjectFixture(t)
	dir := patchWorkspace(t)
	writeCLITestFile(t, filepath.Join(dir, "local.mount.toml"), "source = \""+filepath.ToSlash(patchWorkspace(t))+"\"\nwritable = false\n")
	writeCLITestFile(t, filepath.Join(dir, "factile.views.toml"), "[[views]]\nid = \"local\"\npaths = [\"/guide\", \"/local\"]\n")
	runCLIJSON[remotesource.ProjectDetail](t, "--workspace", dir, "connect", projectName, "--json")
	fixture.mode.Store("pin-denied")
	fixture.pinRequests.Store(0)
	for _, args := range [][]string{
		{"validate", "/local"}, {"read", "/guide"}, {"read", rulePath},
		{"stat", "/guide"}, {"list", "/local"}, {"list", "/", "--view", "local", "--brief"},
		{"graph", "/", "--view", "local"}, {"context", "/", "Guide", "--view", "local"},
		{"validate", "/", "--view", "local"}, {"search", "/", "Guide", "--view", "local"},
		{"search", "/local", "Guide"}, {"context", "/local", "Guide"}, {"context", "/local", "Guide", "--passages"}, {"graph", "/local"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			result := runCLIJSON[map[string]any](t, append([]string{"--workspace", dir, "--json"}, args...)...)
			check, ok := result["project_check"].(map[string]any)
			if !ok || check["scope"] != "scoped" || check["required_access"] != "unchecked" {
				t.Fatalf("scoped operation with unchecked requirements: %v", check)
			}
			var out, stderr bytes.Buffer
			if exit := Run(t.Context(), append([]string{"--workspace", dir}, args...), nil, &out, &stderr); exit != 0 || !strings.Contains(out.String(), "Scoped") {
				t.Fatalf("exit=%d %s %s", exit, out.String(), stderr.String())
			}
		})
	}
	if got := fixture.pinRequests.Load(); got != 0 {
		t.Fatalf("scoped operations made %d requests to an unrelated protected source", got)
	}
}

func TestProjectUnavailableViewWithoutCache(t *testing.T) {
	fixture := newProjectFixture(t)
	dir := patchWorkspace(t)
	writeCLITestFile(t, filepath.Join(dir, vfs.ProjectFilename), "[project]\nname = \"acme/forecast\"\nid = \"project_123\"\n")
	writeCLITestFile(t, filepath.Join(dir, "factile.views.toml"), "[[views]]\nid = \"library\"\npaths = [\"/library\"]\n")
	writeCLITestFile(t, filepath.Join(dir, "library/notes.md"), "---\ntype: Guide\n---\nLocal.\n")
	fixture.mode.Store("required")
	projectError(t, dir, "project_incomplete", "validate", "/", "--view", "library")
	writeCLITestFile(t, filepath.Join(dir, "library/git/guide.md"), "---\ntype: Guide\n---\nImpostor.\n")
	projectError(t, dir, "project_incomplete", "read", gitPath)
	runCLIJSON[factile.ConceptResult](t, "--workspace", dir, "read", "/guide", "--json")
	if err := os.RemoveAll(filepath.Join(dir, "library/git")); err != nil {
		t.Fatal(err)
	}
	fixture.mode.Store("pin-denied")
	projectError(t, dir, "project_incomplete", "validate", "/", "--view", "library")
	fixture.mode.Store("optional-denied")
	projectError(t, dir, "permission_denied", "validate", "/", "--view", "library")
}

func TestProjectInspectionAtExistingDescriptor(t *testing.T) {
	const git = "source = \"factile://acme/git\"\n"
	const pin = git + `revision = "pin1"`
	const rules = "source = \"factile://acme/rules\"\nrevision = \"rev1\""
	for _, tc := range []struct{ name, mode, descriptor, code, access string }{
		{"pin-denied", "pin-denied", pin, "project_incomplete", "unchecked"},
		{"optional-denied", "optional-denied", pin, "permission_denied", "unchecked"},
		{"incomplete", "required", pin, "project_incomplete", "blocked"},
		{"omitted", "required", rules, "project_incomplete", "blocked"},
		{"changed-pin", "required", git + `revision = "pin0"`, "project_incomplete", "blocked"},
		{"changed-ref", "required", git + `ref = "stable"`, "project_incomplete", "blocked"},
		{"signed-out", "signed-out", pin, "auth_required", "unknown"},
		{"revoked", "revoked", pin, "permission_denied", "unknown"},
		{"outage", "outage", pin, "remote_source_unavailable", "unknown"},
	} {
		for _, cache := range []string{"fresh", "warm"} {
			t.Run(tc.name+"/"+cache, func(t *testing.T) {
				fixture := newProjectFixture(t)
				dir := patchWorkspace(t)
				writeCLITestFile(t, filepath.Join(dir, vfs.ProjectFilename), "[project]\nname = \"acme/forecast\"\nid = \"project_123\"\n")
				writeCLITestFile(t, filepath.Join(dir, "parent/notes.md"), "---\ntype: Guide\n---\nLocal.\n")
				writeCLITestFile(t, filepath.Join(dir, "factile.views.toml"), `[[views]]
id = "parent"
paths = ["/parent"]
[[views]]
id = "local"
paths = ["/parent/notes"]
`)
				descriptor := filepath.Join(dir, "parent/existing.mount.toml")
				if cache == "warm" {
					initial, policy := pin, "pin"
					if tc.descriptor == rules {
						initial, policy = rules, "follow"
					}
					writeCLITestFile(t, descriptor, initial+"\nwritable = false\n")
					read := runCLIJSON[factile.ConceptResult](t, "--workspace", dir, "read", "/parent/existing/guide", "--json")
					if read.Concept.Origin["policy"] != policy {
						t.Fatal("existing descriptor did not supply the selected source")
					}
				}
				writeCLITestFile(t, descriptor, tc.descriptor+"\nwritable = false\n")
				switch tc.mode {
				case "signed-out":
					t.Setenv("FACTILE_TOKEN", "")
				case "outage":
					offline := httptest.NewServer(http.NotFoundHandler())
					offline.Close()
					t.Setenv("FACTILE_SERVER", offline.URL)
				default:
					fixture.mode.Store(tc.mode)
				}
				fixture.pinRequests.Store(0)
				read := runCLIJSON[factile.ConceptResult](t, "--workspace", dir, "read", "/parent/notes", "--json")
				if read.ProjectCheck == nil || read.ProjectCheck.RequiredAccess != tc.access {
					t.Fatalf("independent read: %+v", read.ProjectCheck)
				}
				for _, args := range [][]string{{"/parent/notes"}, {"/parent/notes", "--view", "parent"}, {"/", "--view", "local"}} {
					report := runCLIJSON[factile.ValidationResult](t, append([]string{"--workspace", dir, "--json", "validate"}, args...)...)
					if !report.Valid || report.ProjectCheck == nil || report.ProjectCheck.RequiredAccess != tc.access {
						t.Fatalf("independent validation %v: %+v", args, report)
					}
				}
				if tc.access == "unknown" {
					for _, args := range [][]string{{"validate", "/"}, {"status"}, {"mounts"}} {
						result := runCLIJSON[map[string]any](t, append([]string{"--workspace", dir, "--json"}, args...)...)
						check, ok := result["project_check"].(map[string]any)
						if !ok || check["scope"] != "local" || check["required_access"] != "unknown" || check["code"] != tc.code ||
							strings.Contains(fmtJSON(result), "factile://acme") || strings.Contains(fmtJSON(result), "Confidential watermark") {
							t.Fatalf("local diagnostics %v: %v", args, result)
						}
					}
				}
				if fixture.pinRequests.Load() != 0 {
					t.Fatal("local inspection should not fetch the pin")
				}
				t.Run("view", func(t *testing.T) {
					projectError(t, dir, tc.code, "validate", "/", "--view", "parent")
				})
				t.Run("parent", func(t *testing.T) {
					if tc.mode != "optional-denied" {
						projectError(t, dir, tc.code, "validate", "/parent")
						return
					}
					report := runCLIJSON[factile.ValidationResult](t, "--workspace", dir, "validate", "/parent", "--json")
					if !report.Valid || report.ProjectCheck == nil || report.ProjectCheck.Code != "project_partial" || report.ProjectCheck.Scope != "available" {
						t.Fatalf("optional source should leave a partial result: %+v", report)
					}
				})
				if tc.mode == "required" && fixture.pinRequests.Load() != 0 {
					t.Fatal("incomplete catalog must block validation before fetching")
				}
			})
		}
	}
}

func TestProjectValidationCoverage(t *testing.T) {
	fixture := newProjectFixture(t)
	dir := patchWorkspace(t)
	runCLIJSON[remotesource.ProjectDetail](t, "--workspace", dir, "connect", projectName, "--json")
	for _, tc := range []struct{ mode, access string }{{"", "passed"}, {"empty", "none"}} {
		fixture.mode.Store(tc.mode)
		status := runCLIJSON[factile.SummaryResult](t, "--workspace", dir, "status", "--json")
		if status.ProjectCheck == nil || status.ProjectCheck.Scope != "project" || status.ProjectCheck.RequiredAccess != tc.access {
			t.Fatalf("incorrect access claim: %+v", status.ProjectCheck)
		}
		if tc.mode == "empty" && !strings.Contains(status.ProjectCheck.Message, "No project sources") {
			t.Fatal("empty project described as checked sources")
		}
	}
	fixture.mode.Store("optional-denied")
	for _, args := range [][]string{{"status"}, {"validate", "/"}, {"mounts"}, {"context", "/", "watermark"}, {"search", "/", "watermark"}} {
		result := runCLIJSON[map[string]any](t, append([]string{"--workspace", dir, "--json"}, args...)...)
		for _, hidden := range []string{"pin1", "git-link", "factile://acme/git", "/library/git", "abc123"} {
			if strings.Contains(fmtJSON(result), hidden) {
				t.Fatalf("%v leaked denied source %s", args, hidden)
			}
		}
	}
	projectError(t, dir, "permission_denied", "read", gitPath)
	fixture.mode.Store("optional")
	for _, args := range [][]string{{"read", "/guide"}, {"validate", "/"}, {"status"}} {
		result := runCLIJSON[map[string]any](t, append([]string{"--workspace", dir, "--json"}, args...)...)
		check, ok := result["project_check"].(map[string]any)
		if !ok || check["scope"] != "available" || check["code"] != "project_partial" {
			t.Fatalf("%v: %v", args, result)
		}
	}
	for _, mode := range []string{"required", "pin-denied"} {
		fixture.mode.Store(mode)
		for _, args := range [][]string{{"status"}, {"validate", "/"}, {"search", "/", "watermark"}, {"context", "/", "watermark"}} {
			projectError(t, dir, "project_incomplete", args...)
		}
	}
	fixture.mode.Store("required")
	result := runCLIJSON[map[string]any](t, "--workspace", dir, "read", "/guide", "--json")
	if result["project_check"].(map[string]any)["required_access"] != "blocked" {
		t.Fatal(result)
	}
}

func TestProjectLocalInspectionFreshBinding(t *testing.T) {
	dir := patchWorkspace(t)
	t.Setenv("FACTILE_TOKEN", "")
	t.Setenv("FACTILE_CONFIG_DIR", t.TempDir())
	writeCLITestFile(t, filepath.Join(dir, vfs.ProjectFilename), "[project]\nname = \"acme/forecast\"\nid = \"project_123\"\n")
	runCLIJSON[factile.ConceptResult](t, "--workspace", dir, "read", "/guide", "--json")
	writeCLITestFile(t, filepath.Join(dir, "broken.md"), "---\ninvalid: [\n---\n")
	report := runCLIJSONWithCode[map[string]json.RawMessage](t, 3, "--workspace", dir, "validate", "/", "--json")
	if string(report["valid"]) != "false" || report["project_check"] == nil {
		t.Fatal("lost validation failure or scope")
	}
	if _, err := os.Stat(filepath.Join(dir, ".factile", "cache")); !os.IsNotExist(err) {
		t.Fatal("offline inspection created a cache")
	}
}

func TestProjectUnavailableOptionalSourceCannotBeShadowed(t *testing.T) {
	fixture := newProjectFixture(t)
	dir := patchWorkspace(t)
	runCLIJSON[remotesource.ProjectDetail](t, "--workspace", dir, "connect", projectName, "--json")
	// A Git location remains a portable hint when every selected source is present.
	runCLIJSON[factile.ConceptResult](t, "--workspace", dir, "read", "#editing/guide?git=github.com/acme/editing", "--json")
	fixture.mode.Store("optional")
	writeCLITestFile(t, filepath.Join(dir, "factile.views.toml"), `[[views]]
id = "available"
paths = ["/library/git"]
[[views]]
id = "mixed"
paths = ["/guide", "/library"]
`)
	projectError(t, dir, "ambiguous_target", "validate", "/", "--view", "mixed")
	result := runCLIJSON[factile.ValidationResult](t, "--workspace", dir, "validate", "/", "--view", "available", "--json")
	if !result.Valid || result.ProjectCheck == nil || result.ProjectCheck.RequiredAccess != "unchecked" || result.ProjectCheck.Code != "project_partial" {
		t.Fatalf("available view in a partial project: %+v", result)
	}
	alias := patchWorkspace(t)
	writeCLITestFile(t, filepath.Join(alias, "factile.toml"), "version = 2\n[bundle]\nname = \"rules\"\n")
	writeCLITestFile(t, filepath.Join(dir, "local.mount.toml"), "source = \""+filepath.ToSlash(alias)+"\"\nwritable = false\n")
	projectError(t, dir, "mount_not_found", "read", "#rules/guide?cloud=acme/rules")
	projectError(t, dir, "ambiguous_target", "read", "#rules/guide")
	projectError(t, dir, "mount_not_found", "read", "#rules/guide?git=github.com/acme/rules")
	projectError(t, dir, "mount_not_found", "read", "#git/guide?git=github.com/acme/missing")
	cliGitRun(t, alias, "init")
	cliGitRun(t, alias, "remote", "add", "origin", "https://github.com/acme/rules.git")
	runCLIJSON[factile.ConceptResult](t, "--workspace", dir, "read", "#rules/guide?git=github.com/acme/rules", "--json")
	runCLIJSON[factile.ConceptResult](t, "--workspace", dir, "read", "/local/guide", "--json")
	writeCLITestFile(t, filepath.Join(dir, "library/rules/guide.md"), "---\ntype: Guide\n---\nImpostor.\n")
	runCLIJSON[factile.ConceptResult](t, "--workspace", dir, "read", "/guide", "--json")
	for _, args := range [][]string{{"read", rulePath}, {"link", rulePath}, {"search", "/", "Impostor"}, {"context", "/", "Impostor"}} {
		projectError(t, dir, "ambiguous_target", args...)
	}
}
