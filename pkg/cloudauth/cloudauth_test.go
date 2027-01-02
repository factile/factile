package cloudauth

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestValidateServerURLEnforcesHTTPSOnNonLoopback(t *testing.T) {
	if got, err := ValidateServerURL("https://factile.com/"); err != nil || got != "https://factile.com" {
		t.Fatalf("https server: got=%q err=%v", got, err)
	}
	if got, err := ValidateServerURL("http://127.0.0.1:8080/"); err != nil || got != "http://127.0.0.1:8080" {
		t.Fatalf("loopback server: got=%q err=%v", got, err)
	}
	if _, err := ValidateServerURL("http://factile.com"); err == nil {
		t.Fatal("expected insecure non-loopback http server to be rejected")
	}
	if _, err := ValidateServerURL("https://user:pass@factile.com"); err == nil {
		t.Fatal("expected userinfo in server URL to be rejected")
	}
	if _, err := ValidateServerURL("https://factile.com?a=1"); err == nil {
		t.Fatal("expected query in server URL to be rejected")
	}
}

func TestNewHTTPClientUsesCustomCABundleWithoutDisablingTLS(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	// Without CA bundle, self-signed TLS cert must fail verification.
	t.Setenv("FACTILE_CA_BUNDLE", "")
	t.Setenv("SSL_CERT_FILE", "")
	clientNoCA, err := NewHTTPClient(5 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := clientNoCA.Get(srv.URL); err == nil {
		t.Fatal("expected self-signed cert to fail TLS verification without CA bundle")
	}

	// With FACTILE_CA_BUNDLE pointing to the server cert PEM, verification succeeds.
	caFile := filepath.Join(t.TempDir(), "ca.pem")
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	if err := os.WriteFile(caFile, certPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FACTILE_CA_BUNDLE", caFile)
	clientWithCA, err := NewHTTPClient(5 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := clientWithCA.Get(srv.URL)
	if err != nil {
		t.Fatalf("expected TLS verification with FACTILE_CA_BUNDLE to succeed: %v", err)
	}
	resp.Body.Close()
}

func TestNewHTTPClientRefusesRedirectsAndDoesNotForwardAuthHeaders(t *testing.T) {
	var targetHits atomic.Int32
	var seenAuth atomic.Value
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		seenAuth.Store(r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusOK)
	}))
	defer targetSrv.Close()

	var sameHostHits atomic.Int32
	var tlsSrv *httptest.Server
	tlsSrv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/downgrade":
			// Simulate HTTPS -> HTTP downgrade / cross-host redirect.
			http.Redirect(w, r, targetSrv.URL+"/steal?token=secret", http.StatusFound)
		case "/same-host":
			http.Redirect(w, r, tlsSrv.URL+"/final", http.StatusFound)
		case "/final":
			sameHostHits.Add(1)
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer tlsSrv.Close()

	caFile := filepath.Join(t.TempDir(), "ca.pem")
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: tlsSrv.Certificate().Raw})
	if err := os.WriteFile(caFile, certPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FACTILE_CA_BUNDLE", caFile)

	client, err := NewHTTPClient(5 * time.Second)
	if err != nil {
		t.Fatal(err)
	}

	req, err := http.NewRequest(http.MethodGet, tlsSrv.URL+"/downgrade", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer top-secret-token")
	req.Header.Set("Factile-Organization-Id", "org-acme")

	resp, err := client.Do(req)
	if resp != nil && resp.Body != nil {
		resp.Body.Close()
	}
	if err == nil {
		t.Fatal("expected HTTPS -> HTTP redirect to be refused")
	}
	var redirectErr *Error
	if !errors.As(err, &redirectErr) {
		t.Fatalf("expected *cloudauth.Error on redirect refusal, got: %T (%v)", err, err)
	}
	if !strings.Contains(redirectErr.Message, "redirect") {
		t.Fatalf("expected redirect error message, got: %v", redirectErr)
	}
	if strings.Contains(redirectErr.Message, "token=secret") {
		t.Fatalf("redirect error message leaked query string: %v", redirectErr.Message)
	}
	if targetHits.Load() != 0 {
		t.Fatalf("redirect target was contacted %d times (seenAuth=%v); redirects must not be followed", targetHits.Load(), seenAuth.Load())
	}

	sameReq, err := http.NewRequest(http.MethodGet, tlsSrv.URL+"/same-host", nil)
	if err != nil {
		t.Fatal(err)
	}
	sameReq.Header.Set("Authorization", "Bearer top-secret-token")
	sameResp, err := client.Do(sameReq)
	if sameResp != nil && sameResp.Body != nil {
		sameResp.Body.Close()
	}
	if err == nil {
		t.Fatal("expected same-host 302 redirect to be refused")
	}
	if sameHostHits.Load() != 0 {
		t.Fatalf("same-host redirect target was contacted %d times", sameHostHits.Load())
	}
}

func TestDarwinKeychainSetHexEncodingAndInteractiveErrorFallback(t *testing.T) {
	secretJSON := `{"server":"https://factile.com","access_token":"tok\"with\\quotes","display_name":"Jos\u00e9"}`
	line, err := formatDarwinKeychainSetCommand("https://factile.com", secretJSON)
	if err != nil {
		t.Fatalf("formatDarwinKeychainSetCommand failed: %v", err)
	}
	expectedHex := hex.EncodeToString([]byte(secretJSON))
	expectedLine := `add-generic-password -U -s "factile-cli" -a "https://factile.com" -X ` + expectedHex + "\n"
	if line != expectedLine {
		t.Fatalf("unexpected security -i line:\ngot:  %q\nwant: %q", line, expectedLine)
	}
	if strings.Contains(line, " -w ") {
		t.Fatalf("security -i command must use -X hex encoding instead of -w: %q", line)
	}
	if _, err := formatDarwinKeychainSetCommand("https://factile.com\ndelete-generic-password", secretJSON); err == nil {
		t.Fatal("expected newline in keychain account to be rejected")
	}

	// Hex decoding on Get handles non-ASCII UTF-8 secrets returned as hex by macOS security -w.
	utf8JSON := `{"server":"https://factile.com","display_name":"José — Prod"}`
	decoded, ok := decodeDarwinKeychainHex(hex.EncodeToString([]byte(utf8JSON)))
	if !ok || decoded != utf8JSON {
		t.Fatalf("decodeDarwinKeychainHex mismatch: ok=%v decoded=%q", ok, decoded)
	}

	if runtime.GOOS == "windows" {
		return
	}

	// Verify darwinKeychain.Set streams the -X hex command to security -i and succeeds when output is empty.
	tmpDir := t.TempDir()
	capturedStdin := filepath.Join(tmpDir, "stdin.txt")
	okBinary := filepath.Join(tmpDir, "fake-security-ok.sh")
	okScript := "#!/bin/sh\ncat > " + capturedStdin + "\nexit 0\n"
	if err := os.WriteFile(okBinary, []byte(okScript), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := (darwinKeychain{binary: okBinary}).Set("https://factile.com", secretJSON); err != nil {
		t.Fatalf("darwinKeychain.Set failed against clean mock binary: %v", err)
	}
	gotStdin, err := os.ReadFile(capturedStdin)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotStdin) != expectedLine {
		t.Fatalf("captured stdin mismatch:\ngot:  %q\nwant: %q", string(gotStdin), expectedLine)
	}

	// Verify that an interactive error printed by `security -i` while still exiting 0
	// is detected as an error and triggers clean fallback to FileStore in KeychainStore.
	errBinary := filepath.Join(tmpDir, "fake-security-err.sh")
	errScript := "#!/bin/sh\ncat >/dev/null\necho 'security: SecKeychainItemCreateFromContent (<NULL>): User interaction is not allowed.' >&2\nexit 0\n"
	if err := os.WriteFile(errBinary, []byte(errScript), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := (darwinKeychain{binary: errBinary}).Set("https://factile.com", secretJSON); err == nil {
		t.Fatal("expected darwinKeychain.Set to fail when security -i writes SecKeychain error to stderr even with exit 0")
	}

	cfgDir := filepath.Join(tmpDir, "cfg")
	ks := &KeychainStore{
		configDir: cfgDir,
		backend:   darwinKeychain{binary: errBinary},
		fallback:  NewFileStore(cfgDir),
	}
	wantCred := StoredCredential{
		Server:       "https://factile.com",
		ClientID:     "cli_123",
		AccessToken:  "fallback-access",
		RefreshToken: "fallback-refresh",
	}
	if err := ks.Save(wantCred); err != nil {
		t.Fatalf("KeychainStore.Save should fall back to FileStore on security -i error: %v", err)
	}
	loaded, ok, err := ks.fallback.Load("https://factile.com")
	if err != nil || !ok || loaded.AccessToken != "fallback-access" {
		t.Fatalf("expected fallback FileStore to persist credential: ok=%v err=%v cred=%+v", ok, err, loaded)
	}
}

func TestFileStorePermissionsAndSymlinkProtection(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cfg")
	store := NewFileStore(dir)
	if err := store.Save(StoredCredential{
		Server:       "https://factile.com",
		ClientID:     "cli_123",
		AccessToken:  "secret-access",
		RefreshToken: "secret-refresh",
	}); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(dir, "credentials.json"))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("credentials.json mode=%o, want 0600", info.Mode().Perm())
		}
		dirInfo, err := os.Stat(dir)
		if err != nil {
			t.Fatal(err)
		}
		if dirInfo.Mode().Perm() != 0o700 {
			t.Fatalf("config dir mode=%o, want 0700", dirInfo.Mode().Perm())
		}
	}
	loaded, ok, err := store.Load("https://factile.com/")
	if err != nil || !ok || loaded.AccessToken != "secret-access" {
		t.Fatalf("load mismatch: ok=%v err=%v cred=%+v", ok, err, loaded)
	}
	deleted, err := store.Delete("https://factile.com")
	if err != nil || !deleted {
		t.Fatalf("delete: deleted=%v err=%v", deleted, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "credentials.json")); !os.IsNotExist(err) {
		t.Fatalf("expected credentials file removed after last delete, got err=%v", err)
	}

	// Symlink protection.
	outside := filepath.Join(t.TempDir(), "outside.json")
	if err := os.WriteFile(outside, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "credentials.json")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Load("https://factile.com"); err == nil {
		t.Fatal("expected symlink credentials file read to fail")
	}
}

type mockDeviceServer struct {
	mu           sync.Mutex
	server       *httptest.Server
	polls        int
	revoked      []string
	activeAccess string
	activeRef    string
	revokedAll   bool
}

func newMockDeviceServer(t *testing.T) *mockDeviceServer {
	t.Helper()
	m := &mockDeviceServer{
		activeAccess: "access-token-1",
		activeRef:    "refresh-token-1",
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/auth/cli-config", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                            m.server.URL,
			"resource":                          m.server.URL + "/api",
			"client_id":                         "cli-public-id",
			"scopes":                            []string{"factile.publish", "factile.read", "offline_access", "senseid.self.read"},
			"authorization_server_metadata_url": m.server.URL + "/.well-known/oauth-authorization-server",
		})
	})
	mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                        m.server.URL,
			"device_authorization_endpoint": m.server.URL + "/oauth/device/authorization/",
			"token_endpoint":                m.server.URL + "/oauth/token/",
			"revocation_endpoint":           m.server.URL + "/oauth/revoke/",
		})
	})
	mux.HandleFunc("/oauth/device/authorization/", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", 400)
			return
		}
		if r.Form.Get("client_id") != "cli-public-id" || r.Form.Get("resource") != m.server.URL+"/api" {
			http.Error(w, `{"error":"invalid_client"}`, 401)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"device_code":               "dev-code-123",
			"user_code":                 "ABCD-EFGH",
			"verification_uri":          m.server.URL + "/oauth/device/",
			"verification_uri_complete": m.server.URL + "/oauth/device/?user_code=ABCD-EFGH",
			"expires_in":                600,
			"interval":                  1,
		})
	})
	mux.HandleFunc("/oauth/token/", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", 400)
			return
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		switch r.Form.Get("grant_type") {
		case DeviceGrantType:
			m.polls++
			if m.polls == 1 {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "authorization_pending"})
				return
			}
			if m.polls == 2 {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "slow_down"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  m.activeAccess,
				"refresh_token": m.activeRef,
				"token_type":    "Bearer",
				"expires_in":    600,
				"scope":         "factile.publish factile.read offline_access senseid.self.read",
			})
		case "refresh_token":
			if m.revokedAll || r.Form.Get("refresh_token") != m.activeRef || r.Form.Get("resource") != m.server.URL+"/api" {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})
				return
			}
			m.activeAccess = "access-token-rotated"
			m.activeRef = "refresh-token-rotated"
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  m.activeAccess,
				"refresh_token": m.activeRef,
				"token_type":    "Bearer",
				"expires_in":    600,
				"scope":         "factile.publish factile.read offline_access senseid.self.read",
			})
		default:
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "unsupported_grant_type"})
		}
	})
	mux.HandleFunc("/oauth/revoke/", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		m.mu.Lock()
		defer m.mu.Unlock()
		m.revoked = append(m.revoked, r.Form.Get("token"))
		m.revokedAll = true
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/api/v1/auth/principal", func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		defer m.mu.Unlock()
		authz := r.Header.Get("Authorization")
		if m.revokedAll || authz != "Bearer "+m.activeAccess {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{"code": "auth_required", "message": "Authentication required."},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"kind":          "human",
			"principal_id":  "acct_alice",
			"primary_email": "alice@acme.example",
			"display_name":  "Alice",
			"organizations": []map[string]any{
				{"organization_id": "org-acme-uuid", "slug": "acme", "name": "Acme Corp", "level": "owner", "is_personal": false},
				{"organization_id": "org-personal-uuid", "slug": "alice", "name": "Alice Personal", "level": "owner", "is_personal": true},
			},
		})
	})
	m.server = httptest.NewServer(mux)
	t.Cleanup(m.server.Close)
	return m
}

type testKeychain map[string]string

func (k testKeychain) Get(account string) (string, bool, error) {
	raw, ok := k[account]
	return raw, ok, nil
}

func (k testKeychain) Set(account, value string) error {
	k[account] = value
	return nil
}

func (k testKeychain) Delete(account string) (bool, error) {
	_, ok := k[account]
	delete(k, account)
	return ok, nil
}

func TestAgentLoginAndRefreshKeepDefaultServer(t *testing.T) {
	t.Setenv("FACTILE_TOKEN", "")
	for _, mode := range []string{"file", "keychain"} {
		t.Run(mode, func(t *testing.T) {
			mock := newMockDeviceServer(t)
			dir := t.TempDir()
			var store Store = NewFileStore(dir)
			if mode == "keychain" {
				store = &KeychainStore{configDir: dir, backend: testKeychain{}, fallback: NewFileStore(dir)}
			}
			now := time.Now()
			client := &Client{
				HTTPClient: mock.server.Client(), Store: store, Now: func() time.Time { return now },
				Sleep: func(context.Context, time.Duration) error { return nil },
			}
			checkDefault := func(want string) {
				t.Helper()
				if got, err := store.DefaultServer(); err != nil || got != want {
					t.Fatalf("default server = %q, %v, want %q", got, err, want)
				}
			}
			login := LoginOptions{Server: mock.server.URL, DeferOrganization: true}
			if _, err := client.Login(t.Context(), login, nil); err != nil {
				t.Fatal(err)
			}
			checkDefault(mock.server.URL)
			const primary = "https://primary.example"
			if err := store.Save(StoredCredential{Server: primary, AccessToken: "unchanged"}); err != nil {
				t.Fatal(err)
			}
			checkDefault(primary)
			if _, err := client.Login(t.Context(), login, nil); err != nil {
				t.Fatal(err)
			}
			checkDefault(primary)
			now = now.Add(time.Hour)
			if token, err := client.EnsureToken(t.Context(), mock.server.URL); err != nil || !token.Refreshed {
				t.Fatal("automatic refresh failed")
			}
			checkDefault(primary)
			if current, ok, err := store.Load(primary); err != nil || !ok || current.AccessToken != "unchanged" {
				t.Fatal("primary credentials were disturbed")
			}
			login.DeferOrganization = false
			if _, err := client.Login(t.Context(), login, nil); err != nil {
				t.Fatal(err)
			}
			checkDefault(mock.server.URL)
		})
	}
}

type failingStore struct {
	Store
	partial bool
}

func (s failingStore) Save(cred StoredCredential) error {
	if s.partial {
		if err := s.Store.Save(cred); err != nil {
			return err
		}
	}
	return errors.New("save failed")
}

func TestAgentLoginCleansUpOnlyUnsavedGrants(t *testing.T) {
	for _, tc := range []struct{ failure, wantRevoke, wantError string }{
		{"account", "refresh-token-1", "account_mismatch"},
		{"organization", "refresh-token-1", "organization_unavailable"},
		{"access only", "access-token-1", "account_mismatch"},
		{"shared access", "", "account_mismatch"},
		{"shared refresh", "", "account_mismatch"},
		{"failed save", "refresh-token-1", "save failed"},
		{"partial save", "", "save failed"},
		{"failed cleanup", "refresh-token-1", "account_mismatch"},
	} {
		t.Run(tc.failure, func(t *testing.T) {
			mock := newMockDeviceServer(t)
			store := NewFileStore(t.TempDir())
			client := &Client{HTTPClient: mock.server.Client(), Store: store, Sleep: func(context.Context, time.Duration) error { return nil }}
			opts := LoginOptions{Server: mock.server.URL, DeferOrganization: true, ExpectedPrincipalID: "other"}
			old := StoredCredential{Server: opts.Server, AccessToken: "old", RefreshToken: "older", PrincipalID: "acct_alice"}
			switch tc.failure {
			case "organization":
				opts.ExpectedPrincipalID, opts.Org = "", "missing"
			case "access only":
				mock.activeRef = ""
			case "shared access":
				old.AccessToken = mock.activeAccess
			case "shared refresh":
				old.RefreshToken = mock.activeRef
			case "failed save", "partial save":
				opts.ExpectedPrincipalID = ""
				client.Store = failingStore{Store: store, partial: tc.failure == "partial save"}
			case "failed cleanup":
				mock.server.Config.Handler.(*http.ServeMux).HandleFunc("POST /oauth/revoke/", func(w http.ResponseWriter, r *http.Request) {
					mock.mu.Lock()
					mock.revoked = append(mock.revoked, r.FormValue("token"))
					mock.mu.Unlock()
					http.Error(w, "private provider failure", http.StatusServiceUnavailable)
				})
			}
			if err := store.Save(old); err != nil {
				t.Fatal(err)
			}
			_, err := client.Login(t.Context(), opts, nil)
			var failure *Error
			if err == nil || !(errors.As(err, &failure) && failure.Code == tc.wantError || err.Error() == tc.wantError) {
				t.Fatal("original rejection was lost")
			}
			mock.mu.Lock()
			defer mock.mu.Unlock()
			if strings.Join(mock.revoked, ",") != tc.wantRevoke {
				t.Fatal("unexpected grant revocation")
			}
			if got, ok, err := store.Load(opts.Server); err != nil || !ok || tc.failure != "partial save" && got.AccessToken != old.AccessToken {
				t.Fatal("stored credentials lost")
			}
		})
	}
}

func TestDeviceFlowLoginRefreshStatusAndLogout(t *testing.T) {
	mockSrv := newMockDeviceServer(t)
	store := NewFileStore(t.TempDir())
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	var sleeps []time.Duration
	client := &Client{
		HTTPClient:      mockSrv.server.Client(),
		Store:           store,
		Now:             func() time.Time { return now },
		MinPollInterval: time.Millisecond,
		Sleep: func(ctx context.Context, d time.Duration) error {
			sleeps = append(sleeps, d)
			return nil
		},
	}

	var prompted DeviceAuthorization
	loginRes, err := client.Login(context.Background(), LoginOptions{
		Server: mockSrv.server.URL,
		Org:    "acme",
	}, func(auth DeviceAuthorization) {
		prompted = auth
	})
	if err != nil {
		t.Fatalf("login failed: %v", err)
	}
	if prompted.UserCode != "ABCD-EFGH" {
		t.Fatalf("unexpected user code: %q", prompted.UserCode)
	}
	if len(sleeps) != 3 || sleeps[2] <= sleeps[1] {
		t.Fatalf("expected slow_down to increase polling interval, got sleeps=%v", sleeps)
	}
	if loginRes.Email != "alice@acme.example" || loginRes.OrganizationSlug != "acme" || loginRes.OrganizationID != "org-acme-uuid" {
		t.Fatalf("unexpected login result: %+v", loginRes)
	}
	loginJSON, _ := json.Marshal(loginRes)
	if strings.Contains(string(loginJSON), "access-token") || strings.Contains(string(loginJSON), "refresh-token") {
		t.Fatalf("login JSON leaked secret tokens: %s", loginJSON)
	}

	// Advance clock past access token expiry and verify automatic refresh rotation.
	now = now.Add(15 * time.Minute)
	active, err := client.EnsureToken(context.Background(), mockSrv.server.URL)
	if err != nil {
		t.Fatalf("EnsureToken refresh failed: %v", err)
	}
	if !active.Refreshed || active.AccessToken != "access-token-rotated" {
		t.Fatalf("expected rotated token, got %+v", active)
	}

	// Status reports active identity without leaking secrets.
	status, err := client.Status(context.Background(), StatusOptions{Server: mockSrv.server.URL})
	if err != nil {
		t.Fatalf("status failed: %v", err)
	}
	if !status.Authenticated || status.Email != "alice@acme.example" || status.OrganizationSlug != "acme" {
		t.Fatalf("unexpected status: %+v", status)
	}
	statusJSON, _ := json.Marshal(status)
	if strings.Contains(string(statusJSON), "access-token") || strings.Contains(string(statusJSON), "refresh-token") {
		t.Fatalf("status JSON leaked secret tokens: %s", statusJSON)
	}

	// Logout revokes server-side and deletes stored credentials.
	logout, err := client.Logout(context.Background(), LogoutOptions{Server: mockSrv.server.URL})
	if err != nil {
		t.Fatalf("logout failed: %v", err)
	}
	if !logout.LoggedOut || !logout.ServerRevoked || !logout.HadCredentials {
		t.Fatalf("unexpected logout result: %+v", logout)
	}
	if len(mockSrv.revoked) != 1 || mockSrv.revoked[0] != "refresh-token-rotated" {
		t.Fatalf("expected server-side refresh token revocation, got %v", mockSrv.revoked)
	}

	// After logout, status reports logged_out cleanly.
	afterStatus, err := client.Status(context.Background(), StatusOptions{Server: mockSrv.server.URL})
	if err != nil {
		t.Fatalf("status after logout failed: %v", err)
	}
	if afterStatus.Authenticated || afterStatus.State != "logged_out" {
		t.Fatalf("expected logged_out, got %+v", afterStatus)
	}
}

func TestRevokedGrantReportsActionableErrorAndEnvTokenWorks(t *testing.T) {
	mockSrv := newMockDeviceServer(t)
	store := NewFileStore(t.TempDir())
	client := &Client{
		HTTPClient:      mockSrv.server.Client(),
		Store:           store,
		MinPollInterval: time.Millisecond,
		Sleep:           func(context.Context, time.Duration) error { return nil },
	}

	if _, err := client.Login(context.Background(), LoginOptions{Server: mockSrv.server.URL}, nil); err != nil {
		t.Fatal(err)
	}
	// Simulate grant revocation on server.
	mockSrv.mu.Lock()
	mockSrv.revokedAll = true
	mockSrv.mu.Unlock()

	status, err := client.Status(context.Background(), StatusOptions{Server: mockSrv.server.URL})
	if err != nil {
		t.Fatal(err)
	}
	if status.Authenticated || status.State != "revoked" || !strings.Contains(status.Message, "factile auth login") {
		t.Fatalf("expected revoked status with login guidance, got %+v", status)
	}

	// Test FACTILE_TOKEN env var for CI/headless pipelines.
	mockSrv.mu.Lock()
	mockSrv.revokedAll = false
	mockSrv.mu.Unlock()
	t.Setenv("FACTILE_TOKEN", "access-token-1")
	t.Setenv("FACTILE_ORGANIZATION_ID", "org-acme-uuid")

	tok, err := client.EnsureToken(context.Background(), mockSrv.server.URL)
	if err != nil || tok.Source != "env" || tok.AccessToken != "access-token-1" || tok.OrganizationID != "org-acme-uuid" {
		t.Fatalf("unexpected env token: %+v err=%v", tok, err)
	}
	envStatus, err := client.Status(context.Background(), StatusOptions{Server: mockSrv.server.URL})
	if err != nil || !envStatus.Authenticated || envStatus.Source != "env" {
		t.Fatalf("unexpected env status: %+v err=%v", envStatus, err)
	}
	rawStatus, _ := json.Marshal(envStatus)
	if strings.Contains(string(rawStatus), "access-token-1") {
		t.Fatalf("FACTILE_TOKEN leaked in status JSON: %s", rawStatus)
	}
}
