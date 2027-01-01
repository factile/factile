package publisher

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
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
)

func writeBundleFixture(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "bundle")
	if err := os.MkdirAll(filepath.Join(dir, "guides"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "factile.toml"), "version = 2\n\n[bundle]\nname = \"handbook\"\ntitle = \"Acme Handbook\"\ndescription = \"Company engineering standards\"\n")
	writeFile(t, filepath.Join(dir, "index.md"), "---\nokf_version: \"0.3\"\ntitle: Acme Handbook\ndescription: Company engineering standards\n---\n\n# Acme Handbook\n")
	writeFile(t, filepath.Join(dir, "guides", "deploy.md"), "---\ntype: Guide\ntitle: Deploy Guide\ndescription: How to deploy safely\ntags: [deploy, release]\n---\n\n# Deploy Guide\n\nVerify staging before production.\n")
	// Workspace control files that must be excluded from published archive.
	writeFile(t, filepath.Join(dir, "factile.project.toml"), "[project]\nname = \"acme/forecast\"\nid = \"project_1\"\n")
	writeFile(t, filepath.Join(dir, "external.mount.toml"), "source = \"factile://public/ref\"\nwritable = false\n")
	if err := os.MkdirAll(filepath.Join(dir, ".factile", "cache"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, ".factile", "cache", "ignore.txt"), "cached\n")
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, ".git", "HEAD"), "ref: refs/heads/main\n")
	return dir
}

func writeFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestPrepareBundleDeterministicAndExcludesWorkspaceControlFiles(t *testing.T) {
	dir := writeBundleFixture(t)
	first, err := PrepareBundle(context.Background(), dir)
	if err != nil {
		t.Fatalf("PrepareBundle failed: %v", err)
	}
	second, err := PrepareBundle(context.Background(), dir)
	if err != nil {
		t.Fatalf("second PrepareBundle failed: %v", err)
	}
	if !bytes.Equal(first.Archive, second.Archive) || first.ContentHash != second.ContentHash {
		t.Fatalf("expected deterministic ZIP archive; hash1=%s hash2=%s", first.ContentHash, second.ContentHash)
	}
	if first.FileCount != 2 || first.ConceptCount != 1 || first.Title != "Acme Handbook" {
		t.Fatalf("unexpected prepared metadata: %#v", first)
	}

	zr, err := zip.NewReader(bytes.NewReader(first.Archive), int64(len(first.Archive)))
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(zr.File))
	for _, f := range zr.File {
		names = append(names, f.Name)
	}
	if strings.Join(names, ",") != "guides/deploy.md,index.md" {
		t.Fatalf("unexpected archive entries: %v", names)
	}
}

func TestPrepareBundleRejectsSymlinksSecretsAndInvalidOKF(t *testing.T) {
	t.Run("symlink rejected", func(t *testing.T) {
		dir := writeBundleFixture(t)
		if err := os.Symlink(filepath.Join(dir, "index.md"), filepath.Join(dir, "guides", "link.md")); err != nil {
			t.Fatal(err)
		}
		_, err := PrepareBundle(context.Background(), dir)
		if factile.ErrorCode(err) != ErrUnsafeSymlink {
			t.Fatalf("expected %s, got %v", ErrUnsafeSymlink, err)
		}
	})

	t.Run("secret filename rejected", func(t *testing.T) {
		dir := writeBundleFixture(t)
		writeFile(t, filepath.Join(dir, ".env"), "API_KEY=supersecret\n")
		_, err := PrepareBundle(context.Background(), dir)
		if factile.ErrorCode(err) != ErrSecretDetected {
			t.Fatalf("expected %s, got %v", ErrSecretDetected, err)
		}
	})

	t.Run("embedded private key rejected without leaking secret", func(t *testing.T) {
		dir := writeBundleFixture(t)
		secretToken := "ghp_1234567890abcdefghijklmnopqrstuvwxyz1234"
		writeFile(t, filepath.Join(dir, "guides", "leak.md"), "---\ntype: Guide\ntitle: Leak\n---\n\nToken: "+secretToken+"\n")
		_, err := PrepareBundle(context.Background(), dir)
		if factile.ErrorCode(err) != ErrSecretDetected {
			t.Fatalf("expected %s, got %v", ErrSecretDetected, err)
		}
		if strings.Contains(err.Error(), secretToken) {
			t.Fatalf("error message must not echo secret token: %s", err.Error())
		}
	})

	t.Run("invalid OKF frontmatter rejected locally", func(t *testing.T) {
		dir := writeBundleFixture(t)
		writeFile(t, filepath.Join(dir, "guides", "broken.md"), "---\ntype: [unterminated\n---\n\n# Broken\n")
		_, err := PrepareBundle(context.Background(), dir)
		if factile.ErrorCode(err) != ErrOKFValidationFailed {
			t.Fatalf("expected %s, got %v", ErrOKFValidationFailed, err)
		}
	})
}

type fakePublisherAPI struct {
	mu                 sync.Mutex
	namespaces         map[string]bool
	bundles            map[string]map[string]any
	promoted           map[string]string
	lastIdempotencyKey string
	uploadedBytes      []byte
	failValidation     bool
	requiredToken      string
	lastOrgHeader      string
	calls              int
}

func newFakePublisherServer(t *testing.T) (*fakePublisherAPI, *httptest.Server) {
	t.Helper()
	api := &fakePublisherAPI{
		namespaces:    map[string]bool{},
		bundles:       map[string]map[string]any{},
		promoted:      map[string]string{},
		requiredToken: "pub-token-secret",
	}

	mux := http.NewServeMux()
	checkAuth := func(w http.ResponseWriter, r *http.Request) bool {
		api.mu.Lock()
		defer api.mu.Unlock()
		api.calls++
		api.lastOrgHeader = r.Header.Get("Factile-Organization-Id")
		if r.Header.Get("Authorization") != "Bearer "+api.requiredToken {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{"code": "auth_required", "message": "Unauthorized"},
			})
			return false
		}
		return true
	}

	mux.HandleFunc("/api/v1/publisher/namespaces", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		slug, _ := body["publisher_slug"].(string)
		api.mu.Lock()
		api.namespaces[slug] = true
		api.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"publisher_slug": slug, "display_name": body["display_name"]})
	})

	mux.HandleFunc("/api/v1/publisher/namespaces/", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		slug := strings.TrimPrefix(r.URL.Path, "/api/v1/publisher/namespaces/")
		api.mu.Lock()
		exists := api.namespaces[slug]
		api.mu.Unlock()
		if !exists {
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "publisher_not_found", "message": "Publisher not found."}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"publisher_slug": slug})
	})

	mux.HandleFunc("/api/v1/publisher/bundles", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		key := body["publisher_slug"].(string) + "/" + body["bundle_slug"].(string)
		api.mu.Lock()
		api.bundles[key] = map[string]any{
			"publisher_slug":  body["publisher_slug"],
			"bundle_slug":     body["bundle_slug"],
			"title":           body["title"],
			"description":     body["description"],
			"visibility":      "draft",
			"default_channel": body["default_channel"],
		}
		out := api.bundles[key]
		api.mu.Unlock()
		_ = json.NewEncoder(w).Encode(out)
	})

	mux.HandleFunc("/api/v1/publisher/bundles/", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		rest := strings.TrimPrefix(r.URL.Path, "/api/v1/publisher/bundles/")
		parts := strings.Split(rest, "/")
		if len(parts) < 2 {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		key := parts[0] + "/" + parts[1]

		if len(parts) == 2 && r.Method == http.MethodGet {
			api.mu.Lock()
			bundle, ok := api.bundles[key]
			api.mu.Unlock()
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "bundle_not_found", "message": "Bundle not found."}})
				return
			}
			_ = json.NewEncoder(w).Encode(bundle)
			return
		}

		if len(parts) == 2 && r.Method == http.MethodPatch {
			var patch map[string]any
			_ = json.NewDecoder(r.Body).Decode(&patch)
			api.mu.Lock()
			bundle := api.bundles[key]
			for k, v := range patch {
				bundle[k] = v
			}
			api.mu.Unlock()
			_ = json.NewEncoder(w).Encode(bundle)
			return
		}

		if len(parts) == 3 && parts[2] == "revisions" && r.Method == http.MethodPost {
			idem := r.Header.Get("Idempotency-Key")
			if idem == "" {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "validation_failed", "message": "Idempotency-Key required"}})
				return
			}
			file, _, err := r.FormFile("file")
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			defer file.Close()
			raw, _ := io.ReadAll(file)
			api.mu.Lock()
			api.lastIdempotencyKey = idem
			api.uploadedBytes = raw
			fail := api.failValidation
			api.mu.Unlock()
			if fail {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"revision":     "sha256:failedrev",
					"status":       "failed",
					"content_hash": "sha256:failedrev",
					"validation": map[string]any{
						"valid":         false,
						"issue_count":   1,
						"error_count":   1,
						"warning_count": 0,
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"revision":     "sha256:readyrev1",
				"status":       "ready",
				"content_hash": "sha256:readyrev1",
				"validation": map[string]any{
					"valid":         true,
					"issue_count":   0,
					"error_count":   0,
					"warning_count": 0,
				},
			})
			return
		}

		if len(parts) == 5 && parts[2] == "revisions" && parts[4] == "validation" && r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"validation": map[string]any{
					"valid": false,
					"issues": []map[string]any{
						{"severity": "error", "code": "invalid_reserved_file", "message": "Server-side validation error", "path": "/index"},
					},
				},
			})
			return
		}

		if len(parts) == 5 && parts[2] == "channels" && parts[4] == "promote" && r.Method == http.MethodPost {
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			channel := parts[3]
			api.mu.Lock()
			api.promoted[key+":"+channel] = body["revision"]
			api.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"channel": channel, "revision": body["revision"]})
			return
		}

		w.WriteHeader(http.StatusNotFound)
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return api, srv
}

func TestPublishFullFlowDryRunAndServerValidationFailure(t *testing.T) {
	t.Setenv("FACTILE_TOKEN", "")
	t.Setenv("FACTILE_ORGANIZATION_ID", "")

	dir := writeBundleFixture(t)
	api, srv := newFakePublisherServer(t)

	store := cloudauth.NewFileStore(filepath.Join(t.TempDir(), "creds.json"))
	if err := store.Save(cloudauth.StoredCredential{
		Server:         srv.URL,
		ClientID:       "cli",
		Resource:       srv.URL + "/api",
		TokenEndpoint:  srv.URL + "/oauth/token/",
		AccessToken:    api.requiredToken,
		OrganizationID: "org-acme",
		ExpiresAt:      time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	client := &Client{
		Auth:      &cloudauth.Client{HTTPClient: srv.Client(), Store: store},
		ServerURL: srv.URL,
	}

	// 1. Dry-run makes zero network calls.
	dry, err := client.Publish(context.Background(), PublishOptions{
		BundleDir:  dir,
		Target:     "factile://acme/handbook",
		Channel:    "stable",
		Visibility: "private",
		DryRun:     true,
	})
	if err != nil {
		t.Fatalf("dry-run failed: %v", err)
	}
	if !dry.DryRun || dry.Promoted || api.calls != 0 || dry.FileCount != 2 {
		t.Fatalf("unexpected dry-run result: %#v calls=%d", dry, api.calls)
	}

	// 2. Full publish auto-creates namespace & bundle, uploads archive, promotes stable, sets private visibility.
	res, err := client.Publish(context.Background(), PublishOptions{
		BundleDir:  dir,
		Target:     "factile://acme/handbook",
		Channel:    "stable",
		Visibility: "private",
	})
	if err != nil {
		t.Fatalf("publish failed: %v", err)
	}
	if !res.CreatedNamespace || !res.CreatedBundle || !res.Promoted || res.Visibility != "private" || res.Revision != "sha256:readyrev1" {
		t.Fatalf("unexpected publish result: %#v", res)
	}
	if api.promoted["acme/handbook:stable"] != "sha256:readyrev1" {
		t.Fatalf("expected stable promoted to sha256:readyrev1, got %#v", api.promoted)
	}
	if api.lastOrgHeader != "org-acme" {
		t.Fatalf("expected Factile-Organization-Id=org-acme, got %q", api.lastOrgHeader)
	}
	if !strings.HasPrefix(api.lastIdempotencyKey, "publish:acme/handbook:sha256:") {
		t.Fatalf("expected deterministic Idempotency-Key, got %q", api.lastIdempotencyKey)
	}

	// 3. Server validation failure surfaces diagnostics and NEVER moves stable!
	api.mu.Lock()
	api.failValidation = true
	api.mu.Unlock()
	_, err = client.Publish(context.Background(), PublishOptions{
		BundleDir: dir,
		Target:    "factile://acme/handbook",
		Channel:   "stable",
	})
	if factile.ErrorCode(err) != ErrOKFValidationFailed {
		t.Fatalf("expected okf_validation_failed, got %v", err)
	}
	if !strings.Contains(err.Error(), "Server-side validation error") {
		t.Fatalf("expected server validation diagnostic in error, got: %s", err.Error())
	}
	if api.promoted["acme/handbook:stable"] != "sha256:readyrev1" {
		t.Fatalf("stable channel must NOT move on validation failure: %#v", api.promoted)
	}

	// 4. Headless FACTILE_TOKEN works without stored credentials.
	api.mu.Lock()
	api.failValidation = false
	api.mu.Unlock()
	t.Setenv("FACTILE_TOKEN", api.requiredToken)
	t.Setenv("FACTILE_ORGANIZATION_ID", "org-ci")
	emptyStore := cloudauth.NewFileStore(filepath.Join(t.TempDir(), "empty.json"))
	ciClient := &Client{
		Auth:      &cloudauth.Client{HTTPClient: srv.Client(), Store: emptyStore},
		ServerURL: srv.URL,
	}
	ciRes, err := ciClient.Publish(context.Background(), PublishOptions{
		BundleDir: dir,
		Target:    "factile://acme/handbook",
		Channel:   "stable",
	})
	if err != nil || ciRes.Revision != "sha256:readyrev1" || api.lastOrgHeader != "org-ci" {
		t.Fatalf("FACTILE_TOKEN headless publish failed: res=%#v org=%q err=%v", ciRes, api.lastOrgHeader, err)
	}
}
