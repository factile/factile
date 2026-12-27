package remotesource

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/factile/factile/pkg/cloudauth"
	"github.com/factile/factile/pkg/okf"
	"github.com/factile/factile/pkg/vfs"
)

func TestParseSourceURIAndValidateMountIntent(t *testing.T) {
	valid := []struct {
		raw       string
		publisher string
		source    string
	}{
		{"factile://acme/handbook", "acme", "handbook"},
		{"factile://public/getting-started-2", "public", "getting-started-2"},
		{"factile://a/b", "a", "b"},
	}
	for _, tc := range valid {
		got, err := ParseSourceURI(tc.raw)
		if err != nil {
			t.Fatalf("ParseSourceURI(%q) unexpected err: %v", tc.raw, err)
		}
		if got.Publisher != tc.publisher || got.Source != tc.source || got.Raw != tc.raw {
			t.Fatalf("ParseSourceURI(%q) = %#v", tc.raw, got)
		}
	}

	invalid := []string{
		"",
		"https://factile.com/acme/handbook",
		"factile://acme",
		"factile://acme/",
		"factile://acme/handbook/extra",
		"factile://Acme/handbook",
		"factile://acme/hand_book",
		"factile://user:pass@acme/handbook",
		"factile://acme/handbook?ref=stable",
		"factile://acme/handbook#frag",
		"factile://acme:443/handbook",
		"factile://-acme/handbook",
		"factile://acme/handbook-",
	}
	for _, raw := range invalid {
		_, err := ParseSourceURI(raw)
		var remErr *Error
		if !errors.As(err, &remErr) || remErr.Code != ErrInvalidSourceURI {
			t.Fatalf("ParseSourceURI(%q) = %v, want %s", raw, err, ErrInvalidSourceURI)
		}
	}

	if err := ValidateMountIntent(Intent{Source: "factile://acme/handbook", Writable: true}); err == nil || asRemoteError(err).Code != ErrSourceReadOnly {
		t.Fatalf("expected source_read_only for writable intent, got %v", err)
	}
	if err := ValidateMountIntent(Intent{Source: "factile://acme/handbook", Ref: "stable", Revision: "sha256:abc", RefSet: true, RevisionSet: true}); err == nil || asRemoteError(err).Code != ErrInvalidSourceSelector {
		t.Fatalf("expected invalid_source_selector for ref+revision, got %v", err)
	}
	if err := ValidateMountIntent(Intent{Source: "factile://acme/handbook", Revision: "sha256:0123456789abcdef", RevisionSet: true}); err != nil {
		t.Fatalf("expected opaque sha256 revision to validate, got %v", err)
	}
}

type fakeRemoteFixture struct {
	mu             sync.Mutex
	tokenValid     string
	refreshToken   string
	rotatedAccess  string
	rotatedRefresh string
	revoked        bool
	unavailable    bool
	requireOrgID   string
	activeRevision string
	resolveCalls   int
	readCalls      int
	refreshCalls   int
	revisions      map[string]map[string]ConceptPayload
	bundleTitle    string
	bundleDesc     string
	lastOrgHeader  string
	lastAuthHeader string
}

func newFakeRemoteFixture() *fakeRemoteFixture {
	return &fakeRemoteFixture{
		tokenValid:     "access-v1",
		refreshToken:   "refresh-v1",
		rotatedAccess:  "access-v2",
		rotatedRefresh: "refresh-v2",
		requireOrgID:   "org-acme",
		activeRevision: "sha256:rev111",
		bundleTitle:    "Acme Handbook",
		bundleDesc:     "Company standards",
		revisions: map[string]map[string]ConceptPayload{
			"sha256:rev111": {
				"/guides/onboarding": {
					Path:      "/guides/onboarding",
					ConceptID: "guides/onboarding",
					Revision:  "server-revision:sha256:rev111:guides/onboarding",
					Frontmatter: map[string]any{
						"type":        "Guide",
						"title":       "Onboarding v1",
						"description": "Initial onboarding steps",
						"tags":        []any{"onboarding", "team"},
					},
					Markdown: "# Onboarding v1\n\nWelcome to Acme.\n",
				},
			},
			"sha256:rev222": {
				"/guides/onboarding": {
					Path:      "/guides/onboarding",
					ConceptID: "guides/onboarding",
					Revision:  "server-revision:sha256:rev222:guides/onboarding",
					Frontmatter: map[string]any{
						"type":        "Guide",
						"title":       "Onboarding v2",
						"description": "Updated onboarding steps",
						"tags":        []any{"onboarding", "team"},
					},
					Markdown: "# Onboarding v2\n\nUpdated in Cloud Curator.\n",
				},
			},
		},
	}
}

func (f *fakeRemoteFixture) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/oauth/token/", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		f.mu.Lock()
		defer f.mu.Unlock()
		f.refreshCalls++
		if f.revoked || r.FormValue("refresh_token") != f.refreshToken {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "invalid_grant", "error_description": "Grant revoked"})
			return
		}
		f.tokenValid = f.rotatedAccess
		f.refreshToken = f.rotatedRefresh
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  f.rotatedAccess,
			"refresh_token": f.rotatedRefresh,
			"token_type":    "Bearer",
			"expires_in":    3600,
			"scope":         "offline_access factile.read factile.publish",
		})
	})

	checkAuth := func(w http.ResponseWriter, r *http.Request, sourceURI string) bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.lastAuthHeader = r.Header.Get("Authorization")
		f.lastOrgHeader = r.Header.Get("Factile-Organization-Id")
		if f.unavailable {
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{"code": "remote_source_unavailable", "message": "Temporary outage"},
			})
			return false
		}
		if sourceURI == "factile://public/docs" {
			// Public source works anonymously; still reject an explicitly supplied revoked/bad bearer token.
			if f.lastAuthHeader != "" && (f.revoked || f.lastAuthHeader != "Bearer "+f.tokenValid) {
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"error": map[string]any{"code": "auth_required", "message": "Invalid bearer token"},
				})
				return false
			}
			return true
		}
		if f.lastAuthHeader == "" {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{"code": "auth_required", "message": "Authentication required for source: " + sourceURI},
			})
			return false
		}
		if f.revoked || f.lastAuthHeader != "Bearer "+f.tokenValid {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{"code": "auth_required", "message": "Token expired or revoked"},
			})
			return false
		}
		if f.requireOrgID != "" && f.lastOrgHeader != "" && f.lastOrgHeader != f.requireOrgID {
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{"code": "permission_denied", "message": "Organization access denied"},
			})
			return false
		}
		return true
	}

	mux.HandleFunc("/api/v1/sources/resolve", func(w http.ResponseWriter, r *http.Request) {
		sourceURI := r.URL.Query().Get("source_uri")
		if sourceURI == "factile://acme/missing" {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{"code": "source_not_found", "message": "Remote source not found: " + sourceURI},
			})
			return
		}
		if sourceURI == "factile://acme/limited" {
			w.Header().Set("Retry-After", "45")
			w.WriteHeader(http.StatusTooManyRequests)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{"code": "rate_limited", "message": "Rate limit exceeded"},
			})
			return
		}
		if !checkAuth(w, r, sourceURI) {
			return
		}
		f.mu.Lock()
		f.resolveCalls++
		rev := r.URL.Query().Get("revision")
		ref := r.URL.Query().Get("ref")
		if rev == "" {
			rev = f.activeRevision
			if ref == "" {
				ref = "stable"
			}
		}
		_, exists := f.revisions[rev]
		title := f.bundleTitle
		desc := f.bundleDesc
		f.mu.Unlock()
		if !exists {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{"code": "revision_not_available", "message": "Revision not available"},
			})
			return
		}
		w.Header().Set("Factile-Source-Revision", rev)
		w.Header().Set("Factile-Source-ETag", rev)
		vis := "private"
		if sourceURI == "factile://public/docs" {
			vis = "public"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"source": map[string]any{
				"source_uri":  sourceURI,
				"kind":        "factile",
				"title":       title,
				"description": desc,
				"visibility":  vis,
				"default_ref": "stable",
				"bundle_metadata": map[string]any{
					"title":       title,
					"description": desc,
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
				"ttl_seconds": 300,
			},
		})
	})

	mux.HandleFunc("/api/v1/reader/list", func(w http.ResponseWriter, r *http.Request) {
		sourceURI := r.URL.Query().Get("source_uri")
		if !checkAuth(w, r, sourceURI) {
			return
		}
		rev := r.URL.Query().Get("revision")
		dir := r.URL.Query().Get("path")
		f.mu.Lock()
		docs := f.revisions[rev]
		f.mu.Unlock()
		if docs == nil {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "revision_not_available", "message": "Not found"}})
			return
		}
		w.Header().Set("Factile-Source-Revision", rev)
		w.Header().Set("Factile-Source-ETag", rev)
		if dir == "/" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"path":    "/",
				"folders": []map[string]any{{"path": "/guides", "title": "Guides"}},
			})
			return
		}
		if dir == "/guides" {
			doc := docs["/guides/onboarding"]
			_ = json.NewEncoder(w).Encode(map[string]any{
				"path": "/guides",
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
		if !checkAuth(w, r, sourceURI) {
			return
		}
		rev := r.URL.Query().Get("revision")
		p := r.URL.Query().Get("path")
		f.mu.Lock()
		f.readCalls++
		doc, ok := f.revisions[rev][p]
		f.mu.Unlock()
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "concept_not_found", "message": "Not found"}})
			return
		}
		w.Header().Set("Factile-Source-Revision", rev)
		w.Header().Set("Factile-Source-ETag", rev)
		_ = json.NewEncoder(w).Encode(map[string]any{"concept": doc})
	})

	mux.HandleFunc("/api/v1/reader/validate", func(w http.ResponseWriter, r *http.Request) {
		sourceURI := r.URL.Query().Get("source_uri")
		if !checkAuth(w, r, sourceURI) {
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"path": "/", "valid": true, "issues": []any{}})
	})
	return mux
}

func testClient(t *testing.T, serverURL string, store *cloudauth.FileStore) *Client {
	t.Helper()
	t.Setenv("FACTILE_TOKEN", "")
	t.Setenv("FACTILE_ORGANIZATION_ID", "")
	t.Setenv("FACTILE_SERVER", serverURL)
	auth := &cloudauth.Client{
		HTTPClient: &http.Client{Timeout: 5 * time.Second},
		Store:      store,
	}
	return &Client{Auth: auth, ServerURL: serverURL}
}

func TestClientAuthRefreshRotationAndErrorMapping(t *testing.T) {
	fixture := newFakeRemoteFixture()
	srv := httptest.NewServer(fixture.handler())
	defer srv.Close()

	store := cloudauth.NewFileStore(filepath.Join(t.TempDir(), "credentials.json"))
	client := testClient(t, srv.URL, store)

	// Anonymous public resolve succeeds.
	res, meta, err := client.Resolve(context.Background(), ResolveRequest{SourceURI: "factile://public/docs", IncludeBundleMetadata: true})
	if err != nil {
		t.Fatalf("anonymous public resolve failed: %v", err)
	}
	if res.Resolved.Revision != "sha256:rev111" || meta.SourceRevision != "sha256:rev111" {
		t.Fatalf("unexpected resolve result: %#v meta=%#v", res, meta)
	}

	// Anonymous private resolve fails closed with actionable auth_required.
	_, _, err = client.Resolve(context.Background(), ResolveRequest{SourceURI: "factile://acme/handbook"})
	remErr := asRemoteError(err)
	if remErr == nil || remErr.Code != ErrAuthRequired || !strings.Contains(remErr.Message, "factile auth login") {
		t.Fatalf("expected actionable auth_required, got %#v", err)
	}

	// Rate limited preserves Retry-After.
	_, _, err = client.Resolve(context.Background(), ResolveRequest{SourceURI: "factile://acme/limited"})
	remErr = asRemoteError(err)
	if remErr == nil || remErr.Code != ErrRateLimited || remErr.RetryAfterSeconds != 45 {
		t.Fatalf("expected rate_limited with retry_after=45, got %#v", err)
	}

	// Save stale access token + valid refresh token -> 401 triggers ForceRefresh rotation and retries once!
	if err := store.Save(cloudauth.StoredCredential{
		Server:         srv.URL,
		ClientID:       "cli-client",
		Resource:       srv.URL + "/api",
		TokenEndpoint:  srv.URL + "/oauth/token/",
		AccessToken:    "stale-access-token",
		RefreshToken:   "refresh-v1",
		OrganizationID: "org-acme",
		ExpiresAt:      time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	res, _, err = client.Resolve(context.Background(), ResolveRequest{SourceURI: "factile://acme/handbook"})
	if err != nil {
		t.Fatalf("expected auto refresh retry to succeed, got %v", err)
	}
	if res.Resolved.Revision != "sha256:rev111" || fixture.refreshCalls != 1 {
		t.Fatalf("unexpected refresh behavior: rev=%s refreshCalls=%d", res.Resolved.Revision, fixture.refreshCalls)
	}
	if fixture.lastOrgHeader != "org-acme" {
		t.Fatalf("expected Factile-Organization-Id=org-acme, got %q", fixture.lastOrgHeader)
	}
	updatedCred, ok, err := store.Load(srv.URL)
	if err != nil || !ok || updatedCred.AccessToken != "access-v2" || updatedCred.RefreshToken != "refresh-v2" {
		t.Fatalf("expected rotated tokens stored, got %#v ok=%v err=%v", updatedCred, ok, err)
	}

	// Revoke grant on server -> next call fails closed with auth_required.
	fixture.mu.Lock()
	fixture.revoked = true
	fixture.mu.Unlock()
	_, _, err = client.Resolve(context.Background(), ResolveRequest{SourceURI: "factile://acme/handbook"})
	remErr = asRemoteError(err)
	if remErr == nil || remErr.Code != ErrAuthRequired {
		t.Fatalf("expected revoked grant to fail closed with auth_required, got %#v", err)
	}
}

func TestCacheMaterializeRefreshPinnedAndFailClosed(t *testing.T) {
	fixture := newFakeRemoteFixture()
	srv := httptest.NewServer(fixture.handler())
	defer srv.Close()

	store := cloudauth.NewFileStore(filepath.Join(t.TempDir(), "credentials.json"))
	if err := store.Save(cloudauth.StoredCredential{
		Server:         srv.URL,
		ClientID:       "cli-client",
		Resource:       srv.URL + "/api",
		TokenEndpoint:  srv.URL + "/oauth/token/",
		AccessToken:    "access-v1",
		RefreshToken:   "refresh-v1",
		OrganizationID: "org-acme",
		ExpiresAt:      time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	client := testClient(t, srv.URL, store)

	wsDir := t.TempDir()
	ws := vfs.WorkspaceContext{
		WorkspaceDir:  wsDir,
		RootBundleDir: wsDir,
		StateDir:      filepath.Join(wsDir, ".factile"),
	}

	// Status before caching does NOT create .factile!
	statusCache, err := OpenCacheForStatus(ws, nil)
	if err != nil {
		t.Fatal(err)
	}
	intent := Intent{MountPath: "/company", Source: "factile://acme/handbook", Ref: "stable", RefSet: true}
	st, err := statusCache.Status(intent)
	if err != nil {
		t.Fatal(err)
	}
	if st.SnapshotAvailable || !st.RefreshDue {
		t.Fatalf("expected uncached refresh-due status, got %#v", st)
	}
	if _, statErr := os.Stat(ws.StateDir); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("OpenCacheForStatus must not create .factile, statErr=%v", statErr)
	}

	now := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	cache, err := OpenCacheWithClock(ws, client, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}

	// Initial resolve downloads and caches under .factile/cache/remote/<mount-key>/<revision>/.
	res1, err := cache.Resolve(context.Background(), intent)
	if err != nil {
		t.Fatalf("initial resolve failed: %v", err)
	}
	if !res1.Updated || res1.Status.SelectedRevision != "sha256:rev111" {
		t.Fatalf("unexpected initial resolution: %#v", res1)
	}
	if !strings.Contains(filepath.ToSlash(res1.SourcePath), "/.factile/cache/remote/") {
		t.Fatalf("expected cache under .factile/cache/remote/, got %s", res1.SourcePath)
	}
	gitignoreBytes, err := os.ReadFile(filepath.Join(ws.StateDir, "cache", ".gitignore"))
	if err != nil || string(gitignoreBytes) != "*\n" {
		t.Fatalf("expected .factile/cache/.gitignore = *, got %q err=%v", string(gitignoreBytes), err)
	}
	if _, err := os.Stat(filepath.Join(res1.SourcePath, "guides", "onboarding.md")); err != nil {
		t.Fatalf("expected materialized concept file, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(res1.SourcePath, "index.md")); err != nil {
		t.Fatalf("expected synthesized index.md, err=%v", err)
	}

	// Private reads reauthorize the selected revision without downloading or advancing it.
	fixture.mu.Lock()
	fixture.activeRevision = "sha256:rev222"
	prevResolves, prevReads := fixture.resolveCalls, fixture.readCalls
	fixture.mu.Unlock()
	res2, err := cache.Resolve(context.Background(), intent)
	if err != nil {
		t.Fatal(err)
	}
	if res2.Updated || res2.SourcePath != res1.SourcePath || fixture.resolveCalls != prevResolves+1 || fixture.readCalls != prevReads {
		t.Fatalf("expected reauthorized cache hit, resolves=%d->%d reads=%d->%d", prevResolves, fixture.resolveCalls, prevReads, fixture.readCalls)
	}
	if _, err := statusCache.CachedResolution(intent); err == nil || asRemoteError(err).Code != ErrCacheMiss {
		t.Fatalf("offline scan exposed private snapshot: %v", err)
	}

	// Explicit refresh picks up the new revision.
	refreshed, err := cache.Refresh(context.Background(), intent)
	if err != nil {
		t.Fatalf("refresh failed: %v", err)
	}
	if refreshed.Outcome != "updated" || refreshed.Status.SelectedRevision != "sha256:rev222" {
		t.Fatalf("expected updated to sha256:rev222, got %#v", refreshed)
	}
	res3, err := cache.Resolve(context.Background(), intent)
	if err != nil {
		t.Fatal(err)
	}
	bodyBytes, err := os.ReadFile(filepath.Join(res3.SourcePath, "guides", "onboarding.md"))
	if err != nil || !strings.Contains(string(bodyBytes), "Updated in Cloud Curator") {
		t.Fatalf("expected updated content, got %q err=%v", string(bodyBytes), err)
	}

	// Pinned revision stays immutable at sha256:rev111 even though stable is sha256:rev222!
	pinnedIntent := Intent{MountPath: "/pinned", Source: "factile://acme/handbook", Revision: "sha256:rev111", RevisionSet: true}
	pinnedRes, err := cache.Resolve(context.Background(), pinnedIntent)
	if err != nil {
		t.Fatalf("pinned resolve failed: %v", err)
	}
	if pinnedRes.Status.SelectedRevision != "sha256:rev111" {
		t.Fatalf("expected pinned sha256:rev111, got %#v", pinnedRes)
	}
	pinnedRefresh, err := cache.Refresh(context.Background(), pinnedIntent)
	if err != nil {
		t.Fatalf("pinned refresh failed: %v", err)
	}
	if pinnedRefresh.Outcome != "unchanged" || pinnedRefresh.Status.SelectedRevision != "sha256:rev111" {
		t.Fatalf("expected pinned revision unchanged at sha256:rev111, got %#v", pinnedRefresh)
	}

	public := Intent{MountPath: "/public", Source: "factile://public/docs"}
	if _, err := cache.Resolve(t.Context(), public); err != nil {
		t.Fatal(err)
	}
	fixture.mu.Lock()
	fixture.unavailable = true
	fixture.mu.Unlock()
	if result, err := cache.Resolve(t.Context(), public); err != nil || result.Status.Stale {
		t.Fatalf("fresh public cache hit: %v, %v", result, err)
	}
	for _, private := range []Intent{intent, pinnedIntent} {
		if result, err := cache.Resolve(t.Context(), private); err == nil || result.SourcePath != "" {
			t.Fatalf("private snapshot exposed during outage: %v, %v", result, err)
		}
	}
	fixture.mu.Lock()
	fixture.unavailable = false
	fixture.revoked = true
	fixture.mu.Unlock()
	for _, private := range []Intent{intent, pinnedIntent} {
		if _, err := cache.Refresh(t.Context(), private); err == nil {
			t.Fatal("refresh accepted revoked grant")
		}
		if result, err := cache.Resolve(t.Context(), private); err == nil || result.SourcePath != "" {
			t.Fatalf("private snapshot exposed after denied refresh: %v, %v", result, err)
		}
	}

	now = now.Add(2 * time.Hour)
	fixture.mu.Lock()
	fixture.unavailable = true
	fixture.mu.Unlock()
	staleRes, err := cache.Resolve(t.Context(), public)
	if err != nil || !staleRes.Status.Stale || staleRes.Status.Warning == nil {
		t.Fatalf("expected stale public cache fallback: %v, %v", staleRes, err)
	}
	if result, err := cache.Resolve(t.Context(), intent); err == nil || result.SourcePath != "" {
		t.Fatalf("expired private snapshot exposed during outage: %v, %v", result, err)
	}
}

func TestSerializeRemoteConceptPreservesBody(t *testing.T) {
	for _, body := range []string{"# Vision\n", "\n# Vision\n", "\n\n# Vision\r\n", ""} {
		data := serializeRemoteConcept("vision", ConceptPayload{Frontmatter: map[string]any{"title": "Vision"}, Markdown: body})
		doc, err := okf.ParseConcept("vision", data)
		if err != nil || doc.Markdown != body {
			t.Fatalf("round-trip %q: got %q, %v", body, doc.Markdown, err)
		}
	}
}

func seedLegacySnapshot(t *testing.T, cache *Cache, intent Intent, visibility, revision string, doc ConceptPayload, lastSuccess time.Time) (Entry, string) {
	t.Helper()
	uri, selected, err := validateIntent(intent)
	if err != nil {
		t.Fatal(err)
	}
	entry, err := cache.ensureEntry(intent.MountPath, uri.Raw)
	if err != nil {
		t.Fatal(err)
	}
	legacyDirName := safeRevisionDir(revision)
	legacyDir := filepath.Join(entry.Dir, legacyDirName)
	relFile, err := okf.RelFromConceptID(doc.ConceptID)
	if err != nil {
		t.Fatal(err)
	}
	docPath := filepath.Join(legacyDir, filepath.FromSlash(relFile))
	if err := os.MkdirAll(filepath.Dir(docPath), 0o700); err != nil {
		t.Fatal(err)
	}
	// Reproduce v0.11.1 okf.Serialize, which inserts an extra leading newline before non-blank Markdown.
	legacyBytes := okf.Serialize(okf.Document{
		HasFrontmatter: true,
		ConceptID:      doc.ConceptID,
		Frontmatter:    doc.Frontmatter,
		Markdown:       doc.Markdown,
	})
	if err := os.WriteFile(docPath, legacyBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	state := State{
		Version:           cacheStateVersion,
		Key:               entry.Key,
		MountPath:         entry.MountPath,
		Source:            entry.Source,
		SelectorMode:      selected.mode,
		Ref:               selected.ref,
		RequestedRevision: selected.revision,
		ResolvedRef:       selected.ref,
		ResolvedRevision:  revision,
		SelectedDir:       legacyDirName,
		ContentHash:       revision,
		ETag:              revision,
		Visibility:        visibility,
		Title:             "Acme Handbook",
		Description:       "Company standards",
		TTLSeconds:        300,
		LastAttemptAt:     lastSuccess.UTC().Format(time.RFC3339),
		LastSuccessAt:     lastSuccess.UTC().Format(time.RFC3339),
	}
	if err := cache.saveState(entry, state); err != nil {
		t.Fatal(err)
	}
	return entry, legacyDir
}

func readMaterializedMarkdown(t *testing.T, snapshotDir, conceptID string) string {
	t.Helper()
	rel, err := okf.RelFromConceptID(conceptID)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(snapshotDir, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	doc, err := okf.ParseConcept(conceptID, data)
	if err != nil {
		t.Fatal(err)
	}
	return doc.Markdown
}

func TestCacheUpgradesLegacySnapshotsWithoutMovingChannelRevision(t *testing.T) {
	fixture := newFakeRemoteFixture()
	srv := httptest.NewServer(fixture.handler())
	defer srv.Close()

	store := cloudauth.NewFileStore(filepath.Join(t.TempDir(), "credentials.json"))
	if err := store.Save(cloudauth.StoredCredential{
		Server:         srv.URL,
		ClientID:       "cli-client",
		Resource:       srv.URL + "/api",
		TokenEndpoint:  srv.URL + "/oauth/token/",
		AccessToken:    "access-v1",
		RefreshToken:   "refresh-v1",
		OrganizationID: "org-acme",
		ExpiresAt:      time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	client := testClient(t, srv.URL, store)

	wsDir := t.TempDir()
	userFile := filepath.Join(wsDir, "user-notes.md")
	userContent := "---\ntype: Note\ntitle: User Notes\n---\n# Keep me\n"
	if err := os.WriteFile(userFile, []byte(userContent), 0o600); err != nil {
		t.Fatal(err)
	}
	ws := vfs.WorkspaceContext{
		WorkspaceDir:  wsDir,
		RootBundleDir: wsDir,
		StateDir:      filepath.Join(wsDir, ".factile"),
	}

	now := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	cache, err := OpenCacheWithClock(ws, client, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	statusCache, err := OpenCacheForStatus(ws, nil)
	if err != nil {
		t.Fatal(err)
	}

	currentIntent := Intent{MountPath: "/current", Source: "factile://acme/handbook", Ref: "stable", RefSet: true}
	originalIntent := Intent{MountPath: "/original", Source: "factile://acme/handbook", Revision: "sha256:rev111", RevisionSet: true}
	otherIntent := Intent{MountPath: "/other", Source: "factile://acme/handbook", Ref: "stable", RefSet: true}

	rev1Doc := fixture.revisions["sha256:rev111"]["/guides/onboarding"]
	currentEntry, legacyCurrentDir := seedLegacySnapshot(t, cache, currentIntent, "private", "sha256:rev111", rev1Doc, now)
	originalEntry, legacyOriginalDir := seedLegacySnapshot(t, cache, originalIntent, "private", "sha256:rev111", rev1Doc, now)
	otherEntry, _ := seedLegacySnapshot(t, cache, otherIntent, "private", "sha256:rev111", rev1Doc, now)
	otherStateBefore, err := os.ReadFile(otherEntry.StatePath)
	if err != nil {
		t.Fatal(err)
	}

	// Confirm the legacy fixtures reproduce the extra leading newline bug.
	if got := readMaterializedMarkdown(t, legacyCurrentDir, "guides/onboarding"); got != "\n"+rev1Doc.Markdown {
		t.Fatalf("expected legacy current snapshot to have extra leading newline, got %q", got)
	}
	if got := readMaterializedMarkdown(t, legacyOriginalDir, "guides/onboarding"); got != "\n"+rev1Doc.Markdown {
		t.Fatalf("expected legacy original snapshot to have extra leading newline, got %q", got)
	}

	// Advance server channel before first upgraded read; upgrade must not move /current from rev111 to rev222.
	fixture.mu.Lock()
	fixture.activeRevision = "sha256:rev222"
	fixture.mu.Unlock()

	// Offline link scans still hide private legacy snapshots.
	for _, intent := range []Intent{currentIntent, originalIntent} {
		if _, err := statusCache.CachedResolution(intent); err == nil || asRemoteError(err).Code != ErrCacheMiss {
			t.Fatalf("offline scan exposed legacy private snapshot %s: %v", intent.MountPath, err)
		}
	}

	// Outage and revocation before upgrade fail closed and leave snapshot_format unupgraded.
	fixture.mu.Lock()
	fixture.unavailable = true
	fixture.mu.Unlock()
	for _, intent := range []Intent{currentIntent, originalIntent} {
		if res, err := cache.Resolve(context.Background(), intent); err == nil || res.SourcePath != "" {
			t.Fatalf("legacy private mount %s exposed during outage: %#v %v", intent.MountPath, res, err)
		}
	}
	fixture.mu.Lock()
	fixture.unavailable = false
	fixture.revoked = true
	fixture.mu.Unlock()
	for _, intent := range []Intent{currentIntent, originalIntent} {
		if res, err := cache.Resolve(context.Background(), intent); err == nil || res.SourcePath != "" {
			t.Fatalf("legacy private mount %s exposed while revoked: %#v %v", intent.MountPath, res, err)
		}
	}
	for _, entry := range []Entry{currentEntry, originalEntry} {
		st, ok, err := cache.loadState(entry)
		if err != nil || !ok || st.SnapshotFormat != 0 {
			t.Fatalf("expected denied legacy entry %s to remain unupgraded, got %#v ok=%v err=%v", entry.MountPath, st, ok, err)
		}
	}

	// Restore access: first permitted online read upgrades both mounts to exact Markdown without moving /current.
	fixture.mu.Lock()
	fixture.revoked = false
	fixture.mu.Unlock()
	now = now.Add(time.Minute) // still within 300s TTL

	resCurrent, err := cache.Resolve(context.Background(), currentIntent)
	if err != nil {
		t.Fatalf("upgrade resolve /current failed: %v", err)
	}
	if !resCurrent.Updated || resCurrent.Status.SelectedRevision != "sha256:rev111" {
		t.Fatalf("expected /current to upgrade at sha256:rev111 without advancing channel, got %#v", resCurrent)
	}
	if got := readMaterializedMarkdown(t, resCurrent.SourcePath, "guides/onboarding"); got != rev1Doc.Markdown {
		t.Fatalf("/current markdown mismatch after upgrade: got %q, want %q", got, rev1Doc.Markdown)
	}
	stCurrent, ok, err := cache.loadState(currentEntry)
	if err != nil || !ok || stCurrent.SnapshotFormat != snapshotFormatVersion || stCurrent.LastSuccessAt != "2026-06-01T10:00:00Z" || stCurrent.LastErrorCode != "" {
		t.Fatalf("unexpected upgraded /current state: %#v ok=%v err=%v", stCurrent, ok, err)
	}

	resOriginal, err := cache.Resolve(context.Background(), originalIntent)
	if err != nil {
		t.Fatalf("upgrade resolve /original failed: %v", err)
	}
	if !resOriginal.Updated || resOriginal.Status.SelectedRevision != "sha256:rev111" {
		t.Fatalf("expected /original to upgrade at sha256:rev111, got %#v", resOriginal)
	}
	if got := readMaterializedMarkdown(t, resOriginal.SourcePath, "guides/onboarding"); got != rev1Doc.Markdown {
		t.Fatalf("/original markdown mismatch after upgrade: got %q, want %q", got, rev1Doc.Markdown)
	}

	// Verify permissions on upgraded cache artifacts and untouched user content and sibling mounts.
	if runtime.GOOS != "windows" {
		for _, dir := range []string{resCurrent.SourcePath, resOriginal.SourcePath} {
			info, err := os.Stat(dir)
			if err != nil || info.Mode().Perm() != 0o700 {
				t.Fatalf("expected 0700 perms on %s, got %v err=%v", dir, info, err)
			}
		}
		for _, file := range []string{
			currentEntry.StatePath,
			filepath.Join(resCurrent.SourcePath, "guides", "onboarding.md"),
			originalEntry.StatePath,
			filepath.Join(resOriginal.SourcePath, "guides", "onboarding.md"),
		} {
			info, err := os.Stat(file)
			if err != nil || info.Mode().Perm() != 0o600 {
				t.Fatalf("expected 0600 perms on %s, got %v err=%v", file, info, err)
			}
		}
	}
	if gotUser, err := os.ReadFile(userFile); err != nil || string(gotUser) != userContent {
		t.Fatalf("user file modified: %q err=%v", string(gotUser), err)
	}
	if gotOtherState, err := os.ReadFile(otherEntry.StatePath); err != nil || string(gotOtherState) != string(otherStateBefore) {
		t.Fatalf("unrelated mount /other state modified during /current and /original upgrades")
	}

	// Subsequent reads reuse the upgraded snapshot without re-downloading, while still reauthorizing online.
	fixture.mu.Lock()
	prevResolves, prevReads := fixture.resolveCalls, fixture.readCalls
	fixture.mu.Unlock()
	resCurrent2, err := cache.Resolve(context.Background(), currentIntent)
	if err != nil || resCurrent2.Updated || resCurrent2.SourcePath != resCurrent.SourcePath || fixture.resolveCalls != prevResolves+1 || fixture.readCalls != prevReads {
		t.Fatalf("expected reauthorized hit on upgraded /current: res=%#v resolves=%d->%d reads=%d->%d err=%v", resCurrent2, prevResolves, fixture.resolveCalls, prevReads, fixture.readCalls, err)
	}

	// Explicit refresh advances /current to rev222 and leaves /original pinned at rev111.
	refreshed, err := cache.Refresh(context.Background(), currentIntent)
	if err != nil || refreshed.Outcome != "updated" || refreshed.Status.SelectedRevision != "sha256:rev222" {
		t.Fatalf("expected /current refresh to rev222, got %#v err=%v", refreshed, err)
	}
	pinnedRefreshed, err := cache.Refresh(context.Background(), originalIntent)
	if err != nil || pinnedRefreshed.Outcome != "unchanged" || pinnedRefreshed.Status.SelectedRevision != "sha256:rev111" {
		t.Fatalf("expected /original refresh unchanged at rev111, got %#v err=%v", pinnedRefreshed, err)
	}

	// Rolling /current back to rev111 reuses the upgraded v2 snapshot, never the legacy dir.
	fixture.mu.Lock()
	fixture.activeRevision = "sha256:rev111"
	fixture.mu.Unlock()
	if _, err := cache.Refresh(context.Background(), currentIntent); err != nil {
		t.Fatal(err)
	}
	rolledBack, err := cache.Resolve(context.Background(), currentIntent)
	if err != nil {
		t.Fatal(err)
	}
	if got := readMaterializedMarkdown(t, rolledBack.SourcePath, "guides/onboarding"); got != rev1Doc.Markdown {
		t.Fatalf("rollback reused legacy snapshot: got %q, want %q", got, rev1Doc.Markdown)
	}

	// Revocation after upgrade still fails closed on both mounts.
	fixture.mu.Lock()
	fixture.revoked = true
	fixture.mu.Unlock()
	for _, intent := range []Intent{currentIntent, originalIntent} {
		if res, err := cache.Resolve(context.Background(), intent); err == nil || res.SourcePath != "" {
			t.Fatalf("upgraded private mount %s exposed after revocation: %#v %v", intent.MountPath, res, err)
		}
	}
}

func TestCacheLegacyRefreshAndPublicOfflineSemantics(t *testing.T) {
	fixture := newFakeRemoteFixture()
	srv := httptest.NewServer(fixture.handler())
	defer srv.Close()

	store := cloudauth.NewFileStore(filepath.Join(t.TempDir(), "credentials.json"))
	client := testClient(t, srv.URL, store)

	wsDir := t.TempDir()
	ws := vfs.WorkspaceContext{
		WorkspaceDir:  wsDir,
		RootBundleDir: wsDir,
		StateDir:      filepath.Join(wsDir, ".factile"),
	}
	now := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	cache, err := OpenCacheWithClock(ws, client, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	statusCache, err := OpenCacheForStatus(ws, nil)
	if err != nil {
		t.Fatal(err)
	}

	rev1Doc := fixture.revisions["sha256:rev111"]["/guides/onboarding"]
	pubIntent := Intent{MountPath: "/public", Source: "factile://public/docs", Ref: "stable", RefSet: true}
	pubEntry, legacyPubDir := seedLegacySnapshot(t, cache, pubIntent, "public", "sha256:rev111", rev1Doc, now)

	// Direct Refresh on an unchanged revision also upgrades a legacy snapshot instead of reusing it.
	refreshIntent := Intent{MountPath: "/public-refresh", Source: "factile://public/docs", Ref: "stable", RefSet: true}
	seedLegacySnapshot(t, cache, refreshIntent, "public", "sha256:rev111", rev1Doc, now)
	directRef, err := cache.Refresh(context.Background(), refreshIntent)
	if err != nil || directRef.Outcome != "updated" || directRef.Status.SelectedRevision != "sha256:rev111" {
		t.Fatalf("expected direct refresh on legacy same-revision cache to upgrade, got %#v err=%v", directRef, err)
	}
	directRes, err := cache.Resolve(context.Background(), refreshIntent)
	if err != nil {
		t.Fatal(err)
	}
	if got := readMaterializedMarkdown(t, directRes.SourcePath, "guides/onboarding"); got != rev1Doc.Markdown {
		t.Fatalf("direct refresh markdown mismatch: got %q, want %q", got, rev1Doc.Markdown)
	}

	// Advance server channel before testing public offline fallback and subsequent online upgrade.
	fixture.mu.Lock()
	fixture.activeRevision = "sha256:rev222"
	fixture.unavailable = true
	fixture.mu.Unlock()

	// Legacy public snapshot remains readable offline with stale warning and offline link scan works.
	if cached, err := statusCache.CachedResolution(pubIntent); err != nil || cached.SourcePath != legacyPubDir {
		t.Fatalf("expected offline public CachedResolution to keep working, got %#v err=%v", cached, err)
	}
	offlineBefore, err := cache.Resolve(context.Background(), pubIntent)
	if err != nil || !offlineBefore.Status.Stale || offlineBefore.Status.Warning == nil || offlineBefore.SourcePath != legacyPubDir {
		t.Fatalf("expected legacy public mount to fall back offline, got %#v err=%v", offlineBefore, err)
	}
	if st, ok, err := cache.loadState(pubEntry); err != nil || !ok || st.SnapshotFormat != 0 {
		t.Fatalf("offline fallback must not mark legacy snapshot upgraded: %#v ok=%v err=%v", st, ok, err)
	}

	// First online read upgrades public snapshot at rev111 without advancing channel to rev222.
	fixture.mu.Lock()
	fixture.unavailable = false
	fixture.mu.Unlock()
	now = now.Add(time.Minute)
	upgradedPub, err := cache.Resolve(context.Background(), pubIntent)
	if err != nil || !upgradedPub.Updated || upgradedPub.Status.SelectedRevision != "sha256:rev111" {
		t.Fatalf("expected public upgrade at rev111, got %#v err=%v", upgradedPub, err)
	}
	if got := readMaterializedMarkdown(t, upgradedPub.SourcePath, "guides/onboarding"); got != rev1Doc.Markdown {
		t.Fatalf("upgraded public markdown mismatch: got %q, want %q", got, rev1Doc.Markdown)
	}

	// Fresh upgraded public cache serves offline with zero network calls and Stale=false.
	fixture.mu.Lock()
	fixture.unavailable = true
	prevResolves, prevReads := fixture.resolveCalls, fixture.readCalls
	fixture.mu.Unlock()
	offlineFresh, err := cache.Resolve(context.Background(), pubIntent)
	if err != nil || offlineFresh.Status.Stale || offlineFresh.SourcePath != upgradedPub.SourcePath || fixture.resolveCalls != prevResolves || fixture.readCalls != prevReads {
		t.Fatalf("expected fresh upgraded public offline hit with zero calls: res=%#v resolves=%d->%d reads=%d->%d err=%v", offlineFresh, prevResolves, fixture.resolveCalls, prevReads, fixture.readCalls, err)
	}

	// Expired upgraded public cache falls back offline with Stale=true and exact Markdown.
	now = now.Add(2 * time.Hour)
	offlineStale, err := cache.Resolve(context.Background(), pubIntent)
	if err != nil || !offlineStale.Status.Stale || offlineStale.Status.Warning == nil || offlineStale.SourcePath != upgradedPub.SourcePath {
		t.Fatalf("expected expired upgraded public stale fallback, got %#v err=%v", offlineStale, err)
	}
}

func TestCacheUpgradeRejectsSymlinkDestination(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink test requires unix symlinks")
	}
	fixture := newFakeRemoteFixture()
	srv := httptest.NewServer(fixture.handler())
	defer srv.Close()

	store := cloudauth.NewFileStore(filepath.Join(t.TempDir(), "credentials.json"))
	client := testClient(t, srv.URL, store)

	wsDir := t.TempDir()
	outside := t.TempDir()
	sentinel := filepath.Join(outside, "sentinel.md")
	if err := os.WriteFile(sentinel, []byte("untouched\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ws := vfs.WorkspaceContext{
		WorkspaceDir:  wsDir,
		RootBundleDir: wsDir,
		StateDir:      filepath.Join(wsDir, ".factile"),
	}
	now := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	cache, err := OpenCacheWithClock(ws, client, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	pubIntent := Intent{MountPath: "/public", Source: "factile://public/docs", Ref: "stable", RefSet: true}
	entry, _ := seedLegacySnapshot(t, cache, pubIntent, "public", "sha256:rev111", fixture.revisions["sha256:rev111"]["/guides/onboarding"], now)

	// Place a symlink at the target format-2 directory path; upgrade must fail closed without touching outside.
	if err := os.Symlink(outside, filepath.Join(entry.Dir, snapshotDirName("sha256:rev111"))); err != nil {
		t.Fatal(err)
	}
	if _, err := cache.Resolve(context.Background(), pubIntent); err == nil || asRemoteError(err).Code != ErrValidationFailed {
		t.Fatalf("expected validation_failed on symlinked snapshot destination, got %v", err)
	}
	if data, err := os.ReadFile(sentinel); err != nil || string(data) != "untouched\n" {
		t.Fatalf("outside sentinel modified: %q err=%v", string(data), err)
	}
}

func TestClientAllRemoteReaderOperations(t *testing.T) {
	var seenMethods []string
	var seenPaths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenMethods = append(seenMethods, r.Method)
		seenPaths = append(seenPaths, r.URL.Path)
		w.Header().Set("Factile-Source-Revision", "sha256:rev1")
		w.Header().Set("Factile-Source-ETag", "sha256:rev1")
		switch r.URL.Path {
		case "/api/v1/reader/stat":
			_ = json.NewEncoder(w).Encode(map[string]any{"card": map[string]any{"path": "/doc", "title": "Doc"}})
		case "/api/v1/reader/search":
			_ = json.NewEncoder(w).Encode(map[string]any{"path": "/", "query": "deploy", "results": []any{}})
		case "/api/v1/reader/context":
			_ = json.NewEncoder(w).Encode(map[string]any{"path": "/", "query": "deploy", "concepts": []any{}})
		case "/api/v1/reader/graph":
			_ = json.NewEncoder(w).Encode(map[string]any{"path": "/", "nodes": []any{}, "edges": []any{}})
		case "/api/v1/reader/validate":
			_ = json.NewEncoder(w).Encode(map[string]any{"path": "/", "valid": true, "issues": []any{}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	store := cloudauth.NewFileStore(filepath.Join(t.TempDir(), "creds.json"))
	client := testClient(t, srv.URL, store)
	ctx := context.Background()

	if stat, meta, err := client.Stat(ctx, StatRequest{SourceURI: "factile://public/docs", Path: "/doc", Revision: "sha256:rev1"}); err != nil || stat.Card["title"] != "Doc" || meta.SourceRevision != "sha256:rev1" {
		t.Fatalf("Stat failed: %#v %#v %v", stat, meta, err)
	}
	if _, _, err := client.Search(ctx, SearchRequest{SourceURI: "factile://public/docs", Path: "/", Query: "deploy", Ref: "stable"}); err != nil {
		t.Fatalf("Search failed: %v", err)
	}
	if _, _, err := client.Context(ctx, ContextRequest{SourceURI: "factile://public/docs", Path: "/", Query: "deploy", MaxTokens: 2000, Depth: 1, Ref: "stable"}); err != nil {
		t.Fatalf("Context failed: %v", err)
	}
	if _, _, err := client.Graph(ctx, GraphRequest{SourceURI: "factile://public/docs", Path: "/", Depth: 1, Ref: "stable"}); err != nil {
		t.Fatalf("Graph failed: %v", err)
	}
	if val, _, err := client.Validate(ctx, ValidateRequest{SourceURI: "factile://public/docs", Path: "/", Revision: "sha256:rev1"}); err != nil || !val.Valid {
		t.Fatalf("Validate failed: %#v %v", val, err)
	}
	wantMethods := []string{"GET", "POST", "POST", "GET", "GET"}
	wantPaths := []string{"/api/v1/reader/stat", "/api/v1/reader/search", "/api/v1/reader/context", "/api/v1/reader/graph", "/api/v1/reader/validate"}
	for i := range wantPaths {
		if seenMethods[i] != wantMethods[i] || seenPaths[i] != wantPaths[i] {
			t.Fatalf("call %d = %s %s, want %s %s", i, seenMethods[i], seenPaths[i], wantMethods[i], wantPaths[i])
		}
	}
}
