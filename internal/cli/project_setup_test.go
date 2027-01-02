package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/factile/factile/pkg/remotesource"
	"github.com/factile/factile/pkg/vfs"
)

const newForecast = `{"create":{"title":"Forecast","description":"Delivery","group_ids":[]}}`
const selectForecast = `{"project_id":"project_123"}`
const addRules = `{"project_id":"project_123","add":[{"knowledge_base_id":"rules","policy":"pin","relation":"uses","required":true}]}`

type setupFixture struct {
	mu            sync.Mutex
	writes        int
	mode          string
	appURL        string
	defaultPin    string
	detail        map[string]any
	key, revision string
	receipt       map[string]any
}

func terminalFixture(t *testing.T) *setupFixture {
	t.Helper()
	t.Chdir(t.TempDir())
	f := &setupFixture{revision: "initial"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer "+projectToken || r.Header.Get("Factile-Organization-Id") != "org-1" {
			t.Error("missing signed-in fixture identity")
			w.WriteHeader(403)
			return
		}
		encode := json.NewEncoder(w).Encode
		const path = "/api/v1/catalog/projects"
		key := r.Header.Get("Idempotency-Key")
		switch {
		case r.Method == "GET" && r.URL.Path == path:
			if f.mode == "no-catalog" {
				w.WriteHeader(403)
				encode(map[string]any{"error": map[string]any{"code": "permission_denied", "details": map[string]string{"cloud_app_url": f.appURL}}})
				return
			}
			if f.mode == "old" {
				fmt.Fprint(w, emptyCatalog)
				return
			}
			state := map[string]any{
				"cloud_app_url": f.appURL,
				"slug":          "forecast", "principal_id": "alice", "organization_id": "org-1", "detail": f.detail,
				"revision": f.revision, "direct": f.mode != "delegated", "admin": f.mode != "member", "publish": f.mode != "readonly",
			}
			if key != "" && key == f.key {
				state["receipt"] = f.receipt
			}
			if f.mode == "switched" {
				state["principal_id"] = "other"
			}
			if f.mode == "wrong-org" {
				state["organization_id"] = "other"
			}
			index := map[string]any{
				"organization_slug": "acme", "projects": []any{}, "defaults": []any{}, "groups": []any{}, "defaults_version": 0,
				"can_manage": state["direct"] == true && state["admin"] == true && state["publish"] == true,
				"setup":      state, "knowledge_bases": []any{map[string]any{"knowledge_base_id": "rules", "title": "Rules",
					"library_slug": "docs", "knowledge_base_slug": "rules", "available": true,
					"links": []any{map[string]any{"bundle_link_id": "link", "source_uri": "factile://acme/rules", "revision": "r1", "ref": "stable", "origin": "cloud", "path": "/"}}}},
			}
			if f.detail != nil {
				index["projects"] = []any{f.detail["project"]}
			}
			if f.defaultPin != "" {
				index["defaults"] = []any{map[string]any{"knowledge_base_id": "rules", "policy": "pin", "relation": "uses", "required": true, "pins": map[string]string{"link": f.defaultPin}}}
			}
			if f.mode == "pages" || f.mode == "broken-page" || f.mode == "loop" {
				if r.URL.Query().Get("cursor") == "" || f.mode == "loop" {
					index["has_more"], index["next_cursor"] = true, "next"
				} else if f.mode == "broken-page" {
					w.WriteHeader(503)
					return
				} else {
					index["knowledge_bases"] = []any{}
					index["projects"] = []any{map[string]string{"project_id": "another", "slug": "other", "title": "Forecast"}}
				}
			}
			encode(index)
		case r.Method == "POST" && r.URL.Path == path+"/forecast/setup-preview":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body) != 3 || key != "" ||
				body["setup_revision"] != f.revision || body["group_ids"] == nil || body["selections"] == nil {
				t.Errorf("unexpected resolution request: %v", body)
			}
			if f.mode == "unsupported-preview" {
				w.WriteHeader(404)
				return
			}
			issues := []any{}
			if f.mode == "optional" {
				issues = append(issues, map[string]any{"code": "knowledge_unavailable", "required": false})
			}
			if f.defaultPin == "r0" && len(body["selections"].([]any)) > 0 {
				issues = append(issues, map[string]any{"code": "revision_conflict", "required": true})
			}
			encode(map[string]any{"inherited": []any{}, "issues": issues, "sources": []any{}, "complete": f.defaultPin != "r0"})
		case r.Method == "GET" && r.URL.Path == path+"/forecast":
			if f.mode == "lost-readback" {
				w.WriteHeader(503)
				return
			}
			if f.mode == "edited-during-readback" {
				if err := os.WriteFile("docs/factile.toml", []byte("version = 2\n[bundle]\nname = \"concurrent\"\n"), 0o644); err != nil {
					t.Error(err)
				}
			}
			encode(f.detail)
		case (r.Method == "POST" && r.URL.Path == path) || (r.Method == "PUT" && r.URL.Path == path+"/forecast"):
			f.writes++
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || key == "" || body["setup_revision"] != f.revision {
				t.Errorf("unexpected mutation: %v", body)
			}
			for _, field := range []string{"organization_id", "project_id", "allow_agent_proposals", "open_to_organization", "checkout"} {
				if _, ok := body[field]; ok {
					t.Errorf("unapproved field %s", field)
				}
			}
			if f.mode == "concurrent" {
				w.WriteHeader(409)
				fmt.Fprint(w, `{"error":{"code":"version_conflict","message":"Review a new preview."}}`)
				return
			}
			if f.mode == "forbidden" {
				w.WriteHeader(403)
				return
			}
			if r.Method == "PUT" && (body["version"] != float64(1) || body["title"] != "Forecast" || body["description"] != "Delivery") {
				t.Error("update lost metadata or version")
			}
			version := f.writes
			f.key = key
			f.receipt = map[string]any{"project_id": "project_123", "version": version, "before_revision": f.revision, "revision": fmt.Sprint(version)}
			f.revision = fmt.Sprint(version)
			f.detail = map[string]any{
				"organization_slug": "acme", "selections": body["selections"], "inherited": []any{}, "sources": []any{}, "issues": []any{}, "complete": true,
				"project": map[string]any{"project_id": "project_123", "slug": "forecast", "title": body["title"], "version": version,
					"description": body["description"], "group_ids": body["group_ids"], "repositories": body["repositories"]},
			}
			if f.mode == "lost-response" {
				w.WriteHeader(502)
				return
			}
			if r.Method == "POST" {
				w.WriteHeader(201)
			}
			encode(f.detail)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(server.Close)
	t.Setenv("FACTILE_SERVER", server.URL)
	t.Setenv("FACTILE_CONFIG_DIR", t.TempDir())
	t.Setenv("FACTILE_TOKEN", projectToken)
	t.Setenv("FACTILE_ORGANIZATION_ID", "org-1")
	return f
}

func terminalRun(t *testing.T, input, approval, dir, wantError string) remotesource.ProjectSetup {
	t.Helper()
	args := []string{"project", "setup", projectName, "--input", "-", "--json"}
	if approval != "" {
		args = append(args, "--apply", approval)
	}
	if dir != "" {
		args = append(args, "--workspace", dir)
	}
	var out, stderr bytes.Buffer
	code := Run(t.Context(), args, strings.NewReader(input), &out, &stderr)
	if strings.Contains(out.String()+stderr.String(), projectToken) {
		t.Fatal("credential in output")
	}
	if wantError != "" {
		if code == 0 || out.Len() != 0 || !strings.Contains(stderr.String(), wantError) {
			t.Fatalf("expected %s, got %d %s %s", wantError, code, &out, &stderr)
		}
		return remotesource.ProjectSetup{}
	}
	var got remotesource.ProjectSetup
	if code != 0 || json.Unmarshal(out.Bytes(), &got) != nil {
		t.Fatalf("setup failed %d %s %s", code, &out, &stderr)
	}
	return got
}

func TestTerminalProjectSetupRecoversEachWrite(t *testing.T) {
	f := terminalFixture(t)
	p := terminalRun(t, newForecast, "", ".", "")
	if p.Status != "preview" || p.Action != "create" || p.Approval == "" || p.Checkout == nil || len(p.Checkout.Files) == 0 {
		t.Fatal(p)
	}
	if files, _ := os.ReadDir("."); len(files) != 0 || f.writes != 0 {
		t.Fatal("preview changed state")
	}
	terminalRun(t, strings.Replace(newForecast, "Delivery", "Changed", 1), p.Approval, ".", "revision_mismatch")
	f.mode = "switched"
	terminalRun(t, newForecast, p.Approval, ".", "revision_mismatch")
	f.mode = "lost-readback"
	terminalRun(t, newForecast, p.Approval, ".", "project_123")
	if files, _ := os.ReadDir("."); len(files) != 0 || f.writes != 1 {
		t.Fatal("unverified connection or duplicate creation")
	}
	f.mode = ""
	for range 2 {
		got := terminalRun(t, newForecast, p.Approval, ".", "")
		if got.Status != "reconciled" || got.Verified.Project.ID != "project_123" || f.writes != 1 {
			t.Fatal(got)
		}
	}
	binding, err := vfs.LoadProject(".")
	if err != nil || binding == nil || binding.ID != "project_123" {
		t.Fatal(binding, err)
	}
	terminalRun(t, selectForecast, "unreviewed", ".", "revision_mismatch")
	terminalRun(t, newForecast, p.Approval, t.TempDir(), "revision_mismatch")
	terminalRun(t, newForecast, "", ".", "ambiguous_source")
	update := terminalRun(t, addRules, "", "", "")
	if update.Action != "update" || update.Change.Selections[0].Pins["link"] != "r1" {
		t.Fatal(update)
	}
	f.mode = "lost-response"
	first := terminalRun(t, addRules, update.Approval, "", "")
	retry := terminalRun(t, addRules, update.Approval, "", "")
	if first.Status != "saved" || retry.Status != "reconciled" || f.writes != 2 || retry.Verified.Project.Version != 2 {
		t.Fatal(first, retry)
	}
	if got := terminalRun(t, addRules, "", "", ""); got.Change != nil || got.Action != "select" {
		t.Fatal(got)
	}
	f.revision = "renamed"
	f.detail["project"].(map[string]any)["title"] = "New title"
	terminalRun(t, addRules, update.Approval, "", "revision_mismatch")
	if got := terminalRun(t, selectForecast, "", "", ""); got.Access.Detail.Project.Title != "New title" || f.writes != 2 {
		t.Fatal(got)
	}
}

func TestTerminalProjectSetupPreservesWorkspaceAndChecksMountsOnReplay(t *testing.T) {
	dir, other := patchWorkspace(t), patchWorkspace(t)
	f := terminalFixture(t)
	agent := filepath.Join(dir, "AGENTS.md")
	writeCLITestFile(t, agent, "custom instructions")
	preview := terminalRun(t, newForecast, "", dir, "")
	if preview.Audience != "organization" || len(preview.Checkout.Files) != 1 || preview.Checkout.Files[0] != vfs.ProjectFilename {
		t.Fatal(preview)
	}
	terminalRun(t, newForecast, preview.Approval, dir, "")
	before, err := os.Stat(filepath.Join(dir, vfs.ProjectFilename))
	if err != nil {
		t.Fatal(err)
	}
	terminalRun(t, newForecast, preview.Approval, dir, "")
	after, err := os.Stat(filepath.Join(dir, vfs.ProjectFilename))
	if err != nil || before.ModTime() != after.ModTime() {
		t.Fatal("binding rewritten on replay")
	}
	writeCLITestFile(t, filepath.Join(dir, "local.mount.toml"), "source = \""+filepath.ToSlash(other)+"\"\nwritable = false\n")
	terminalRun(t, newForecast, preview.Approval, dir, "revision_mismatch")
	if body, err := os.ReadFile(agent); err != nil || string(body) != "custom instructions" || f.writes != 1 {
		t.Fatal("custom setup changed")
	}
}

func TestTerminalProjectSetupPermissionsAndDrift(t *testing.T) {
	f := terminalFixture(t)
	for mode, reason := range map[string]string{"member": "owner or administrator", "readonly": "factile.publish", "delegated": "direct human"} {
		f.mode = mode
		got := terminalRun(t, newForecast, "", "", "")
		if got.Status != "blocked" || got.Approval != "" || !strings.Contains(got.Handoff, reason) || !strings.Contains(got.Handoff, "/orgs/acme/projects") {
			t.Fatal(got)
		}
		terminalRun(t, newForecast, "unapproved", "", "permission_denied")
	}
	for mode, want := range map[string]string{"pages": "ambiguous_source", "loop": "remote_source_unavailable", "broken-page": "remote_source_unavailable", "wrong-org": "permission_denied", "old": "cannot verify"} {
		f.mode = mode
		terminalRun(t, newForecast, "", "", want)
	}
	f.mode = ""
	terminalRun(t, `{"create":{"title":"Forecast"}}`, "", "", "validation_failed")
	terminalRun(t, `{"project_id":"x","allow_agent_proposals":true}`, "", "", "validation_failed")
	dir := t.TempDir()
	p := terminalRun(t, newForecast, "", dir, "")
	writeCLITestFile(t, filepath.Join(dir, "AGENTS.md"), "custom instructions")
	terminalRun(t, newForecast, p.Approval, dir, "revision_mismatch")
	if f.writes != 0 {
		t.Fatal("unexpected write")
	}
	p = terminalRun(t, newForecast, "", dir, "")
	f.mode = "concurrent"
	terminalRun(t, newForecast, p.Approval, dir, "version_conflict")
	f.mode = "forbidden"
	terminalRun(t, newForecast, p.Approval, dir, "/orgs/acme/projects")
	if _, err := os.Stat(filepath.Join(dir, vfs.ProjectFilename)); !os.IsNotExist(err) {
		t.Fatal("connection after conflict")
	}
}

func TestTerminalMemberSelectionAndRestrictedSource(t *testing.T) {
	f := terminalFixture(t)
	preview := terminalRun(t, newForecast, "", "", "")
	terminalRun(t, newForecast, preview.Approval, "", "")
	f.mode = "member"
	member := terminalRun(t, selectForecast, "", "", "")
	if member.CanManage || member.Approval == "" || member.Change != nil {
		t.Fatal(member)
	}
	terminalRun(t, selectForecast, member.Approval, "", "")
	if got := terminalRun(t, addRules, "", "", ""); got.Status != "blocked" || !strings.Contains(got.Handoff, "/projects/forecast") {
		t.Fatal(got)
	}
	f.detail["issues"] = []any{map[string]any{"code": "knowledge_unavailable", "required": true}}
	f.detail["complete"] = false
	for _, dir := range []string{"", "."} {
		member = terminalRun(t, selectForecast, "", dir, "")
		if member.Approval != "" || member.Status != "blocked" || !strings.Contains(member.Handoff, "/projects/forecast") {
			t.Fatal(member)
		}
		terminalRun(t, selectForecast, "stale", dir, "project_incomplete")
	}
	if files, _ := os.ReadDir("."); len(files) != 0 || f.writes != 1 {
		t.Fatal("member changed state")
	}
}

func TestTerminalProjectCloudHandoffs(t *testing.T) {
	f := terminalFixture(t)
	f.mode = "old"
	terminalRun(t, newForecast, "", "", os.Getenv("FACTILE_SERVER")+"/app/orgs/acme/projects")
	f.mode = "member"
	for _, app := range []string{"https://factile.com/app/orgs", "https://cloud.example.net/ui/orgs"} {
		f.appURL = app + "/"
		got := terminalRun(t, newForecast, "", "", "")
		if got.URL != app+"/acme/projects" || !strings.Contains(got.Handoff, got.URL) {
			t.Fatal(got)
		}
	}
	for _, app := range []string{"http://untrusted.example/orgs", "https://user@host/orgs", "https://example.test/../orgs", "https://example.test/orgs?secret=1", "https://example.test/orgs#fragment"} {
		f.appURL = app
		got := terminalRun(t, newForecast, "", "", "")
		if got.URL != got.Server+"/app/orgs/acme/projects" || strings.Contains(got.Handoff, app) || got.Access.CloudAppURL == app {
			t.Fatal(got)
		}
	}
	const cloud = "https://cloud.example.org/portal/orgs"
	f.appURL = cloud
	f.mode = "no-catalog"
	terminalRun(t, selectForecast, "", "", cloud+"/acme/projects/forecast")
	f.mode = "unsupported-preview"
	terminalRun(t, newForecast, "", "", cloud+"/acme/projects")
	f.mode = ""
	preview := terminalRun(t, newForecast, "", "", "")
	got := terminalRun(t, newForecast, preview.Approval, "", "")
	if got.URL != cloud+"/acme/projects/forecast" || terminalRun(t, newForecast, preview.Approval, "", "").URL != got.URL {
		t.Fatal(got)
	}
	terminalRun(t, strings.Replace(addRules, "rules", "missing", 1), "", "", cloud+"/acme/library")
	update := terminalRun(t, addRules, "", "", "")
	f.mode = "forbidden"
	terminalRun(t, addRules, update.Approval, "", got.URL)
}

func TestTerminalProjectChecksPinsAndInheritedIssuesBeforeApproval(t *testing.T) {
	f := terminalFixture(t)
	f.mode = "optional"
	blocked := terminalRun(t, newForecast, "", "", "")
	if blocked.Status != "blocked" || blocked.Approval != "" || blocked.Change != nil || blocked.Resolution.Issues[0].Required {
		t.Fatal(blocked)
	}
	terminalRun(t, newForecast, "stale", "", "inherited defaults")
	f.mode = ""
	preview := terminalRun(t, newForecast, "", "", "")
	terminalRun(t, newForecast, preview.Approval, "", "")
	f.defaultPin = "r1"
	if got := terminalRun(t, addRules, "", "", ""); got.Action != "select" || got.Approval == "" {
		t.Fatal(got)
	}
	f.defaultPin = "r0"
	got := terminalRun(t, addRules, "", "", "")
	if got.Status != "blocked" || got.Approval != "" || got.Resolution.Issues[0].Code != "revision_conflict" || !strings.Contains(got.Handoff, got.URL) {
		t.Fatal(got)
	}
	f.defaultPin = ""
	f.detail["selections"] = []any{map[string]any{"knowledge_base_id": "rules", "policy": "pin", "relation": "uses", "required": true, "pins": map[string]string{"link": "r0"}}}
	got = terminalRun(t, addRules, "", "", "")
	if got.Status != "blocked" || got.Approval != "" || got.Change != nil || !strings.Contains(got.Handoff, "pins") || !strings.Contains(got.Handoff, got.URL) || f.writes != 1 {
		t.Fatal(got)
	}
}

func TestTerminalProjectRechecksCheckoutAfterSave(t *testing.T) {
	f := terminalFixture(t)
	const manifest = "docs/factile.toml"
	writeCLITestFile(t, manifest, "version = 2\n[bundle]\nname = \"initial\"\n")
	p := terminalRun(t, newForecast, "", ".", "")
	f.mode = "edited-during-readback"
	terminalRun(t, newForecast, p.Approval, ".", "Checkout connection incomplete")
	if data, err := os.ReadFile(manifest); err != nil || !strings.Contains(string(data), "concurrent") || f.writes != 1 {
		t.Fatalf("concurrent edit lost %q, %v", data, err)
	}
	if _, err := os.Lstat(vfs.ProjectFilename); !os.IsNotExist(err) {
		t.Fatal("connected over local changes")
	}
	f.mode = ""
	retry := terminalRun(t, selectForecast, "", ".", "")
	terminalRun(t, selectForecast, retry.Approval, ".", "")
	if f.writes != 1 {
		t.Fatal("checkout recovery repeated the cloud write")
	}
}

func TestTerminalProjectBootstrapPreviewMatchesChanges(t *testing.T) {
	for _, metadata := range []string{"", "title = \"Existing\"\ndescription = \"Keep me\"\n"} {
		t.Run(fmt.Sprint(len(metadata)), func(t *testing.T) {
			f := terminalFixture(t)
			const manifest = "docs/factile.toml"
			original := "version = 2\n[bundle]\nname = \"existing\"\n" + metadata
			writeCLITestFile(t, manifest, original)
			writeCLITestFile(t, "docs/index.md", "# Existing\n")
			writeCLITestFile(t, ".gitignore", "tmp/\n")
			p := terminalRun(t, newForecast, "", ".", "")
			if slices.Contains(p.Checkout.Files, manifest) != (metadata == "") || slices.Contains(p.Checkout.Files, "docs/index.md") {
				t.Fatal(p.Checkout.Files)
			}
			original += "# concurrent edit\n"
			writeCLITestFile(t, manifest, original)
			terminalRun(t, newForecast, p.Approval, ".", "revision_mismatch")
			if f.writes != 0 {
				t.Fatal("saved after local change")
			}
			p = terminalRun(t, newForecast, "", ".", "")
			terminalRun(t, newForecast, p.Approval, ".", "")
			before := map[string]string{manifest: original, "docs/index.md": "# Existing\n", ".gitignore": "tmp/\n"}
			var changes []string
			err := filepath.WalkDir(".", func(name string, entry fs.DirEntry, err error) error {
				if err != nil || entry.IsDir() {
					return err
				}
				data, err := os.ReadFile(name)
				if prior, ok := before[name]; !ok || string(data) != prior {
					changes = append(changes, name)
				}
				return err
			})
			slices.Sort(p.Checkout.Files)
			slices.Sort(changes)
			if err != nil || !slices.Equal(changes, p.Checkout.Files) {
				t.Fatalf("diff %v preview %v err %v", changes, p.Checkout.Files, err)
			}
		})
	}
}
