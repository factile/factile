package remotesource

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/factile/factile/pkg/cloudauth"
)

func TestMaterialStageReplaysOnlyForSameAccountRefresh(t *testing.T) {
	for _, changed := range []bool{false, true} {
		t.Run(fmt.Sprintf("accountChanged=%t", changed), func(t *testing.T) {
			var posts, refreshes atomic.Int32
			store := cloudauth.NewFileStore(t.TempDir())
			mux := http.NewServeMux()
			server := httptest.NewServer(mux)
			defer server.Close()
			client := testClient(t, server.URL, store)
			cred := cloudauth.StoredCredential{
				Server: server.URL, ClientID: "client", Resource: server.URL + "/api", TokenEndpoint: server.URL + "/oauth/token/",
				PrincipalID: "agent", OrganizationID: "org1", AccessToken: "original", RefreshToken: "refresh",
			}
			if err := store.Save(cred); err != nil {
				t.Fatal(err)
			}
			mux.HandleFunc("/oauth/token/", func(w http.ResponseWriter, r *http.Request) {
				refreshes.Add(1)
				fmt.Fprint(w, `{"access_token":"rotated","expires_in":600}`)
			})
			var first []byte
			mux.HandleFunc("/api/v1/materials/stage", func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Idempotency-Key") != "example-retry" || r.Header.Get("Factile-Organization-Id") != "org1" {
					t.Error("retry key or organization changed")
				}
				body, _ := io.ReadAll(r.Body)
				if posts.Add(1) == 1 {
					first = body
					if changed {
						other := cred
						other.PrincipalID, other.AccessToken = "other", "other-token"
						if err := store.Save(other); err != nil {
							t.Error(err)
						}
					}
					w.WriteHeader(401)
					return
				}
				if !bytes.Equal(first, body) || r.Header.Get("Authorization") != "Bearer rotated" {
					t.Error("request changed on refresh")
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, `{"material_id":"mat_1","material_version":"ver_new"}`)
			})
			out, err := client.StageMaterial(t.Context(), MaterialStage{
				SourceURI: "factile://example/photos", Channel: "stable", MaterialID: "mat_1", ExpectedVersion: "ver_old",
				Files: []MaterialFile{{File: "photo.jpg", Format: "jpeg", Content: strings.NewReader("photo")}},
			}, "example-retry")
			if changed {
				if err == nil || asRemoteError(err).Code != ErrPermissionDenied || posts.Load() != 1 || refreshes.Load() != 0 {
					t.Fatal(out, err)
				}
			} else if err != nil || out.MaterialVersion != "ver_new" || posts.Load() != 2 || refreshes.Load() != 1 {
				t.Fatal(out, err)
			}
		})
	}
}

func TestMaterialNegotiatedReadBound(t *testing.T) {
	for _, tc := range []struct {
		name, body, code string
		length           int64
		read             int
	}{
		{"zero", "", "", 0, 0},
		{"exact", "abcd", "", 4, 4},
		{"known oversize", "abcdef", "material_too_large", 6, 0},
		{"declared oversize", "", "material_too_large", 5, 0},
		{"chunked exact", "abcd", "", -1, 4},
		{"chunked oversize", "abcdef", "material_too_large", -1, 5},
		{"truncated", "abc", ErrRemoteSourceUnavailable, 4, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := strings.NewReader(tc.body)
			resp := &http.Response{Body: io.NopCloser(body), ContentLength: tc.length, ProtoMajor: 1}
			if tc.length < 0 {
				resp.TransferEncoding = []string{"chunked"}
			}
			data, err := readMaterialBody(resp, "file", 4)
			if got := len(tc.body) - body.Len(); got != tc.read {
				t.Fatalf("read %d bytes, want %d", got, tc.read)
			}
			if tc.code == "" {
				if err != nil || string(data) != tc.body {
					t.Fatal(data, err)
				}
			} else if err == nil || asRemoteError(err).Code != tc.code || data != nil {
				t.Fatal(data, err)
			}
		})
	}
}

func TestMaterialReadRejectsWrongIdentityAndRedirect(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/materials/lookup":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"material_id":"mat_one","material_version":"ver_first","source_uri":"factile://example/photos","revision":"other","record_revision":"doc","path":"/photo"}`)
		case "/api/v1/materials/file":
			http.Redirect(w, r, "/untrusted", http.StatusTemporaryRedirect)
		default:
			t.Error("followed an original redirect")
		}
	}))
	defer server.Close()
	client := testClient(t, server.URL, cloudauth.NewFileStore(t.TempDir()))
	t.Setenv("FACTILE_TOKEN", "sample-token")
	selection := MaterialLookup{MaterialID: "mat_one", Revision: "pin"}
	if out, err := client.LookupMaterial(t.Context(), selection); err == nil || asRemoteError(err).Code != ErrRemoteSourceUnavailable || out != (MaterialLocator{}) {
		t.Fatal(out, err)
	}
	if data, err := client.FetchMaterial(t.Context(), MaterialFetch{MaterialLookup: selection, MaterialVersion: "ver_first", File: "one"}); err == nil || asRemoteError(err).Code != ErrRemoteSourceUnavailable || data != nil {
		t.Fatal(err)
	}
}
