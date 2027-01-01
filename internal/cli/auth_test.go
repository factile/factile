package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/factile/factile/pkg/cloudauth"
)

func TestAuthHelpDoesNotRequireWorkspace(t *testing.T) {
	missing := t.TempDir() + "/no-workspace"
	for _, args := range [][]string{
		{"--workspace", missing, "auth", "--help"},
		{"--workspace", missing, "help", "auth"},
		{"--workspace", missing, "auth", "login", "--help"},
		{"--workspace", missing, "auth", "status", "--help"},
		{"--workspace", missing, "auth", "logout", "--help"},
	} {
		var out, errOut bytes.Buffer
		code := Run(context.Background(), args, nil, &out, &errOut)
		if code != 0 || errOut.Len() != 0 || out.Len() == 0 {
			t.Fatalf("%v: exit=%d out=%q err=%q", args, code, out.String(), errOut.String())
		}
	}
}

func cliLoginFixture(t *testing.T) (*httptest.Server, string, string) {
	t.Helper()
	const secretAccess = "cli-secret-access-token-xyz"
	const secretRefresh = "cli-secret-refresh-token-xyz"

	var srv *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/auth/cli-config", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                            srv.URL,
			"resource":                          srv.URL + "/api",
			"client_id":                         "cli-client-1",
			"scopes":                            []string{"factile.publish", "factile.read", "offline_access", "senseid.self.read"},
			"authorization_server_metadata_url": srv.URL + "/.well-known/oauth-authorization-server",
		})
	})
	mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                        srv.URL,
			"device_authorization_endpoint": srv.URL + "/oauth/device/authorization/",
			"token_endpoint":                srv.URL + "/oauth/token/",
			"revocation_endpoint":           srv.URL + "/oauth/revoke/",
		})
	})
	mux.HandleFunc("/oauth/device/authorization/", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"device_code":               "dev-code-cli",
			"user_code":                 "WXYZ-1234",
			"verification_uri":          srv.URL + "/oauth/device/",
			"verification_uri_complete": srv.URL + "/oauth/device/?user_code=WXYZ-1234",
			"expires_in":                600,
			"interval":                  1,
		})
	})
	mux.HandleFunc("/oauth/token/", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  secretAccess,
			"refresh_token": secretRefresh,
			"token_type":    "Bearer",
			"expires_in":    600,
			"scope":         "factile.publish factile.read offline_access senseid.self.read",
		})
	})
	mux.HandleFunc("/oauth/revoke/", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/api/v1/auth/principal", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secretAccess {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "auth_required", "message": "Authentication required."}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"kind":          "human",
			"principal_id":  "acct_cli_user",
			"primary_email": "dev@acme.example",
			"display_name":  "Dev User",
			"organizations": []map[string]any{
				{"organization_id": "org-1", "slug": "acme", "name": "Acme", "level": "owner", "is_personal": false},
			},
		})
	})
	mux.HandleFunc("/api/v1/catalog/projects/forecast", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secretAccess || r.Header.Get("Factile-Organization-Id") != "org-1" {
			w.WriteHeader(403)
			return
		}
		w.Write([]byte(`{"organization_slug":"acme","project":{"project_id":"project_1","slug":"forecast"},"complete":true,"issues":[],"sources":[]}`))
	})
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	cfgDir := t.TempDir()
	origFactory := newCloudAuthClient
	t.Cleanup(func() { newCloudAuthClient = origFactory })
	newCloudAuthClient = func() (*cloudauth.Client, error) {
		return &cloudauth.Client{
			HTTPClient:      srv.Client(),
			Store:           cloudauth.NewFileStore(cfgDir),
			MinPollInterval: time.Millisecond,
			Sleep:           func(context.Context, time.Duration) error { return nil },
		}, nil
	}
	t.Setenv("FACTILE_TOKEN", "")
	t.Setenv("FACTILE_NO_BROWSER", "1")

	return srv, secretAccess, secretRefresh
}

func TestConnectDeviceLoginAndReuse(t *testing.T) {
	srv, access, refresh := cliLoginFixture(t)
	dir := t.TempDir()
	t.Setenv("FACTILE_CONFIG_DIR", t.TempDir())
	t.Setenv("FACTILE_SERVER", srv.URL)
	var stdout, stderr bytes.Buffer
	code := Run(t.Context(), []string{"connect", "acme/forecast", "--no-browser", "--workspace", dir, "--json"}, nil, &stdout, &stderr)
	if code != 0 || !strings.Contains(stderr.String(), "WXYZ-1234") || !json.Valid(stdout.Bytes()) {
		t.Fatalf("login exit=%d %s %s", code, stdout.String(), stderr.String())
	}
	for _, secret := range []string{access, refresh} {
		if strings.Contains(stdout.String()+stderr.String(), secret) {
			t.Fatal("credential leaked in connect output")
		}
	}
	runCLIJSON[map[string]any](t, "--workspace", dir, "connect", "--json")
}

func TestCLIAuthLoginStatusLogoutNoSecretLeakage(t *testing.T) {
	srv, secretAccess, secretRefresh := cliLoginFixture(t)
	// Login with --json: verification prompt goes to stderr, clean JSON goes to stdout, zero secrets anywhere.
	var loginOut, loginErr bytes.Buffer
	if code := Run(context.Background(), []string{"auth", "login", "--server", srv.URL, "--org", "acme", "--no-browser", "--json"}, nil, &loginOut, &loginErr); code != 0 {
		t.Fatalf("auth login exit=%d stderr=%s", code, loginErr.String())
	}
	if !strings.Contains(loginErr.String(), "WXYZ-1234") {
		t.Fatalf("expected user code prompt on stderr, got: %s", loginErr.String())
	}
	if strings.Contains(loginOut.String(), secretAccess) || strings.Contains(loginOut.String(), secretRefresh) ||
		strings.Contains(loginErr.String(), secretAccess) || strings.Contains(loginErr.String(), secretRefresh) {
		t.Fatal("auth login leaked secret tokens to output")
	}
	var loginRes cloudauth.LoginResult
	if err := json.Unmarshal(loginOut.Bytes(), &loginRes); err != nil {
		t.Fatalf("invalid login JSON: %v (%s)", err, loginOut.String())
	}
	if loginRes.Email != "dev@acme.example" || loginRes.OrganizationSlug != "acme" {
		t.Fatalf("unexpected login result: %+v", loginRes)
	}

	// Status with --json reports authenticated identity without leaking secrets.
	var statusOut, statusErr bytes.Buffer
	if code := Run(context.Background(), []string{"auth", "status", "--server", srv.URL, "--json"}, nil, &statusOut, &statusErr); code != 0 {
		t.Fatalf("auth status exit=%d stderr=%s", code, statusErr.String())
	}
	if strings.Contains(statusOut.String(), secretAccess) || strings.Contains(statusOut.String(), secretRefresh) {
		t.Fatal("auth status leaked secret tokens")
	}
	var statusRes cloudauth.StatusResult
	if err := json.Unmarshal(statusOut.Bytes(), &statusRes); err != nil {
		t.Fatalf("invalid status JSON: %v", err)
	}
	if !statusRes.Authenticated || statusRes.Email != "dev@acme.example" || statusRes.OrganizationSlug != "acme" {
		t.Fatalf("unexpected status result: %+v", statusRes)
	}

	// Logout with --json revokes server-side and deletes local credentials.
	var logoutOut, logoutErr bytes.Buffer
	if code := Run(context.Background(), []string{"auth", "logout", "--server", srv.URL, "--json"}, nil, &logoutOut, &logoutErr); code != 0 {
		t.Fatalf("auth logout exit=%d stderr=%s", code, logoutErr.String())
	}
	var logoutRes cloudauth.LogoutResult
	if err := json.Unmarshal(logoutOut.Bytes(), &logoutRes); err != nil {
		t.Fatalf("invalid logout JSON: %v", err)
	}
	if !logoutRes.LoggedOut || !logoutRes.ServerRevoked {
		t.Fatalf("unexpected logout result: %+v", logoutRes)
	}
}
