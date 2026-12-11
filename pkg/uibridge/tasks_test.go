package uibridge

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/factile/factile/pkg/factile"
)

func TestTaskCapabilityUsesResolvedWorkspace(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell stub for bd")
	}
	base := t.TempDir()
	workspace := filepath.Join(base, "project")
	bundle := filepath.Join(workspace, "docs")
	mount := filepath.Join(base, "mounted")
	for _, root := range []string{base, workspace, mount} {
		if err := os.MkdirAll(filepath.Join(root, ".beads"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeUIWorkspaceManifest(t, workspace, "docs")
	writeUIBundleManifest(t, bundle, "main")
	writeUIBundleManifest(t, mount, "mounted")
	writeUIConcept(t, filepath.Join(bundle, "guide.md"), "Workspace guide")
	writeUIConcept(t, filepath.Join(mount, "guide.md"), "Mounted guide")
	writeUITestFile(t, filepath.Join(bundle, "ref.mount.toml"), "source = \"../../mounted\"\nwritable = false\n")

	bin := filepath.Join(base, "bin")
	writeUITestFile(t, filepath.Join(bin, "bd"), `#!/bin/sh
test "$BEADS_DIR" = "$PWD/.beads" || exit 1
test -z "$BEADS_DB" || exit 1
test "$*" = "--readonly --sandbox --json where" || exit 1
printf '{"path":"%s","prefix":"local"}\n' "${FAKE_BEADS_REDIRECT:-$BEADS_DIR}"
`)
	if err := os.Chmod(filepath.Join(bin, "bd"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BEADS_DIR", filepath.Join(mount, ".beads"))
	t.Setenv("BEADS_DB", filepath.Join(base, "outside.db"))

	for _, tc := range []struct {
		name, path, redirect string
		options              factile.WorkspaceOptions
		wantTasks            bool
	}{
		{"subdirectory", bin, "", factile.WorkspaceOptions{WorkDir: bundle}, true},
		{"explicit selection from mounted directory", bin, "", factile.WorkspaceOptions{Workspace: workspace, WorkDir: mount}, true},
		{"missing bd", base, "", factile.WorkspaceOptions{Workspace: workspace}, false},
		{"redirected tracker", bin, filepath.Join(mount, ".beads"), factile.WorkspaceOptions{Workspace: workspace}, false},
		{"ancestor and mounted trackers only", bin, "", factile.WorkspaceOptions{Workspace: workspace}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PATH", tc.path)
			t.Setenv("FAKE_BEADS_REDIRECT", tc.redirect)
			if tc.name == "ancestor and mounted trackers only" {
				if err := os.Remove(filepath.Join(workspace, ".beads")); err != nil {
					t.Fatal(err)
				}
			}
			server, err := Start(factile.NewWorkspace(tc.options), Options{})
			if err != nil {
				t.Fatal(err)
			}
			defer server.listener.Close()
			handler := server.server.Handler
			for _, path := range []string{"/guide", "/ref/guide"} {
				read := request(handler, http.MethodGet, APIPrefix+"/reader/read?path="+path)
				if read.Code != http.StatusOK || !strings.Contains(read.Body.String(), "guide") {
					t.Fatalf("read %s: %d %s", path, read.Code, read.Body.String())
				}
				response := request(handler, http.MethodGet, APIPrefix+"/capabilities")
				var caps struct {
					Tasks *taskIdentity `json:"tasks"`
				}
				if err := json.Unmarshal(response.Body.Bytes(), &caps); err != nil {
					t.Fatal(err)
				}
				if response.Code != http.StatusOK || (caps.Tasks != nil) != tc.wantTasks ||
					(caps.Tasks != nil && *caps.Tasks != (taskIdentity{Name: "project", Prefix: "local"})) {
					t.Fatalf("capabilities after %s: %d %s", path, response.Code, response.Body.String())
				}
			}
			if tc.name == "ancestor and mounted trackers only" {
				if _, err := os.Stat(filepath.Join(workspace, ".beads")); !os.IsNotExist(err) {
					t.Fatalf("UI changed absent tracker: %v", err)
				}
			}
		})
	}
}

func TestTaskReadsUseWorkspaceAndFixedCommands(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell stub for bd")
	}
	workspace := t.TempDir()
	bd := filepath.Join(workspace, "bd")
	writeUITestFile(t, bd, `#!/bin/sh
test "$PWD/bd" = "$0" && test "$BEADS_DIR" = "$PWD/.beads" || exit 9
test "$1 $2 $3" = "--readonly --sandbox --json" || exit 9
shift 3
case "$*" in
  'list --limit=0 --status=open,in_progress,blocked,deferred')
    printf '%s\n' '[{"id":"local-1","title":"Ready","status":"open","description":"private to details"},{"id":"local-2","title":"Dependency-blocked","status":"open"},{"id":"local-3","title":"Started","status":"in_progress"},{"id":"local-4","title":"Blocked","status":"blocked"},{"id":"local-5","title":"Deferred","status":"deferred"}]' ;;
  'list --all --limit=0 --brief')
    printf '%s\n' '[
      {"id":"local-epic","title":"Rollout","issue_type":"epic","status":"open"},
      {"id":"local-epic.1","title":"Completed child","parent":"local-epic","status":"closed"},
      {"id":"local-epic.2","title":"Waiting child","parent":"local-epic","status":"open"},
      {"id":"local-epic.2.1","title":"Nested task","parent":"local-epic.2","status":"closed"},
      {"id":"foreign-1","title":"Foreign child","parent":"local-epic","status":"closed"},
      {"id":"local-empty","title":"Empty","issue_type":"epic","status":"open"}
    ]' ;;
  'ready --limit=0')
    printf '%s\n' '[{"id":"local-1","title":"Ready","status":"open"}]' ;;
  'list --limit=0 --status=closed'|'search --limit=0 --query=retired child'|'search --limit=0 --query=local-1.1')
    printf '%s\n' '[{"id":"local-1.1","title":"Retired child","status":"closed"}]' ;;
  'search --limit=0 --query=--status=open')
    test "$#" = 3 || exit 9
    printf 'null\n' ;;
  'show --brief-deps --include-dependents --id=local-1.1')
    printf '%s\n' '[{"id":"local-1.1","title":"Retired child","status":"closed","description":"Old approach","notes":"Verified","close_reason":"Shipped"}]' ;;
  'show --brief-deps --include-dependents --id=local-missing')
    printf '{"error":"no issues found matching the provided IDs"}\n'
    exit 1 ;;
  'search --limit=0 --query=offline'|'show --brief-deps --include-dependents --id=local-offline')
    printf '{"error":"database unavailable"}\n'
    exit 1 ;;
  *) exit 9 ;;
esac
`)
	if err := os.Chmod(bd, 0o755); err != nil {
		t.Fatal(err)
	}
	tracker := &taskTracker{workspace: workspace, executable: bd, identity: taskIdentity{Prefix: "local"}}
	handler := newHandler(fakeReader{}, Options{}, tracker)
	for _, tc := range []struct {
		path, includes, excludes string
		status                   int
	}{
		{"/list?workspace=/ignored&view=outstanding", `"status":"deferred"`, `"description"`, http.StatusOK},
		{"/list", `"title":"Dependency-blocked"`, `"status":"closed"`, http.StatusOK},
		{"/list?view=epics", `{"issues":[{"id":"local-epic","title":"Rollout","status":"open","issue_type":"epic","epic_progress":{"done":1,"total":2}},{"id":"local-empty","title":"Empty","status":"open","issue_type":"epic","epic_progress":{"done":0,"total":0}}]}`, "Nested task", http.StatusOK},
		{"/list?view=ready", `"title":"Ready"`, `"local-2"`, http.StatusOK},
		{"/list?view=closed", `"id":"local-1.1"`, `"id":"local-1"`, http.StatusOK},
		{"/list?view=ready&query=retired+child", `"status":"closed"`, "", http.StatusOK},
		{"/list?view=ready&query=local-1.1", `"id":"local-1.1"`, "", http.StatusOK},
		{"/list?query=--status%3Dopen", `"issues":[]`, "", http.StatusOK},
		{"/list?view=unknown", `"code":"invalid_task_view"`, "", http.StatusBadRequest},
		{"/list?query=offline", `"code":"task_read_failed"`, "database unavailable", http.StatusBadGateway},
		{"/show?id=local-1.1", `"issue":{"id":"local-1.1","title":"Retired child","status":"closed","description":"Old approach","notes":"Verified","close_reason":"Shipped"}`, "", http.StatusOK},
		{"/show?id=local-missing", `"code":"task_not_found"`, "", http.StatusNotFound},
		{"/show?id=foreign-1", `"code":"task_not_found"`, "", http.StatusNotFound},
		{"/show?id=--current", `"code":"invalid_task_id"`, "", http.StatusBadRequest},
		{"/show?id=local-offline", `"code":"task_read_failed"`, "", http.StatusBadGateway},
	} {
		t.Run(tc.path, func(t *testing.T) {
			response := request(handler, http.MethodGet, APIPrefix+"/tasks"+tc.path)
			body := response.Body.String()
			if response.Code != tc.status || !strings.Contains(body, tc.includes) ||
				(tc.excludes != "" && strings.Contains(body, tc.excludes)) {
				t.Fatalf("got %d %s", response.Code, body)
			}
		})
	}
	post := request(handler, http.MethodPost, APIPrefix+"/tasks/show?id=local-1.1")
	if post.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST accepted: %d %s", post.Code, post.Body.String())
	}
	missing := request(NewHandler(fakeReader{}, Options{}), http.MethodGet, APIPrefix+"/tasks/list")
	if missing.Code != http.StatusNotFound || !strings.Contains(missing.Body.String(), "tasks_unavailable") {
		t.Fatalf("unavailable tracker: %d %s", missing.Code, missing.Body.String())
	}
}

func TestReadyPrerequisitesFollowActiveBlockers(t *testing.T) {
	edges := map[string][]string{
		"a": {"b", "c", "missing"},
		"b": {"d", "a"},
		"c": {"e", "d"},
	}
	ready := map[string]taskReference{
		"d": {ID: "d"}, "e": {ID: "e"}, "unrelated": {ID: "unrelated"},
	}
	got := readyPrerequisites("a", edges, ready)
	if len(got) != 2 || got[0].ID != "d" || got[1].ID != "e" {
		t.Fatalf("unexpected ready prerequisites: %+v", got)
	}
}

func TestClosedSortsAllRowsNewestFirst(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell stub for bd")
	}
	dir := t.TempDir()
	bd := filepath.Join(dir, "bd")
	writeUITestFile(t, bd, `#!/bin/sh
test "$*" = "--readonly --sandbox --json list --limit=0 --status=closed" || exit 9
cat rows.json
`)
	if err := os.Chmod(bd, 0o755); err != nil {
		t.Fatal(err)
	}

	rows := []taskRow{{taskReference: taskReference{ID: "local-undated", Status: "closed"}}}
	created := time.Date(2026, time.October, 5, 11, 0, 0, 0, time.UTC)
	for i := range 11 {
		closed := time.Date(2026, time.December, i+1, 9, 0, 0, 0, time.UTC)
		rows = append(rows, taskRow{
			taskReference: taskReference{ID: fmt.Sprintf("local-%d", i+1), Status: "closed"},
			CreatedAt:     &created,
			ClosedAt:      &closed,
		})
	}
	data, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	writeUITestFile(t, filepath.Join(dir, "rows.json"), string(data))
	handler := newHandler(fakeReader{}, Options{}, &taskTracker{workspace: dir, executable: bd})
	for _, view := range []string{"closed", "recently_closed"} {
		response := request(handler, http.MethodGet, APIPrefix+"/tasks/list?view="+view)
		var result struct {
			Issues []taskRow
		}
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &result) != nil {
			t.Fatalf("got %d %s", response.Code, response.Body.String())
		}
		if len(result.Issues) != 12 || result.Issues[11].ID != "local-undated" {
			t.Fatalf("unexpected closure rows: %+v", result.Issues)
		}
		for i, row := range result.Issues[:11] {
			if want := fmt.Sprintf("local-%d", 11-i); row.ID != want {
				t.Errorf("row %d = %s, want %s", i, row.ID, want)
			}
			if row.CreatedAt == nil || !row.CreatedAt.Equal(created) {
				t.Errorf("row %d has creation timestamp %v, want %s", i, row.CreatedAt, created)
			}
		}
	}
}

func TestOrderTaskRows(t *testing.T) {
	at := func(day int) *time.Time {
		ts := time.Date(2026, time.October, day, 9, 0, 0, 0, time.UTC)
		return &ts
	}
	row := func(id string, created *time.Time, dependencies ...taskPrerequisite) taskChild {
		return taskChild{
			taskRow:      taskRow{taskReference: taskReference{ID: id}, CreatedAt: created},
			Dependencies: dependencies,
		}
	}
	blocks := func(id string) taskPrerequisite { return taskPrerequisite{ID: id, Type: "blocks"} }
	start := row("start", at(2))
	start.Status = "closed"
	blockedRow := func(id string, created *time.Time, blockedBy ...string) taskChild {
		return taskChild{
			taskRow: taskRow{taskReference: taskReference{ID: id}, CreatedAt: created, BlockedBy: blockedBy},
		}
	}
	dupEdge := row("dup-dep", at(2), blocks("dup-base"), blocks("dup-base"))
	dupEdge.BlockedBy = []string{"dup-base"}

	for _, test := range []struct {
		name  string
		items []taskChild
		want  []string
	}{
		{
			name: "branched chain with oldest-first creation date tie break",
			items: []taskChild{
				row("finish", at(5), blocks("second"), blocks("parallel")),
				row("second", at(4), blocks("start")),
				row("unrelated", at(3), blocks("outside-epic"), taskPrerequisite{ID: "finish", Type: "related"}, taskPrerequisite{ID: "start", Type: "parent-child"}),
				start,
				row("parallel", at(1), blocks("start")),
			},
			want: []string{"start", "parallel", "unrelated", "second", "finish"},
		},
		{
			name: "newer prerequisite unblocks older dependent before newer independent row",
			items: []taskChild{
				row("newest-independent", at(3)),
				row("newer-prereq", at(2)),
				row("older-dependent", at(1), blocks("newer-prereq")),
			},
			want: []string{"newer-prereq", "older-dependent", "newest-independent"},
		},
		{
			name: "dated rows appear before undated rows with deterministic tie break",
			items: []taskChild{
				row("undated-first", nil),
				row("newer", at(10)),
				row("undated-second", nil),
				row("older-a", at(1)),
				row("older-b", at(1)),
			},
			want: []string{"older-a", "older-b", "newer", "undated-first", "undated-second"},
		},
		{
			name: "blocked_by edges order prerequisites before dependents and deduplicate edges",
			items: []taskChild{
				blockedRow("step-3", at(1), "step-2"),
				blockedRow("step-2", at(2), "step-1"),
				blockedRow("step-1", at(3), "outside"),
				dupEdge,
				row("dup-base", at(4)),
			},
			want: []string{"step-1", "step-2", "step-3", "dup-base", "dup-dep"},
		},
		{
			name: "cyclic rows remain visible in oldest-first creation order",
			items: []taskChild{
				row("cycle-newer", at(2), blocks("cycle-older")),
				row("cycle-older", at(1), blocks("cycle-newer")),
				row("independent", at(5)),
				row("self-loop", at(3), blocks("self-loop")),
			},
			want: []string{"independent", "cycle-older", "cycle-newer", "self-loop"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			rows := orderTaskRows(test.items)
			var got []string
			for _, row := range rows {
				got = append(got, row.ID)
			}
			if !slices.Equal(got, test.want) {
				t.Fatalf("order = %v, want %v", got, test.want)
			}
		})
	}
}

func TestTaskListsOrderByDependenciesThenOldestFirst(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell stub for bd")
	}
	dir := t.TempDir()
	bd := filepath.Join(dir, "bd")
	writeUITestFile(t, bd, `#!/bin/sh
test "$1 $2 $3" = "--readonly --sandbox --json" || exit 9
shift 3
case "$*" in
  'list --all --limit=0 --brief')
    printf '%s\n' '[
      {"id":"local-e4","title":"Epic 4","issue_type":"epic","status":"open","created_at":"2026-10-04T09:00:00Z"},
      {"id":"local-e3","title":"Epic 3","issue_type":"epic","status":"open","created_at":"2026-10-03T09:00:00Z","dependencies":[{"depends_on_id":"local-e4","type":"blocks"}]},
      {"id":"local-e2","title":"Epic 2","issue_type":"epic","status":"open","created_at":"2026-10-02T09:00:00Z","dependencies":[{"depends_on_id":"local-e4","type":"related"}]},
      {"id":"local-e1","title":"Epic 1","issue_type":"epic","status":"open","created_at":"2026-10-01T09:00:00Z"},
      {"id":"local-e5","title":"Undated epic","issue_type":"epic","status":"open"},
      {"id":"local-e3.1","title":"Child","parent":"local-e3","status":"closed"}
    ]' ;;
  'show --brief-deps --include-dependents --id=local-e3')
    printf '%s\n' '[{"id":"local-e3","title":"Epic 3","issue_type":"epic","status":"open"}]' ;;
  'list --all --limit=0 --parent=local-e3')
    printf '%s\n' '[
      {"id":"local-e3.3","title":"Third","parent":"local-e3","status":"open","created_at":"2026-10-03T09:00:00Z"},
      {"id":"local-e3.2","title":"Second","parent":"local-e3","status":"open","created_at":"2026-10-02T09:00:00Z"},
      {"id":"local-e3.1","title":"First","parent":"local-e3","status":"open","created_at":"2026-10-01T09:00:00Z","dependencies":[{"depends_on_id":"local-e3.2","type":"blocks"}]}
    ]' ;;
  'ready --limit=0 --parent=local-e3')
    printf '%s\n' '[{"id":"local-e3.2","title":"Second","status":"open"},{"id":"local-e3.3","title":"Third","status":"open"}]' ;;
  'list --limit=0 --status=open,in_progress,blocked,deferred')
    printf '%s\n' '[
      {"id":"local-3","title":"Newest","status":"open","created_at":"2026-10-03T09:00:00Z"},
      {"id":"local-2","title":"Middle prereq","status":"open","created_at":"2026-10-02T09:00:00Z"},
      {"id":"local-1","title":"Oldest dependent","status":"open","created_at":"2026-10-01T09:00:00Z","dependencies":[{"depends_on_id":"local-2","type":"blocks"}]}
    ]' ;;
  'ready --limit=0')
    printf '%s\n' '[
      {"id":"local-r2","title":"Newer ready","status":"open","created_at":"2026-10-02T09:00:00Z"},
      {"id":"local-r1","title":"Older ready","status":"open","created_at":"2026-10-01T09:00:00Z"}
    ]' ;;
  'blocked')
    printf '%s\n' '[
      {"id":"local-b1","title":"Oldest blocked by b2","status":"open","created_at":"2026-10-01T09:00:00Z","blocked_by":["local-b2"]},
      {"id":"local-b2","title":"Newer blocked by r1","status":"open","created_at":"2026-10-02T09:00:00Z","blocked_by":["local-r1"]},
      {"id":"local-b3","title":"Independent blocked","status":"open","created_at":"2026-10-03T09:00:00Z","blocked_by":["local-r2"]}
    ]' ;;
  'search --limit=0 --query=work')
    printf '%s\n' '[
      {"id":"local-s3","title":"Work 3","status":"open","created_at":"2026-10-03T09:00:00Z"},
      {"id":"local-s2","title":"Work 2","status":"open","created_at":"2026-10-02T09:00:00Z"},
      {"id":"local-s1","title":"Work 1","status":"open","created_at":"2026-10-01T09:00:00Z","dependencies":[{"depends_on_id":"local-s2","type":"blocks"}]}
    ]' ;;
  *) exit 9 ;;
esac
`)
	if err := os.Chmod(bd, 0o755); err != nil {
		t.Fatal(err)
	}
	handler := newHandler(fakeReader{}, Options{}, &taskTracker{workspace: dir, executable: bd, identity: taskIdentity{Prefix: "local"}})

	for _, tc := range []struct {
		target string
		want   []string
	}{
		{"/tasks/list?view=epics", []string{"local-e1", "local-e2", "local-e4", "local-e3", "local-e5"}},
		{"/tasks/list?view=outstanding", []string{"local-2", "local-1", "local-3"}},
		{"/tasks/list?view=ready", []string{"local-r1", "local-r2"}},
		{"/tasks/list?view=blocked", []string{"local-b2", "local-b1", "local-b3"}},
		{"/tasks/list?query=work", []string{"local-s2", "local-s1", "local-s3"}},
	} {
		t.Run(tc.target, func(t *testing.T) {
			response := request(handler, http.MethodGet, APIPrefix+tc.target)
			var result struct {
				Issues []taskRow `json:"issues"`
			}
			if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &result) != nil {
				t.Fatalf("got %d %s", response.Code, response.Body.String())
			}
			var got []string
			for _, row := range result.Issues {
				got = append(got, row.ID)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("%s order = %v, want %v", tc.target, got, tc.want)
			}
		})
	}

	t.Run("/tasks/epic?id=local-e3", func(t *testing.T) {
		response := request(handler, http.MethodGet, APIPrefix+"/tasks/epic?id=local-e3")
		var result struct {
			Children []taskRow `json:"children"`
			ReadyIDs []string  `json:"ready_ids"`
		}
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &result) != nil {
			t.Fatalf("got %d %s", response.Code, response.Body.String())
		}
		var got []string
		for _, row := range result.Children {
			got = append(got, row.ID)
		}
		want := []string{"local-e3.2", "local-e3.1", "local-e3.3"}
		if !slices.Equal(got, want) {
			t.Fatalf("epic children order = %v, want %v", got, want)
		}
		if !slices.Equal(result.ReadyIDs, []string{"local-e3.2", "local-e3.3"}) {
			t.Fatalf("ready_ids = %v, want [local-e3.2 local-e3.3]", result.ReadyIDs)
		}
	})
}
