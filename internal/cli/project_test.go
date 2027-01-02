package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/factile/factile/pkg/factile"
	"github.com/factile/factile/pkg/remotesource"
	"github.com/factile/factile/pkg/vfs"
)

const (
	projectToken = "example-private-test-token"
	projectName  = "acme/forecast"
	ruleMount    = "/library/rules"
	rulePath     = ruleMount + "/guide"
	gitPath      = "/library/git/guide"
)

type projectFixture struct {
	mode        atomic.Value
	posts       atomic.Int32
	fetches     atomic.Int32
	pinRequests atomic.Int32
}

func newProjectFixture(t *testing.T) *projectFixture {
	t.Helper()
	f := &projectFixture{}
	f.mode.Store("")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mode := f.mode.Load().(string)
		enc := json.NewEncoder(w)
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer "+projectToken || r.Header.Get("Factile-Organization-Id") != "org-1" || mode == "revoked" {
			w.WriteHeader(403)
			fmt.Fprint(w, `{"error":{"code":"permission_denied","message":"Access revoked."}}`)
			return
		}
		follow := vfs.ProjectSource{KnowledgeBaseID: "rules", BundleLinkID: "rules-link", SourceURI: "factile://acme/rules", Ref: "stable", Revision: "rev1", MountPath: ruleMount, Origin: "cloud", Policy: "follow", Relation: "uses", Required: true}
		pin := vfs.ProjectSource{KnowledgeBaseID: "git", BundleLinkID: "git-link", SourceURI: "factile://acme/git", Revision: "pin1", MountPath: "/library/git", Origin: "git", GitCommit: "abc123", Policy: "pin", Relation: "maintains", Required: true}
		if mode == "updated" {
			follow.Revision = "rev2"
		}
		if mode == "preview" {
			follow.Ref = "preview"
		}
		if mode == "replacement-link" {
			follow.BundleLinkID = "replacement-link"
			follow.SourceURI = "factile://acme/replacement"
		}
		if mode == "nested" {
			follow.MountPath = "/company/policy/standards/rules"
		}
		if mode == "bootstrap-conflict" {
			follow.MountPath = "/overview/rules"
		}
		if mode == "external" {
			pin.Origin = "external"
		}
		switch r.URL.Path {
		case "/api/v1/catalog/projects/forecast":
			if mode == "membership-lost" {
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprint(w, `{"error":{"code":"project_not_found","message":"Project not found."}}`)
				return
			}
			detail := remotesource.ProjectDetail{OrganizationSlug: "acme", Sources: []vfs.ProjectSource{follow, pin}, Complete: true, Issues: []remotesource.ProjectIssue{}}
			detail.Project.ID = "project_123"
			detail.Project.Slug = "forecast"
			detail.Project.AgentProposalsEnabled = mode != "disabled"
			switch mode {
			case "wrong-id":
				detail.Project.ID = "project_other"
			case "wrong-org":
				detail.OrganizationSlug = "elsewhere"
			case "removed":
				detail.Sources = detail.Sources[1:]
			case "optional-denied":
				detail.Sources[1].Required = false
			case "empty":
				detail.Sources = nil
			case "required", "optional":
				detail.Complete = mode == "optional"
				detail.Issues = append(detail.Issues, remotesource.ProjectIssue{Code: "knowledge_unavailable", Message: "Selected knowledge unavailable.", Required: mode == "required"})
				detail.Sources = detail.Sources[1:]
			case "unsafe":
				detail.Sources[0].MountPath = "/library/../bad"
			case "conflict", "duplicate":
				duplicate := follow
				duplicate.MountPath = "/elsewhere"
				if mode == "conflict" {
					duplicate.Revision = "rev2"
				}
				detail.Sources = append(detail.Sources, duplicate)
			}
			enc.Encode(detail)
		case "/api/v1/sources/resolve", "/api/v1/reader/list", "/api/v1/reader/read":
			query := r.URL.Query()
			source := follow
			if query.Get("source_uri") == pin.SourceURI {
				f.pinRequests.Add(1)
				source = pin
			}
			if query.Get("revision") != source.Revision || query.Get("source_uri") != source.SourceURI || query.Get("ref") != "" {
				t.Errorf("wrong immutable selector: %s", r.URL)
				w.WriteHeader(400)
				return
			}
			if (mode == "pin-denied" || mode == "optional-denied") && source == pin {
				w.WriteHeader(403)
				fmt.Fprint(w, `{"error":{"code":"permission_denied","message":"Source access revoked."}}`)
				return
			}
			w.Header().Set("Factile-Source-Revision", source.Revision)
			switch r.URL.Path {
			case "/api/v1/sources/resolve":
				if mode == "wrong-revision" {
					source.Revision = "other"
				}
				enc.Encode(remotesource.ResolveResponse{Source: remotesource.ResolveSourceInfo{SourceURI: source.SourceURI, Visibility: "private", Title: source.KnowledgeBaseID}, Resolved: remotesource.ResolvedRevisionInfo{Revision: source.Revision, ContentHash: "hash-" + source.Revision}})
			case "/api/v1/reader/list":
				listing := remotesource.ListResponse{Path: "/", Folders: []remotesource.FolderSummary{}, Documents: []remotesource.DocumentSummary{{Path: "/guide", Type: "Guide", Revision: "document-hash"}}}
				if query.Get("path") != "/" {
					t.Errorf("followed a child of a malformed listing: %s", query.Get("path"))
				}
				switch mode {
				case "empty-object":
					fmt.Fprint(w, "{}")
					return
				case "trailing-junk":
					fmt.Fprint(w, `{"path":"/","folders":[],"documents":[{"path":"/guide"}]}invalid`)
					return
				case "missing-children":
					fmt.Fprint(w, `{"path":"/"}`)
					return
				case "missing-folders":
					fmt.Fprint(w, `{"path":"/","documents":[{"path":"/guide"}]}`)
					return
				case "missing-documents":
					fmt.Fprint(w, `{"path":"/","folders":[{"path":"/valid"}]}`)
					return
				case "null-folders":
					listing.Folders = nil
				case "null-documents":
					listing.Folders = []remotesource.FolderSummary{{Path: "/valid"}}
					listing.Documents = nil
				case "null-cards":
					fmt.Fprint(w, `{"path":"/","folders":[],"documents":[{"path":"/guide"}],"cards":null}`)
					return
				case "null-child":
					fmt.Fprint(w, `{"path":"/","folders":[],"documents":[{"path":"/guide"},null]}`)
					return
				case "missing-revision":
					w.Header().Del("Factile-Source-Revision")
				case "other-revision":
					w.Header().Set("Factile-Source-Revision", "other")
				case "other-path":
					listing.Path = "/other"
				case "unsafe-doc":
					listing.Documents = append(listing.Documents, remotesource.DocumentSummary{Path: "/../bad"})
				case "bad-folder":
					listing.Folders = []remotesource.FolderSummary{{Path: "/bad/child"}}
				case "duplicate-doc":
					listing.Documents = append(listing.Documents, listing.Documents[0])
				case "doc-folder-collision":
					listing.Folders = []remotesource.FolderSummary{{Path: "/guide"}}
				case "wrong-doc-revision":
					listing.Documents[0].Revision = "other"
				}
				enc.Encode(map[string]any{"path": listing.Path, "folders": listing.Folders, "documents": listing.Documents})
			case "/api/v1/reader/read":
				f.fetches.Add(1)
				if mode == "missing-read-revision" {
					w.Header().Del("Factile-Source-Revision")
				}
				if mode == "missing-markdown" {
					fmt.Fprint(w, `{"concept":{"path":"/guide","concept_id":"guide","revision":"document-hash","frontmatter":{"type":"Guide"}}}`)
					return
				}
				enc.Encode(remotesource.ReadResponse{Concept: remotesource.ConceptPayload{Path: "/guide", ConceptID: "guide", Revision: "document-hash", Frontmatter: map[string]any{"type": "Guide", "title": "Shared facts"}, Markdown: "# Approved\n\nConfidential watermark " + source.Revision + "\n"}})
			}
		case "/api/v1/catalog/proposals":
			f.posts.Add(1)
			var req remotesource.ProposalRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
			}
			source := follow
			if req.BundleLinkID == pin.BundleLinkID {
				source = pin
			}
			if r.Method != "POST" || req.BundleLinkID != source.BundleLinkID || req.Path != "/guide" || req.ExpectedRevision != source.Revision || req.ExpectedChannel != source.Channel() || req.ProposedMarkdown != "new text\n" || req.Evidence != "ticket" || req.Reason != "correction" {
				t.Errorf("wrong proposal: %#v", req)
			}
			if mode == "retarget-before-post" {
				w.WriteHeader(http.StatusConflict)
				fmt.Fprint(w, `{"error":{"code":"channel_mismatch","message":"Destination changed."}}`)
				return
			}
			response := remotesource.Proposal{ProposalRequest: req, ID: "proposal_1", Origin: source.Origin, Status: "pending"}
			if mode == "bad-receipt" {
				response.ExpectedChannel = "preview"
			}
			if mode == "wrong-link-receipt" {
				response.BundleLinkID = "replacement-link"
			}
			if mode == "incomplete-receipt" {
				response.Related = nil
			}
			if mode == "stale-evidence" {
				response.Evidence = "previous evidence"
			}
			if source.Origin != "cloud" {
				response.Status = "handoff"
				response.Instructions = "Send feedback to " + source.Origin
			}
			enc.Encode(response)
		default:
			t.Errorf("unexpected request %s", r.URL)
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

func projectError(t *testing.T, dir, code string, args ...string) {
	t.Helper()
	var out, errOut bytes.Buffer
	exit := Run(t.Context(), append([]string{"--workspace", dir, "--json"}, args...), strings.NewReader("new text\n"), &out, &errOut)
	var result struct {
		Error factile.AppError `json:"error"`
	}
	if exit == 0 || out.Len() != 0 || json.Unmarshal(errOut.Bytes(), &result) != nil || result.Error.Code != code || strings.Contains(errOut.String(), "Confidential watermark") || strings.Contains(errOut.String(), projectToken) {
		t.Fatalf("%v want %s, got exit=%d stdout=%s stderr=%s", args, code, exit, out.String(), errOut.String())
	}
}

func TestConnectFailedBootstrapPreservesCheckout(t *testing.T) {
	fixture := newProjectFixture(t)
	snapshot := func(t *testing.T, dir string) map[string]string {
		t.Helper()
		files := make(map[string]string)
		root := os.DirFS(dir)
		err := fs.WalkDir(root, ".", func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			files[path] = d.Type().String()
			if !d.IsDir() {
				data, err := fs.ReadFile(root, path)
				if err != nil {
					return err
				}
				files[path] += string(data)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return files
	}
	for _, tc := range []struct{ mode, existing, code string }{
		{"wrong-revision", "", "project_incomplete"},
		{"pin-denied", "docs/index.md", "project_incomplete"},
		{"pin-denied", ".factile/private", "project_incomplete"},
		{"bootstrap-conflict", "", "ambiguous_target"},
		{"", "docs/library.md", "ambiguous_target"},
		{"", "docs/library/rules/local.md", "ambiguous_target"},
	} {
		t.Run(tc.mode+"-"+tc.existing, func(t *testing.T) {
			dir := t.TempDir()
			fixture.mode.Store(tc.mode)
			if tc.existing != "" {
				writeCLITestFile(t, filepath.Join(dir, tc.existing), "preexisting\n")
				writeCLITestFile(t, filepath.Join(dir, ".gitignore"), "keep this line\n")
				writeCLITestFile(t, filepath.Join(dir, "docs/overview.md"), "authored overview\n")
			}
			before := snapshot(t, dir)
			projectError(t, dir, tc.code, "connect", projectName)
			if !maps.Equal(before, snapshot(t, dir)) {
				t.Fatal("unsuccessful connect changed the checkout")
			}
		})
	}
}

func TestConnectProjectAndSecondCheckout(t *testing.T) {
	fixture := newProjectFixture(t)
	dir := t.TempDir()
	detail := runCLIJSON[remotesource.ProjectDetail](t, "--workspace", dir, "connect", projectName, "--json")
	if !detail.Complete || len(detail.Sources) != 2 || fixture.fetches.Load() != 2 {
		t.Fatalf("connect: %#v", detail)
	}
	config, err := os.ReadFile(filepath.Join(dir, vfs.ProjectFilename))
	if err != nil || string(config) != "[project]\nname = \"acme/forecast\"\nid = \"project_123\"\n" {
		t.Fatalf("binding %q %v", config, err)
	}
	mcp, err := os.ReadFile(filepath.Join(dir, ".codex/config.toml"))
	if err != nil || !bytes.Contains(mcp, []byte("--read-only")) {
		t.Fatalf("agent: %s %v", mcp, err)
	}
	read := func(dir, path string) factile.Concept {
		return runCLIJSON[factile.ConceptResult](t, "--workspace", dir, "read", path, "--json").Concept
	}
	rule := read(dir, rulePath)
	if rule.Origin["revision"] != "rev1" || rule.Origin["state"] != "approved_snapshot" || rule.Origin["policy"] != "follow" || !strings.Contains(rule.Markdown, "watermark rev1") {
		t.Fatalf("rule: %#v", rule)
	}
	search := runCLIJSON[factile.SearchResults](t, "--workspace", dir, "search", "/", "watermark", "--json")
	if len(search.Results) != 2 || search.Results[0].Concept.Origin["project"] != projectName {
		t.Fatalf("search: %#v", search)
	}
	pack := runCLIJSON[factile.ContextPack](t, "--workspace", dir, "context", "/library", "watermark", "--passages", "--json")
	if len(pack.Passages) != 2 || pack.Passages[0].Origin["revision"] == "" {
		t.Fatalf("passages: %#v", pack)
	}
	if fixture.fetches.Load() != 2 {
		t.Fatal("re-downloaded immutable snapshots")
	}
	projectError(t, dir, "source_read_only", "write", rulePath, "--body", "-", "--rev", rule.Revision)
	second := t.TempDir()
	for _, file := range []string{vfs.ProjectFilename, "factile.toml", "docs/factile.toml"} {
		data, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil {
			t.Fatal(err)
		}
		writeCLITestFile(t, filepath.Join(second, file), string(data))
	}
	t.Setenv("FACTILE_TOKEN", "")
	projectError(t, second, "auth_required", "connect")
	projectError(t, dir, "auth_required", "read", rulePath)
	t.Setenv("FACTILE_TOKEN", projectToken)
	fixture.mode.Store("updated")
	runCLIJSON[remotesource.ProjectDetail](t, "--workspace", second, "connect", "--json")
	for _, checkout := range []string{dir, second} {
		if read(checkout, rulePath).Origin["revision"] != "rev2" {
			t.Fatal("following project missed update")
		}
		pin := read(checkout, gitPath)
		if pin.Origin["revision"] != "pin1" || pin.Origin["git_commit"] != "abc123" {
			t.Fatal("pin advanced or lost provenance")
		}
		status := runCLIJSON[factile.SummaryResult](t, "--workspace", checkout, "status", "--json")
		if status.Project == nil || len(status.Sources) != 2 || status.Sources[0].Writable || status.Sources[1].Writable {
			t.Fatalf("status: %#v", status)
		}
	}
	fixture.mode.Store("pin-denied")
	projectError(t, dir, "project_incomplete", "read", gitPath)
	projectError(t, dir, "project_incomplete", "read", "#git/guide")
	fixture.mode.Store("removed")
	projectError(t, dir, "concept_not_found", "read", rulePath)
	result := runCLIJSON[factile.SearchResults](t, "--workspace", dir, "search", "/", "watermark", "--json")
	if len(result.Results) != 1 || result.Results[0].Concept.Path != gitPath {
		t.Fatalf("removed selection remained visible: %#v", result)
	}
}

func TestProjectPreservesLocalWorkspaceAndFailsClosed(t *testing.T) {
	fixture := newProjectFixture(t)
	dir := patchWorkspace(t)
	config := filepath.Join(dir, ".codex/config.toml")
	writeCLITestFile(t, config, "# custom\n")
	manifest, err := os.ReadFile(filepath.Join(dir, "factile.toml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []struct{ mode, code string }{{"wrong-org", "permission_denied"}, {"unsafe", "validation_failed"}, {"required", "project_incomplete"}, {"conflict", "ambiguous_source"}, {"wrong-revision", "project_incomplete"}} {
		fixture.mode.Store(m.mode)
		projectError(t, dir, m.code, "connect", projectName)
		if _, err := os.Stat(filepath.Join(dir, vfs.ProjectFilename)); !os.IsNotExist(err) {
			t.Fatal("failed connection left a binding")
		}
	}
	fixture.mode.Store("duplicate")
	res := runCLIJSON[remotesource.ProjectDetail](t, "--workspace", dir, "connect", projectName, "--json")
	if len(res.Sources) != 2 {
		t.Fatal("duplicate snapshot selected twice")
	}
	for file, want := range map[string]string{config: "# custom\n", filepath.Join(dir, "factile.toml"): string(manifest)} {
		if data, err := os.ReadFile(file); err != nil || string(data) != want {
			t.Fatalf("modified existing setup %s", file)
		}
	}
	local := runCLIJSON[factile.ConceptResult](t, "--workspace", dir, "read", "/guide", "--json")
	if local.Concept.Origin["state"] != "local_checkout" {
		t.Fatalf("local checkout is unlabelled: %#v", local)
	}
	fixture.mode.Store("wrong-id")
	projectError(t, dir, "permission_denied", "connect")
	projectError(t, dir, "permission_denied", "read", rulePath)
	fixture.mode.Store("optional")
	connected := runCLIJSON[remotesource.ProjectDetail](t, "--workspace", dir, "connect", "--json")
	if !connected.Complete || len(connected.Issues) != 1 || len(connected.Sources) != 1 {
		t.Fatalf("optional issue: %#v", connected)
	}
	pack := runCLIJSON[factile.ContextPack](t, "--workspace", dir, "context", "/", "watermark", "--json")
	if len(pack.ProjectIssues) != 1 || len(pack.Concepts) != 1 || pack.Concepts[0].Path != gitPath {
		t.Fatalf("partial context did not identify missing knowledge: %#v", pack)
	}
	fixture.mode.Store("required")
	projectError(t, dir, "project_incomplete", "context", "/", "watermark")
	fixture.mode.Store("revoked")
	projectError(t, dir, "permission_denied", "search", "/", "watermark")
	fixture.mode.Store("")
	writeCLITestFile(t, filepath.Join(dir, "library/rules/guide.md"), "local")
	projectError(t, dir, "ambiguous_target", "read", rulePath)
}

func TestProposeProjectChange(t *testing.T) {
	fixture := newProjectFixture(t)
	dir := t.TempDir()
	runCLIJSON[remotesource.ProjectDetail](t, "--workspace", dir, "connect", projectName, "--json")
	args := func(path, rev, channel, link string) []string {
		return []string{"propose", path, "--reason", "correction", "--evidence", "ticket", "--body", "-", "--rev", rev, "--channel", channel, "--link", link}
	}
	rule := runCLIJSON[factile.ConceptResult](t, "--workspace", dir, "read", rulePath, "--json")
	observed := rule.Concept.Origin
	if observed["channel"] != "stable" || observed["bundle_link_id"] != "rules-link" {
		t.Fatalf("lost observed destination: %v", observed)
	}
	submit := args(rulePath, observed["revision"], observed["channel"], observed["bundle_link_id"])
	projectError(t, dir, "revision_required", submit[:len(submit)-2]...)
	projectError(t, dir, "revision_required", args(rulePath, "rev1", "", "rules-link")...)
	projectError(t, dir, "revision_required", args(rulePath, "", "stable", "rules-link")...)
	projectError(t, dir, "revision_mismatch", args(rulePath, "stale", "stable", "rules-link")...)
	projectError(t, dir, "unsupported_source", args("/overview", "rev1", "stable", "rules-link")...)
	fixture.mode.Store("replacement-link")
	projectError(t, dir, "bundle_link_mismatch", submit...)
	fixture.mode.Store("preview")
	projectError(t, dir, "channel_mismatch", submit...)
	projectError(t, dir, "channel_mismatch", args(gitPath, "pin1", "stable", "git-link")...)
	if fixture.posts.Load() != 0 {
		t.Fatal("invalid proposals reached server")
	}
	fixture.mode.Store("retarget-before-post")
	projectError(t, dir, "channel_mismatch", submit...)
	fixture.mode.Store("bad-receipt")
	projectError(t, dir, "remote_source_unavailable", submit...)
	fixture.mode.Store("wrong-link-receipt")
	projectError(t, dir, "remote_source_unavailable", submit...)
	for _, tc := range []struct{ path, revision, origin, status, mode string }{{rulePath, "rev1", "cloud", "pending", ""}, {gitPath, "pin1", "git", "handoff", ""}, {gitPath, "pin1", "external", "handoff", "external"}} {
		fixture.mode.Store(tc.mode)
		read := runCLIJSON[factile.ConceptResult](t, "--workspace", dir, "read", tc.path, "--json")
		channel := read.Concept.Origin["channel"]
		if tc.path == gitPath && channel != "@revision" {
			t.Fatalf("wrong direct revision channel %q", channel)
		}
		link := read.Concept.Origin["bundle_link_id"]
		value := runCLIJSONWithInput[remotesource.Proposal](t, strings.NewReader("new text\n"), append([]string{"--workspace", dir, "--json"}, args(tc.path, tc.revision, channel, link)...)...)
		if value.BundleLinkID != link || value.ExpectedChannel != channel || value.Status != tc.status || value.Origin != tc.origin || (tc.status == "handoff" && value.Instructions == "") {
			t.Fatalf("proposal %#v", value)
		}
		if read := runCLIJSON[factile.ConceptResult](t, "--workspace", dir, "read", tc.path, "--json"); !strings.Contains(read.Concept.Markdown, "watermark") {
			t.Fatal("proposal edited the replica")
		}
	}
}

func TestProjectRejectsMalformedSnapshotsAndRepairsIncompleteCache(t *testing.T) {
	fixture := newProjectFixture(t)
	dir := patchWorkspace(t)
	for _, mode := range []string{
		"empty-object", "missing-children", "missing-revision", "other-revision", "other-path", "trailing-junk", "missing-markdown",
		"missing-folders", "missing-documents", "null-folders", "null-documents", "null-cards", "null-child",
		"unsafe-doc", "bad-folder", "duplicate-doc", "doc-folder-collision", "wrong-doc-revision", "missing-read-revision",
	} {
		t.Run(mode, func(t *testing.T) {
			fixture.mode.Store(mode)
			projectError(t, dir, "project_incomplete", "connect", projectName)
			if _, err := os.Stat(filepath.Join(dir, vfs.ProjectFilename)); !os.IsNotExist(err) {
				t.Fatal("invalid snapshot left a project binding")
			}
			for _, target := range []string{"state.json", "*/index.md", "*/guide.md"} {
				if matches, err := filepath.Glob(filepath.Join(dir, ".factile/cache/remote/*", target)); err != nil || len(matches) != 0 {
					t.Fatalf("snapshot content or state installed: %v, %v", matches, err)
				}
			}
		})
	}
	fixture.mode.Store("")
	runCLIJSON[remotesource.ProjectDetail](t, "--workspace", dir, "connect", projectName, "--json")
	guides, err := filepath.Glob(filepath.Join(dir, ".factile/cache/remote/*/*-rev1/guide.md"))
	if err != nil || len(guides) != 1 {
		t.Fatalf("expected cached guide: %v %v", guides, err)
	}
	if err := os.Remove(guides[0]); err != nil {
		t.Fatal(err)
	}
	fixture.mode.Store("empty-object")
	projectError(t, dir, "project_incomplete", "search", "/", "watermark")
	fixture.mode.Store("")
	result := runCLIJSON[factile.RefreshResult](t, "--workspace", dir, "refresh", ruleMount, "--json")
	if result.Outcome != "updated" || result.Status.SelectedRevision != "rev1" {
		t.Fatalf("failed to rebuild incomplete snapshot: %+v", result)
	}
	guide := runCLIJSON[factile.ConceptResult](t, "--workspace", dir, "read", rulePath, "--json")
	if !strings.Contains(guide.Concept.Markdown, "watermark rev1") {
		t.Fatal("guide not restored")
	}
	original, err := os.ReadFile(guides[0])
	if err != nil {
		t.Fatal(err)
	}
	edited := bytes.Replace(original, []byte("Approved"), []byte("Outdated"), 1)
	if bytes.Equal(original, edited) || len(original) != len(edited) {
		t.Fatal("expected equal-size change")
	}
	for _, operation := range []string{"refresh", "read"} {
		if err := os.WriteFile(guides[0], edited, 0600); err != nil {
			t.Fatal(err)
		}
		before := fixture.fetches.Load()
		if operation == "refresh" {
			refresh := runCLIJSON[factile.RefreshResult](t, "--workspace", dir, "refresh", ruleMount, "--json")
			if refresh.Outcome != "updated" {
				t.Fatalf("equal-size change missed on refresh: %+v", refresh)
			}
		} else {
			fixture.mode.Store("null-folders")
			projectError(t, dir, "project_incomplete", "read", rulePath)
			fixture.mode.Store("")
		}
		repaired := runCLIJSON[factile.ConceptResult](t, "--workspace", dir, "read", rulePath, "--json")
		if repaired.Concept.Markdown != guide.Concept.Markdown || fixture.fetches.Load() != before+1 {
			t.Fatalf("expected %s to replace altered content exactly once", operation)
		}
	}
}

func TestProjectRejectsLocalConceptAtAnyMountAncestor(t *testing.T) {
	fixture := newProjectFixture(t)
	fixture.mode.Store("nested")
	for _, name := range []string{"company", "company/policy", "company/policy/standards", "company/policy/standards/rules"} {
		dir := patchWorkspace(t)
		writeCLITestFile(t, filepath.Join(dir, name+".md"), "---\ntype: Guide\n---\nLocal.\n")
		projectError(t, dir, "ambiguous_target", "connect", projectName)
		if _, err := os.Stat(filepath.Join(dir, vfs.ProjectFilename)); !os.IsNotExist(err) {
			t.Fatalf("bound workspace with collision at %s", name)
		}
	}
	if fixture.fetches.Load() != 0 {
		t.Fatal("downloaded hidden mount")
	}
	dir := patchWorkspace(t)
	runCLIJSON[remotesource.ProjectDetail](t, "--workspace", dir, "connect", projectName, "--json")
	projectError(t, dir, "ambiguous_target", "create", "/company", "--type", "Guide", "--title", "Company", "--body", "-")
	writeCLITestFile(t, filepath.Join(dir, "company.md"), "---\ntype: Guide\n---\nLocal.\n")
	projectError(t, dir, "ambiguous_target", "search", "/company", "Local")
}

func TestConnectedMCPSession(t *testing.T) {
	fixture := newProjectFixture(t)
	dir := t.TempDir()
	runCLIJSON[remotesource.ProjectDetail](t, "--workspace", dir, "connect", projectName, "--json")
	in, send := io.Pipe()
	read, out := io.Pipe()
	done := make(chan int, 1)
	var stderr bytes.Buffer
	go func() {
		done <- Run(context.Background(), []string{"--workspace", dir, "mcp", "serve", "--stdio"}, in, out, &stderr)
		out.Close()
	}()
	defer func() {
		send.Close()
		read.Close()
		if code := <-done; code != 0 {
			t.Errorf("MCP exit %d: %s", code, stderr.String())
		}
	}()
	dec := json.NewDecoder(read)
	call := func(tool string, arguments map[string]any, want string) {
		t.Helper()
		req := map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": arguments}}
		if err := json.NewEncoder(send).Encode(req); err != nil {
			t.Fatal(err)
		}
		var reply json.RawMessage
		if err := dec.Decode(&reply); err != nil {
			t.Fatal(err)
		}
		failed := bytes.Contains(reply, []byte(`"error":`))
		if !bytes.Contains(reply, []byte(want)) || bytes.Contains(reply, []byte(projectToken)) || (failed && bytes.Contains(reply, []byte("Confidential watermark"))) || (want == "permission_denied" && !failed) {
			t.Fatalf("%s expected %q, got %s", tool, want, reply)
		}
	}
	rule := map[string]any{"path": rulePath}
	call("factile_read", rule, "watermark rev1")
	call("factile_validate", map[string]any{"path": "/overview"}, `"required_access":"unchecked"`)
	call("factile_patch", rule, "source_read_only")
	fixture.mode.Store("updated")
	call("factile_read", rule, "project_revision_changed")
	call("factile_search", map[string]any{"path": "/", "query": "watermark"}, "project_revision_changed")
	call("factile_read", map[string]any{"path": gitPath}, "watermark pin1")
	call("factile_refresh", map[string]any{"mount_path": ruleMount}, `"selected_revision":"rev2"`)
	call("factile_context", map[string]any{"path": "/", "query": "watermark"}, "watermark rev2")
	fixture.mode.Store("pin-denied")
	call("factile_read", map[string]any{"path": "#git/guide"}, "project_incomplete")
	fixture.mode.Store("revoked")
	call("factile_read", rule, "permission_denied")
	call("factile_read", map[string]any{"path": "/overview"}, `"scope":"local"`)
	call("factile_validate", map[string]any{"path": "/"}, `"required_access":"unknown"`)
	call("factile_mounts", nil, `"scope":"local"`)
	call("factile_search", map[string]any{"path": "/", "query": "watermark"}, "permission_denied")
	call("factile_read", map[string]any{"path": "#rules/guide"}, "permission_denied")
	call("factile_reference", rule, "permission_denied")
	call("factile_context", map[string]any{"path": "/", "query": "watermark"}, "permission_denied")
	// The long-running reader still knows the protected path without any disk cache.
	if err := os.RemoveAll(filepath.Join(dir, ".factile", "cache", "remote")); err != nil {
		t.Fatal(err)
	}
	writeCLITestFile(t, filepath.Join(dir, "docs/library/rules/guide.md"), "---\ntype: Guide\n---\nImpostor.\n")
	call("factile_read", rule, "permission_denied")
	writeCLITestFile(t, filepath.Join(dir, "factile.views.toml"), "[[views]]\nid = \"rules\"\npaths = [\"/library/rules\"]\n")
	call("factile_validate", map[string]any{"path": "/"}, "permission_denied")
	call("factile_validate", map[string]any{"path": "/", "view": "rules"}, "permission_denied")
	call("factile_mounts", nil, "permission_denied")
}

func TestProjectReferenceSafetyAndLiveAccess(t *testing.T) {
	fixture := newProjectFixture(t)
	for _, value := range []string{
		"[project]\nname = \"acme/forecast\"\nid = \"project_123\"\nserver = \"https://invalid.example\"\n",
		"[project]\nname = \"acme/../forecast\"\nid = \"project_123\"\n",
		"[project]\nname = \"acme/forecast\"\n",
	} {
		dir := t.TempDir()
		writeCLITestFile(t, filepath.Join(dir, vfs.ProjectFilename), value)
		projectError(t, dir, "invalid_workspace", "connect")
		if _, err := os.Stat(vfs.ManifestPath(dir)); !os.IsNotExist(err) {
			t.Fatal("initialized workspace despite malformed binding")
		}
	}
	dir := t.TempDir()
	file := filepath.Join(dir, vfs.ProjectFilename)
	if err := os.Symlink(filepath.Join(t.TempDir(), "missing"), file); err != nil {
		t.Skip(err)
	}
	projectError(t, dir, "invalid_workspace", "connect", projectName)
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	runCLIJSON[remotesource.ProjectDetail](t, "--workspace", dir, "connect", projectName, "--json")
	ws := factile.NewWorkspace(factile.WorkspaceOptions{Workspace: dir, ReadOnly: true})
	target, err := ws.ResolveReference(t.Context(), "#git/guide", false)
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	if _, err := target.Workspace.Read(t.Context(), target.Path, factile.ReadOptions{}); err != nil {
		t.Fatal(err)
	}
	fixture.mode.Store("pin-denied")
	if _, err := target.Workspace.Read(t.Context(), target.Path, factile.ReadOptions{}); factile.ErrorCode(err) != "project_incomplete" {
		t.Fatalf("reference bypassed revocation: %v", err)
	}
	fixture.mode.Store("")
	projectError(t, dir, "invalid_workspace", "connect", "acme/elsewhere")
	projectError(t, dir, "ambiguous_target", "mount", dir, ruleMount, "--writable")
	projectError(t, dir, "invalid_path", "connect", "https://invalid.example/acme/forecast")
}

func TestProjectWithLocalGitChanges(t *testing.T) {
	newProjectFixture(t)
	dir := t.TempDir()
	runCLIJSON[remotesource.ProjectDetail](t, "--workspace", dir, "connect", projectName, "--json")
	cliGitRun(t, dir, "init")
	cliGitRun(t, dir, "add", "--", "docs")
	cliGitRun(t, dir, "-c", "user.name=Factile Test", "-c", "user.email=sample@example.test", "commit", "-m", "local fixture")
	writeCLITestFile(t, filepath.Join(dir, "docs", "draft.md"), "---\ntype: Guide\ntitle: Draft\n---\n\nLocal draft.\n")
	local := runCLIJSON[factile.ConceptResult](t, "--workspace", dir, "read", "/draft", "--json")
	if local.Concept.Origin["state"] != "unpublished_changes" || local.Concept.Origin["checkout_revision"] == "" {
		t.Fatalf("origin: %#v", local.Concept.Origin)
	}
	status := runCLIJSON[factile.SummaryResult](t, "--workspace", dir, "status", "--json")
	if checkout := status.Workspace.LocalCheckout; checkout == nil || checkout.Dirty == nil || !*checkout.Dirty {
		t.Fatalf("checkout status: %#v", checkout)
	}
}

func TestProjectDeduplicatesPinnedDescriptorAndChecksOnline(t *testing.T) {
	newProjectFixture(t)
	dir := patchWorkspace(t)
	descriptor := filepath.Join(dir, "existing.mount.toml")
	content := "source = \"factile://acme/git\"\nrevision = \"pin1\"\nwritable = false\n"
	writeCLITestFile(t, descriptor, content)
	runCLIJSON[remotesource.ProjectDetail](t, "--workspace", dir, "connect", projectName, "--json")
	data, err := os.ReadFile(descriptor)
	if err != nil || string(data) != content {
		t.Fatal("replaced existing descriptor")
	}
	result := runCLIJSON[factile.SearchResults](t, "--workspace", dir, "search", "/", "watermark", "--json")
	if len(result.Results) != 2 {
		t.Fatalf("duplicated selection: %#v", result)
	}
	read := runCLIJSON[factile.ConceptResult](t, "--workspace", dir, "read", "/existing/guide", "--json")
	if read.Concept.Origin["policy"] != "pin" {
		t.Fatal("lost project binding")
	}
	offline := httptest.NewServer(http.NotFoundHandler())
	offline.Close()
	t.Setenv("FACTILE_SERVER", offline.URL)
	projectError(t, dir, "remote_source_unavailable", "read", "/existing/guide")
	projectError(t, dir, "remote_source_unavailable", "read", "#git/guide")
}

func TestAutonomousProjectContributions(t *testing.T) {
	fixture := newProjectFixture(t)
	dir := t.TempDir()
	runCLIJSON[remotesource.ProjectDetail](t, "--workspace", dir, "connect", projectName, "--json")
	req := remotesource.ProposalRequest{
		ProjectID: "project_123", Kind: "correction", ExpectedOrigin: "cloud", Trigger: "incident",
		SourceURI: "factile://acme/rules", BundleLinkID: "rules-link", Path: rulePath, ExpectedChannel: "stable", ExpectedRevision: "rev1",
		Evidence: "ticket", Reason: "correction", Impact: "Both projects", Uncertainty: "Local only", ProposedMarkdown: "new text\n",
		Related: []remotesource.RelatedChange{{Path: ruleMount + "/rules", Title: "Recovery", Type: "Guide", ProposedMarkdown: "New guide.\n"}},
	}
	data, _ := json.Marshal(req)
	result := runCLIJSONWithInput[remotesource.Proposal](t, bytes.NewReader(data), "--workspace", dir, "propose", "--input", "-", "--json")
	if result.Status != "pending" || len(result.Related) != 1 || result.Related[0].Path != "/rules" {
		t.Fatalf("unexpected receipt: %#v", result)
	}
	ws := factile.NewWorkspace(factile.WorkspaceOptions{Workspace: dir})
	for _, mode := range []string{"disabled", "preview", "replacement-link", "updated", "revoked"} {
		fixture.mode.Store(mode)
		if _, err := ws.Propose(t.Context(), rulePath, req); err == nil {
			t.Fatalf("allowed %s", mode)
		}
	}
	fixture.mode.Store("")
	for _, path := range []string{rulePath, rulePath + "/nested", gitPath, "/local"} {
		req.Related[0].Path = path
		if _, err := ws.Propose(t.Context(), rulePath, req); err == nil {
			t.Fatalf("allowed related %s", path)
		}
	}
	if fixture.posts.Load() != 1 {
		t.Fatal("unexpected submission")
	}
	req.Related[0].Path = ruleMount + "/rules"
	for _, mode := range []string{"incomplete-receipt", "stale-evidence"} {
		fixture.mode.Store(mode)
		if _, err := ws.Propose(t.Context(), rulePath, req); err == nil {
			t.Fatalf("accepted %s", mode)
		}
	}
}
