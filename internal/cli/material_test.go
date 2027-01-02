package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/factile/factile/pkg/factile"
	"github.com/factile/factile/pkg/remotesource"
)

const materialSource = "factile://example/samples"
const materialLocator = `{"source_uri":"factile://example/samples","revision":"r1","record_revision":"doc1","path":"/samples/one","material_id":"mat_one","material_version":"ver_first"}`

func materialServer(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-user" || r.Header.Get("Factile-Organization-Id") != "org" {
			t.Error("missing active session")
		}
		w.Header().Set("Content-Type", "application/json")
		handler(w, r)
	}))
	t.Cleanup(server.Close)
	t.Setenv("FACTILE_CONFIG_DIR", t.TempDir())
	t.Setenv("FACTILE_SERVER", server.URL)
	t.Setenv("FACTILE_TOKEN", "test-user")
	t.Setenv("FACTILE_ORGANIZATION_ID", "org")
	t.Chdir(t.TempDir())
}

func TestMaterialCaptureCLI(t *testing.T) {
	const record = "---\ntype: Material\nmaterial_id: mat_one\nmaterial_version: ver_first\n---\nAgent text.\n"
	var posts atomic.Int32
	materialServer(t, func(w http.ResponseWriter, r *http.Request) {
		posts.Add(1)
		if r.Method != "POST" || r.ContentLength < 1 || r.Header.Get("Idempotency-Key") != "single-key" {
			t.Error("wrong method, length or retry key")
		}
		switch r.URL.Path {
		case "/api/v1/materials/stage":
			reader, err := r.MultipartReader()
			if err != nil {
				t.Error(err)
				return
			}
			meta, err := reader.NextPart()
			if err != nil || meta.FormName() != "metadata" || meta.Header.Get("Content-Type") != "application/json" {
				t.Error("missing metadata")
				return
			}
			raw, _ := io.ReadAll(meta)
			want := `{"source_uri":"factile://example/samples","channel":"stable","files":[{"file":"Δ a.bin","format":"binary"},{"file":"guide.txt","format":"plain"}]}`
			if string(raw) != want {
				t.Errorf("metadata: %s", raw)
			}
			for _, data := range []string{"a\x00b\r\n", "guide"} {
				part, err := reader.NextPart()
				if err != nil || part.FormName() != "file" || part.FileName() == "" || strings.Contains(part.FileName(), "private") {
					t.Error("wrong part")
					return
				}
				raw, _ := io.ReadAll(part)
				if string(raw) != data {
					t.Errorf("part: %q", raw)
				}
			}
			if _, err := reader.NextPart(); err != io.EOF {
				t.Error("extra part")
			}
			fmt.Fprint(w, `{"material_id":"mat_one","material_version":"ver_first"}`)
		case "/api/v1/materials/accept":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
				return
			}
			want := map[string]any{"source_uri": materialSource, "channel": "stable", "path": "/samples/one", "record": record, "expected_version": nil, "expected_revision": nil}
			if body["move_from"] != nil {
				want["move_from"], want["keep_old"] = "/old", true
				want["expected_revision"], want["expected_version"] = "r0", "ver_first"
			}
			if fmtJSON(body) != fmtJSON(want) {
				t.Errorf("wrong acceptance: %v", body)
			}
			fmt.Fprint(w, materialLocator)
		default:
			t.Error("unexpected endpoint")
		}
	})
	writeCLITestFile(t, "private.bin", "a\x00b\r\n")
	writeCLITestFile(t, "private.txt", "guide")
	flags := []string{"--json", "--source", materialSource, "--key", "single-key", "--channel", "stable"}
	args := append([]string{"material", "stage", "--file", "private.bin", "--filename", "Δ a.bin", "--file-format", "binary", "--file", "private.txt", "--filename", "guide.txt", "--file-format", "plain"}, flags...)
	receipt := runCLIJSON[map[string]string](t, args...)
	if len(receipt) != 2 || receipt["material_id"] != "mat_one" || receipt["material_version"] != "ver_first" {
		t.Fatal(receipt)
	}
	accept := append([]string{"material", "accept", "/samples/one", "--record", "-"}, flags...)
	for _, extra := range [][]string{
		{"--expected-revision", "null", "--expected-version", "null"},
		{"--expected-revision", "r0", "--expected-version", "ver_first", "--move-from", "/old", "--keep-old"},
	} {
		result := runCLIJSONWithInput[remotesource.MaterialLocator](t, strings.NewReader(record), append(accept, extra...)...)
		if result.Revision != "r1" || result.RecordRevision != "doc1" || result.MaterialID != "mat_one" {
			t.Fatal(result)
		}
	}
	assertCLIJSONError(t, 2, "invalid_request", "--expected-revision", accept...)
	assertCLIJSONError(t, 2, "invalid_request", "--expected-version", append(args, "--id", "mat_one")...)
	assertCLIJSONError(t, 2, "invalid_request", "--key", "material", "stage", "--source", materialSource, "--channel", "stable", "--json")
	assertCLIJSONError(t, 2, "invalid_path", "--source", append(args, "--source", "factile://other/place")...)
	assertCLIJSONError(t, 2, "invalid_request", "input", append(accept, "--expected-revision", "null", "--expected-version", "null")...)
	if posts.Load() != 3 {
		t.Fatalf("%d POSTs", posts.Load())
	}
}

func TestMaterialFetchCLI(t *testing.T) {
	data := bytes.Repeat([]byte{0, 255, 1}, 2<<20)
	var calls atomic.Int32
	materialServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		query := r.URL.Query()
		if r.Method != "GET" || r.URL.Path != "/api/v1/materials/file" || query.Get("material_id") != "mat_one" || query.Get("material_version") != "ver_first" || query.Get("revision") != "r0" || query.Get("source_uri") != materialSource {
			t.Error("missing exact selector")
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		switch query.Get("file") {
		case "A + %?.bin":
			w.Write(data)
		case "truncated":
			w.Header().Set("Content-Length", "100")
			w.Write([]byte("short"))
		case "partial":
			w.WriteHeader(206)
			w.Write([]byte("slice"))
		case "invalid":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, "unexpected")
		case "race":
			if err := os.WriteFile("race", []byte("other writer"), 0600); err != nil {
				t.Error(err)
			}
			w.Write(data[:2])
		case "denied":
			w.WriteHeader(404)
			fmt.Fprint(w, `{"error":{"code":"material_unavailable","message":"private text","details":{"request_id":"req_01234567","path":"/private"}}}`)
		default:
			t.Error("unexpected filename")
		}
	})
	args := func(file, dest string) []string {
		return []string{"material", "fetch", "mat_one", "--file", file, "--material-version", "ver_first", "--source", materialSource, "--revision", "r0", "--output", dest, "--json"}
	}
	res := runCLIJSON[map[string]any](t, args("A + %?.bin", "exact")...)
	saved, err := os.ReadFile("exact")
	if err != nil || !bytes.Equal(saved, data) || res["bytes"] != float64(len(data)) || len(res) != 5 {
		t.Fatal(res, err)
	}
	assertCLIJSONError(t, 5, "path_already_exists", "unused", args("denied", "exact")...)
	assertCLIJSONError(t, 5, "path_already_exists", "unused", args("race", "race")...)
	for _, file := range []string{"partial", "truncated", "invalid"} {
		assertCLIJSONError(t, 6, "remote_source_unavailable", "", args(file, "missing")...)
	}
	assertCLIJSONError(t, 4, "material_unavailable", "unavailable", args("denied", "missing")...)
	assertCLIJSONError(t, 2, "invalid_request", "", args("../unsafe", "missing")...)
	assertCLIJSONError(t, 6, "invalid_source_selector", "", append(args("any", "missing"), "--ref", "stable")...)
	if calls.Load() != 6 {
		t.Fatalf("unexpected transfer count %d", calls.Load())
	}
	entries, err := os.ReadDir(".")
	saved, _ = os.ReadFile("exact")
	race, _ := os.ReadFile("race")
	if err != nil || len(entries) != 2 || !bytes.Equal(data, saved) || string(race) != "other writer" {
		t.Fatal(entries, err)
	}
}

func TestMaterialProjectScopeCLI(t *testing.T) {
	t.Run("pin", func(t *testing.T) { checkMaterialProjectSnapshot(t, `"policy":"pin"`) })
	t.Run("follow", func(t *testing.T) { checkMaterialProjectSnapshot(t, `"policy":"follow","ref":"stable"`) })
}

func checkMaterialProjectSnapshot(t *testing.T, selection string) {
	var fetches atomic.Int32
	materialServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/catalog/projects/samples" {
			fmt.Fprintf(w, `{"organization_slug":"example","project":{"project_id":"p1","slug":"samples"},"complete":true,"sources":[{"knowledge_base_id":"k1","bundle_link_id":"l1","source_uri":"factile://example/samples","revision":"r1","mount_path":"/reports","origin":"cloud",%s,"relation":"uses","required":true}]}`, selection)
			return
		}
		query := r.URL.Query()
		if query.Get("source_uri") != materialSource || query.Get("revision") != "r1" || query.Has("ref") || r.Header.Get("Factile-Material-Channel") != "" {
			t.Error("escaped project pin")
		}
		switch r.URL.Path {
		case "/api/v1/materials/lookup":
			if id := query.Get("material_id"); id != "mat_one" {
				code := "source_not_found"
				if id == "mat_outside_grant" {
					code = "revision_not_available"
				}
				w.WriteHeader(404)
				fmt.Fprintf(w, `{"error":{"code":%q,"message":"hidden"}}`, code)
				return
			}
			fmt.Fprint(w, materialLocator)
		case "/api/v1/materials/file":
			fetches.Add(1)
			w.Header().Set("Content-Type", "application/octet-stream")
			fmt.Fprint(w, "file")
		default:
			t.Error("unexpected request")
		}
	})
	writeCLICombinedWorkspace(t, ".")
	writeCLITestFile(t, "factile.project.toml", "[project]\nname=\"example/samples\"\nid=\"p1\"\n")
	for _, view := range []string{"one", "other"} {
		runCLIJSON[any](t, "view", "set", view, "--path", "/reports/samples/"+view, "--json")
	}
	loc := runCLIJSON[remotesource.MaterialLocator](t, "material", "lookup", "mat_one", "--json", "--view", "one")
	if loc.Revision != "r1" || loc.Path != "/samples/one" {
		t.Fatal(loc)
	}
	request := []string{"material", "fetch", "mat_one", "--material-version", "ver_first", "--file", "one.txt", "--output", "download", "--json"}
	assertCLIJSONError(t, 6, "source_not_found", "", append(request, "--view", "other")...)
	assertCLIJSONError(t, 6, "source_not_found", "", append(request, "--source", "factile://example/other")...)
	assertCLIJSONError(t, 6, "revision_not_available", "", append(request, "--ref", "draft")...)
	assertCLIJSONError(t, 6, "revision_not_available", "", append(request, "--revision", "r2")...)
	stale := append([]string{}, request...)
	stale[4] = "ver_other"
	assertCLIJSONError(t, 4, "material_unavailable", "", append(stale, "--view", "one")...)
	assertCLIJSONError(t, 4, "material_unavailable", "", stale...)
	for _, id := range []string{"mat_later", "mat_outside_grant"} {
		hidden := append([]string{}, request...)
		hidden[2] = id
		for _, selector := range [][]string{nil, {"--revision", "r1"}, {"--revision", "r2"}, {"--ref", "stable"}} {
			assertCLIJSONError(t, 6, "source_not_found", "", append(hidden, selector...)...)
		}
	}
	runCLIJSON[any](t, append(request, "--view", "one")...)
	if fetches.Load() != 1 {
		t.Fatal("hidden request reached file endpoint")
	}
}

func TestMaterialMountChannelCLI(t *testing.T) {
	const header = "Factile-Material-Channel"
	for _, channel := range []string{"stable", "@default"} {
		t.Run(channel, func(t *testing.T) {
			var files atomic.Int32
			materialServer(t, func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				if r.Header.Get(header) != channel || q.Get("source_uri") != materialSource || q.Has("channel") {
					t.Error("missing mount restriction or unexpected query parameter")
				}
				id := q.Get("material_id")
				if id != "mat_unsupported" && id != "mat_unsupported_missing" {
					w.Header().Set(header, channel)
				}
				switch r.URL.Path {
				case "/api/v1/materials/lookup":
					if id == "mat_removed" || id == "mat_unsupported_missing" {
						w.WriteHeader(404)
						fmt.Fprint(w, `{"error":{"code":"source_not_found","message":"removed"}}`)
						return
					}
					fmt.Fprint(w, strings.Replace(materialLocator, "mat_one", id, 1))
				case "/api/v1/materials/file":
					files.Add(1)
					switch id {
					case "mat_unsupported", "mat_unsupported_missing":
						t.Error("file requested without support for scoped reads")
					case "mat_mismatch":
						w.Header().Set(header, "draft")
					}
					if q.Get("ref") == "stable" {
						w.WriteHeader(404)
						fmt.Fprint(w, `{"error":{"code":"material_unavailable","message":"head only"}}`)
						return
					}
					if q.Has("ref") || q.Has("revision") && q.Get("revision") != "r1" {
						t.Errorf("unexpected selector %v", q)
					}
					w.Header().Set("Content-Type", "application/octet-stream")
					fmt.Fprint(w, "older file")
				default:
					t.Error("unexpected endpoint")
				}
			})
			writeCLICombinedWorkspace(t, ".")
			desc := "source = \"" + materialSource + "\"\nwritable = false\n"
			if channel != "@default" {
				desc += "ref = \"stable\"\n"
			}
			writeCLITestFile(t, "reports.mount.toml", desc)
			fetch := func(id, out string, args ...string) []string {
				return append([]string{"material", "fetch", id, "--material-version", "ver_old", "--file", "one.txt", "--output", out, "--json"}, args...)
			}
			runCLIJSON[any](t, fetch("mat_one", "historical")...)
			runCLIJSON[any](t, fetch("mat_one", "selected", "--revision", "r1")...)
			runCLIJSON[any](t, fetch("mat_removed", "removed")...)
			assertCLIJSONError(t, 4, "material_unavailable", "", fetch("mat_one", "denied", "--ref", "stable")...)
			for _, id := range []string{"mat_unsupported", "mat_unsupported_missing", "mat_mismatch"} {
				assertCLIJSONError(t, 6, "remote_source_unavailable", "", fetch(id, "denied")...)
			}
			if _, err := os.Stat("denied"); !os.IsNotExist(err) || files.Load() != 5 {
				t.Errorf("unexpected file or unscoped retry: %v, %d transfers", err, files.Load())
			}
		})
	}
}

func TestMaterialErrorsCLI(t *testing.T) {
	var calls atomic.Int32
	materialServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path == "/api/v1/materials/accept" {
			w.WriteHeader(409)
			fmt.Fprint(w, `{"error":{"code":"material_version_mismatch","message":"sensitive","details":{"field":"/private","material_id":"mat_hidden","request_id":"req_12345678"}}}`)
			return
		}
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(429)
		fmt.Fprint(w, `{"error":{"code":"rate_limited","message":"sensitive","details":{"bucket":"reader","request_id":"req_98765432","secret":"test-user"}}}`)
	})
	for i, args := range [][]string{
		{"material", "accept", "/samples/one", "--record", "-", "--source", materialSource, "--key", "k", "--channel", "stable", "--expected-revision", "r1", "--expected-version", "ver_first"},
		{"material", "lookup", "mat_one"},
	} {
		var stdout, stderr bytes.Buffer
		rc := Run(t.Context(), append(args, "--json"), strings.NewReader("text"), &stdout, &stderr)
		fail := decodeJSON[struct{ Error factile.AppError }](t, stderr.Bytes()).Error
		if rc == 0 || stdout.Len() > 0 || strings.Contains(stderr.String(), "sensitive") || strings.Contains(stderr.String(), "test-user") {
			t.Fatal(rc, stderr.String())
		}
		if i == 0 && (fail.Code != "material_version_mismatch" || len(fail.Details) != 1 || fail.Details["request_id"] != "req_12345678") {
			t.Fatal(fail)
		}
		if i == 1 && (fail.Code != "rate_limited" || len(fail.Details) != 3 || fail.Details["retry_after_seconds"] != float64(30) || fail.Details["bucket"] != "reader") {
			t.Fatal(fail)
		}
	}
	if calls.Load() != 2 {
		t.Fatal("unexpected retry")
	}
}

func TestMaterialOutputRejectsReadOnlyMount(t *testing.T) {
	ws := cliV2Workspace(t)
	materialServer(t, func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected transfer") })
	for _, dir := range []string{filepath.Join(filepath.Dir(ws), "bundles", "shared-guides"), filepath.Join(ws, ".factile", "cache")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		assertCLIJSONError(t, 6, "source_read_only", "", "--workspace", ws, "material", "fetch", "mat_one", "--material-version", "ver_first", "--file", "one.txt", "--output", filepath.Join(dir, "file"), "--json")
	}
}
