package cli

import (
	"bytes"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	clirender "github.com/factile/factile/internal/cli/render"
	"github.com/factile/factile/pkg/cloudauth"
	"github.com/factile/factile/pkg/factile"
)

func TestSetupCodexOutsideWorkspace(t *testing.T) {
	home, checkout := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CODEX_HOME", filepath.Join(home, ".custom-codex"))
	t.Chdir(checkout)
	original := newCloudAuthClient
	t.Cleanup(func() { newCloudAuthClient = original })
	newCloudAuthClient = func() (*cloudauth.Client, error) {
		t.Fatal("noninteractive setup touched Cloud credentials")
		return nil, nil
	}

	t.Setenv("FACTILE_TOKEN", "synthetic-environment-token")
	var envOutput bytes.Buffer
	if msg, ok := setupCloud(t.Context(), &envOutput, clirender.Styles{}); ok || !strings.Contains(msg, "FACTILE_TOKEN") || strings.Contains(msg, "synthetic") || envOutput.Len() != 0 {
		t.Fatal("setup should leave environment authentication alone")
	}
	t.Setenv("FACTILE_TOKEN", "")
	for _, args := range [][]string{{"--help"}, {"help", "setup"}, {"setup", "codex", "--help"}} {
		var out bytes.Buffer
		code := Run(t.Context(), args, nil, &out, &out)
		if code != 0 || !strings.Contains(out.String(), "factile setup codex") {
			t.Fatalf("help %v: %d %s", args, code, &out)
		}
	}
	for _, args := range [][]string{{"setup", "codex", "--help"}, {"auth", "login", "--help"}} {
		var out bytes.Buffer
		if Run(t.Context(), args, nil, &out, &out) != 0 {
			t.Fatalf("help failed for %v", args)
		}
		for _, phrase := range []string{"factile auth login --agent --json", "xdg-open", "SSH", "private terminal"} {
			if !strings.Contains(out.String(), phrase) {
				t.Errorf("%v missing terminal guidance for %q", args, phrase)
			}
		}
	}
	assertCLIJSONError(t, 2, factile.ErrInvalidPath, "factile setup codex", "setup", "codex", "--bogus", "--json")
	for _, extra := range [][]string{nil, {"--json"}, {"--quiet"}} {
		var out bytes.Buffer
		args := append([]string{"setup", "codex", "--sign-in-only"}, extra...)
		if Run(t.Context(), args, nil, &out, &out) == 0 || !strings.Contains(out.String(), "private terminal") {
			t.Fatal("sign-in only must reject captured streams")
		}
	}
	missing := runCLIJSON[setupResult](t, "setup", "codex", "--check", "--json")
	if missing.Ready || len(missing.Files) == 0 || missing.Files[0].Action != "missing" || !strings.Contains(missing.Next, "installation was requested") {
		t.Fatal("missing onboarding skill was not distinguished from installation")
	}
	if _, err := os.Stat(filepath.Join(home, ".agents")); !os.IsNotExist(err) {
		t.Fatal("help or invalid options installed a skill")
	}

	for _, file := range []string{"factile.toml", "factile.project.toml", "AGENTS.md", ".codex/config.toml", ".agents/skills/factile/SKILL.md"} {
		writeCLITestFile(t, filepath.Join(checkout, file), "leave unchanged")
	}
	root := filepath.Join(home, ".agents", "skills", "factile-onboard")
	sentinels := []string{
		filepath.Join(home, ".agents", "skills", "factile", "SKILL.md"),
		filepath.Join(home, ".custom-codex", "config.toml"),
		filepath.Join(home, ".custom-codex", "skills", "factile", "SKILL.md"),
		filepath.Join(root, "notes.txt"),
	}
	for _, path := range sentinels {
		writeCLITestFile(t, path, "leave unchanged")
	}
	for _, action := range []string{"created", "unchanged"} {
		result := runCLIJSON[setupResult](t, "setup", "codex", "--json")
		if !result.Ready || result.SkillPath != filepath.Join(root, "SKILL.md") || result.Cloud != "not_checked" || len(result.Files) < 3 ||
			!strings.Contains(result.Next, "factile auth login --agent --json") {
			t.Fatalf("bad receipt: %+v", result)
		}
		for _, file := range result.Files {
			if file.Action != action {
				t.Fatalf("wanted %s, got %+v", action, file)
			}
		}
	}
	verified := runCLIJSON[setupResult](t, "setup", "codex", "--check", "--json")
	if !verified.Ready || verified.SkillPath != missing.SkillPath {
		t.Fatal("setup check did not find the installed skill")
	}
	guidance, err := os.ReadFile(verified.SkillPath)
	if err != nil || !bytes.Contains(guidance, []byte("factile auth login --agent --json")) ||
		bytes.Contains(guidance, []byte("Never run device login in an agent session")) {
		t.Fatal("installed skill needs the private sign-in procedure")
	}
	for _, args := range [][]string{{"setup", "codex"}, {"setup", "codex", "--offline"}, {"setup", "codex", "--quiet"}} {
		var out, stderr bytes.Buffer
		in := strings.NewReader("yes\n")
		if code := Run(t.Context(), args, in, &out, &stderr); code != 0 || stderr.Len() != 0 || in.Len() != 4 {
			t.Fatalf("setup %v: %d %s %s", args, code, &out, &stderr)
		}
		if args[len(args)-1] == "--quiet" && out.Len() != 0 {
			t.Fatal("quiet setup wrote output")
		}
		if args[len(args)-1] != "--quiet" && (!strings.Contains(out.String(), "Get me started with this project.") || strings.Contains(out.String(), "Onboard this project") || strings.Contains(out.String(), "SKILL.md")) {
			t.Fatalf("expected only the connected project prompt: %s", &out)
		}
	}
	for _, path := range sentinels {
		if got, err := os.ReadFile(path); err != nil || string(got) != "leave unchanged" {
			t.Fatalf("unrelated user file changed: %s", path)
		}
	}
	count := 0
	err = filepath.WalkDir(checkout, func(path string, entry os.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			count++
			if got, err := os.ReadFile(path); err != nil || string(got) != "leave unchanged" {
				t.Errorf("unexpected checkout file: %s", path)
			}
		}
		return err
	})
	if err != nil || count != 5 {
		t.Fatalf("checkout changed: %d files, %v", count, err)
	}
	writeCLITestFile(t, verified.SkillPath, "local edits")
	for _, args := range [][]string{{"setup", "codex", "--check", "--json"}, {"setup", "codex", "--json"}} {
		assertCLIJSONError(t, 2, factile.ErrInvalidPath, "manual review", args...)
	}
	if data, err := os.ReadFile(verified.SkillPath); err != nil || string(data) != "local edits" {
		t.Fatal("edited skill was overwritten")
	}
}

func TestSetupCodexReceipt(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("TERM", "xterm-256color")
	t.Chdir(t.TempDir())
	for _, test := range []struct {
		mode, noColor string
		styled        bool
	}{
		{"auto", "", false},
		{"always", "", true},
		{"never", "", false},
		{"always", "1", false},
	} {
		t.Setenv("NO_COLOR", test.noColor)
		var out bytes.Buffer
		if code := Run(t.Context(), []string{"setup", "codex", "--offline", "--color", test.mode}, nil, &out, &out); code != 0 {
			t.Fatalf("setup failed: %s", &out)
		}
		if test.styled {
			if !strings.Contains(out.String(), "\x1b[") || !strings.Contains(out.String(), "Onboard this project to Factile.") {
				t.Fatalf("missing highlighted prompt: %q", &out)
			}
		} else if out.String() != "✓ Factile is ready for Codex\n\nOpen Codex in your project and say\n  “Onboard this project to Factile.”\n" {
			t.Fatalf("unexpected plain output: %q", &out)
		}
	}
}

func TestSetupCodexPrivateTerminalKeepsCustomizedSkill(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux private terminal")
	}
	terminal, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		t.Skip("no pseudo-terminal")
	}
	defer terminal.Close()
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := filepath.Join(home, ".agents", "skills", "factile-onboard")
	path := filepath.Join(root, "SKILL.md")
	writeCLITestFile(t, path, "custom")
	_, client, opened := agentLoginFixture(t)
	if err := client.Store.Save(cloudauth.StoredCredential{Server: "https://primary.example", PrincipalID: "primary"}); err != nil {
		t.Fatal(err)
	}
	if code := Run(t.Context(), []string{"setup", "codex", "--sign-in-only"}, terminal, terminal, terminal); code != 0 {
		t.Fatalf("private sign-in failed with exit code %d", code)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "custom" {
		t.Fatal("sign-in changed the customized skill")
	}
	if files, err := os.ReadDir(root); err != nil || len(files) != 1 {
		t.Fatal("sign-in installed skill files")
	}
	t.Setenv("FACTILE_NO_BROWSER", "1")
	runAgentLogin(t, t.Context(), "", "--org", "acme")
	if server, err := client.Store.DefaultServer(); err != nil || server != "https://primary.example" || *opened != 0 {
		t.Fatal("private sign-in changed the default server or required a browser")
	}
	t.Setenv("FACTILE_SERVER", "http://127.0.0.1:1")
	if code := Run(t.Context(), []string{"setup", "codex", "--sign-in-only"}, terminal, terminal, terminal); code == 0 {
		t.Fatal("sign-in-only reported success without access")
	}
}

func TestSetupCloudAccountRecovery(t *testing.T) {
	for _, id := range []string{"", "other"} {
		t.Run("stored-"+id, func(t *testing.T) {
			_, client, opened := agentLoginFixture(t)
			server := os.Getenv("FACTILE_SERVER")
			cred := cloudauth.StoredCredential{Server: server, PrincipalID: id, AccessToken: "expired", ExpiresAt: time.Now().Add(-time.Hour)}
			if err := client.Store.Save(cred); err != nil {
				t.Fatal(err)
			}
			var terminal bytes.Buffer
			msg, ok := setupCloud(t.Context(), &terminal, clirender.Styles{})
			if ok || !strings.Contains(msg, "factile auth status") || !strings.Contains(msg, "factile auth login") || strings.Contains(msg, "WXYZ") {
				t.Fatal("missing safe account recovery instructions")
			}
			runAgentLogin(t, t.Context(), "account_mismatch")
			if id == "" && (terminal.Len() != 0 || *opened != 0) {
				t.Fatal("missing stored identity should stop before the device prompt")
			}
			if saved, ok, err := client.Store.Load(server); err != nil || !ok || saved.PrincipalID != id || saved.AccessToken != cred.AccessToken {
				t.Fatal("credential replaced or removed on account mismatch")
			}
		})
	}
}

func TestSetupCloudShowsOneLinkAndReusesSession(t *testing.T) {
	srv, access, refresh := cliLoginFixture(t)
	t.Setenv("FACTILE_SERVER", srv.URL)
	mux := srv.Config.Handler.(*http.ServeMux)
	mux.HandleFunc("GET /api/v1/auth/principal", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"kind":"human","principal_id":"user","organizations":[{"organization_id":"1","slug":"one"},{"organization_id":"2","slug":"two"}]}`)
	})
	var prompt bytes.Buffer
	msg, ok := setupCloud(t.Context(), &prompt, clirender.NewStyles(true))
	if !ok || !strings.Contains(msg, "Signed in") || strings.Contains(msg, "WXYZ-1234") {
		t.Fatal(msg)
	}
	if !strings.Contains(prompt.String(), srv.URL+"/oauth/device/?user_code=WXYZ-1234") || strings.Count(prompt.String(), "WXYZ-1234") != 1 ||
		!strings.Contains(prompt.String(), "Ctrl+C to skip") || strings.Contains(prompt.String(), "[y/N]") {
		t.Fatalf("expected one direct sign-in link: %q", &prompt)
	}
	for _, secret := range []string{access, refresh, "dev-code-cli"} {
		if strings.Contains(msg+prompt.String(), secret) {
			t.Fatal("login exposed a credential")
		}
	}
	status := runCLIJSON[cloudauth.StatusResult](t, "auth", "status", "--json")
	if !status.Authenticated || status.OrganizationID != "" || len(status.Organizations) != 2 {
		t.Fatal("setup should defer selection when multiple organizations are available")
	}
	t.Setenv("FACTILE_SERVER", "") // Use the server saved by login.
	prompt.Reset()
	if msg, ok := setupCloud(t.Context(), &prompt, clirender.Styles{}); !ok || !strings.Contains(msg, "Signed in") || prompt.Len() != 0 {
		t.Fatal("setup prompted a signed-in user")
	}
	srv.Close()
	if msg, ok := setupCloud(t.Context(), &prompt, clirender.Styles{}); ok || !strings.Contains(msg, "locally") || prompt.Len() != 0 {
		t.Fatal("unreachable server triggered reauthentication")
	}
}

func TestOnboardingAgentConnectNeverStartsSignIn(t *testing.T) {
	srv, _, _ := cliLoginFixture(t)
	t.Setenv("FACTILE_SERVER", srv.URL)
	t.Chdir(t.TempDir())
	var out, stderr bytes.Buffer
	code := Run(t.Context(), []string{"--workspace", ".", "connect", "acme/forecast", "--quiet", "--json", "--no-browser"}, nil, &out, &stderr)
	if code == 0 || out.Len() != 0 || !strings.Contains(stderr.String(), "auth_required") || strings.Contains(stderr.String(), "WXYZ-1234") {
		t.Fatal("expired agent session should stop for private sign-in")
	}
}

func TestSetupCloudManualCodeAndDenial(t *testing.T) {
	srv, _, _ := cliLoginFixture(t)
	t.Setenv("FACTILE_SERVER", srv.URL)
	mux := srv.Config.Handler.(*http.ServeMux)
	mux.HandleFunc("POST /oauth/device/authorization/", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"device_code":"private","user_code":"MANUAL","verification_uri":"%s/approve"}`, srv.URL)
	})
	mux.HandleFunc("POST /oauth/token/", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"error":"access_denied"}`)
	})
	var prompt bytes.Buffer
	msg, ok := setupCloud(t.Context(), &prompt, clirender.Styles{})
	if ok || !strings.Contains(msg, "denied") || !strings.Contains(msg, "locally") || !strings.Contains(prompt.String(), srv.URL+"/approve\n  Enter code MANUAL") {
		t.Fatal("expected one sign-in attempt and a local fallback")
	}
}
