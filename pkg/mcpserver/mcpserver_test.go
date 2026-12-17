package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/factile/factile/pkg/factile"
	"github.com/factile/factile/pkg/gitsource"
	"github.com/factile/factile/pkg/version"
	"github.com/factile/factile/pkg/vfs"
)

func TestToolsRespectReadOnly(t *testing.T) {
	ws := factile.NewWorkspace(factile.WorkspaceOptions{})
	readOnly := New(ws, Options{ReadOnly: true})
	descriptions := map[string]string{}
	schemas := map[string]map[string]any{}
	for _, tool := range readOnly.Tools() {
		descriptions[tool.Name] = tool.Description
		schemas[tool.Name] = tool.InputSchema
		if tool.InputSchema == nil {
			t.Fatalf("tool missing input schema: %s", tool.Name)
		}
		if strings.Contains(tool.Name, "write") || strings.Contains(tool.Name, "create") || strings.Contains(tool.Name, "delete") || strings.Contains(tool.Name, "link") || strings.Contains(tool.Name, "mkdir") {
			t.Fatalf("read-only tools include write tool: %s", tool.Name)
		}
	}
	if descriptions["factile_context"] != "Retrieve focused OKF context for a task or question." {
		t.Fatalf("unexpected context description: %q", descriptions["factile_context"])
	}
	if descriptions["factile_mounts"] != "List configured mounts and cached Git source status without refreshing." || descriptions["factile_refresh"] != "Immediately check and refresh generated state for one Git mount." {
		t.Fatalf("unexpected Git reader tool descriptions: %#v", descriptions)
	}
	if descriptions["factile_stat"] == "" || descriptions["factile_mounts"] == "" || descriptions["factile_refresh"] == "" || descriptions["factile_view_list"] == "" || descriptions["factile_view_inspect"] == "" {
		t.Fatalf("read-only tools missing reader, mount, or view inspection tools: %#v", descriptions)
	}
	if descriptions["factile_kb_list"] != "" || descriptions["factile_kb_inspect"] != "" || descriptions["factile_mount"] != "" || descriptions["factile_unmount"] != "" || descriptions["factile_view_set"] != "" || descriptions["factile_view_delete"] != "" || descriptions["factile_mkdir"] != "" {
		t.Fatalf("read-only tools should hide catalog and write tools: %#v", descriptions)
	}
	for _, name := range []string{"factile_list", "factile_search", "factile_context", "factile_graph", "factile_validate"} {
		properties, ok := schemas[name]["properties"].(map[string]any)
		if !ok {
			t.Fatalf("%s schema missing properties: %#v", name, schemas[name])
		}
		if properties["view"] == nil || schemas[name]["additionalProperties"] != false {
			t.Fatalf("%s schema missing view or closed-shape contract: %#v", name, schemas[name])
		}
	}
	readWrite := New(ws, Options{})
	if len(readWrite.Tools()) <= len(readOnly.Tools()) {
		t.Fatal("expected write tools in read-write mode")
	}
	readWriteSchemas := map[string]map[string]any{}
	readWriteDescriptions := map[string]string{}
	for _, tool := range readWrite.Tools() {
		readWriteSchemas[tool.Name] = tool.InputSchema
		readWriteDescriptions[tool.Name] = tool.Description
	}
	if readWriteDescriptions["factile_mount"] != "Create or replace a read-only-by-default local or Git path mount." {
		t.Fatalf("unexpected mount tool description: %q", readWriteDescriptions["factile_mount"])
	}
	properties, ok := readWriteSchemas["factile_mount"]["properties"].(map[string]any)
	if !ok || properties["mount_path"] == nil || properties["source"] == nil || properties["writable"] == nil || properties["read_only"] == nil || properties["ref"] == nil || properties["revision"] == nil || readWriteSchemas["factile_mount"]["additionalProperties"] != false {
		t.Fatalf("write tools missing mount schema: %#v", readWriteSchemas["factile_mount"])
	}
	properties, ok = readWriteSchemas["factile_unmount"]["properties"].(map[string]any)
	if !ok || properties["mount_path"] == nil || readWriteSchemas["factile_unmount"]["additionalProperties"] != false {
		t.Fatalf("write tools missing unmount schema: %#v", readWriteSchemas["factile_unmount"])
	}
	properties, ok = readWriteSchemas["factile_view_set"]["properties"].(map[string]any)
	if !ok || properties["paths"] == nil || readWriteSchemas["factile_view_set"]["additionalProperties"] != false {
		t.Fatalf("write tools missing view set schema: %#v", readWriteSchemas["factile_view_set"])
	}
	properties, ok = readWriteSchemas["factile_mkdir"]["properties"].(map[string]any)
	if !ok || properties["path"] == nil || properties["title"] == nil || properties["log"] == nil || properties["overview"] == nil || properties["bundle"] == nil || readWriteSchemas["factile_mkdir"]["additionalProperties"] != false {
		t.Fatalf("write tools missing mkdir schema: %#v", readWriteSchemas["factile_mkdir"])
	}
	if readWriteSchemas["factile_kb_create"] != nil || readWriteSchemas["factile_kb_link"] != nil || readWriteSchemas["factile_kb_unlink"] != nil {
		t.Fatalf("MCP should not expose KB catalog write tools: %#v", readWriteSchemas)
	}
}

func TestReadOnlyRejectsHiddenWriteToolCalls(t *testing.T) {
	ws := factile.NewWorkspace(factile.WorkspaceOptions{Workspace: mcpWorkspace(t)})
	input := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"factile_mount","arguments":{"source":"./docs","mount_path":"/docs"}}}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"factile_unmount","arguments":{"mount_path":"/docs"}}}
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"factile_create","arguments":{"path":"/engineering/note","type":"Note","title":"Note","markdown":"Body"}}}
{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"factile_view_set","arguments":{"id":"reader","paths":["/engineering"]}}}
{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"factile_view_delete","arguments":{"id":"reader"}}}
{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"factile_mkdir","arguments":{"path":"/engineering/guides","bundle":true}}}
`)
	var out bytes.Buffer
	if err := Serve(context.Background(), ws, input, &out, Options{ReadOnly: true}); err != nil {
		t.Fatal(err)
	}
	if strings.Count(out.String(), `"code":"source_read_only"`) != 6 {
		t.Fatalf("expected source_read_only error, got:\n%s", out.String())
	}
}

func TestServeToolsListAndReadCall(t *testing.T) {
	workspace := mcpWorkspace(t)
	ws := factile.NewWorkspace(factile.WorkspaceOptions{Workspace: workspace})
	input := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize"}
{"jsonrpc":"2.0","id":2,"method":"tools/list"}
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"factile_read","arguments":{"path":"/product-docs/workflows/invoice-import"}}}
`)
	var out bytes.Buffer
	if err := Serve(context.Background(), ws, input, &out, Options{}); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	if !strings.Contains(text, Instructions) || !strings.Contains(text, "factile_read") || !strings.Contains(text, "/product-docs/workflows/invoice-import") {
		t.Fatalf("unexpected MCP output: %s", text)
	}
	lines := strings.Split(strings.TrimSpace(text), "\n")
	var initialize struct {
		Result struct {
			ServerInfo struct {
				Name    string `json:"name"`
				Version string `json:"version"`
			} `json:"serverInfo"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &initialize); err != nil {
		t.Fatalf("initialize response did not parse: %v\n%s", err, lines[0])
	}
	if initialize.Result.ServerInfo.Name != version.Name || initialize.Result.ServerInfo.Version != version.Current().Version {
		t.Fatalf("unexpected serverInfo: %#v", initialize.Result.ServerInfo)
	}
}

func TestMCPRejectsNonCanonicalPathSeparators(t *testing.T) {
	ws := factile.NewWorkspace(factile.WorkspaceOptions{Workspace: mcpWorkspace(t)})
	input := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"factile_stat","arguments":{"path":"/guides//checklist"}}}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"factile_read","arguments":{"path":"/guides\\checklist"}}}
`)
	var out bytes.Buffer
	if err := Serve(context.Background(), ws, input, &out, Options{ReadOnly: true}); err != nil {
		t.Fatal(err)
	}
	responses := mcpResponses(t, out.String())
	for _, tc := range []struct {
		id      int
		message string
	}{
		{id: 1, message: "repeated slashes"},
		{id: 2, message: "backslashes"},
	} {
		response := responses[tc.id]
		if response.Error == nil {
			t.Fatalf("MCP path rejection %d succeeded: %#v", tc.id, response)
		}
		data, ok := response.Error.Data.(map[string]any)
		if !ok || data["code"] != factile.ErrInvalidPath || !strings.Contains(response.Error.Message, tc.message) {
			t.Fatalf("MCP path rejection %d = %#v, want invalid_path containing %q", tc.id, response, tc.message)
		}
	}
}

func TestServeV2MountToolsAndReaderCards(t *testing.T) {
	tmp := t.TempDir()
	writeMCPCombinedWorkspace(t, tmp)
	writeMCPConceptFile(t, filepath.Join(tmp, "overview.md"), "Guide", "Overview", "# Overview\n\nRoot-local docs are readable.\n")
	product := filepath.Join(t.TempDir(), "product-docs")
	copyMCPBundle(t, filepath.Join("..", "..", "testdata", "bundles", "product-docs"), product, "product-docs")
	ws := factile.NewWorkspace(factile.WorkspaceOptions{WorkDir: tmp})
	input := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"factile_mount","arguments":{"source":"` + product + `","mount_path":"/engineering/docs","title":"Product Docs","read_only":true}}}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"factile_mounts","arguments":{}}}
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"factile_read","arguments":{"path":"/overview"}}}
{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"factile_list","arguments":{"path":"/engineering","brief":true}}}
{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"factile_stat","arguments":{"path":"/engineering/docs"}}}
{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"factile_unmount","arguments":{"mount_path":"/engineering/docs"}}}
`)
	var out bytes.Buffer
	if err := Serve(context.Background(), ws, input, &out, Options{}); err != nil {
		t.Fatal(err)
	}
	responses := mcpResponses(t, out.String())
	mounted := mcpStructured[factile.MountResult](t, responses[1])
	if mounted.Mount.MountPath != "/engineering/docs" || mounted.Mount.Title != "Product Docs" || mounted.Mount.Writable {
		t.Fatalf("unexpected MCP mount result: %#v", mounted)
	}
	mounts := mcpStructured[factile.MountListResult](t, responses[2])
	if !mcpHasMount(mounts.Mounts, "/engineering/docs", product) {
		t.Fatalf("unexpected MCP mounts result: %#v", mounts)
	}
	read := mcpStructured[factile.ConceptResult](t, responses[3])
	if read.Concept.Path != "/overview" || read.Concept.Frontmatter["title"] != "Overview" {
		t.Fatalf("unexpected MCP root-local read: %#v", read.Concept)
	}
	list := mcpStructured[factile.ListResult](t, responses[4])
	if !mcpHasCardPath(list.Cards, "/engineering/docs") {
		t.Fatalf("unexpected MCP mounted cards: %#v", list.Cards)
	}
	stat := mcpStructured[factile.StatResult](t, responses[5])
	if stat.Card.Path != "/engineering/docs" || stat.Card.Title != "Product Docs" || stat.Card.Writable == nil || *stat.Card.Writable {
		t.Fatalf("unexpected MCP mounted stat: %#v", stat.Card)
	}
	unmounted := mcpStructured[factile.UnmountResult](t, responses[6])
	if !unmounted.Removed || unmounted.MountPath != "/engineering/docs" {
		t.Fatalf("unexpected MCP unmount result: %#v", unmounted)
	}
	for _, stale := range []string{filepath.Join(tmp, ".factile", "library.toml"), filepath.Join(tmp, ".factile", "mounts.toml"), filepath.Join(tmp, ".factile", "knowledge-bases")} {
		if _, err := os.Stat(stale); !os.IsNotExist(err) {
			t.Fatalf("v2 MCP mount should not create stale catalog file %s, err=%v", stale, err)
		}
	}
	if _, err := os.Stat(filepath.Join(tmp, "engineering", "docs.mount.toml")); !os.IsNotExist(err) {
		t.Fatalf("expected MCP unmount to remove descriptor, err=%v", err)
	}
}

func TestMCPMountCapabilityCompatibility(t *testing.T) {
	tmp := t.TempDir()
	writeMCPCombinedWorkspace(t, tmp)
	source := filepath.Join(t.TempDir(), "source")
	copyMCPBundle(t, filepath.Join("..", "..", "testdata", "bundles", "product-docs"), source, "product-docs")
	ws := factile.NewWorkspace(factile.WorkspaceOptions{WorkDir: tmp})
	input := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"factile_mount","arguments":{"source":"` + source + `","mount_path":"/default"}}}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"factile_mount","arguments":{"source":"` + source + `","mount_path":"/writable","writable":true}}}
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"factile_mount","arguments":{"source":"` + source + `","mount_path":"/legacy-writable","read_only":false}}}
{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"factile_mount","arguments":{"source":"` + source + `","mount_path":"/conflict","writable":true,"read_only":false}}}
`)
	var out bytes.Buffer
	if err := Serve(context.Background(), ws, input, &out, Options{}); err != nil {
		t.Fatal(err)
	}
	responses := mcpResponses(t, out.String())
	defaultMount := mcpStructured[factile.MountResult](t, responses[1])
	if defaultMount.Mount.Writable {
		t.Fatalf("omitted MCP capability should be read-only: %#v", defaultMount.Mount)
	}
	writableMount := mcpStructured[factile.MountResult](t, responses[2])
	if !writableMount.Mount.Writable {
		t.Fatalf("writable MCP input should enable local writes: %#v", writableMount.Mount)
	}
	legacyMount := mcpStructured[factile.MountResult](t, responses[3])
	if !legacyMount.Mount.Writable {
		t.Fatalf("legacy read_only=false should retain writable behavior: %#v", legacyMount.Mount)
	}
	conflict := responses[4]
	if conflict.Error == nil {
		t.Fatalf("conflicting MCP capability inputs should fail validation: %#v", conflict)
	}
	errorData, ok := conflict.Error.Data.(map[string]any)
	if !ok || errorData["code"] != factile.ErrValidationFailed {
		t.Fatalf("conflicting MCP capability inputs should fail validation: %#v", conflict)
	}
	if _, err := os.Stat(filepath.Join(tmp, "conflict.mount.toml")); !os.IsNotExist(err) {
		t.Fatalf("conflicting MCP capability inputs wrote a descriptor: %v", err)
	}
}

func TestMCPGitMountRefreshAndReadOnlyVisibility(t *testing.T) {
	tmp := t.TempDir()
	writeMCPCombinedWorkspace(t, tmp)
	remote := mcpGitRemote(t)
	ws := factile.NewWorkspace(factile.WorkspaceOptions{WorkDir: tmp})
	input := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"factile_mount","arguments":{"source":"` + remote + `","mount_path":"/git","ref":"main"}}}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"factile_mounts","arguments":{}}}
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"factile_refresh","arguments":{"mount_path":"/git"}}}
{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"factile_mount","arguments":{"source":"` + remote + `","mount_path":"/writable","writable":true}}}
{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"factile_mount","arguments":{"source":"` + remote + `","mount_path":"/conflict","ref":"main","revision":"1111111111111111111111111111111111111111"}}}
{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"factile_mount","arguments":{"source":"` + remote + `","mount_path":"/empty-ref","ref":""}}}
{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"factile_mount","arguments":{"source":"` + remote + `","mount_path":"/empty-revision","revision":""}}}
{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"factile_mkdir","arguments":{"path":"/git/new"}}}
{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"factile_create","arguments":{"path":"/git/new","type":"Guide","title":"New","markdown":"# New"}}}
{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"factile_write","arguments":{"path":"/git/overview","expected_revision":"sha256:unchanged","markdown":"# Changed"}}}
{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"factile_patch","arguments":{"path":"/git/overview","expected_revision":"sha256:unchanged","set":{"status":"draft"}}}}
{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"factile_rename","arguments":{"old_path":"/git/overview","new_path":"/git/renamed","expected_revision":"sha256:unchanged"}}}
{"jsonrpc":"2.0","id":13,"method":"tools/call","params":{"name":"factile_delete","arguments":{"path":"/git/overview","expected_revision":"sha256:unchanged"}}}
{"jsonrpc":"2.0","id":14,"method":"tools/call","params":{"name":"factile_deprecate","arguments":{"path":"/git/overview","expected_revision":"sha256:unchanged","reason":"superseded"}}}
{"jsonrpc":"2.0","id":15,"method":"tools/call","params":{"name":"factile_mount","arguments":{"source":"` + remote + `","mount_path":"/sha256-lower","revision":"` + strings.Repeat("a", 64) + `"}}}
{"jsonrpc":"2.0","id":16,"method":"tools/call","params":{"name":"factile_mount","arguments":{"source":"` + remote + `","mount_path":"/sha256-upper","revision":"` + strings.Repeat("A", 64) + `"}}}
`)
	var out bytes.Buffer
	if err := Serve(context.Background(), ws, input, &out, Options{}); err != nil {
		t.Fatal(err)
	}
	responses := mcpResponses(t, out.String())
	mounted := mcpStructured[factile.MountResult](t, responses[1])
	if mounted.Mount.Kind != "git" || mounted.Mount.Ref != "main" || mounted.Mount.Writable {
		t.Fatalf("unexpected MCP Git mount: %#v", mounted)
	}
	mounts := mcpStructured[factile.MountListResult](t, responses[2])
	if len(mounts.Mounts) != 1 || mounts.Mounts[0].SourceStatus == nil || !mounts.Mounts[0].SourceStatus.SnapshotAvailable {
		t.Fatalf("MCP mounts missing Git status: %#v", mounts)
	}
	refreshed := mcpStructured[factile.RefreshResult](t, responses[3])
	if refreshed.Outcome != "unchanged" || !refreshed.Status.SnapshotAvailable {
		t.Fatalf("unexpected MCP refresh: %#v", refreshed)
	}
	for _, tc := range []struct {
		id   int
		code string
	}{{id: 4, code: factile.ErrSourceReadOnly}, {id: 5, code: factile.ErrValidationFailed}, {id: 6, code: factile.ErrValidationFailed}, {id: 7, code: factile.ErrValidationFailed}, {id: 15, code: factile.ErrValidationFailed}, {id: 16, code: factile.ErrValidationFailed}} {
		response := responses[tc.id]
		if response.Error == nil {
			t.Fatalf("MCP Git rejection %d succeeded: %#v", tc.id, response)
		}
		data, ok := response.Error.Data.(map[string]any)
		if !ok || data["code"] != tc.code {
			t.Fatalf("MCP Git rejection %d code = %#v", tc.id, response)
		}
	}
	for _, mountPath := range []string{"/sha256-lower", "/sha256-upper"} {
		descriptor := filepath.Join(tmp, strings.TrimPrefix(mountPath, "/")+".mount.toml")
		if _, err := os.Stat(descriptor); !os.IsNotExist(err) {
			t.Fatalf("64-hex MCP revision wrote %s: %v", descriptor, err)
		}
	}
	for _, id := range []int{8, 9, 10, 11, 12, 13, 14} {
		response := responses[id]
		if response.Error == nil {
			t.Fatalf("Git mutation %d should fail below the MCP adapter: %#v", id, response)
		}
		data, ok := response.Error.Data.(map[string]any)
		if !ok || data["code"] != factile.ErrSourceReadOnly {
			t.Fatalf("Git mutation %d should fail below the MCP adapter: %#v", id, response)
		}
	}

	out.Reset()
	readOnlyInput := strings.NewReader(`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"factile_refresh","arguments":{"mount_path":"/git"}}}
`)
	if err := Serve(context.Background(), ws, readOnlyInput, &out, Options{ReadOnly: true}); err != nil {
		t.Fatal(err)
	}
	readOnlyRefresh := mcpStructured[factile.RefreshResult](t, mcpResponses(t, out.String())[6])
	if readOnlyRefresh.MountPath != "/git" {
		t.Fatalf("read-only MCP refresh failed: %#v", readOnlyRefresh)
	}

	out.Reset()
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	canceledInput := strings.NewReader(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"factile_refresh","arguments":{"mount_path":"/git"}}}
`)
	if err := Serve(canceledCtx, ws, canceledInput, &out, Options{ReadOnly: true}); err != nil {
		t.Fatal(err)
	}
	canceled := mcpResponses(t, out.String())[7]
	if canceled.Error == nil || !strings.Contains(canceled.Error.Message, "context canceled") {
		t.Fatalf("canceled MCP refresh did not preserve cancellation: %#v", canceled)
	}
}

func TestMCPGitMountUsesCachedSnapshotWhenGitIsUnavailable(t *testing.T) {
	root := t.TempDir()
	writeMCPCombinedWorkspace(t, root)
	remote := mcpGitRemote(t)
	ws := factile.NewWorkspace(factile.WorkspaceOptions{WorkDir: root})
	if _, err := ws.Mount(context.Background(), remote, "/git", factile.MountOptions{}); err != nil {
		t.Fatal(err)
	}
	cache, err := gitsource.OpenCache(vfs.WorkspaceContext{
		WorkspaceDir: root,
		StateDir:     filepath.Join(root, vfs.StateDirname),
	}, gitsource.NewRunner())
	if err != nil {
		t.Fatal(err)
	}
	entry, err := cache.Entry("/git", remote)
	if err != nil {
		t.Fatal(err)
	}
	state, err := cache.ReadState(entry)
	if err != nil {
		t.Fatal(err)
	}
	state.LastAttemptAt = time.Now().Add(-25 * time.Hour).UTC().Format(time.RFC3339Nano)
	if err := cache.WriteState(entry, state); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "uncached.mount.toml"), []byte("source = \""+remote+"\"\nwritable = false\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("PATH", t.TempDir())
	input := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"factile_read","arguments":{"path":"/git/overview"}}}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"factile_refresh","arguments":{"mount_path":"/git"}}}
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"factile_read","arguments":{"path":"/uncached/overview"}}}
`)
	var out bytes.Buffer
	if err := Serve(context.Background(), ws, input, &out, Options{}); err != nil {
		t.Fatal(err)
	}
	responses := mcpResponses(t, out.String())
	read := mcpStructured[factile.ConceptResult](t, responses[1])
	if read.Concept.Path != "/git/overview" {
		t.Fatalf("cached MCP read with missing Git = %#v", read)
	}
	refreshed := mcpStructured[factile.RefreshResult](t, responses[2])
	if refreshed.Outcome != "stale" || refreshed.Warning == nil {
		t.Fatalf("cached MCP refresh with missing Git = %#v", refreshed)
	}
	failed := responses[3]
	if failed.Error == nil {
		t.Fatalf("uncached MCP read with missing Git succeeded: %#v", failed)
	}
	data, ok := failed.Error.Data.(map[string]any)
	if !ok || data["code"] != factile.ErrRemoteSourceUnavailable {
		t.Fatalf("uncached MCP missing-Git error = %#v", failed)
	}
}

func TestMCPRejectsEmptyGitURIDelimitersBeforeMutation(t *testing.T) {
	root := t.TempDir()
	writeMCPCombinedWorkspace(t, root)
	ws := factile.NewWorkspace(factile.WorkspaceOptions{WorkDir: root})
	input := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"factile_mount","arguments":{"source":"https://example.test/repository.git?","mount_path":"/native-query"}}}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"factile_mount","arguments":{"source":"https://example.test/repository.git#","mount_path":"/native-fragment"}}}
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"factile_mount","arguments":{"source":"git+https://example.test/repository.git?","mount_path":"/git-plus-query"}}}
{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"factile_mount","arguments":{"source":"git+https://example.test/repository.git#","mount_path":"/git-plus-fragment"}}}
`)
	var out bytes.Buffer
	if err := Serve(context.Background(), ws, input, &out, Options{}); err != nil {
		t.Fatal(err)
	}
	responses := mcpResponses(t, out.String())
	for id := 1; id <= 4; id++ {
		response := responses[id]
		if response.Error == nil {
			t.Fatalf("empty URI delimiter request %d succeeded: %#v", id, response)
		}
		data, ok := response.Error.Data.(map[string]any)
		if !ok || data["code"] != factile.ErrValidationFailed {
			t.Fatalf("empty URI delimiter request %d error = %#v", id, response)
		}
	}
	for _, mountPath := range []string{"/native-query", "/native-fragment", "/git-plus-query", "/git-plus-fragment"} {
		descriptor := filepath.Join(root, strings.TrimPrefix(mountPath, "/")+".mount.toml")
		if _, err := os.Stat(descriptor); !os.IsNotExist(err) {
			t.Fatalf("empty URI delimiter MCP request wrote %s: %v", descriptor, err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, ".factile", "cache")); !os.IsNotExist(err) {
		t.Fatalf("empty URI delimiter MCP requests initialized Git cache: %v", err)
	}
}

func TestMCPGitStatusRedactsInvalidHandAuthoredSource(t *testing.T) {
	root := t.TempDir()
	writeMCPCombinedWorkspace(t, root)
	source := "https://alice:correct-horse@example.test/private.git?token=hunter2"
	if err := os.WriteFile(filepath.Join(root, "private.mount.toml"), []byte("source = \""+source+"\"\nwritable = false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ws := factile.NewWorkspace(factile.WorkspaceOptions{WorkDir: root})
	input := strings.NewReader("{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"tools/call\",\"params\":{\"name\":\"factile_mounts\",\"arguments\":{}}}\n")
	var out bytes.Buffer
	if err := Serve(context.Background(), ws, input, &out, Options{ReadOnly: true}); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	if !strings.Contains(text, "[redacted]") || !strings.Contains(text, `"last_error_code":"validation_failed"`) {
		t.Fatalf("invalid descriptor status was not safely rendered: %s", text)
	}
	for _, secret := range []string{"alice", "correct-horse", "hunter2", source} {
		if strings.Contains(text, secret) {
			t.Fatalf("MCP status exposed %q: %s", secret, text)
		}
	}
}

func TestServeMkdirTool(t *testing.T) {
	workspace := mcpWorkspace(t)
	ws := factile.NewWorkspace(factile.WorkspaceOptions{Workspace: workspace})
	input := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"factile_mkdir","arguments":{"path":"/product-docs/guides","title":"Guides","bundle":true}}}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"factile_read","arguments":{"path":"/product-docs/guides/overview"}}}
`)
	var out bytes.Buffer
	if err := Serve(context.Background(), ws, input, &out, Options{}); err != nil {
		t.Fatal(err)
	}
	responses := mcpResponses(t, out.String())
	made := mcpStructured[factile.DirectoryResult](t, responses[1])
	if made.Directory.Path != "/product-docs/guides" || !made.Directory.Created || !mcpHasString(made.Directory.Files, "/product-docs/guides/index.md") || !mcpHasString(made.Directory.Files, "/product-docs/guides/log.md") || !mcpHasString(made.Directory.Files, "/product-docs/guides/overview.md") {
		t.Fatalf("unexpected MCP mkdir result: %#v", made.Directory)
	}
	overview := mcpStructured[factile.ConceptResult](t, responses[2])
	if overview.Concept.Path != "/product-docs/guides/overview" || overview.Concept.Frontmatter["title"] != "Guides Overview" {
		t.Fatalf("unexpected MCP mkdir overview: %#v", overview.Concept)
	}
}

func TestServeMountedSourceReaderToolsUseAllSources(t *testing.T) {
	workspaceDir := mcpV2Workspace(t)
	ws := factile.NewWorkspace(factile.WorkspaceOptions{WorkDir: workspaceDir})
	input := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"factile_list","arguments":{"path":"/engineering","brief":true}}}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"factile_search","arguments":{"path":"/engineering","query":"setup"}}}
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"factile_context","arguments":{"path":"/engineering","query":"setup"}}}
{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"factile_graph","arguments":{"path":"/engineering"}}}
`)
	var out bytes.Buffer
	if err := Serve(context.Background(), ws, input, &out, Options{ReadOnly: true}); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, expected := range []string{
		`"path":"/engineering/django"`,
		`"path":"/engineering/common"`,
		`"path":"/engineering/playbook"`,
		`"path":"/engineering/common/guides/setup"`,
		`"path":"/engineering/playbook/guides/setup"`,
	} {
		if !strings.Contains(text, expected) {
			t.Fatalf("mounted source reader MCP output missing %s:\n%s", expected, text)
		}
	}
}

func TestServeViewToolsAndReaderFilters(t *testing.T) {
	workspaceDir := t.TempDir()
	writeMCPCombinedWorkspace(t, workspaceDir)
	product := filepath.Join(t.TempDir(), "product-docs")
	copyMCPBundle(t, filepath.Join("..", "..", "testdata", "bundles", "product-docs"), product, "product-docs")
	if err := os.MkdirAll(filepath.Join(workspaceDir, "engineering"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspaceDir, "engineering", "django.mount.toml"), []byte(`source = "`+product+`"
writable = true
title = "Django"
`), 0o644); err != nil {
		t.Fatal(err)
	}
	writeMCPConceptFile(t, filepath.Join(workspaceDir, "legacy", "notes", "legacy.md"), "Guide", "Legacy", "# Legacy\n\nLegacy note.\n")
	ws := factile.NewWorkspace(factile.WorkspaceOptions{WorkDir: workspaceDir})
	workflowPath := "/engineering/django/workflows/invoice-import"
	runbookPath := "/engineering/django/runbooks/ocr-failure"
	legacyPath := "/legacy/notes/legacy"

	var writeOut bytes.Buffer
	setInput := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"factile_view_set","arguments":{"id":"invoice","title":"Invoice","description":"Invoice workflow and support notes.","paths":["` + workflowPath + `","` + runbookPath + `","/legacy"]}}}
`)
	if err := Serve(context.Background(), ws, setInput, &writeOut, Options{}); err != nil {
		t.Fatal(err)
	}
	setResponses := mcpResponses(t, writeOut.String())
	set := mcpStructured[factile.ViewResult](t, setResponses[1])
	if set.Action != "created" || set.View.ID != "invoice" || len(set.View.Paths) != 3 {
		t.Fatalf("unexpected MCP view set: %#v", set)
	}
	if _, err := os.Stat(filepath.Join(workspaceDir, "factile.views.toml")); err != nil {
		t.Fatalf("expected MCP view set to write factile.views.toml: %v", err)
	}
	if _, err := os.Stat(filepath.Join(workspaceDir, ".factile", "library.toml")); !os.IsNotExist(err) {
		t.Fatalf("MCP view set should not create library.toml, err=%v", err)
	}

	readOnlyInput := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"factile_view_list","arguments":{}}}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"factile_view_inspect","arguments":{"id":"invoice"}}}
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"factile_list","arguments":{"path":"/","view":"invoice"}}}
{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"factile_search","arguments":{"path":"/","query":"setup","view":"invoice"}}}
{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"factile_context","arguments":{"path":"/engineering","query":"posted","view":"invoice"}}}
{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"factile_graph","arguments":{"path":"/engineering","view":"invoice"}}}
{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"factile_validate","arguments":{"path":"/engineering","view":"invoice"}}}
`)
	var readOnlyOut bytes.Buffer
	if err := Serve(context.Background(), ws, readOnlyInput, &readOnlyOut, Options{ReadOnly: true}); err != nil {
		t.Fatal(err)
	}
	responses := mcpResponses(t, readOnlyOut.String())
	views := mcpStructured[factile.ViewListResult](t, responses[1])
	if len(views.Views) != 1 || views.Views[0].ID != "invoice" {
		t.Fatalf("unexpected MCP view list: %#v", views)
	}
	inspected := mcpStructured[factile.ViewResult](t, responses[2])
	if inspected.View.ID != "invoice" || inspected.View.Title != "Invoice" {
		t.Fatalf("unexpected MCP view inspect: %#v", inspected)
	}
	list := mcpStructured[factile.ListResult](t, responses[3])
	if !mcpHasFolderPath(list.Folders, "/engineering") || !mcpHasFolderPath(list.Folders, "/legacy") {
		t.Fatalf("unexpected MCP list --view: %#v", list)
	}
	search := mcpStructured[factile.SearchResults](t, responses[4])
	for _, result := range search.Results {
		if result.Concept.Path != workflowPath && result.Concept.Path != runbookPath && result.Concept.Path != legacyPath {
			t.Fatalf("MCP search --view leaked out-of-view docs: %#v", search.Results)
		}
	}
	contextPack := mcpStructured[factile.ContextPack](t, responses[5])
	if !mcpHasConceptPath(contextPack.Concepts, workflowPath) || !mcpHasConceptPath(contextPack.Concepts, runbookPath) || mcpHasConceptPath(contextPack.Concepts, legacyPath) {
		t.Fatalf("unexpected MCP context --view: %#v", contextPack)
	}
	graph := mcpStructured[factile.GraphResult](t, responses[6])
	if !mcpHasGraphNodePath(graph.Nodes, workflowPath) || !mcpHasGraphNodePath(graph.Nodes, runbookPath) || !mcpHasGraphEdge(graph.Edges, workflowPath, runbookPath, "markdown_link") {
		t.Fatalf("unexpected MCP graph --view: %#v", graph)
	}
	validated := mcpStructured[factile.ValidationResult](t, responses[7])
	if !validated.Valid || len(validated.Issues) != 0 {
		t.Fatalf("unexpected MCP validate --view: %#v", validated)
	}

	writeOut.Reset()
	deleteInput := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"factile_view_delete","arguments":{"id":"invoice"}}}
`)
	if err := Serve(context.Background(), ws, deleteInput, &writeOut, Options{}); err != nil {
		t.Fatal(err)
	}
	deleted := mcpStructured[factile.ViewDeleteResult](t, mcpResponses(t, writeOut.String())[1])
	if !deleted.Deleted || deleted.ID != "invoice" {
		t.Fatalf("unexpected MCP view delete: %#v", deleted)
	}
}

func TestServeUsesOneWorkspaceFromEveryInvocationContext(t *testing.T) {
	base := t.TempDir()
	workspace := filepath.Join(base, "workspace")
	rootBundle := filepath.Join(workspace, "docs")
	secondary := filepath.Join(workspace, "bundles", "reference")
	writeMCPWorkspaceManifest(t, workspace, "docs")
	writeMCPBundleManifest(t, rootBundle, "docs")
	writeMCPBundleManifest(t, secondary, "reference")
	writeMCPConceptFile(t, filepath.Join(rootBundle, "overview.md"), "Reference", "Outer Overview", "# Outer Overview\n")
	writeMCPConceptFile(t, filepath.Join(secondary, "guide.md"), "Guide", "Reference Guide", "# Reference Guide\n")
	writeMCPFile(t, filepath.Join(rootBundle, "reference.mount.toml"), `source = "../bundles/reference"
writable = false
title = "Reference"
`)
	writeMCPFile(t, filepath.Join(workspace, "factile.views.toml"), `[[views]]
id = "all"
title = "All"
paths = ["/overview", "/reference"]
`)

	workDirs := []string{
		workspace,
		filepath.Join(rootBundle, "guides", "deep"),
		filepath.Join(secondary, "notes", "deep"),
	}
	for _, workDir := range workDirs {
		if err := os.MkdirAll(workDir, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Run(filepath.ToSlash(workDir), func(t *testing.T) {
			ws := factile.NewWorkspace(factile.WorkspaceOptions{WorkDir: workDir})
			input := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"factile_read","arguments":{"path":"/overview"}}}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"factile_read","arguments":{"path":"/reference/guide"}}}
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"factile_view_list","arguments":{}}}
{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"factile_mounts","arguments":{}}}
`)
			var out bytes.Buffer
			if err := Serve(context.Background(), ws, input, &out, Options{ReadOnly: true}); err != nil {
				t.Fatal(err)
			}
			responses := mcpResponses(t, out.String())
			root := mcpStructured[factile.ConceptResult](t, responses[1])
			mounted := mcpStructured[factile.ConceptResult](t, responses[2])
			views := mcpStructured[factile.ViewListResult](t, responses[3])
			mounts := mcpStructured[factile.MountListResult](t, responses[4])
			if root.Concept.Frontmatter["title"] != "Outer Overview" || mounted.Concept.Frontmatter["title"] != "Reference Guide" {
				t.Fatalf("invocation context changed logical knowledge: root=%#v mounted=%#v", root.Concept, mounted.Concept)
			}
			if len(views.Views) != 1 || views.Views[0].ID != "all" || !mcpHasMountPath(mounts.Mounts, "/reference") {
				t.Fatalf("invocation context changed workspace views or mounts: views=%#v mounts=%#v", views, mounts)
			}
		})
	}
	if _, err := os.Stat(filepath.Join(workspace, vfs.StateDirname)); !os.IsNotExist(err) {
		t.Fatalf("read-only MCP workspace access created state: %v", err)
	}
}

func TestServeSelectsNestedWorkspaceAndHonorsExplicitOverride(t *testing.T) {
	base := t.TempDir()
	outer := filepath.Join(base, "outer")
	nested := filepath.Join(outer, "nested")
	writeMCPCombinedWorkspace(t, outer)
	writeMCPCombinedWorkspace(t, nested)
	writeMCPConceptFile(t, filepath.Join(outer, "overview.md"), "Reference", "Outer", "# Outer\n")
	writeMCPConceptFile(t, filepath.Join(nested, "overview.md"), "Reference", "Nested", "# Nested\n")
	workDir := filepath.Join(nested, "src", "deep")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name      string
		opts      factile.WorkspaceOptions
		wantTitle string
	}{
		{name: "nearest nested", opts: factile.WorkspaceOptions{WorkDir: workDir}, wantTitle: "Nested"},
		{name: "explicit outer", opts: factile.WorkspaceOptions{Workspace: outer, WorkDir: workDir}, wantTitle: "Outer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"factile_read","arguments":{"path":"/overview"}}}
`)
			var out bytes.Buffer
			if err := Serve(context.Background(), factile.NewWorkspace(tc.opts), input, &out, Options{ReadOnly: true}); err != nil {
				t.Fatal(err)
			}
			result := mcpStructured[factile.ConceptResult](t, mcpResponses(t, out.String())[1])
			if result.Concept.Frontmatter["title"] != tc.wantTitle {
				t.Fatalf("selected title = %v, want %s", result.Concept.Frontmatter["title"], tc.wantTitle)
			}
		})
	}
}

func TestServeRejectsMissingWorkspaceBeforeProtocolOutput(t *testing.T) {
	workDir := t.TempDir()
	ws := factile.NewWorkspace(factile.WorkspaceOptions{WorkDir: workDir})
	input := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize"}
`)
	var out bytes.Buffer
	err := Serve(context.Background(), ws, input, &out, Options{ReadOnly: true})
	if factile.ErrorCode(err) != factile.ErrNoActiveWorkspace {
		t.Fatalf("Serve error = %T %v, want no_active_workspace", err, err)
	}
	if out.Len() != 0 {
		t.Fatalf("missing workspace produced protocol output: %s", out.String())
	}
	if _, err := os.Stat(filepath.Join(workDir, vfs.StateDirname)); !os.IsNotExist(err) {
		t.Fatalf("rejected MCP startup created state: %v", err)
	}
}

func TestServeStructuredContentContracts(t *testing.T) {
	workspace := mcpWorkspace(t)
	ws := factile.NewWorkspace(factile.WorkspaceOptions{Workspace: workspace})
	input := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"factile_read","arguments":{"path":"/product-docs/workflows/invoice-import"}}}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"factile_list","arguments":{"path":"/product-docs"}}}
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"factile_search","arguments":{"path":"/product-docs","query":"invoice"}}}
{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"factile_context","arguments":{"path":"/product-docs","query":"invoice import workflow"}}}
{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"factile_graph","arguments":{"path":"/product-docs"}}}
{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"factile_validate","arguments":{"path":"/product-docs"}}}
`)
	var out bytes.Buffer
	if err := Serve(context.Background(), ws, input, &out, Options{}); err != nil {
		t.Fatal(err)
	}
	responses := mcpResponses(t, out.String())

	read := mcpStructured[factile.ConceptResult](t, responses[1])
	if read.Concept.Path != "/product-docs/workflows/invoice-import" || read.Concept.Frontmatter["type"] != "Workflow" {
		t.Fatalf("unexpected MCP read contract: %#v", read)
	}
	list := mcpStructured[factile.ListResult](t, responses[2])
	if list.Path != "/product-docs" || !mcpHasFolderPath(list.Folders, "/product-docs/runbooks") || !mcpHasFolderPath(list.Folders, "/product-docs/workflows") {
		t.Fatalf("unexpected MCP list contract: %#v", list)
	}
	search := mcpStructured[factile.SearchResults](t, responses[3])
	if search.Query != "invoice" || len(search.Results) == 0 || search.Results[0].Concept.Path != "/product-docs/workflows/invoice-import" {
		t.Fatalf("unexpected MCP search contract: %#v", search)
	}
	contextPack := mcpStructured[factile.ContextPack](t, responses[4])
	if contextPack.Query != "invoice import workflow" || !mcpHasConceptPath(contextPack.Concepts, "/product-docs/workflows/invoice-import") {
		t.Fatalf("unexpected MCP context contract: %#v", contextPack)
	}
	graph := mcpStructured[factile.GraphResult](t, responses[5])
	if !mcpHasGraphEdge(graph.Edges, "/product-docs/workflows/invoice-import", "/product-docs/runbooks/ocr-failure", "markdown_link") {
		t.Fatalf("unexpected MCP graph contract: %#v", graph)
	}
	validation := mcpStructured[factile.ValidationResult](t, responses[6])
	if validation.Path != "/product-docs" || !validation.Valid || len(validation.Issues) != 0 {
		t.Fatalf("unexpected MCP validate contract: %#v", validation)
	}
	var validationPayload map[string]json.RawMessage
	if err := json.Unmarshal(responses[6].Result.StructuredContent, &validationPayload); err != nil {
		t.Fatalf("MCP validation structured content did not parse: %v", err)
	}
	if string(validationPayload["issues"]) != "[]" {
		t.Fatalf("clean MCP validation issues = %s, want []", validationPayload["issues"])
	}
}

func TestMCPNaturalQuestionSearchPreservesOriginalQuery(t *testing.T) {
	workspace := mcpWorkspace(t)
	ws := factile.NewWorkspace(factile.WorkspaceOptions{Workspace: workspace})
	const query = "what does invoice import?"
	input := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"factile_search","arguments":{"path":"/product-docs","query":"what does invoice import?"}}}
`)
	var out bytes.Buffer
	if err := Serve(context.Background(), ws, input, &out, Options{ReadOnly: true}); err != nil {
		t.Fatal(err)
	}
	results := mcpStructured[factile.SearchResults](t, mcpResponses(t, out.String())[1])
	if results.Query != query || len(results.Results) == 0 || results.Results[0].Concept.Path != "/product-docs/workflows/invoice-import" {
		t.Fatalf("natural question search = %#v", results)
	}
	if !strings.Contains(strings.ToLower(results.Results[0].Snippet), "invoice") {
		t.Fatalf("natural question snippet does not use a substantive term: %q", results.Results[0].Snippet)
	}
}

func TestMCPTokenAwareSearchStructuredContent(t *testing.T) {
	workspace := filepath.Join("..", "..", "testdata", "bundles", "search-relevance")
	ws := factile.NewWorkspace(factile.WorkspaceOptions{Workspace: workspace})
	input := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"factile_search","arguments":{"path":"/","query":"CAT?"}}}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"factile_search","arguments":{"path":"/","query":"factile:test/path"}}}
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"factile_search","arguments":{"path":"/","query":"how should an existing repository align with shared engineering practices?"}}}
{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"factile_search","arguments":{"path":"/","query":"lumen harbor"}}}
`)
	var out bytes.Buffer
	if err := Serve(context.Background(), ws, input, &out, Options{ReadOnly: true}); err != nil {
		t.Fatal(err)
	}
	responses := mcpResponses(t, out.String())
	plain := mcpStructured[factile.SearchResults](t, responses[1])
	if plain.Query != "CAT?" || len(plain.Results) != 1 || plain.Results[0].Concept.Path != "/guides/cat" {
		t.Fatalf("token-aware MCP search = %#v", plain)
	}
	identifier := mcpStructured[factile.SearchResults](t, responses[2])
	if identifier.Query != "factile:test/path" || len(identifier.Results) != 1 || identifier.Results[0].Concept.Path != "/guides/identifiers" {
		t.Fatalf("literal identifier MCP search = %#v", identifier)
	}
	ranked := mcpStructured[factile.SearchResults](t, responses[3])
	if len(ranked.Results) < 3 || ranked.Results[0].Concept.Path != "/workflows/project-alignment" {
		t.Fatalf("coverage-ranked MCP search = %#v", ranked)
	}
	passage := mcpStructured[factile.SearchResults](t, responses[4])
	if len(passage.Results) != 2 ||
		passage.Results[0].Concept.Path != "/guides/passage-recovery" ||
		passage.Results[0].Score != 7 ||
		!strings.Contains(passage.Results[0].Snippet, "## Recovery procedure") {
		t.Fatalf("passage-ranked MCP search = %#v", passage)
	}
}

func TestServeIgnoresInitializedNotification(t *testing.T) {
	workspace := mcpWorkspace(t)
	ws := factile.NewWorkspace(factile.WorkspaceOptions{Workspace: workspace})
	input := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"codex","version":"test"}}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/list"}
`)
	var out bytes.Buffer
	if err := Serve(context.Background(), ws, input, &out, Options{}); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected responses only for requests, got %d lines:\n%s", len(lines), out.String())
	}
	if strings.Contains(out.String(), "notifications/initialized") || strings.Contains(out.String(), "Unsupported MCP method") {
		t.Fatalf("notification produced an MCP error response:\n%s", out.String())
	}
	if !strings.Contains(lines[1], `"inputSchema"`) {
		t.Fatalf("tools/list response did not include tool input schemas:\n%s", lines[1])
	}
}

func TestServeTraceFile(t *testing.T) {
	workspace := mcpWorkspace(t)
	traceFile := filepath.Join(t.TempDir(), "usage.jsonl")
	t.Setenv("FACTILE_TRACE_FILE", traceFile)
	ws := factile.NewWorkspace(factile.WorkspaceOptions{Workspace: workspace})
	input := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"factile_read","arguments":{"path":"/product-docs/workflows/invoice-import"}}}
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"factile_list","arguments":{"path":"/product-docs","brief":true}}}
`)
	var out bytes.Buffer
	if err := Serve(context.Background(), ws, input, &out, Options{}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(traceFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"surface":"mcp"`) || !strings.Contains(string(data), `"command":"factile_read"`) {
		t.Fatalf("unexpected trace data: %s", string(data))
	}
	if !strings.Contains(string(data), `"command":"factile_list --brief"`) {
		t.Fatalf("brief list trace missing: %s", string(data))
	}
}

func mcpWorkspace(t *testing.T) string {
	t.Helper()
	parent := t.TempDir()
	workspace := filepath.Join(parent, "workspace")
	product := filepath.Join(parent, "product-docs")
	writeMCPCombinedWorkspace(t, workspace)
	copyMCPBundle(t, filepath.Join("..", "..", "testdata", "bundles", "product-docs"), product, "product-docs")
	writeMCPFile(t, filepath.Join(workspace, "product-docs.mount.toml"), `source = "../product-docs"
writable = true
`)
	return workspace
}

func mcpV2Workspace(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	workspace := filepath.Join(tmp, "workspace")
	writeMCPCombinedWorkspace(t, workspace)
	copyMCPBundle(t, filepath.Join("..", "..", "testdata", "bundles", "product-docs"), filepath.Join(tmp, "bundles", "product-docs"), "product-docs")
	copyMCPBundle(t, filepath.Join("..", "..", "testdata", "bundles", "shared-guides"), filepath.Join(tmp, "bundles", "shared-guides"), "shared-guides")
	writeMCPFile(t, filepath.Join(workspace, "engineering", "common.mount.toml"), `source = "../../bundles/shared-guides"
writable = false
title = "Common Engineering Guides"
description = "Shared setup and operating guides."
trust = "shared"
`)
	writeMCPFile(t, filepath.Join(workspace, "engineering", "django.mount.toml"), `source = "../../bundles/product-docs"
writable = true
title = "Django Product Docs"
description = "Product workflow and runbook examples."
when_to_use = "Use when working on invoice import workflows or runbooks."
trust = "local"
`)
	writeMCPFile(t, filepath.Join(workspace, "engineering", "playbook.mount.toml"), `source = "../../bundles/shared-guides"
writable = false
title = "Engineering Playbook"
description = "The same shared guides mounted at another path."
trust = "shared"
`)
	copyMCPDir(t, filepath.Join("..", "..", "testdata", "bundles", "legacy-notes"), filepath.Join(workspace, "legacy"))
	return workspace
}

func writeMCPFile(t *testing.T, filename string, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(filename), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filename, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeMCPCombinedWorkspace(t *testing.T, root string) {
	t.Helper()
	writeMCPFile(t, filepath.Join(root, "factile.toml"), `version = 2

[workspace]
root = "."

[bundle]
name = "test"
title = "Test"
`)
}

func writeMCPWorkspaceManifest(t *testing.T, root, bundleRoot string) {
	t.Helper()
	writeMCPFile(t, filepath.Join(root, "factile.toml"), `version = 2

[workspace]
root = "`+bundleRoot+`"
`)
}

func writeMCPBundleManifest(t *testing.T, root string, name string) {
	t.Helper()
	writeMCPFile(t, filepath.Join(root, "factile.toml"), `version = 2

[bundle]
name = "`+name+`"
title = "Test Bundle"
`)
}

func writeMCPConceptFile(t *testing.T, filename string, typ string, title string, markdown string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(filename), 0o755); err != nil {
		t.Fatal(err)
	}
	data := `---
type: ` + typ + `
title: ` + title + `
---

` + markdown
	if err := os.WriteFile(filename, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func mcpGitRemote(t *testing.T) string {
	t.Helper()
	source := filepath.Join(t.TempDir(), "source")
	writeMCPBundleManifest(t, source, "git-fixture")
	writeMCPConceptFile(t, filepath.Join(source, "overview.md"), "Reference", "Git Fixture", "# Git Fixture\n")
	mcpGitRun(t, "", "init", "--", source)
	mcpGitRun(t, source, "config", "--local", "--", "user.name", "Factile Test")
	mcpGitRun(t, source, "config", "--local", "--", "user.email", "factile@example.test")
	mcpGitRun(t, source, "add", "--", ".")
	mcpGitRun(t, source, "commit", "-m", "fixture")
	mcpGitRun(t, source, "branch", "-M", "main")
	remotePath := filepath.Join(t.TempDir(), "remote.git")
	mcpGitRun(t, "", "clone", "--bare", "--", source, remotePath)
	absolute, err := filepath.Abs(remotePath)
	if err != nil {
		t.Fatal(err)
	}
	return (&url.URL{Scheme: "file", Path: filepath.ToSlash(absolute)}).String()
}

func mcpGitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	if _, err := gitsource.NewRunner().Run(context.Background(), dir, args...); err != nil {
		t.Fatalf("git %s: %v", strings.Join(args, " "), err)
	}
}

func copyMCPDir(t *testing.T, src, dst string) {
	t.Helper()
	entries, err := os.ReadDir(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		from := filepath.Join(src, entry.Name())
		to := filepath.Join(dst, entry.Name())
		if entry.IsDir() {
			copyMCPDir(t, from, to)
			continue
		}
		data, err := os.ReadFile(from)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(to, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func copyMCPBundle(t *testing.T, src, dst, name string) {
	t.Helper()
	copyMCPDir(t, src, dst)
	writeMCPBundleManifest(t, dst, name)
}

type mcpTestResponse struct {
	JSONRPC string            `json:"jsonrpc"`
	ID      int               `json:"id"`
	Result  mcpTestCallResult `json:"result"`
	Error   *rpcError         `json:"error,omitempty"`
}

type mcpTestCallResult struct {
	Content           []mcpTestContent `json:"content"`
	StructuredContent json.RawMessage  `json:"structuredContent"`
}

type mcpTestContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

func mcpResponses(t *testing.T, output string) map[int]mcpTestResponse {
	t.Helper()
	responses := map[int]mcpTestResponse{}
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var response mcpTestResponse
		if err := json.Unmarshal([]byte(line), &response); err != nil {
			t.Fatalf("MCP response did not parse: %v\n%s", err, line)
		}
		if response.JSONRPC != "2.0" {
			t.Fatalf("unexpected MCP jsonrpc value: %#v", response)
		}
		responses[response.ID] = response
	}
	return responses
}

func mcpStructured[T any](t *testing.T, response mcpTestResponse) T {
	t.Helper()
	if response.Error != nil {
		t.Fatalf("unexpected MCP error: %#v", response.Error)
	}
	if len(response.Result.Content) != 1 || response.Result.Content[0].Type != "text" {
		t.Fatalf("unexpected MCP content shape: %#v", response.Result.Content)
	}
	if len(response.Result.StructuredContent) == 0 {
		t.Fatalf("missing MCP structuredContent: %#v", response)
	}
	var textValue any
	if err := json.Unmarshal([]byte(response.Result.Content[0].Text), &textValue); err != nil {
		t.Fatalf("MCP text content did not contain JSON: %v\n%s", err, response.Result.Content[0].Text)
	}
	var structuredValue any
	if err := json.Unmarshal(response.Result.StructuredContent, &structuredValue); err != nil {
		t.Fatalf("MCP structuredContent did not parse: %v\n%s", err, string(response.Result.StructuredContent))
	}
	textJSON, err := json.Marshal(textValue)
	if err != nil {
		t.Fatal(err)
	}
	structuredJSON, err := json.Marshal(structuredValue)
	if err != nil {
		t.Fatal(err)
	}
	if string(textJSON) != string(structuredJSON) {
		t.Fatalf("MCP text JSON and structuredContent differed:\ntext=%s\nstructured=%s", textJSON, structuredJSON)
	}
	var value T
	if err := json.Unmarshal(response.Result.StructuredContent, &value); err != nil {
		t.Fatalf("MCP structuredContent did not match contract: %v\n%s", err, string(response.Result.StructuredContent))
	}
	return value
}

func mcpHasFolderPath(folders []factile.FolderSummary, path string) bool {
	for _, folder := range folders {
		if folder.Path == path {
			return true
		}
	}
	return false
}

func mcpHasCardPath(cards []factile.CardSummary, path string) bool {
	for _, card := range cards {
		if card.Path == path {
			return true
		}
	}
	return false
}

func mcpHasMount(mounts []factile.Mount, mountPath string, source string) bool {
	for _, mount := range mounts {
		if mount.MountPath == mountPath && mount.Source == source {
			return true
		}
	}
	return false
}

func mcpHasMountPath(mounts []factile.Mount, mountPath string) bool {
	for _, mount := range mounts {
		if mount.MountPath == mountPath {
			return true
		}
	}
	return false
}

func mcpHasString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func mcpHasConceptPath(concepts []factile.Concept, path string) bool {
	for _, concept := range concepts {
		if concept.Path == path {
			return true
		}
	}
	return false
}

func mcpHasSearchResultPath(results []factile.SearchResult, path string) bool {
	for _, result := range results {
		if result.Concept.Path == path {
			return true
		}
	}
	return false
}

func mcpHasGraphNodePath(nodes []factile.GraphNode, path string) bool {
	for _, node := range nodes {
		if node.Concept.Path == path {
			return true
		}
	}
	return false
}

func mcpHasGraphEdge(edges []factile.GraphEdge, from string, to string, kind string) bool {
	for _, edge := range edges {
		if edge.From == from && edge.To == to && edge.Kind == kind {
			return true
		}
	}
	return false
}

func TestPatchSchemaAndReadOnlyGate(t *testing.T) {
	ws := factile.NewWorkspace(factile.WorkspaceOptions{Workspace: mcpWorkspace(t)})
	server := New(ws, Options{})
	found := false
	for _, tool := range server.Tools() {
		if tool.Name != "factile_patch" {
			continue
		}
		found = true
		props := tool.InputSchema["properties"].(map[string]any)
		for _, key := range []string{"operations", "brief", "diff"} {
			if props[key] == nil {
				t.Fatalf("missing %s", key)
			}
		}
		operations := props["operations"].(map[string]any)
		if operations["items"].(map[string]any)["additionalProperties"] != false {
			t.Fatal("operation schema allows typos")
		}
	}
	if !found {
		t.Fatal("missing patch tool")
	}
	for _, args := range []map[string]any{
		{"path": "/index", "expected_revision": "old", "operations": []any{map[string]any{"op": "replace_text", "old": "a", "new": "b"}}, "brief": true},
		{"path": "/log", "replace_body": "changed"},
	} {
		_, err := New(ws, Options{ReadOnly: true}).callTool(context.Background(), "factile_patch", args)
		if factile.ErrorCode(err) != factile.ErrSourceReadOnly {
			t.Fatalf("read only patch: %v", err)
		}
	}
	for _, args := range []map[string]any{
		{"path": "/index", "operations": []any{map[string]any{"op": "replace_text", "old": "a", "typo": true}}},
		{"path": "/index", "brief": "yes"},
	} {
		_, err := server.callTool(context.Background(), "factile_patch", args)
		if factile.ErrorCode(err) != factile.ErrInvalidPatch {
			t.Fatalf("bad patch arguments: %v", err)
		}
	}
}

func TestReadOnlyReferences(t *testing.T) {
	dir := t.TempDir()
	writeMCPWorkspaceManifest(t, dir, "docs")
	writeMCPBundleManifest(t, filepath.Join(dir, "docs"), "acme")
	if err := os.WriteFile(filepath.Join(dir, "docs", "start.md"), []byte("---\ntype: Guide\n---\nWelcome\n"), 0600); err != nil {
		t.Fatal(err)
	}
	server := New(factile.NewWorkspace(factile.WorkspaceOptions{Workspace: dir}), Options{ReadOnly: true})
	got, err := server.callTool(context.Background(), "factile_reference", map[string]any{"path": "/start"})
	if err != nil {
		t.Fatal(err)
	}
	raw := got.(map[string]string)["url"]
	if raw != "https://factile.com/r/#acme/start" {
		t.Fatal(raw)
	}
	for _, input := range []string{raw, "#acme/start"} {
		result, err := server.callTool(context.Background(), "factile_read", map[string]any{"path": input})
		if err != nil || !strings.Contains(result.(factile.ConceptResult).Concept.Markdown, "Welcome") {
			t.Fatal(result, err)
		}
	}
}
