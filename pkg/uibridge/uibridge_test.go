package uibridge

import (
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/factile/factile/pkg/factile"
	"github.com/factile/factile/pkg/okf"
	"github.com/factile/factile/pkg/vfs"
)

type fakeReader struct{}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return fn(request)
}

func (fakeReader) List(ctx context.Context, path string, opts factile.ListOptions) (factile.ListResult, error) {
	_ = ctx
	if path == "" || path == "/" {
		return factile.ListResult{
			Path: "/",
			Folders: []factile.FolderSummary{
				{Path: "/guides", Title: "Guides"},
			},
			Documents: []factile.DocumentSummary{
				{Path: "/guides/onboarding", Type: "Guide", Title: "Onboarding"},
			},
		}, nil
	}
	return factile.ListResult{Path: path}, nil
}

func (fakeReader) Stat(ctx context.Context, path string, opts factile.StatOptions) (factile.StatResult, error) {
	_ = ctx
	_ = opts
	return factile.StatResult{Card: factile.CardSummary{Path: path, Title: "Guides"}}, nil
}

func (fakeReader) Read(ctx context.Context, path string, opts factile.ReadOptions) (factile.ConceptResult, error) {
	_ = ctx
	_ = opts
	if path != "/guides/onboarding" {
		return factile.ConceptResult{}, factile.NewError(factile.ErrConceptNotFound, "Concept not found: "+path)
	}
	return factile.ConceptResult{
		Concept: factile.Concept{
			Path:        path,
			ConceptID:   "guides/onboarding",
			Revision:    "fixture:onboarding",
			Frontmatter: map[string]any{"type": "Guide", "title": "Onboarding"},
			Markdown:    "# Onboarding\n",
		},
	}, nil
}

func (fakeReader) Search(ctx context.Context, path string, query string, opts factile.SearchOptions) (factile.SearchResults, error) {
	_ = ctx
	_ = opts
	return factile.SearchResults{
		Path:  path,
		Query: query,
		Results: []factile.SearchResult{
			{Concept: factile.ConceptSummary{Path: "/guides/onboarding", ConceptID: "guides/onboarding", Type: "Guide"}, Score: 1},
		},
	}, nil
}

func (fakeReader) Context(ctx context.Context, path string, query string, opts factile.ContextOptions) (factile.ContextPack, error) {
	_ = ctx
	_ = opts
	return factile.ContextPack{
		Path:  path,
		Query: query,
		Concepts: []factile.Concept{
			{Path: "/guides/onboarding", ConceptID: "guides/onboarding", Revision: "fixture:onboarding", Frontmatter: map[string]any{}, Markdown: "# Onboarding\n"},
		},
	}, nil
}

func (fakeReader) Graph(ctx context.Context, path string, opts factile.GraphOptions) (factile.GraphResult, error) {
	_ = ctx
	_ = opts
	return factile.GraphResult{
		Path: path,
		Nodes: []factile.GraphNode{
			{Concept: factile.ConceptSummary{Path: "/guides/onboarding", ConceptID: "guides/onboarding", Type: "Guide"}},
		},
		Edges: []factile.GraphEdge{
			{From: "/guides/onboarding", To: "/runbooks/repair-loop", Kind: "markdown_link"},
		},
	}, nil
}

func (fakeReader) Validate(ctx context.Context, path string, opts factile.ValidateOptions) (factile.ValidationResult, error) {
	_ = ctx
	_ = opts
	return factile.ValidationResult{Path: path, Valid: true, Issues: []factile.ValidationIssue{}}, nil
}

func (fakeReader) Summary(ctx context.Context) (factile.SummaryResult, error) {
	_ = ctx
	return factile.SummaryResult{
		Workspace: factile.WorkspaceSummary{
			WorkspaceDir:  "/tmp/factile",
			RootBundleDir: "/tmp/factile/docs",
			StateDir:      "/tmp/factile/.factile",
			Version:       "test",
		},
		Sources: []factile.Mount{
			{MountPath: "/", Source: ".", Kind: "local", Writable: true},
			{
				MountPath: "/git",
				Source:    "https://example.test/knowledge.git",
				Kind:      "git",
				Writable:  false,
				SourceStatus: &factile.SourceStatus{
					MountPath:         "/git",
					Source:            "https://example.test/knowledge.git",
					Kind:              "git",
					SelectorMode:      "head",
					SelectedRevision:  "1111111111111111111111111111111111111111",
					SnapshotAvailable: true,
				},
			},
		},
	}, nil
}

func (fakeReader) ListViews(ctx context.Context) (factile.ViewListResult, error) {
	_ = ctx
	return factile.ViewListResult{Views: []factile.View{{ID: "support", Title: "Support", Paths: []string{"/guides"}}}}, nil
}

func (fakeReader) InspectView(ctx context.Context, id string) (factile.ViewResult, error) {
	_ = ctx
	if id != "support" {
		return factile.ViewResult{}, factile.NewError(factile.ErrMountNotFound, "View not found: "+id)
	}
	return factile.ViewResult{View: factile.View{ID: "support", Title: "Support", Paths: []string{"/guides"}}}, nil
}

func (fakeReader) Create(ctx context.Context, path string, input factile.CreateConceptInput) (factile.ConceptResult, error) {
	_ = ctx
	return conceptResult(path, input.Markdown), nil
}

func (fakeReader) Write(ctx context.Context, path string, input factile.WriteConceptInput) (factile.ConceptResult, error) {
	_ = ctx
	if input.ExpectedRevision != "fixture:onboarding" {
		return factile.ConceptResult{}, factile.NewError(factile.ErrRevisionMismatch, "Revision mismatch")
	}
	return conceptResult(path, input.Markdown), nil
}

func (fakeReader) Patch(ctx context.Context, path string, input factile.PatchConceptInput) (factile.ConceptResult, error) {
	_ = ctx
	if input.ReplaceBody != nil && *input.ReplaceBody == "invalid" {
		err := factile.NewError(factile.ErrValidationFailed, "Validation failed")
		err.Details = map[string]any{
			"issues": []map[string]any{
				{"severity": "error", "code": "invalid_path", "message": "Invalid fixture content", "path": path},
			},
		}
		return factile.ConceptResult{}, err
	}
	body := "# Patched\n"
	if input.ReplaceBody != nil {
		body = *input.ReplaceBody
	}
	return conceptResult(path, body), nil
}

func (fakeReader) Rename(ctx context.Context, oldPath string, newPath string, opts factile.RenameOptions) (factile.RenameResult, error) {
	_ = ctx
	_ = oldPath
	if opts.ExpectedRevision != "fixture:onboarding" {
		return factile.RenameResult{}, factile.NewError(factile.ErrRevisionMismatch, "Revision mismatch")
	}
	return factile.RenameResult{Concept: conceptResult(newPath, "# Renamed\n").Concept}, nil
}

func (fakeReader) Deprecate(ctx context.Context, path string, opts factile.DeprecateOptions) (factile.ConceptResult, error) {
	_ = ctx
	if strings.TrimSpace(opts.Reason) == "" {
		return factile.ConceptResult{}, factile.NewError(factile.ErrValidationFailed, "Deprecation reason is required")
	}
	return conceptResult(path, "# Deprecated\n"), nil
}

func conceptResult(path string, markdown string) factile.ConceptResult {
	return factile.ConceptResult{
		Concept: factile.Concept{
			Path:        path,
			ConceptID:   strings.TrimPrefix(path, "/"),
			Revision:    "fixture:updated",
			Frontmatter: map[string]any{"type": "Guide", "title": "Updated"},
			Markdown:    markdown,
		},
	}
}

type noActiveWorkspaceReader struct {
	fakeReader
}

type nilViewsReader struct {
	fakeReader
}

func (nilViewsReader) ListViews(ctx context.Context) (factile.ViewListResult, error) {
	_ = ctx
	return factile.ViewListResult{}, nil
}

func (noActiveWorkspaceReader) Summary(ctx context.Context) (factile.SummaryResult, error) {
	_ = ctx
	return factile.SummaryResult{}, factile.NewError(factile.ErrNoActiveWorkspace, "No active Factile workspace.")
}

func (noActiveWorkspaceReader) ListViews(ctx context.Context) (factile.ViewListResult, error) {
	_ = ctx
	return factile.ViewListResult{}, factile.NewError(factile.ErrNoActiveWorkspace, "No active Factile workspace.")
}

func TestHandlerHealthCapabilitiesAndRead(t *testing.T) {
	handler := NewHandler(fakeReader{}, Options{})

	health := request(handler, http.MethodGet, APIPrefix+"/health")
	if health.Code != http.StatusOK {
		t.Fatalf("health status = %d body=%s", health.Code, health.Body.String())
	}
	if !strings.Contains(health.Body.String(), `"read_only":true`) {
		t.Fatalf("health missing read_only: %s", health.Body.String())
	}

	capabilities := request(handler, http.MethodGet, APIPrefix+"/capabilities")
	if capabilities.Code != http.StatusOK || !strings.Contains(capabilities.Body.String(), `"transport":"local_http"`) {
		t.Fatalf("capabilities response = %d %s", capabilities.Code, capabilities.Body.String())
	}
	if !strings.Contains(capabilities.Body.String(), `"list":true`) || !strings.Contains(capabilities.Body.String(), `"write":false`) {
		t.Fatalf("capabilities missing reader/write flags: %s", capabilities.Body.String())
	}

	read := request(handler, http.MethodGet, APIPrefix+"/reader/read?path=%2Fguides%2Fonboarding")
	if read.Code != http.StatusOK {
		t.Fatalf("read status = %d body=%s", read.Code, read.Body.String())
	}
	var result factile.ConceptResult
	if err := json.Unmarshal(read.Body.Bytes(), &result); err != nil {
		t.Fatalf("read response did not decode: %v", err)
	}
	if result.Concept.Path != "/guides/onboarding" {
		t.Fatalf("read concept path = %q", result.Concept.Path)
	}
}

func TestHandlerReaderOperations(t *testing.T) {
	handler := NewHandler(fakeReader{}, Options{})

	for _, tc := range []struct {
		name   string
		method string
		target string
		body   string
		want   string
	}{
		{name: "source", method: http.MethodGet, target: APIPrefix + "/source", want: `"source"`},
		{name: "views", method: http.MethodGet, target: APIPrefix + "/views", want: `"views"`},
		{name: "view", method: http.MethodGet, target: APIPrefix + "/view?id=support", want: `"id":"support"`},
		{name: "list", method: http.MethodGet, target: APIPrefix + "/reader/list?path=%2F&brief=true", want: `"folders"`},
		{name: "stat", method: http.MethodGet, target: APIPrefix + "/reader/stat?path=%2Fguides", want: `"card"`},
		{name: "search", method: http.MethodPost, target: APIPrefix + "/reader/search", body: `{"path":"/","query":"invoice"}`, want: `"results"`},
		{name: "context", method: http.MethodPost, target: APIPrefix + "/reader/context", body: `{"path":"/","query":"invoice","depth":0}`, want: `"concepts"`},
		{name: "graph", method: http.MethodGet, target: APIPrefix + "/reader/graph?path=%2F&depth=1", want: `"edges"`},
		{name: "validate", method: http.MethodGet, target: APIPrefix + "/reader/validate?path=%2F", want: `"issues":[]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := requestWithBody(handler, tc.method, tc.target, tc.body)
			if response.Code != http.StatusOK {
				t.Fatalf("%s status = %d body=%s", tc.name, response.Code, response.Body.String())
			}
			if !strings.Contains(response.Body.String(), tc.want) {
				t.Fatalf("%s response missing %q: %s", tc.name, tc.want, response.Body.String())
			}
		})
	}
}

func TestHandlerTokenAwareSearch(t *testing.T) {
	workspace := filepath.Join("..", "..", "testdata", "bundles", "search-relevance")
	handler := NewHandler(factile.NewWorkspace(factile.WorkspaceOptions{Workspace: workspace}), Options{})
	response := requestWithBody(
		handler,
		http.MethodPost,
		APIPrefix+"/reader/search",
		`{"path":"/","query":"CAT?"}`,
	)
	if response.Code != http.StatusOK {
		t.Fatalf("token-aware search status = %d body=%s", response.Code, response.Body.String())
	}
	var result factile.SearchResults
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Query != "CAT?" || len(result.Results) != 1 || result.Results[0].Concept.Path != "/guides/cat" {
		t.Fatalf("token-aware UI search = %#v", result)
	}

	response = requestWithBody(
		handler,
		http.MethodPost,
		APIPrefix+"/reader/search",
		`{"path":"/","query":"lumen harbor"}`,
	)
	if response.Code != http.StatusOK {
		t.Fatalf("passage-ranked search status = %d body=%s", response.Code, response.Body.String())
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Results) != 2 ||
		result.Results[0].Concept.Path != "/guides/passage-recovery" ||
		!strings.Contains(result.Results[0].Snippet, "## Recovery procedure") {
		t.Fatalf("passage-ranked UI search = %#v", result)
	}
}

func TestHandlerSourceIncludesCachedGitStatus(t *testing.T) {
	response := request(NewHandler(fakeReader{}, Options{}), http.MethodGet, APIPrefix+"/source")
	if response.Code != http.StatusOK {
		t.Fatalf("source status = %d body=%s", response.Code, response.Body.String())
	}
	for _, want := range []string{`"mount_path":"/git"`, `"kind":"git"`, `"selected_revision":"1111111111111111111111111111111111111111"`, `"snapshot_available":true`} {
		if !strings.Contains(response.Body.String(), want) {
			t.Fatalf("source response missing %s: %s", want, response.Body.String())
		}
	}
}

func TestHandlerUsesOneWorkspaceFromEveryInvocationContext(t *testing.T) {
	base := t.TempDir()
	workspace := filepath.Join(base, "workspace")
	rootBundle := filepath.Join(workspace, "docs")
	secondary := filepath.Join(workspace, "bundles", "reference")
	writeUIWorkspaceManifest(t, workspace, "docs")
	writeUIBundleManifest(t, rootBundle, "docs")
	writeUIBundleManifest(t, secondary, "reference")
	writeUIConcept(t, filepath.Join(rootBundle, "overview.md"), "Outer Overview")
	writeUIConcept(t, filepath.Join(secondary, "guide.md"), "Reference Guide")
	writeUITestFile(t, filepath.Join(rootBundle, "reference.mount.toml"), `source = "../bundles/reference"
writable = false
title = "Reference"
`)
	writeUITestFile(t, filepath.Join(workspace, "factile.views.toml"), `[[views]]
id = "all"
title = "All"
paths = ["/overview", "/reference"]
`)

	workDirs := []string{
		workspace,
		filepath.Join(rootBundle, "guides", "deep"),
		filepath.Join(secondary, "notes", "deep"),
	}
	for _, workDir := range workDirs {
		if err := os.MkdirAll(workDir, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Run(filepath.ToSlash(workDir), func(t *testing.T) {
			handler := NewHandler(factile.NewWorkspace(factile.WorkspaceOptions{WorkDir: workDir}), Options{})
			source := request(handler, http.MethodGet, APIPrefix+"/source")
			if source.Code != http.StatusOK {
				t.Fatalf("source status = %d body=%s", source.Code, source.Body.String())
			}
			var sourceResult struct {
				Source struct {
					Description string `json:"description"`
					Metadata    struct {
						Workspace factile.WorkspaceSummary `json:"workspace"`
						Sources   []factile.Mount          `json:"sources"`
					} `json:"metadata"`
				} `json:"source"`
			}
			if err := json.Unmarshal(source.Body.Bytes(), &sourceResult); err != nil {
				t.Fatal(err)
			}
			if sourceResult.Source.Description != workspace || sourceResult.Source.Metadata.Workspace.WorkspaceDir != workspace || sourceResult.Source.Metadata.Workspace.RootBundleDir != rootBundle || sourceResult.Source.Metadata.Workspace.StateDir != filepath.Join(workspace, vfs.StateDirname) || !uiHasMount(sourceResult.Source.Metadata.Sources, "/reference") {
				t.Fatalf("invocation context changed UI source: %#v", sourceResult)
			}

			for _, tc := range []struct {
				path  string
				title string
			}{
				{path: "/overview", title: "Outer Overview"},
				{path: "/reference/guide", title: "Reference Guide"},
			} {
				read := request(handler, http.MethodGet, APIPrefix+"/reader/read?path="+tc.path)
				if read.Code != http.StatusOK || !strings.Contains(read.Body.String(), `"title":"`+tc.title+`"`) {
					t.Fatalf("read %s = %d %s", tc.path, read.Code, read.Body.String())
				}
			}
			views := request(handler, http.MethodGet, APIPrefix+"/views")
			if views.Code != http.StatusOK || !strings.Contains(views.Body.String(), `"id":"all"`) {
				t.Fatalf("views = %d %s", views.Code, views.Body.String())
			}
		})
	}
	if _, err := os.Stat(filepath.Join(workspace, vfs.StateDirname)); !os.IsNotExist(err) {
		t.Fatalf("read-only UI access created state: %v", err)
	}

	secret := "ui-state-secret-canary"
	writeUITestFile(t, filepath.Join(workspace, vfs.StateDirname, "private.json"), secret)
	source := request(NewHandler(factile.NewWorkspace(factile.WorkspaceOptions{Workspace: workspace}), Options{}), http.MethodGet, APIPrefix+"/source")
	if source.Code != http.StatusOK || strings.Contains(source.Body.String(), secret) {
		t.Fatalf("source endpoint leaked private state: %d %s", source.Code, source.Body.String())
	}
}

func TestHandlerSelectsNestedWorkspaceAndHonorsExplicitOverride(t *testing.T) {
	base := t.TempDir()
	outer := filepath.Join(base, "outer")
	nested := filepath.Join(outer, "nested")
	writeUICombinedWorkspace(t, outer)
	writeUICombinedWorkspace(t, nested)
	writeUIConcept(t, filepath.Join(outer, "overview.md"), "Outer")
	writeUIConcept(t, filepath.Join(nested, "overview.md"), "Nested")
	workDir := filepath.Join(nested, "src", "deep")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name      string
		opts      factile.WorkspaceOptions
		wantTitle string
	}{
		{name: "nearest nested", opts: factile.WorkspaceOptions{WorkDir: workDir}, wantTitle: "Nested"},
		{name: "explicit outer", opts: factile.WorkspaceOptions{Workspace: outer, WorkDir: workDir}, wantTitle: "Outer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler := NewHandler(factile.NewWorkspace(tc.opts), Options{})
			read := request(handler, http.MethodGet, APIPrefix+"/reader/read?path=/overview")
			if read.Code != http.StatusOK || !strings.Contains(read.Body.String(), `"title":"`+tc.wantTitle+`"`) {
				t.Fatalf("read = %d %s, want %s", read.Code, read.Body.String(), tc.wantTitle)
			}
		})
	}
}

func TestReferenceReaderStopsWhenIdle(t *testing.T) {
	dir := t.TempDir()
	writeUICombinedWorkspace(t, dir)
	server, err := Start(factile.NewWorkspace(factile.WorkspaceOptions{Workspace: dir}), Options{IdleTimeout: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := server.Serve(ctx); err != nil || ctx.Err() != nil {
		t.Fatalf("reader did not close on idle timeout: %v, %v", err, ctx.Err())
	}
}

func TestStartRequiresWorkspaceBeforeListening(t *testing.T) {
	missing := t.TempDir()
	server, err := Start(factile.NewWorkspace(factile.WorkspaceOptions{WorkDir: missing}), Options{})
	if server != nil || factile.ErrorCode(err) != factile.ErrNoActiveWorkspace {
		t.Fatalf("missing workspace Start = %#v, %T %v", server, err, err)
	}
	if _, err := os.Stat(filepath.Join(missing, vfs.StateDirname)); !os.IsNotExist(err) {
		t.Fatalf("rejected UI startup created state: %v", err)
	}
}

func TestHandlerRejectsMissingWorkspace(t *testing.T) {
	handler := NewHandler(noActiveWorkspaceReader{}, Options{})

	response := request(handler, http.MethodGet, APIPrefix+"/source")
	if response.Code != http.StatusNotFound {
		t.Fatalf("source status = %d body=%s", response.Code, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), `"code":"no_active_workspace"`) {
		t.Fatalf("source response hid missing workspace: %s", response.Body.String())
	}

	views := request(handler, http.MethodGet, APIPrefix+"/views")
	if views.Code != http.StatusNotFound {
		t.Fatalf("views status = %d body=%s", views.Code, views.Body.String())
	}
	if !strings.Contains(views.Body.String(), `"code":"no_active_workspace"`) {
		t.Fatalf("views response hid missing workspace: %s", views.Body.String())
	}
}

func TestHandlerNormalizesNilViewsToAnEmptyArray(t *testing.T) {
	handler := NewHandler(nilViewsReader{}, Options{})

	response := request(handler, http.MethodGet, APIPrefix+"/views")
	if response.Code != http.StatusOK {
		t.Fatalf("views status = %d body=%s", response.Code, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), `"views":[]`) {
		t.Fatalf("views response should contain an empty array: %s", response.Body.String())
	}
}

func TestHandlerReadErrors(t *testing.T) {
	handler := NewHandler(fakeReader{}, Options{})

	missingPath := request(handler, http.MethodGet, APIPrefix+"/reader/read")
	if missingPath.Code != http.StatusBadRequest || !strings.Contains(missingPath.Body.String(), `"code":"invalid_path"`) {
		t.Fatalf("missing path response = %d %s", missingPath.Code, missingPath.Body.String())
	}

	missingConcept := request(handler, http.MethodGet, APIPrefix+"/reader/read?path=%2Fmissing")
	if missingConcept.Code != http.StatusNotFound || !strings.Contains(missingConcept.Body.String(), `"code":"concept_not_found"`) {
		t.Fatalf("missing concept response = %d %s", missingConcept.Code, missingConcept.Body.String())
	}

	unsupportedSource := request(handler, http.MethodGet, APIPrefix+"/reader/read?path=%2Fguides%2Fonboarding&source_uri=factile%3A%2F%2Fpublic%2Fdocs")
	if unsupportedSource.Code != http.StatusBadRequest || !strings.Contains(unsupportedSource.Body.String(), `"code":"unsupported_source"`) {
		t.Fatalf("source selector response = %d %s", unsupportedSource.Code, unsupportedSource.Body.String())
	}

	unsupportedWrite := request(handler, http.MethodPost, APIPrefix+"/writer/write")
	if unsupportedWrite.Code != http.StatusNotImplemented || !strings.Contains(unsupportedWrite.Body.String(), `"code":"unsupported_operation"`) {
		t.Fatalf("unsupported write response = %d %s", unsupportedWrite.Code, unsupportedWrite.Body.String())
	}
}

func TestHandlerRejectsNonCanonicalPathSeparatorsBeforeWorkspaceResolution(t *testing.T) {
	missingWorkspace := filepath.Join(t.TempDir(), "missing")
	handler := NewHandler(factile.NewWorkspace(factile.WorkspaceOptions{Workspace: missingWorkspace}), Options{})
	for _, tc := range []struct {
		name    string
		method  string
		target  string
		body    string
		message string
	}{
		{
			name:    "repeated slashes",
			method:  http.MethodGet,
			target:  APIPrefix + "/reader/stat?path=%2Fguides%2F%2Fchecklist",
			message: "repeated slashes",
		},
		{
			name:    "backslash",
			method:  http.MethodPost,
			target:  APIPrefix + "/reader/search",
			body:    `{"path":"/guides\\checklist","query":"checklist"}`,
			message: "backslashes",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := requestWithBody(handler, tc.method, tc.target, tc.body)
			if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), `"code":"invalid_path"`) || !strings.Contains(response.Body.String(), tc.message) {
				t.Fatalf("%s response = %d %s", tc.name, response.Code, response.Body.String())
			}
		})
	}
	if _, err := os.Stat(missingWorkspace); !os.IsNotExist(err) {
		t.Fatalf("UI path rejection accessed or created the missing workspace: %v", err)
	}
}

func TestHandlerCuratorModeExposesWriterRoutes(t *testing.T) {
	handler := NewHandler(fakeReader{}, Options{Curator: true})

	capabilities := request(handler, http.MethodGet, APIPrefix+"/capabilities")
	if capabilities.Code != http.StatusOK || !strings.Contains(capabilities.Body.String(), `"mode":"curator"`) {
		t.Fatalf("capabilities response = %d %s", capabilities.Code, capabilities.Body.String())
	}
	for _, want := range []string{`"create":true`, `"write":true`, `"patch":true`, `"deprecate":true`, `"rename":true`} {
		if !strings.Contains(capabilities.Body.String(), want) {
			t.Fatalf("curator capabilities missing %s: %s", want, capabilities.Body.String())
		}
	}

	create := requestWithBody(handler, http.MethodPost, APIPrefix+"/writer/create", `{"path":"/guides/new","type":"Guide","title":"New","markdown":"# New\n"}`)
	if create.Code != http.StatusOK || !strings.Contains(create.Body.String(), `"path":"/guides/new"`) {
		t.Fatalf("create response = %d %s", create.Code, create.Body.String())
	}

	write := requestWithBody(handler, http.MethodPost, APIPrefix+"/writer/write", `{"path":"/guides/onboarding","expected_revision":"fixture:onboarding","markdown":"# Updated\n"}`)
	if write.Code != http.StatusOK || !strings.Contains(write.Body.String(), `"markdown":"# Updated\n"`) {
		t.Fatalf("write response = %d %s", write.Code, write.Body.String())
	}

	update := requestWithBody(handler, http.MethodPost, APIPrefix+"/writer/update", `{"path":"/guides/onboarding","expected_revision":"fixture:onboarding","markdown":"# Updated\n"}`)
	if update.Code != http.StatusOK || !strings.Contains(update.Body.String(), `"path":"/guides/onboarding"`) {
		t.Fatalf("update alias response = %d %s", update.Code, update.Body.String())
	}

	rename := requestWithBody(handler, http.MethodPost, APIPrefix+"/writer/rename", `{"old_path":"/guides/onboarding","new_path":"/guides/renamed","expected_revision":"fixture:onboarding"}`)
	if rename.Code != http.StatusOK || !strings.Contains(rename.Body.String(), `"path":"/guides/renamed"`) {
		t.Fatalf("rename response = %d %s", rename.Code, rename.Body.String())
	}

	deprecate := requestWithBody(handler, http.MethodPost, APIPrefix+"/writer/deprecate", `{"path":"/guides/onboarding","expected_revision":"fixture:onboarding","reason":"Old"}`)
	if deprecate.Code != http.StatusOK || !strings.Contains(deprecate.Body.String(), `"markdown":"# Deprecated\n"`) {
		t.Fatalf("deprecate response = %d %s", deprecate.Code, deprecate.Body.String())
	}

	validate := requestWithBody(handler, http.MethodPost, APIPrefix+"/writer/validate", `{"path":"/guides/onboarding"}`)
	if validate.Code != http.StatusOK || !strings.Contains(validate.Body.String(), `"valid":true`) {
		t.Fatalf("writer validate response = %d %s", validate.Code, validate.Body.String())
	}
}

func TestHandlerCuratorModeWriteErrors(t *testing.T) {
	handler := NewHandler(fakeReader{}, Options{Curator: true})

	conflict := requestWithBody(handler, http.MethodPost, APIPrefix+"/writer/write", `{"path":"/guides/onboarding","expected_revision":"stale","markdown":"# Updated\n"}`)
	if conflict.Code != http.StatusConflict || !strings.Contains(conflict.Body.String(), `"code":"revision_mismatch"`) {
		t.Fatalf("conflict response = %d %s", conflict.Code, conflict.Body.String())
	}

	validation := requestWithBody(handler, http.MethodPost, APIPrefix+"/writer/patch", `{"path":"/guides/onboarding","expected_revision":"fixture:onboarding","replace_body":"invalid"}`)
	if validation.Code != http.StatusUnprocessableEntity || !strings.Contains(validation.Body.String(), `"code":"validation_failed"`) {
		t.Fatalf("validation response = %d %s", validation.Code, validation.Body.String())
	}

	unsupportedSource := requestWithBody(handler, http.MethodPost, APIPrefix+"/writer/write", `{"path":"/guides/onboarding","source_uri":"factile://public/docs","expected_revision":"fixture:onboarding","markdown":"# Updated\n"}`)
	if unsupportedSource.Code != http.StatusBadRequest || !strings.Contains(unsupportedSource.Body.String(), `"code":"unsupported_source"`) {
		t.Fatalf("source selector response = %d %s", unsupportedSource.Code, unsupportedSource.Body.String())
	}
}

func TestHandlerServesEmbeddedSPAFallback(t *testing.T) {
	handler := NewHandler(fakeReader{}, Options{})

	for _, target := range []string{
		"/guides/onboarding",
		"/guides/onboarding?view=support",
		"/guides/onboarding?view=support#related",
	} {
		response := request(handler, http.MethodGet, target)
		if response.Code != http.StatusOK {
			t.Fatalf("fallback %s status = %d body=%s", target, response.Code, response.Body.String())
		}
		if !strings.Contains(response.Body.String(), `<div id="root">`) {
			t.Fatalf("fallback %s did not serve root HTML: %s", target, response.Body.String())
		}
		if strings.Contains(response.Body.String(), "not embedded") {
			t.Fatalf("fallback %s served placeholder instead of embedded UI: %s", target, response.Body.String())
		}
		if got := response.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("fallback %s cache control = %q", target, got)
		}
	}
}

func TestHandlerCachesHashedAssetsAndRejectsMissingAssets(t *testing.T) {
	handler := NewHandler(fakeReader{}, Options{})
	staticFS, err := fs.Sub(embeddedStatic, "static")
	if err != nil {
		t.Fatal(err)
	}
	assets, err := fs.Glob(staticFS, "assets/*")
	if err != nil || len(assets) == 0 {
		t.Fatalf("embedded assets = %v, %v", assets, err)
	}

	asset := request(handler, http.MethodGet, "/"+assets[0])
	if asset.Code != http.StatusOK {
		t.Fatalf("asset status = %d body=%s", asset.Code, asset.Body.String())
	}
	if got := asset.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Fatalf("asset cache control = %q", got)
	}

	missing := request(handler, http.MethodGet, "/assets/missing-build-hash.js")
	if missing.Code != http.StatusNotFound {
		t.Fatalf("missing asset status = %d body=%s", missing.Code, missing.Body.String())
	}
	if strings.Contains(missing.Body.String(), `<div id="root">`) {
		t.Fatalf("missing asset served the SPA entry point: %s", missing.Body.String())
	}
}

func TestHandlerDevAssetsProxyKeepsTheLocalAPI(t *testing.T) {
	previousTransport := http.DefaultTransport
	http.DefaultTransport = roundTripFunc(func(request *http.Request) (*http.Response, error) {
		return &http.Response{
			Body:       io.NopCloser(strings.NewReader("dev:" + request.URL.RequestURI())),
			Header:     make(http.Header),
			StatusCode: http.StatusOK,
		}, nil
	})
	defer func() { http.DefaultTransport = previousTransport }()

	handler := NewHandler(fakeReader{}, Options{DevAssets: "http://dev-assets.test"})
	deepRoute := request(handler, http.MethodGet, "/guides/onboarding?view=support")
	if deepRoute.Code != http.StatusOK || deepRoute.Body.String() != "dev:/guides/onboarding?view=support" {
		t.Fatalf("dev asset proxy response = %d %q", deepRoute.Code, deepRoute.Body.String())
	}

	capabilities := request(handler, http.MethodGet, APIPrefix+"/capabilities")
	if capabilities.Code != http.StatusOK || !strings.Contains(capabilities.Body.String(), `"transport":"local_http"`) {
		t.Fatalf("dev asset mode did not preserve the local API: %d %s", capabilities.Code, capabilities.Body.String())
	}
}

func request(handler http.Handler, method string, target string) *httptest.ResponseRecorder {
	return requestWithBody(handler, method, target, "")
}

func requestWithBody(handler http.Handler, method string, target string, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)
	return recorder
}

func writeUIWorkspaceManifest(t *testing.T, root, bundleRoot string) {
	t.Helper()
	writeUITestFile(t, filepath.Join(root, "factile.toml"), `version = 2

[workspace]
root = "`+bundleRoot+`"
`)
}

func writeUIBundleManifest(t *testing.T, root, name string) {
	t.Helper()
	writeUITestFile(t, filepath.Join(root, "factile.toml"), `version = 2

[bundle]
name = "`+name+`"
title = "Test Bundle"
`)
}

func writeUICombinedWorkspace(t *testing.T, root string) {
	t.Helper()
	writeUITestFile(t, filepath.Join(root, "factile.toml"), `version = 2

[workspace]
root = "."

[bundle]
name = "test"
title = "Test"
`)
}

func TestCuratorDraftsPersistInWorkspaceState(t *testing.T) {
	root, other := t.TempDir(), t.TempDir()
	writeUICombinedWorkspace(t, root)
	writeUICombinedWorkspace(t, other)
	handlerFor := func(root string, curator bool) http.Handler {
		return NewHandler(factile.NewWorkspace(factile.WorkspaceOptions{Workspace: root}), Options{Curator: curator})
	}
	const route = APIPrefix + "/writer/draft?path=%2Fguide&mode=edit"
	const draft = `{"path":"/guide","type":"Guide","title":"Guide","description":"","tags":"","markdown":"unfinished text","revision":"old"}`
	const updated = `{"path":"/guide","type":"Guide","title":"Guide","description":"","tags":"","markdown":"newer draft","revision":"old"}`
	assert := func(handler http.Handler, method, path, body string, status int, contains string) {
		t.Helper()
		res := requestWithBody(handler, method, path, body)
		if res.Code != status || !strings.Contains(res.Body.String(), contains) {
			t.Fatalf("%s %s: got %d %s, want %d with %q", method, path, res.Code, res.Body.String(), status, contains)
		}
	}
	first := handlerFor(root, true)
	assert(first, http.MethodGet, APIPrefix+"/capabilities", "", http.StatusOK, `"drafts":true`)
	assert(first, http.MethodGet, route, "", http.StatusOK, "null")
	assert(first, http.MethodPut, route, draft, http.StatusOK, "null")
	second := handlerFor(root, true)
	assert(second, http.MethodGet, route, "", http.StatusOK, draft)
	assert(second, http.MethodGet, APIPrefix+"/writer/draft?path=%2Fguide&mode=create", "", http.StatusOK, "null")
	assert(handlerFor(other, true), http.MethodGet, route, "", http.StatusOK, "null")
	assert(handlerFor(root, false), http.MethodGet, route, "", http.StatusNotImplemented, `"unsupported_operation"`)
	assert(second, http.MethodPut, route, updated, http.StatusOK, "null")
	assert(first, http.MethodDelete, route, draft, http.StatusOK, "null")
	assert(second, http.MethodGet, route, "", http.StatusOK, updated)
	assert(second, http.MethodDelete, route, updated, http.StatusOK, "null")
	assert(first, http.MethodGet, route, "", http.StatusOK, "null")
}

func writeUIConcept(t *testing.T, filename, title string) {
	t.Helper()
	writeUITestFile(t, filename, "---\ntype: Reference\ntitle: "+title+"\n---\n\n# "+title+"\n")
}

func writeUITestFile(t *testing.T, filename, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(filename), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filename, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func uiHasMount(mounts []factile.Mount, mountPath string) bool {
	for _, mount := range mounts {
		if mount.MountPath == mountPath {
			return true
		}
	}
	return false
}

func TestPatchBridgeUsesSharedEditing(t *testing.T) {
	dir := t.TempDir()
	writeUICombinedWorkspace(t, dir)
	source := "---\r\n# Preserve\r\ntype: Guide\r\ntitle: \"Title\"\r\n---\r\nOld sentence.\r\n"
	writeUITestFile(t, filepath.Join(dir, "guide.md"), source)
	ws := factile.NewWorkspace(factile.WorkspaceOptions{Workspace: dir})
	read, err := ws.Read(context.Background(), "/guide", factile.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	input := map[string]any{"path": "/guide", "expected_revision": read.Concept.Revision, "operations": []factile.PatchOperation{{Op: "replace_text", Old: "Old sentence.", New: "New sentence."}}, "brief": true, "diff": true}
	body, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(ws, Options{Curator: true})
	response := requestWithBody(handler, http.MethodPost, APIPrefix+"/writer/patch", string(body))
	if response.Code != http.StatusOK {
		t.Fatalf("patch: %s", response.Body.String())
	}
	var receipt factile.EditReceipt
	if err = json.Unmarshal(response.Body.Bytes(), &receipt); err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(filepath.Join(dir, "guide.md"))
	if err != nil {
		t.Fatal(err)
	}
	comparable, err := okf.PatchFrontmatter("guide", saved, nil, []string{"generated"})
	if err != nil {
		t.Fatal(err)
	}
	if string(comparable) != strings.Replace(source, "Old sentence.", "New sentence.", 1) || !receipt.Changed || receipt.Diff == nil || strings.Contains(response.Body.String(), `"concept"`) {
		t.Fatalf("bridge patch: %s %q", response.Body.String(), saved)
	}
	conflict := requestWithBody(handler, http.MethodPost, APIPrefix+"/writer/patch", string(body))
	if conflict.Code != http.StatusConflict || !strings.Contains(conflict.Body.String(), receipt.Revision) {
		t.Fatalf("conflict details: %s", conflict.Body.String())
	}
	input["expected_revision"] = receipt.Revision
	input["operations"] = []factile.PatchOperation{{Op: "replace_text", Old: "missing", New: "new"}}
	body, _ = json.Marshal(input)
	response = requestWithBody(handler, http.MethodPost, APIPrefix+"/writer/patch", string(body))
	if response.Code != http.StatusUnprocessableEntity {
		t.Fatalf("matching status: %d %s", response.Code, response.Body.String())
	}
	reader := requestWithBody(NewHandler(ws, Options{}), http.MethodPost, APIPrefix+"/writer/patch", string(body))
	if reader.Code != http.StatusNotImplemented {
		t.Fatalf("reader patch status: %d", reader.Code)
	}
}

func TestPatchBridgePreservesPortableNumbers(t *testing.T) {
	dir := t.TempDir()
	writeUICombinedWorkspace(t, dir)
	writeUITestFile(t, filepath.Join(dir, "numbers.md"), "---\ntype: Note\n---\nEvidence.\n")
	ws := factile.NewWorkspace(factile.WorkspaceOptions{Workspace: dir})
	read, err := ws.Read(context.Background(), "/numbers", factile.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	input := `{"path":"/numbers","expected_revision":"` + read.Concept.Revision + `","set":{"extension":{"count":9007199254740993,"ratio":0.12345678901234567890123456789}},"operations":[{"op":"set","key":"observation","value":9007199254740993123456789}]}`
	response := requestWithBody(NewHandler(ws, Options{Curator: true}), http.MethodPost, APIPrefix+"/writer/patch", input)
	if response.Code != http.StatusOK {
		t.Fatalf("patch: %s", response.Body.String())
	}
	saved, err := os.ReadFile(filepath.Join(dir, "numbers.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, number := range []string{"9007199254740993", "0.12345678901234567890123456789", "9007199254740993123456789"} {
		if !strings.Contains(string(saved), number) || !strings.Contains(response.Body.String(), number) {
			t.Fatalf("portable number lost: %s: saved %s response %s", number, saved, response.Body.String())
		}
	}
}

func (fakeReader) Review(ctx context.Context, path string, opts factile.ReviewOptions) (factile.ConceptResult, error) {
	return factile.ConceptResult{}, nil
}

func (fakeReader) ValidateDraft(ctx context.Context, path string, input factile.DraftValidationInput) (factile.ValidationResult, error) {
	return factile.ValidationResult{}, nil
}

func TestReviewBridgeUsesActualProcessAndRevision(t *testing.T) {
	dir := t.TempDir()
	writeUICombinedWorkspace(t, dir)
	writeUITestFile(t, filepath.Join(dir, "guide.md"), "---\ntype: Guide\ngenerated: {by: 'agent:fixture', at: '2026-01-01T00:00:00Z'}\ncustom: keep\n---\nClaim.\n")
	ws := factile.NewWorkspace(factile.WorkspaceOptions{Workspace: dir})
	initial, err := ws.Read(context.Background(), "/guide", factile.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(map[string]any{"path": "/guide", "expected_revision": initial.Concept.Revision})
	reader := NewHandler(ws, Options{})
	if response := requestWithBody(reader, http.MethodPost, APIPrefix+"/writer/review", string(payload)); response.Code != http.StatusNotImplemented {
		t.Fatalf("read-only review: %d %s", response.Code, response.Body.String())
	}
	curator := NewHandler(ws, Options{Curator: true})
	forged := strings.TrimSuffix(string(payload), "}") + `,"by":"human:forged"}`
	if response := requestWithBody(curator, http.MethodPost, APIPrefix+"/writer/review", forged); response.Code != http.StatusBadRequest {
		t.Fatalf("forged: %s", response.Body.String())
	}
	response := requestWithBody(curator, http.MethodPost, APIPrefix+"/writer/review", string(payload))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "process:factile/") {
		t.Fatalf("review: %s", response.Body.String())
	}
	if retry := requestWithBody(curator, http.MethodPost, APIPrefix+"/writer/review", string(payload)); retry.Code != http.StatusConflict {
		t.Fatalf("conflict: %s", retry.Body.String())
	}
	reopened := NewHandler(factile.NewWorkspace(factile.WorkspaceOptions{Workspace: dir}), Options{})
	read := request(reopened, http.MethodGet, APIPrefix+"/reader/read?path=/guide&include_review=true")
	if read.Code != http.StatusOK || !strings.Contains(read.Body.String(), `"tier":"machine-confirmed"`) || !strings.Contains(read.Body.String(), `"custom":"keep"`) {
		t.Fatalf("reopened: %s", read.Body.String())
	}
	search := requestWithBody(reopened, http.MethodPost, APIPrefix+"/reader/search", `{"path":"/","query":"Claim","review_tier":"human-reviewed","evaluated_at":"2026-09-11T09:00:00Z"}`)
	if search.Code != http.StatusOK || !strings.Contains(search.Body.String(), `"reason":"tier"`) {
		t.Fatalf("review filter: %s", search.Body.String())
	}
}

type summaryOverrideReader struct {
	fakeReader
	summary factile.SummaryResult
}

func (r summaryOverrideReader) Summary(ctx context.Context) (factile.SummaryResult, error) {
	_ = ctx
	return r.summary, nil
}

func TestHumanizeRepoName(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want string
	}{
		{"factile", "Factile"},
		{"factile-cli", "Factile CLI"},
		{"factile-ui", "Factile UI"},
		{"factile-cloud", "Factile Cloud"},
		{"factile-server", "Factile Server"},
		{"factile-contracts", "Factile Contracts"},
		{"senseid_bff_api", "Senseid BFF API"},
		{"okf-mcp-sdk", "OKF MCP SDK"},
		{"my_ai_db_ux", "My AI DB UX"},
		{"GraphQL-server", "GraphQL Server"},
		{"iOS_app", "iOS App"},
		{"  factile   cli  ", "Factile CLI"},
		{"---___", ""},
		{"", ""},
	} {
		if got := humanizeRepoName(tc.raw); got != tc.want {
			t.Errorf("humanizeRepoName(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestSourceHandlerDerivesHumanFriendlyRepoName(t *testing.T) {
	t.Setenv("PATH", "/nonexistent")

	t.Run("distinct repo directories with identical or omitted bundle titles", func(t *testing.T) {
		base := t.TempDir()
		for _, tc := range []struct {
			dir  string
			want string
		}{
			{"factile", "Factile"},
			{"factile-cli", "Factile CLI"},
			{"factile-ui", "Factile UI"},
			{"factile-cloud", "Factile Cloud"},
			{"factile-server", "Factile Server"},
			{"factile-contracts", "Factile Contracts"},
		} {
			repoDir := filepath.Join(base, tc.dir)
			docsDir := filepath.Join(repoDir, "docs")
			writeUITestFile(t, filepath.Join(repoDir, ".git", "HEAD"), "ref: refs/heads/main\n")
			writeUIWorkspaceManifest(t, repoDir, "docs")
			writeUIBundleManifest(t, docsDir, "docs")
			writeUIConcept(t, filepath.Join(docsDir, "overview.md"), "Overview")

			handler := NewHandler(factile.NewWorkspace(factile.WorkspaceOptions{Workspace: repoDir}), Options{})
			response := request(handler, http.MethodGet, APIPrefix+"/source")
			if response.Code != http.StatusOK {
				t.Fatalf("%s source status = %d body=%s", tc.dir, response.Code, response.Body.String())
			}
			var decoded struct {
				Source struct {
					Title       string `json:"title"`
					Description string `json:"description"`
					Metadata    struct {
						Repository string `json:"repository"`
					} `json:"metadata"`
				} `json:"source"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &decoded); err != nil {
				t.Fatal(err)
			}
			if decoded.Source.Title != tc.want {
				t.Errorf("%s title = %q, want %q", tc.dir, decoded.Source.Title, tc.want)
			}
			if decoded.Source.Description != repoDir {
				t.Errorf("%s description = %q, want %q", tc.dir, decoded.Source.Description, repoDir)
			}
			if decoded.Source.Metadata.Repository != tc.dir {
				t.Errorf("%s repository = %q, want %q", tc.dir, decoded.Source.Metadata.Repository, tc.dir)
			}
		}
	})

	t.Run("nested workspace inside git repository or worktree", func(t *testing.T) {
		base := t.TempDir()
		repoDir := filepath.Join(base, "factile-cli")
		nestedWorkspace := filepath.Join(repoDir, "docs")
		if err := os.MkdirAll(nestedWorkspace, 0o755); err != nil {
			t.Fatal(err)
		}
		writeUITestFile(t, filepath.Join(repoDir, ".git"), "gitdir: /tmp/git/worktrees/factile-cli\n")
		writeUICombinedWorkspace(t, nestedWorkspace)

		handler := NewHandler(factile.NewWorkspace(factile.WorkspaceOptions{WorkDir: nestedWorkspace}), Options{})
		response := request(handler, http.MethodGet, APIPrefix+"/source")
		if response.Code != http.StatusOK {
			t.Fatalf("nested source status = %d body=%s", response.Code, response.Body.String())
		}
		var decoded struct {
			Source struct {
				Title       string `json:"title"`
				Description string `json:"description"`
			} `json:"source"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &decoded); err != nil {
			t.Fatal(err)
		}
		if decoded.Source.Title != "Factile CLI" {
			t.Fatalf("nested title = %q, want Factile CLI", decoded.Source.Title)
		}
		if decoded.Source.Description != nestedWorkspace {
			t.Fatalf("nested description = %q, want %q", decoded.Source.Description, nestedWorkspace)
		}
	})

	t.Run("ignores empty ancestor .git directories and preserves distinct nested workspace names", func(t *testing.T) {
		base := t.TempDir()
		if err := os.MkdirAll(filepath.Join(base, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		workspace := filepath.Join(base, "my-workspace")
		writeUICombinedWorkspace(t, workspace)

		handler := NewHandler(factile.NewWorkspace(factile.WorkspaceOptions{Workspace: workspace}), Options{})
		response := request(handler, http.MethodGet, APIPrefix+"/source")
		if response.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
		}
		var decoded struct {
			Source struct {
				Title string `json:"title"`
			} `json:"source"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &decoded); err != nil {
			t.Fatal(err)
		}
		if decoded.Source.Title != "My Workspace" {
			t.Fatalf("title = %q, want My Workspace", decoded.Source.Title)
		}
	})

	t.Run("standalone OKF bundle metadata title takes precedence", func(t *testing.T) {
		reader := summaryOverrideReader{
			summary: factile.SummaryResult{
				Workspace: factile.WorkspaceSummary{WorkspaceDir: "/tmp/factile-cli"},
				Sources: []factile.Mount{{
					MountPath:   "/",
					Title:       "Standalone Guide Bundle",
					Description: "Portable bundle description",
					BundleMetadata: &vfs.BundleMetadata{
						Title:  "Standalone Guide Bundle",
						Origin: "index.md",
					},
				}},
			},
		}
		response := request(NewHandler(reader, Options{}), http.MethodGet, APIPrefix+"/source")
		if response.Code != http.StatusOK {
			t.Fatalf("standalone status = %d body=%s", response.Code, response.Body.String())
		}
		var decoded struct {
			Source struct {
				Title       string `json:"title"`
				Description string `json:"description"`
			} `json:"source"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &decoded); err != nil {
			t.Fatal(err)
		}
		if decoded.Source.Title != "Standalone Guide Bundle" {
			t.Fatalf("standalone title = %q, want Standalone Guide Bundle", decoded.Source.Title)
		}
		if decoded.Source.Description != "Portable bundle description" {
			t.Fatalf("standalone description = %q, want Portable bundle description", decoded.Source.Description)
		}
	})

	t.Run("falls back when workspace dir has no meaningful name", func(t *testing.T) {
		for _, dir := range []string{"", "/", ".", "/---"} {
			reader := summaryOverrideReader{
				summary: factile.SummaryResult{
					Workspace: factile.WorkspaceSummary{WorkspaceDir: dir},
				},
			}
			response := request(NewHandler(reader, Options{}), http.MethodGet, APIPrefix+"/source")
			if response.Code != http.StatusOK {
				t.Fatalf("dir %q status = %d body=%s", dir, response.Code, response.Body.String())
			}
			var decoded struct {
				Source struct {
					Title string `json:"title"`
				} `json:"source"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &decoded); err != nil {
				t.Fatal(err)
			}
			if decoded.Source.Title != defaultWorkspaceTitle {
				t.Errorf("dir %q title = %q, want %q", dir, decoded.Source.Title, defaultWorkspaceTitle)
			}
		}
	})
}

func (fakeReader) Links(ctx context.Context, path, section string) (factile.ReferenceLinks, error) {
	return factile.ReferenceLinks{URL: factile.Reference{Bundle: "guide", Path: path, Section: section}.URL()}, nil
}

func TestPortableReferenceRoute(t *testing.T) {
	w := httptest.NewRecorder()
	NewHandler(fakeReader{}, Options{}).ServeHTTP(w, httptest.NewRequest(http.MethodGet, APIPrefix+"/reader/links?path=/guide&section=intro", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "https://factile.com/r/#guide/guide?section=intro") {
		t.Fatal(w.Code, w.Body.String())
	}
}
