package mcpserver

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/factile/factile/pkg/factile"
)

func initializeMaterials(t *testing.T, s *Server, offer string, want int) {
	t.Helper()
	params := `{"capabilities":{}}`
	if offer != "" {
		params = `{"capabilities":{"experimental":{"dev.factile/materials":` + offer + `}}}`
	}
	reply := s.handle(t.Context(), rpcRequest{Method: "initialize", Params: json.RawMessage(params)})
	capabilities := reply.Result.(map[string]any)["capabilities"].(map[string]any)
	expected := map[string]any{"tools": map[string]any{}}
	if want > 0 {
		expected["experimental"] = map[string]any{"dev.factile/materials": map[string]any{"version": "1", "max_file_bytes": want}}
	}
	if !reflect.DeepEqual(capabilities, expected) {
		t.Fatalf("capabilities for %s = %v", offer, capabilities)
	}
}

func materialRPC(t *testing.T, s *Server, name, args, fail string, code int) string {
	t.Helper()
	params := fmt.Sprintf(`{"name":%q,"arguments":%s}`, name, args)
	response := s.handle(t.Context(), rpcRequest{Method: "tools/call", Params: json.RawMessage(params)})
	if fail != "" {
		if response.Error == nil || response.Error.Code != code || response.Error.Data.(map[string]any)["code"] != fail || response.Result != nil {
			t.Fatalf("wanted %s, got %s", fail, mustJSON(response))
		}
		for _, private := range []string{"secret", "mat_test", "ver_v", "data.bin", "bytes_base64", "factile://", "/sample"} {
			if strings.Contains(mustJSON(response), private) {
				t.Fatalf("unsafe error %s", mustJSON(response))
			}
		}
		return mustJSON(response.Error.Data)
	}
	if response.Error != nil {
		t.Fatal(mustJSON(response))
	}
	result := response.Result.(map[string]any)
	structured := mustJSON(result["structuredContent"])
	if result["content"].([]map[string]any)[0]["text"] != structured {
		t.Fatal("MCP result representations disagree")
	}
	return structured
}

const fileArgs = `{"material_id":"mat_test","material_version":"ver_v","file":"data.bin"}`

func TestMaterialDiscoveryPerSession(t *testing.T) {
	ws := factile.NewWorkspace(factile.WorkspaceOptions{Workspace: mcpWorkspace(t)})
	legacy := New(ws, Options{ReadOnly: true})
	base := legacy.Tools()
	if len(base) != 12 {
		t.Fatal("incomplete base list")
	}
	for _, offer := range []string{"", "null", "true", "[]", `{"version":1,"max_file_bytes":1}`, `{"version":"2","max_file_bytes":1}`, `{"version":"1"}`, `{"version":"1","max_file_bytes":1,"write":true}`} {
		initializeMaterials(t, legacy, offer, 0)
	}
	for _, raw := range []string{"0", "-1", "1.5", "true", "null", `"4"`, "[]", "{}"} {
		initializeMaterials(t, legacy, `{"version":"1","max_file_bytes":`+raw+`}`, 0)
	}
	for _, readOnly := range []bool{true, false} {
		s := New(ws, Options{ReadOnly: readOnly})
		original := s.Tools()
		initializeMaterials(t, s, `{"version":"1","max_file_bytes":2097152}`, 1<<20)
		got := s.Tools()
		if len(got) != len(original)+2 || !reflect.DeepEqual(original, got[:len(original)]) {
			t.Fatal("base tools changed")
		}
		for i, name := range []string{"factile_material_lookup", "factile_material_fetch"} {
			tool := got[len(original)+i]
			schema := tool.InputSchema
			required := []string{"material_id"}
			if i == 1 {
				required = append(required, "material_version", "file")
			}
			if tool.Name != name || schema["additionalProperties"] != false || !reflect.DeepEqual(schema["required"], required) || strings.Contains(mustJSON(tool), "securitySchemes") {
				t.Fatal(tool)
			}
			properties := schema["properties"].(map[string]any)
			if len(properties) != len(required)+3 {
				t.Fatal(properties)
			}
			for _, key := range append(required, "source_uri", "ref", "revision") {
				if properties[key].(map[string]any)["type"] != "string" {
					t.Fatal(key)
				}
			}
		}
		materialRPC(t, s, materialFetch, fileArgs, "source_not_found", -32004)
	}
	if !reflect.DeepEqual(legacy.Tools(), base) {
		t.Fatal("session leaked capability")
	}
	materialRPC(t, legacy, materialFetch, fileArgs, "unsupported_command", -32000)
}

func TestMaterialConcurrentStdioSessions(t *testing.T) {
	for _, limit := range []int{0, 1, 1024} {
		t.Run(fmt.Sprint(limit), func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			writeMCPCombinedWorkspace(t, root)
			workspace := factile.NewWorkspace(factile.WorkspaceOptions{Workspace: root})
			input := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"capabilities":{"experimental":{"dev.factile/materials":{"version":"1","max_file_bytes":%d}}}}}
{"jsonrpc":"2.0","id":2,"method":"tools/list"}
`, limit)
			var out bytes.Buffer
			if err := Serve(t.Context(), workspace, strings.NewReader(input), &out, Options{ReadOnly: true}); err != nil {
				t.Fatal(err)
			}
			decoder := json.NewDecoder(&out)
			var init, list struct {
				Result struct {
					Capabilities struct {
						Experimental map[string]struct {
							Limit int `json:"max_file_bytes"`
						} `json:"experimental"`
					} `json:"capabilities"`
					Tools []Tool `json:"tools"`
				} `json:"result"`
			}
			if decoder.Decode(&init) != nil || decoder.Decode(&list) != nil {
				t.Fatal("invalid stdio response")
			}
			want := 12
			if limit > 0 {
				want += 2
			}
			if init.Result.Capabilities.Experimental[materialCapability].Limit != limit || len(list.Result.Tools) != want {
				t.Fatal("session negotiation crossed streams")
			}
		})
	}
}

func TestMaterialErrorRedaction(t *testing.T) {
	for _, code := range []string{"secret", "project_revision_changed", "rate_limited"} {
		err := &factile.AppError{Code: code, Message: "secret", Details: map[string]any{
			"path": "/secret", "request_id": "req_invalid/secret", "bucket": "reader", "retry_after_seconds": 3,
		}}
		failure := mustJSON(materialFailure(err))
		if strings.Contains(failure, "secret") || strings.Contains(failure, "retry_after_seconds") != (code == "rate_limited") {
			t.Fatal(failure)
		}
	}
}

func TestMaterialExactTransferAndScope(t *testing.T) {
	ws := t.TempDir()
	writeMCPCombinedWorkspace(t, ws)
	trace := filepath.Join(t.TempDir(), "trace")
	t.Setenv("FACTILE_TRACE_FILE", trace)
	t.Setenv("FACTILE_CONFIG_DIR", t.TempDir())
	t.Setenv("FACTILE_TOKEN", "secret-token")
	t.Setenv("FACTILE_ORGANIZATION_ID", "")
	var requests, files atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		query := r.URL.Query()
		if r.Header.Get("Authorization") != "Bearer secret-token" || query.Get("source_uri") != "factile://example/reports" || query.Get("revision") != "r1" || query.Get("material_id") != "mat_test" || r.Method != "GET" {
			t.Error("wrong transfer authority or selector")
		}
		switch r.URL.Path {
		case "/api/v1/materials/lookup":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"source_uri":"factile://example/reports","revision":"r1","path":"/sample","record_revision":"doc1","material_id":"mat_test","material_version":"ver_v"}`)
		case "/api/v1/materials/file":
			files.Add(1)
			if query.Get("file") != "data.bin" || query.Get("material_version") != "ver_v" {
				t.Error("wrong file")
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write([]byte{0, 255, 1, 2})
		default:
			t.Error("unexpected request")
		}
	}))
	defer server.Close()
	t.Setenv("FACTILE_SERVER", server.URL)
	workspace := factile.NewWorkspace(factile.WorkspaceOptions{Workspace: ws})
	small, exact := New(workspace, Options{ReadOnly: true}), New(workspace, Options{ReadOnly: true})
	initializeMaterials(t, small, `{"version":"1","max_file_bytes":3}`, 3)
	initializeMaterials(t, exact, `{"version":"1","max_file_bytes":4}`, 4)
	materialRPC(t, exact, materialFetch, fileArgs, "source_not_found", -32004)
	writeMCPFile(t, filepath.Join(ws, "reports.mount.toml"), `source = "factile://example/reports"
revision = "r1"
writable = false
`)
	for _, args := range []string{
		"[]", "null", "{}", `{"material_id":"mat_test"}`, `{"material_id":3}`,
		strings.Replace(fileArgs, "data.bin", "../secret", 1),
		strings.Replace(fileArgs, "ver_v", "secret", 1),
		fileArgs[:len(fileArgs)-1] + `,"path":"/secret","query":"secret"}`,
	} {
		materialRPC(t, exact, materialFetch, args, "invalid_request", -32602)
	}
	materialRPC(t, exact, materialLookup, fileArgs, "invalid_request", -32602)
	materialRPC(t, exact, materialLookup, `{"material_id":"mat_test","ref":"stable","revision":"r1"}`, "invalid_source_selector", -32602)
	materialRPC(t, exact, materialLookup, `{"material_id":"mat_test","source_uri":"factile://example/elsewhere"}`, "source_not_found", -32004)
	if requests.Load() != 0 {
		t.Fatal("malformed or out-of-scope calls reached upstream")
	}
	if got := materialRPC(t, exact, materialLookup, `{"material_id":"mat_test"}`, "", 0); !strings.Contains(got, `"record_revision":"doc1"`) {
		t.Fatal(got)
	}
	materialRPC(t, exact, materialLookup, `{"material_id":"mat_test","revision":"r2"}`, "revision_not_available", -32004)
	if files.Load() != 0 {
		t.Fatal("implicit original read")
	}
	materialRPC(t, small, materialFetch, fileArgs, "material_too_large", -32053)
	if got := materialRPC(t, exact, materialFetch, fileArgs, "", 0); got != `{"bytes_base64":"AP8BAg==","file":"data.bin","material_id":"mat_test","material_version":"ver_v"}` {
		t.Fatal(got)
	}
	if files.Load() != 2 {
		t.Fatal("unexpected file retry or cache")
	}
	data, err := os.ReadFile(trace)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"secret", "data.bin", "mat_test", "AP8BAg"} {
		if bytes.Contains(data, []byte(secret)) {
			t.Fatalf("sensitive trace %s", data)
		}
	}
	server.Close()
	materialRPC(t, exact, materialFetch, fileArgs, "remote_source_unavailable", -32053)
	t.Setenv("FACTILE_TOKEN", "")
	materialRPC(t, exact, materialFetch, fileArgs, "auth_required", -32001)
}
