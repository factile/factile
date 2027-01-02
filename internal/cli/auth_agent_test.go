package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/factile/factile/pkg/cloudauth"
)

func agentLoginFixture(t *testing.T) (*http.ServeMux, *cloudauth.Client, *int) {
	t.Helper()
	srv, _, _ := cliLoginFixture(t)
	t.Setenv("FACTILE_SERVER", srv.URL)
	t.Setenv("FACTILE_NO_BROWSER", "")
	t.Setenv("DISPLAY", ":mock")
	t.Setenv("FACTILE_TRACE_FILE", filepath.Join(t.TempDir(), "trace"))
	client, err := newCloudAuthClient()
	if err != nil {
		t.Fatal(err)
	}
	original := startAuthBrowser
	t.Cleanup(func() { startAuthBrowser = original })
	opened := 0
	startAuthBrowser = func(address, browser string) (<-chan error, error) {
		opened++
		if strings.Contains(browser, "lynx") || strings.Contains(browser, "xdg-open") || strings.Contains(browser, "sensible-browser") {
			t.Fatal("text or recursive handler reached the opener")
		}
		if !strings.HasPrefix(address, "http://127.0.0.1:") || strings.ContainsAny(address, "?#") || strings.Contains(address, "WXYZ") {
			t.Fatal("expected a private local browser handoff")
		}
		resp, err := http.Get(address)
		if err != nil {
			t.Fatal("could not open approval page")
		}
		defer resp.Body.Close()
		page, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != 200 || resp.Header.Get("Cache-Control") != "no-store" ||
			resp.Header.Get("Referrer-Policy") != "no-referrer" || strings.Count(string(page), "<a ") != 1 ||
			!strings.Contains(string(page), `href="`+srv.URL+`/oauth/device/?user_code=WXYZ-1234"`) ||
			strings.Contains(string(page), "dev-code-cli") {
			t.Fatal("browser should see just one private approval link")
		}
		return nil, nil
	}
	return srv.Config.Handler.(*http.ServeMux), client, &opened
}

func runAgentLogin(t *testing.T, ctx context.Context, wantErr string, args ...string) cloudauth.StatusResult {
	t.Helper()
	var out, stderr bytes.Buffer
	code := Run(ctx, append([]string{"auth", "login", "--agent", "--json"}, args...), nil, &out, &stderr)
	trace, err := os.ReadFile(os.Getenv("FACTILE_TRACE_FILE"))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"WXYZ", "dev-code-cli", "cli-secret", "user_code", "device_code", "/oauth/", "provider-private"} {
		if strings.Contains(out.String()+stderr.String()+string(trace), secret) {
			t.Fatal("approval details leaked into agent streams or traces")
		}
	}
	var status cloudauth.StatusResult
	if wantErr != "" {
		var envelope struct{ Error struct{ Code string } }
		if code == 0 || out.Len() != 0 || json.Unmarshal(stderr.Bytes(), &envelope) != nil || envelope.Error.Code != wantErr {
			t.Fatalf("expected safe error %s, exit code %d", wantErr, code)
		}
	} else if code != 0 || stderr.Len() != 0 || json.Unmarshal(out.Bytes(), &status) != nil || !status.Authenticated ||
		status.State != "authenticated" || status.PrincipalKind != "human" || status.Server != os.Getenv("FACTILE_SERVER") {
		t.Fatal("expected verified online account")
	}
	return status
}

func TestAgentLoginWaitsRechecksAndReuses(t *testing.T) {
	mux, client, opened := agentLoginFixture(t)
	var polls, checks atomic.Int32
	mux.HandleFunc("POST /oauth/token/", func(w http.ResponseWriter, r *http.Request) {
		if polls.Add(1) == 1 {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":"authorization_pending"}`)
			return
		}
		fmt.Fprint(w, `{"access_token":"cli-secret","expires_in":600}`)
	})
	mux.HandleFunc("GET /api/v1/auth/principal", func(w http.ResponseWriter, r *http.Request) {
		checks.Add(1)
		if r.Header.Get("Authorization") != "Bearer cli-secret" || r.Header.Get("Factile-Organization-Id") != "" {
			t.Error("membership verification must be authenticated and independent of the default")
		}
		fmt.Fprint(w, `{"kind":"human","principal_id":"user","organizations":[{"organization_id":"1","slug":"one"},{"organization_id":"2","slug":"two"}]}`)
	})
	status := runAgentLogin(t, t.Context(), "", "--principal", "user")
	if *opened != 1 || polls.Load() != 2 || checks.Load() != 2 || len(status.Organizations) != 2 || status.OrganizationID != "" {
		t.Fatal("expected one approval, two live checks and no implicit selection")
	}
	cred, _, _ := client.Store.Load(status.Server)
	cred.OrganizationID, cred.OrganizationSlug = "1", "one"
	cred.ExpiresAt = time.Now().Add(45 * time.Second)
	if err := client.Store.Save(cred); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FACTILE_NO_BROWSER", "1")
	status = runAgentLogin(t, t.Context(), "", "--org", "two")
	runAgentLogin(t, t.Context(), "organization_unavailable", "--org", "three")
	runAgentLogin(t, t.Context(), "account_mismatch", "--principal", "wrong")
	saved, _, _ := client.Store.Load(status.Server)
	if status.OrganizationID != "2" || saved.OrganizationID != "1" || *opened != 1 || polls.Load() != 2 {
		t.Fatal("existing access should be reused without changing the default")
	}
}

func TestAgentLoginLinuxTerminal(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux desktop and SSH presentation")
	}
	for _, test := range []struct {
		name, display, wayland, browser, ssh, disabled, wantErr string
	}{
		{"desktop", ":mock", "", "", "", "", ""},
		{"wayland", "", "wayland-mock", "", "", "", ""},
		{"forwarded display", "localhost:10.0", "", "", "mock", "", ""},
		{"configured browser", "", "", "/mock/private-browser", "mock", "", ""},
		{"configured fallback", "", "", "lynx:xdg-open:/usr/bin/sensible-browser:/mock/private-browser %s", "mock", "", ""},
		{"sensible browser", "", "", "sensible-browser", "mock", "", "private_ui_unavailable"},
		{"sensible browser path", "", "", "/usr/bin/sensible-browser %s", "mock", "", "private_ui_unavailable"},
		{"text browser", "", "", "/usr/bin/lynx %s", "mock", "", "private_ui_unavailable"},
		{"text alternatives", "", "", "www-browser:links2:elinks:links:w3m", "mock", "", "private_ui_unavailable"},
		{"recursive opener", "", "", "/usr/bin/xdg-open", "mock", "", "private_ui_unavailable"},
		{"headless", "", "", "", "", "", "private_ui_unavailable"},
		{"SSH terminal alone", "", "", "", "mock", "", "private_ui_unavailable"},
		{"disabled", ":mock", "", "/mock/private-browser", "mock", "1", "private_ui_unavailable"},
	} {
		t.Run(test.name, func(t *testing.T) {
			mux, _, opened := agentLoginFixture(t)
			t.Setenv("DISPLAY", test.display)
			t.Setenv("WAYLAND_DISPLAY", test.wayland)
			t.Setenv("BROWSER", test.browser)
			t.Setenv("SSH_TTY", test.ssh)
			t.Setenv("FACTILE_NO_BROWSER", test.disabled)
			if test.wantErr != "" {
				mux.HandleFunc("GET /api/v1/auth/cli-config", func(w http.ResponseWriter, r *http.Request) {
					t.Error("device login started without a private browser")
				})
			}
			runAgentLogin(t, t.Context(), test.wantErr, "--org", "acme")
			if test.wantErr != "" {
				if *opened != 0 {
					t.Fatal("unexpected opener")
				}
				return
			}
			t.Setenv("DISPLAY", "")
			t.Setenv("WAYLAND_DISPLAY", "")
			t.Setenv("BROWSER", "")
			runAgentLogin(t, t.Context(), "", "--org", "acme")
			if *opened != 1 {
				t.Fatal("a signed-in headless session should not need another browser")
			}
		})
	}
}

func TestAgentLoginOpenerFailure(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("uses xdg-open")
	}
	mux, _, _ := agentLoginFixture(t)
	mux.HandleFunc("POST /oauth/token/", func(w http.ResponseWriter, r *http.Request) {
		t.Error("polled after opener failure")
	})
	dir := t.TempDir()
	script := "#!/bin/sh\necho provider-private\necho provider-private >&2\nexit 4\n"
	if err := os.WriteFile(filepath.Join(dir, "xdg-open"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	startAuthBrowser = cloudauth.StartBrowser
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	runAgentLogin(t, ctx, "private_ui_unavailable")
}

func TestAgentLoginRequiresSlugBeforeDiscovery(t *testing.T) {
	mux, _, opened := agentLoginFixture(t)
	mux.HandleFunc("GET /api/v1/auth/cli-config", func(w http.ResponseWriter, r *http.Request) {
		t.Error("invalid slug reached discovery")
	})
	for _, value := range []string{"Senseware", "some name", "", "-dash", "dash-", "a/b", strings.Repeat("a", 101)} {
		runAgentLogin(t, t.Context(), "validation_failed", "--org", value)
	}
	if *opened != 0 {
		t.Fatal("invalid slug reached the browser")
	}
}

func TestAgentLoginRecovery(t *testing.T) {
	for _, state := range []string{"expired", "revoked"} {
		t.Run(state, func(t *testing.T) {
			_, client, opened := agentLoginFixture(t)
			server := os.Getenv("FACTILE_SERVER")
			old := cloudauth.StoredCredential{Server: server, PrincipalID: "acct_cli_user", AccessToken: "rejected", OrganizationID: "old"}
			if state == "expired" {
				old.ExpiresAt = time.Now().Add(-time.Hour)
			}
			if err := client.Store.Save(old); err != nil {
				t.Fatal(err)
			}
			if status, err := client.Status(t.Context(), cloudauth.StatusOptions{}); err != nil || status.State != state {
				t.Fatalf("expected %s", state)
			}
			status := runAgentLogin(t, t.Context(), "", "--org", "acme")
			cred, _, _ := client.Store.Load(server)
			if *opened != 1 || status.OrganizationSlug != "acme" || cred.OrganizationID != "old" {
				t.Fatal("new session did not preserve saved organization")
			}
		})
	}
}

func TestAgentLoginEnvironmentPin(t *testing.T) {
	mux, _, opened := agentLoginFixture(t)
	t.Setenv("FACTILE_TOKEN", "cli-secret")
	mux.HandleFunc("GET /api/v1/auth/principal", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer cli-secret" {
			t.Error("unexpected session")
		}
		id := r.Header.Get("Factile-Organization-Id")
		if id == "" || id == "invalid" {
			id = "1" // A provider default must not replace or create a pin.
		}
		fmt.Fprintf(w, `{"kind":"human","principal_id":"user","organization_id":%q,"organizations":[{"organization_id":"1","slug":"one"},{"organization_id":"2","slug":"second","name":"Senseware"}]}`, id)
	})
	t.Setenv("FACTILE_ORGANIZATION_ID", "")
	if status := runAgentLogin(t, t.Context(), ""); status.OrganizationID != "" || len(status.Organizations) != 2 || status.Organizations[1].Name != "Senseware" {
		t.Fatal("display names and slugs must remain available for a choice")
	}
	t.Setenv("FACTILE_ORGANIZATION_ID", "2")
	for _, args := range [][]string{nil, {"--org", "second"}} {
		status := runAgentLogin(t, t.Context(), "", args...)
		if status.OrganizationID != "2" || status.OrganizationSlug != "second" || status.OrganizationName != "Senseware" {
			t.Fatal("the environment pin must remain visible")
		}
	}
	runAgentLogin(t, t.Context(), "organization_unavailable", "--org", "one")
	for _, invalid := range []string{"invalid", "unknown"} {
		t.Setenv("FACTILE_ORGANIZATION_ID", invalid)
		runAgentLogin(t, t.Context(), "organization_unavailable")
	}
	if *opened != 0 {
		t.Fatal("environment authentication should never start device login")
	}
}

func TestAgentLoginStructuredServiceErrors(t *testing.T) {
	for _, test := range []struct {
		code, path    string
		status, opens int
	}{
		{"cli_auth_unavailable", "/api/v1/auth/cli-config", http.StatusServiceUnavailable, 0},
		{"authentication_unavailable", "/api/v1/auth/principal", http.StatusServiceUnavailable, 1},
		{"rate_limited", "/api/v1/auth/principal", http.StatusTooManyRequests, 1},
	} {
		t.Run(test.code, func(t *testing.T) {
			mux, client, opened := agentLoginFixture(t)
			var calls atomic.Int32
			mux.HandleFunc("GET "+test.path, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.WriteHeader(test.status)
				fmt.Fprintf(w, `{"error":{"code":%q,"message":"provider-private","details":{"value":"cli-secret"}}}`, test.code)
			})
			runAgentLogin(t, t.Context(), "unreachable")
			_, saved, err := client.Store.Load(os.Getenv("FACTILE_SERVER"))
			if calls.Load() != 1 || *opened != test.opens || err != nil || saved {
				t.Fatal("service error retried, opened an unexpected prompt or stored a session")
			}
		})
	}
}

func TestAgentLoginDoesNotRetryOrEchoFailures(t *testing.T) {
	for _, test := range []struct{ failure, want string }{
		{"access_denied", "auth_denied"}, {"expired_token", "auth_expired"}, {"cancel", "auth_cancelled"},
		{"wrong", "account_mismatch"}, {"missing", "organization_unavailable"}, {"offline", "unreachable"},
		{"no_browser", "private_ui_unavailable"}, {"open_failed", "private_ui_unavailable"},
		{"bad_link", "unreachable"}, {"no_link", "private_ui_unavailable"}, {"env", "revoked"},
		{"changed", "account_mismatch"}, {"machine", "account_mismatch"}, {"malformed", "auth_failed"},
		{"service", "unreachable"}, {"denied_principal", "organization_unavailable"},
	} {
		t.Run(test.failure, func(t *testing.T) {
			mux, client, opened := agentLoginFixture(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var args []string
			switch test.failure {
			case "service":
				mux.HandleFunc("POST /oauth/token/", func(w http.ResponseWriter, r *http.Request) {
					http.Error(w, "provider-private", http.StatusServiceUnavailable)
				})
			case "denied_principal":
				t.Setenv("FACTILE_TOKEN", "provider-private")
				mux.HandleFunc("GET /api/v1/auth/principal", func(w http.ResponseWriter, r *http.Request) {
					http.Error(w, "provider-private", http.StatusForbidden)
				})
				status := runCLIJSON[cloudauth.StatusResult](t, "auth", "status", "--json")
				if status.Authenticated || status.State != "permission_denied" || strings.Contains(status.Message, "provider-private") {
					t.Fatal("account status should distinguish a denied check without echoing a server response")
				}
			case "access_denied", "expired_token", "malformed":
				mux.HandleFunc("POST /oauth/token/", func(w http.ResponseWriter, r *http.Request) {
					w.WriteHeader(http.StatusBadRequest)
					fmt.Fprintf(w, `{"error":%q,"error_description":"provider-private WXYZ"}`, test.failure)
				})
			case "cancel":
				startAuthBrowser = func(string, string) (<-chan error, error) { cancel(); return nil, nil }
			case "wrong":
				args = []string{"--principal", "other"}
			case "missing":
				args = []string{"--org", "not-a-member"}
			case "changed", "machine":
				var calls atomic.Int32
				mux.HandleFunc("GET /api/v1/auth/principal", func(w http.ResponseWriter, r *http.Request) {
					kind := "human"
					if test.failure == "machine" {
						kind = "system"
					}
					fmt.Fprintf(w, `{"kind":%q,"principal_id":"user%d","organizations":[{"organization_id":"1","slug":"one"}]}`, kind, calls.Add(1))
				})
			case "offline":
				t.Setenv("FACTILE_SERVER", "http://127.0.0.1:1")
			case "env":
				t.Setenv("FACTILE_TOKEN", "provider-private")
			case "no_browser":
				t.Setenv("FACTILE_NO_BROWSER", "1")
			case "open_failed":
				startAuthBrowser = func(string, string) (<-chan error, error) { return nil, errors.New("provider-private") }
			case "bad_link", "no_link":
				mux.HandleFunc("POST /oauth/device/authorization/", func(w http.ResponseWriter, r *http.Request) {
					link := ""
					if test.failure == "bad_link" {
						link = "https://bad%host/provider-private"
					}
					fmt.Fprintf(w, `{"device_code":"dev-code-cli","user_code":"WXYZ","verification_uri":"https://example.com","verification_uri_complete":%q}`, link)
				})
			}
			runAgentLogin(t, ctx, test.want, args...)
			_, saved, err := client.Store.Load(os.Getenv("FACTILE_SERVER"))
			if err != nil || *opened > 1 || (test.failure != "changed" && saved) {
				t.Fatal("unexpected sign-in retry or stored session")
			}
		})
	}
}
