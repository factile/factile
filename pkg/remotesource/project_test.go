package remotesource

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/factile/factile/pkg/cloudauth"
	"github.com/factile/factile/pkg/vfs"
)

func TestProjectCrossOrganizationRefresh(t *testing.T) {
	for _, mode := range []string{"expired", "second-401", "changed-account"} {
		t.Run(mode, func(t *testing.T) {
			store := cloudauth.NewFileStore(t.TempDir())
			var lookups, refreshes, projects atomic.Int32
			mux := http.NewServeMux()
			server := httptest.NewServer(mux)
			defer server.Close()
			client := testClient(t, server.URL, store)
			cred := cloudauth.StoredCredential{
				Server: server.URL, ClientID: "client", Resource: server.URL + "/api", TokenEndpoint: server.URL + "/oauth/token/",
				OrganizationID: "org-1", OrganizationSlug: "first", PrincipalID: "alice", AccessToken: "old", RefreshToken: "original-refresh",
			}
			if err := store.Save(cred); err != nil {
				t.Fatal(err)
			}
			mux.HandleFunc("/api/v1/auth/principal", func(w http.ResponseWriter, r *http.Request) {
				lookups.Add(1)
				if mode == "changed-account" {
					other := cred
					other.PrincipalID, other.AccessToken = "bob", "different"
					if err := store.Save(other); err != nil {
						t.Error(err)
					}
				}
				if r.Header.Get("Authorization") != "Bearer rotated" || mode == "second-401" {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				w.Write([]byte(`{"principal_id":"alice","organizations":[{"slug":"acme","organization_id":"org-2"}]}`))
			})
			mux.HandleFunc("/oauth/token/", func(w http.ResponseWriter, r *http.Request) {
				refreshes.Add(1)
				w.Write([]byte(`{"access_token":"rotated","expires_in":600}`))
			})
			mux.HandleFunc("/api/v1/catalog/projects/demo", func(w http.ResponseWriter, r *http.Request) {
				projects.Add(1)
				if r.Header.Get("Authorization") != "Bearer rotated" || r.Header.Get("Factile-Organization-Id") != "org-2" {
					t.Error("project did not use the rotated token and requested organization")
				}
				w.Write([]byte(`{"organization_slug":"acme","project":{"project_id":"p1","slug":"demo"},"complete":true}`))
			})
			_, _, err := client.Project(t.Context(), vfs.ProjectReference{Name: "acme/demo"})
			switch mode {
			case "expired":
				if err != nil || lookups.Load() != 2 || refreshes.Load() != 1 || projects.Load() != 1 {
					t.Fatalf("expected principal refresh and successful project lookup: %v", err)
				}
			case "second-401":
				if err == nil || asRemoteError(err).Code != ErrAuthRequired || lookups.Load() != 2 || refreshes.Load() != 1 || projects.Load() != 0 {
					t.Fatalf("expected a single retry: %v", err)
				}
			case "changed-account":
				if err == nil || asRemoteError(err).Code != ErrPermissionDenied || lookups.Load() != 1 || refreshes.Load() != 0 || projects.Load() != 0 {
					t.Fatalf("changed account should stop before refresh: %v", err)
				}
			}
		})
	}
}

func TestProjectProposalRetryStaysWithOriginalAccount(t *testing.T) {
	for _, mode := range []string{"refresh", "changed-account"} {
		t.Run(mode, func(t *testing.T) {
			var posts, refreshes atomic.Int32
			request := ProposalRequest{BundleLinkID: "rules", Path: "/guide", ExpectedRevision: "rev1", ExpectedChannel: "stable"}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/catalog/projects/demo":
					w.Write([]byte(`{"organization_slug":"acme","project":{"project_id":"p1","slug":"demo"},"complete":true}`))
				case "/api/v1/catalog/proposals":
					posts.Add(1)
					if r.Header.Get("Factile-Organization-Id") != "org-1" {
						t.Error("lost project organization")
					}
					if r.Header.Get("Authorization") == "Bearer original" {
						w.WriteHeader(http.StatusUnauthorized)
						return
					}
					if r.Header.Get("Authorization") != "Bearer rotated" {
						t.Error("unexpected account")
					}
					var body map[string]string
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["expected_channel"] != "stable" {
						t.Error("proposal lost its channel")
					}
					json.NewEncoder(w).Encode(Proposal{ProposalRequest: request, ID: "proposal_1", Status: "pending"})
				case "/oauth/token/":
					refreshes.Add(1)
					if r.FormValue("refresh_token") != "original-refresh" {
						t.Error("refreshed the replacement login")
					}
					w.Write([]byte(`{"access_token":"rotated","token_type":"Bearer","expires_in":600}`))
				default:
					t.Errorf("unexpected request %s", r.URL)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()
			store := cloudauth.NewFileStore(t.TempDir())
			client := testClient(t, server.URL, store)
			cred := cloudauth.StoredCredential{
				Server: server.URL, ClientID: "client", Resource: server.URL + "/api", TokenEndpoint: server.URL + "/oauth/token/",
				OrganizationID: "org-1", OrganizationSlug: "acme", PrincipalID: "alice", AccessToken: "original", RefreshToken: "original-refresh",
			}
			if err := store.Save(cred); err != nil {
				t.Fatal(err)
			}
			session, _, err := client.Project(t.Context(), vfs.ProjectReference{Name: "acme/demo"})
			if err != nil {
				t.Fatal(err)
			}
			if mode == "changed-account" {
				cred.PrincipalID, cred.AccessToken, cred.RefreshToken = "bob", "other", "other-refresh"
				if err := store.Save(cred); err != nil {
					t.Fatal(err)
				}
			}
			_, err = session.Propose(t.Context(), request)
			if mode == "changed-account" {
				if err == nil || asRemoteError(err).Code != ErrPermissionDenied || posts.Load() != 1 || refreshes.Load() != 0 {
					t.Fatalf("proposal must stop without rotating another login: %v", err)
				}
			} else if err != nil || posts.Load() != 2 || refreshes.Load() != 1 {
				t.Fatalf("expected one safe retry: %v", err)
			}
		})
	}
}
