package factile_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/factile/factile/pkg/cloudauth"
	"github.com/factile/factile/pkg/factile"
	"github.com/factile/factile/pkg/remotesource"
)

type mockCloudServer struct {
	mu             sync.Mutex
	activeRevision string
	token          string
	revoked        bool
	revisions      map[string]map[string]remotesource.ConceptPayload
}

func newMockCloudServer(t *testing.T) (*mockCloudServer, *httptest.Server) {
	t.Helper()
	m := &mockCloudServer{
		activeRevision: "sha256:cloudrev1",
		token:          "valid-bearer-secret",
		revisions: map[string]map[string]remotesource.ConceptPayload{
			"sha256:cloudrev1": {
				"/standards/deploy": {
					Path:      "/standards/deploy",
					ConceptID: "standards/deploy",
					Revision:  "server-revision:sha256:cloudrev1:standards/deploy",
					Frontmatter: map[string]any{
						"type":        "Policy",
						"title":       "Deploy Standard",
						"description": "Production deployment rules",
						"tags":        []any{"deploy", "production"},
					},
					Markdown: "# Deploy Standard\n\nAlways run release verification before deploying.\n",
				},
			},
			"sha256:cloudrev2": {
				"/standards/deploy": {
					Path:      "/standards/deploy",
					ConceptID: "standards/deploy",
					Revision:  "server-revision:sha256:cloudrev2:standards/deploy",
					Frontmatter: map[string]any{
						"type":        "Policy",
						"title":       "Deploy Standard v2",
						"description": "Updated production deployment rules",
						"tags":        []any{"deploy", "production"},
					},
					Markdown: "# Deploy Standard v2\n\nRequire canary verification after curator edit.\n",
				},
			},
		},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/oauth/token/", func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		revoked := m.revoked
		m.mu.Unlock()
		if revoked {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "invalid_grant", "error_description": "Grant revoked"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  m.token,
			"refresh_token": "refresh-secret",
			"token_type":    "Bearer",
			"expires_in":    3600,
		})
	})
	authorize := func(w http.ResponseWriter, r *http.Request, sourceURI string) bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		if sourceURI == "factile://public/open-guides" {
			return true
		}
		auth := r.Header.Get("Authorization")
		if auth == "" || m.revoked || auth != "Bearer "+m.token {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{
					"code":    "auth_required",
					"message": "Authentication required for source: " + sourceURI,
				},
			})
			return false
		}
		return true
	}

	mux.HandleFunc("/api/v1/sources/resolve", func(w http.ResponseWriter, r *http.Request) {
		sourceURI := r.URL.Query().Get("source_uri")
		if !authorize(w, r, sourceURI) {
			return
		}
		m.mu.Lock()
		rev := r.URL.Query().Get("revision")
		ref := r.URL.Query().Get("ref")
		if rev == "" {
			rev = m.activeRevision
			if ref == "" {
				ref = "stable"
			}
		}
		_, ok := m.revisions[rev]
		m.mu.Unlock()
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "revision_not_available", "message": "Revision not found"}})
			return
		}
		vis := "private"
		title := "Acme Private Standards"
		if sourceURI == "factile://public/open-guides" {
			vis = "public"
			title = "Public Open Guides"
		}
		w.Header().Set("Factile-Source-Revision", rev)
		w.Header().Set("Factile-Source-ETag", rev)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"source": map[string]any{
				"source_uri":  sourceURI,
				"kind":        "factile",
				"title":       title,
				"description": "Hosted knowledge bundle",
				"visibility":  vis,
				"default_ref": "stable",
				"bundle_metadata": map[string]any{
					"title":       title,
					"description": "Hosted knowledge bundle",
					"okf_version": "0.3",
					"origin":      "index.md",
				},
			},
			"resolved": map[string]any{
				"ref":          ref,
				"revision":     rev,
				"content_hash": rev,
				"resolved_at":  "2026-06-01T00:00:00Z",
			},
			"cache": map[string]any{
				"status":      "fresh",
				"etag":        rev,
				"ttl_seconds": 3600,
			},
		})
	})

	mux.HandleFunc("/api/v1/reader/list", func(w http.ResponseWriter, r *http.Request) {
		sourceURI := r.URL.Query().Get("source_uri")
		if !authorize(w, r, sourceURI) {
			return
		}
		rev := r.URL.Query().Get("revision")
		dir := r.URL.Query().Get("path")
		m.mu.Lock()
		docs := m.revisions[rev]
		m.mu.Unlock()
		if dir == "/" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"path":    "/",
				"folders": []map[string]any{{"path": "/standards", "title": "Standards"}},
			})
			return
		}
		if dir == "/standards" {
			doc := docs["/standards/deploy"]
			_ = json.NewEncoder(w).Encode(map[string]any{
				"path": "/standards",
				"documents": []map[string]any{
					{
						"path":        doc.Path,
						"type":        doc.Frontmatter["type"],
						"title":       doc.Frontmatter["title"],
						"description": doc.Frontmatter["description"],
						"revision":    doc.Revision,
					},
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"path": dir})
	})

	mux.HandleFunc("/api/v1/reader/read", func(w http.ResponseWriter, r *http.Request) {
		sourceURI := r.URL.Query().Get("source_uri")
		if !authorize(w, r, sourceURI) {
			return
		}
		rev := r.URL.Query().Get("revision")
		p := r.URL.Query().Get("path")
		m.mu.Lock()
		doc, ok := m.revisions[rev][p]
		m.mu.Unlock()
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "concept_not_found", "message": "Not found"}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"concept": doc})
	})

	mux.HandleFunc("/api/v1/reader/validate", func(w http.ResponseWriter, r *http.Request) {
		sourceURI := r.URL.Query().Get("source_uri")
		if !authorize(w, r, sourceURI) {
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"path": "/", "valid": true, "issues": []any{}})
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return m, srv
}

func TestWorkspaceRemoteMountComposeRefreshAndRevoke(t *testing.T) {
	t.Setenv("FACTILE_TOKEN", "")
	t.Setenv("FACTILE_ORGANIZATION_ID", "")

	mockSrv, srv := newMockCloudServer(t)
	ctx := context.Background()

	root := filepath.Join(t.TempDir(), "ws")
	writeRootConfig(t, root)
	mustWriteWorkspace(t, filepath.Join(root, "local-runbook.md"), "---\ntype: Runbook\ntitle: Local Deploy Runbook\ndescription: Local repo deploy checklist\n---\n\n# Local Deploy Runbook\n\nCheck local deploy configuration before shipping.\n")

	// Unauthenticated client: public mount succeeds, private mount fails with auth_required.
	anonStore := cloudauth.NewFileStore(filepath.Join(t.TempDir(), "anon-creds.json"))
	anonClient := &remotesource.Client{
		Auth:      &cloudauth.Client{HTTPClient: srv.Client(), Store: anonStore},
		ServerURL: srv.URL,
	}
	anonWS := factile.NewWorkspace(factile.WorkspaceOptions{WorkDir: root, RemoteClient: anonClient})

	if _, err := anonWS.Mount(ctx, "factile://acme/standards", "/company", factile.MountOptions{Ref: "stable", RefSet: true}); factile.ErrorCode(factile.NormalizeError(err)) != factile.ErrAuthRequired {
		t.Fatalf("expected auth_required for unauthenticated private mount, got %v", err)
	}
	pubMount, err := anonWS.Mount(ctx, "factile://public/open-guides", "/public", factile.MountOptions{})
	if err != nil {
		t.Fatalf("expected anonymous public mount to succeed, got %v", err)
	}
	if pubMount.Mount.Kind != "factile" || pubMount.Mount.Writable {
		t.Fatalf("unexpected public mount result: %#v", pubMount.Mount)
	}

	// Authenticated client mounts private company source alongside local docs.
	authStore := cloudauth.NewFileStore(filepath.Join(t.TempDir(), "auth-creds.json"))
	if err := authStore.Save(cloudauth.StoredCredential{
		Server:         srv.URL,
		ClientID:       "cli",
		Resource:       srv.URL + "/api",
		TokenEndpoint:  srv.URL + "/oauth/token/",
		AccessToken:    mockSrv.token,
		RefreshToken:   "refresh-secret",
		OrganizationID: "org-acme",
		ExpiresAt:      time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	authClient := &remotesource.Client{
		Auth:      &cloudauth.Client{HTTPClient: srv.Client(), Store: authStore},
		ServerURL: srv.URL,
	}
	ws := factile.NewWorkspace(factile.WorkspaceOptions{WorkDir: root, RemoteClient: authClient})

	mounted, err := ws.Mount(ctx, "factile://acme/standards", "/company", factile.MountOptions{Ref: "stable", RefSet: true})
	if err != nil {
		t.Fatalf("authenticated private mount failed: %v", err)
	}
	if mounted.Mount.SourceStatus == nil || mounted.Mount.SourceStatus.SelectedRevision != "sha256:cloudrev1" {
		t.Fatalf("expected resolved source status, got %#v", mounted.Mount)
	}

	// Verify descriptor file is portable and NEVER contains tokens or server URLs.
	descBytes, err := os.ReadFile(filepath.Join(root, "company.mount.toml"))
	if err != nil {
		t.Fatal(err)
	}
	desc := string(descBytes)
	if strings.Contains(desc, mockSrv.token) || strings.Contains(desc, "refresh-secret") || strings.Contains(desc, srv.URL) {
		t.Fatalf("mount descriptor must NEVER contain credentials or server secrets:\n%s", desc)
	}
	if !strings.Contains(desc, `source = "factile://acme/standards"`) || !strings.Contains(desc, `ref = "stable"`) || !strings.Contains(desc, `writable = false`) {
		t.Fatalf("unexpected mount descriptor:\n%s", desc)
	}

	// Verify read, list, context composing local + remote, validate, and bundle inspect.
	readRes, err := ws.Read(ctx, "/company/standards/deploy", factile.ReadOptions{})
	if err != nil {
		t.Fatalf("remote read failed: %v", err)
	}
	if !strings.Contains(readRes.Concept.Markdown, "Always run release verification") {
		t.Fatalf("unexpected remote content: %s", readRes.Concept.Markdown)
	}

	ctxPack, err := ws.Context(ctx, "/", "deploy", factile.ContextOptions{MaxTokens: 4000, Depth: 1})
	if err != nil {
		t.Fatalf("composed context failed: %v", err)
	}
	foundLocal := false
	foundRemote := false
	for _, c := range ctxPack.Concepts {
		if c.Path == "/local-runbook" {
			foundLocal = true
		}
		if c.Path == "/company/standards/deploy" {
			foundRemote = true
			if c.Origin["kind"] != "factile" || c.Origin["source_uri"] != "factile://acme/standards" || c.Origin["revision"] != "sha256:cloudrev1" {
				t.Fatalf("unexpected remote origin provenance: %#v", c.Origin)
			}
		}
	}
	if !foundLocal || !foundRemote {
		t.Fatalf("expected composed context to include both local and remote docs, got %#v", ctxPack.Concepts)
	}

	// Local writes on factile:// mount remain strictly rejected as read-only.
	if _, err := ws.Write(ctx, "/company/standards/deploy", factile.WriteConceptInput{
		ExpectedRevision: readRes.Concept.Revision,
		Markdown:         "# Mutated\n",
	}); factile.ErrorCode(factile.NormalizeError(err)) != factile.ErrSourceReadOnly {
		t.Fatalf("expected source_read_only on write to factile:// mount, got %v", err)
	}
	if _, err := ws.Delete(ctx, "/company/standards/deploy", factile.DeleteOptions{ExpectedRevision: readRes.Concept.Revision}); factile.ErrorCode(factile.NormalizeError(err)) != factile.ErrSourceReadOnly {
		t.Fatalf("expected source_read_only on delete in factile:// mount, got %v", err)
	}

	// Pinning --revision stays immutable while mutable --ref advances on refresh.
	if _, err := ws.Mount(ctx, "factile://acme/standards", "/company-pinned", factile.MountOptions{Revision: "sha256:cloudrev1", RevisionSet: true}); err != nil {
		t.Fatalf("pinned mount failed: %v", err)
	}
	mockSrv.mu.Lock()
	mockSrv.activeRevision = "sha256:cloudrev2"
	mockSrv.mu.Unlock()

	refreshed, err := ws.Refresh(ctx, "/company")
	if err != nil {
		t.Fatalf("refresh /company failed: %v", err)
	}
	if refreshed.Outcome != "updated" || refreshed.Status.SelectedRevision != "sha256:cloudrev2" {
		t.Fatalf("expected /company to advance to sha256:cloudrev2, got %#v", refreshed)
	}
	readAfter, err := ws.Read(ctx, "/company/standards/deploy", factile.ReadOptions{})
	if err != nil || !strings.Contains(readAfter.Concept.Markdown, "Require canary verification") {
		t.Fatalf("expected updated remote doc after refresh, got %#v err=%v", readAfter, err)
	}
	pinnedRefreshed, err := ws.Refresh(ctx, "/company-pinned")
	if err != nil {
		t.Fatalf("refresh /company-pinned failed: %v", err)
	}
	if pinnedRefreshed.Outcome != "unchanged" || pinnedRefreshed.Status.SelectedRevision != "sha256:cloudrev1" {
		t.Fatalf("expected pinned mount to stay at sha256:cloudrev1, got %#v", pinnedRefreshed)
	}

	// InspectBundle supports factile:// directly.
	inspected, err := ws.InspectBundle(ctx, "factile://acme/standards")
	if err != nil {
		t.Fatalf("InspectBundle factile:// failed: %v", err)
	}
	if inspected.Kind != "factile" || !inspected.PlausibleOKF || len(inspected.Concepts) != 1 {
		t.Fatalf("unexpected remote bundle inspection: %#v", inspected)
	}

	// Revoking token causes next refresh to fail closed with auth_required.
	mockSrv.mu.Lock()
	mockSrv.revoked = true
	mockSrv.mu.Unlock()
	if _, err := ws.Refresh(ctx, "/company"); factile.ErrorCode(factile.NormalizeError(err)) != factile.ErrAuthRequired {
		t.Fatalf("expected auth_required after token revocation, got %v", err)
	}
}
