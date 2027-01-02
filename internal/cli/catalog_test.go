package cli

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/factile/factile/pkg/cloudauth"
)

const emptyCatalog = `{"organization_slug":"acme","projects":[],"knowledge_bases":[],"defaults":[]}`

func catalogFixture(t *testing.T, status int, body string) {
	t.Helper()
	t.Chdir(t.TempDir())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.RequestURI != "/api/v1/catalog/projects" ||
			r.Header.Get("Authorization") != "Bearer "+projectToken || r.Header.Get("Factile-Organization-Id") != "org-1" {
			t.Errorf("unexpected catalog request %s %s", r.Method, r.RequestURI)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}))
	t.Cleanup(server.Close)
	t.Setenv("FACTILE_SERVER", server.URL)
	t.Setenv("FACTILE_CONFIG_DIR", t.TempDir())
	t.Setenv("FACTILE_TOKEN", projectToken)
	t.Setenv("FACTILE_ORGANIZATION_ID", "org-1")
}

func TestCatalogWithoutWorkspace(t *testing.T) {
	const visible = `{
		"organization_slug":"acme",
		"projects":[{"project_id":"project_1","slug":"forecast","title":"Forecast","group_ids":["team1"]},{"project_id":"project_2","slug":"reports","title":"Reports"}],
		"knowledge_bases":[{"knowledge_base_id":"kb_1","library_slug":"eng","knowledge_base_slug":"rules","title":"Rules","maintained_by":"forecast","used_by":["reports"]}],
		"defaults":[{"knowledge_base_id":"kb_1","policy":"follow","required":true},{"knowledge_base_id":"kb_1","group_id":"team1","group_name":"Design","policy":"pin","required":false}]
	}`
	const full = `{
		"organization_slug":"acme","access_token":"` + projectToken + `","can_manage":true,
		"projects":[
			{"project_id":"project_1","slug":"forecast","title":"Forecast","group_ids":["team1"],"repositories":["private"]},
			{"project_id":"project_2","slug":"reports","title":"Reports","group_ids":[]}
		],
		"knowledge_bases":[{"knowledge_base_id":"kb_1","library_slug":"eng","knowledge_base_slug":"rules","title":"Rules",
			"maintained_by":"forecast","used_by":["reports"],"links":[{"private":"source"}]}],
		"groups":[{"group_id":"team1","name":"Design"},{"group_id":"team2","name":"Unrelated"}],
		"defaults":[
			{"knowledge_base_id":"kb_1","policy":"follow","required":true,"relation":"uses","pins":{}},
			{"knowledge_base_id":"kb_1","group_id":"team1","policy":"pin","required":false,"relation":"uses","pins":{"link":"r1"}}
		]
	}`
	for _, tc := range []struct {
		name, response, want string
		lines                []string
	}{
		{"empty", emptyCatalog, emptyCatalog, []string{"Projects (0)", "Knowledge bases (0)", "Defaults (0)"}},
		{"visible", full, visible, []string{"acme/forecast", "eng/rules", `used by "reports"`, "Organization  eng/rules  follow  required", `Team "Design"  eng/rules  pin  optional`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			catalogFixture(t, 200, tc.response)
			got := runCLIJSON[map[string]any](t, "catalog", "--org", "acme", "--json")
			if !reflect.DeepEqual(got, decodeJSON[map[string]any](t, []byte(tc.want))) {
				t.Fatalf("unexpected discovery fields: %#v", got)
			}
			var out, stderr bytes.Buffer
			if code := Run(t.Context(), []string{"catalog", "--org", "acme"}, nil, &out, &stderr); code != 0 || stderr.Len() != 0 || strings.Contains(out.String(), projectToken) {
				t.Fatalf("catalog exit=%d stderr=%s", code, &stderr)
			}
			for _, line := range tc.lines {
				if !strings.Contains(out.String(), line) {
					t.Fatalf("missing %q in %s", line, &out)
				}
			}
			if entries, err := os.ReadDir("."); err != nil || len(entries) != 0 {
				t.Fatalf("catalog changed the directory: %v %v", entries, err)
			}
		})
	}
}

func TestCatalogHelpExplainsPrivateSignIn(t *testing.T) {
	var out, stderr bytes.Buffer
	if code := Run(t.Context(), []string{"catalog", "--help"}, strings.NewReader(""), &out, &stderr); code != 0 {
		t.Fatal(code, stderr.String())
	}
	for _, hint := range []string{"factile auth login --agent --org acme --json", "private_ui_unavailable", "factile setup codex --sign-in-only", "factile project setup --help"} {
		if !strings.Contains(out.String(), hint) {
			t.Fatalf("missing %q in %s", hint, out.String())
		}
	}
}

func TestCatalogFailuresAreNotEmpty(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     int
		body, code string
	}{
		{"unauthorized", 401, "", "auth_required"},
		{"denied", 403, `{"error":{"code":"permission_denied","message":"Permission denied."}}`, "permission_denied"},
		{"wrong organization", 200, strings.Replace(emptyCatalog, "acme", "elsewhere", 1), "permission_denied"},
		{"missing lists", 200, `{"organization_slug":"acme"}`, "remote_source_unavailable"},
		{"null projects", 200, strings.Replace(emptyCatalog, "[]", "null", 1), "remote_source_unavailable"},
		{"invalid project", 200, strings.Replace(emptyCatalog, "[]", `[{"slug":"forecast"}]`, 1), "remote_source_unavailable"},
		{"conflicting identity", 200, strings.Replace(emptyCatalog, "[]", `[{"slug":"forecast","project_id":"p1"},{"slug":"other","project_id":"p1"}]`, 1), "remote_source_unavailable"},
		{"unknown default", 200, strings.Replace(emptyCatalog, `"defaults":[]`, `"defaults":[{"knowledge_base_id":"hidden","policy":"follow","required":true}]`, 1), "remote_source_unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			catalogFixture(t, tc.status, tc.body)
			assertCLIJSONError(t, 6, tc.code, "", "catalog", "--org", "acme", "--json")
		})
	}
}

func TestCatalogRequiresExplicitOrganizationAndLogin(t *testing.T) {
	catalogFixture(t, 200, emptyCatalog)
	assertCLIJSONError(t, 2, "invalid_path", "--org", "catalog", "--json")
	assertCLIJSONError(t, 2, "invalid_path", "--org", "catalog", "--org", "one", "--org", "acme", "--json")
	assertCLIJSONError(t, 3, "validation_failed", "--org", "catalog", "--org", "acme/demo", "--json")
	t.Setenv("FACTILE_TOKEN", "")
	assertCLIJSONError(t, 6, "auth_required", "auth login", "catalog", "--org", "acme", "--json")
}

func TestCatalogUsesSignedInAccountForAnotherOrganization(t *testing.T) {
	t.Setenv("FACTILE_TOKEN", "")
	t.Setenv("FACTILE_SERVER", "")
	dir := t.TempDir()
	t.Setenv("FACTILE_CONFIG_DIR", dir)
	store := cloudauth.NewFileStore(dir)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer "+projectToken {
			t.Error("unexpected authentication request")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/v1/auth/principal":
			fmt.Fprint(w, `{"kind":"human","principal_id":"alice","organizations":[{"slug":"acme","organization_id":"org-1"}]}`)
		case "/api/v1/catalog/projects":
			if r.Header.Get("Factile-Organization-Id") != "org-1" {
				t.Error("catalog lost the requested organization")
			}
			fmt.Fprint(w, emptyCatalog)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
	}))
	t.Cleanup(server.Close)
	cred := cloudauth.StoredCredential{Server: server.URL, AccessToken: projectToken, PrincipalID: "alice", OrganizationID: "org-2", OrganizationSlug: "other"}
	if err := store.Save(cred); err != nil {
		t.Fatal(err)
	}
	runCLIJSON[map[string]any](t, "catalog", "--org", "acme", "--json")
	if saved, ok, err := store.Load(server.URL); err != nil || !ok || saved.OrganizationID != "org-2" {
		t.Fatal("catalog changed the saved organization")
	}
	assertCLIJSONError(t, 6, "permission_denied", "unavailable", "catalog", "--org", "unknown", "--json")
	cred.PrincipalID = "bob"
	if err := store.Save(cred); err != nil {
		t.Fatal(err)
	}
	assertCLIJSONError(t, 6, "permission_denied", "account", "catalog", "--org", "acme", "--json")
}
