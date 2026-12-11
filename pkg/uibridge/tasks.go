package uibridge

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/factile/factile/pkg/factile"
)

type taskIdentity struct {
	Name   string `json:"name"`
	Prefix string `json:"prefix"`
}

type taskTracker struct {
	workspace  string
	executable string
	identity   taskIdentity
}

func detectTaskTracker(workspace string) *taskTracker {
	if workspace == "" {
		return nil
	}
	beadsDir := filepath.Join(workspace, ".beads")
	info, err := os.Lstat(beadsDir)
	if err != nil || !info.IsDir() {
		return nil
	}
	bd, err := exec.LookPath("bd")
	if err != nil {
		return nil
	}
	bd, err = filepath.Abs(bd)
	if err != nil {
		return nil
	}
	tracker := &taskTracker{workspace: workspace, executable: bd}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	output, err := tracker.command(ctx, "where").Output()
	var location struct {
		Path   string `json:"path"`
		Prefix string `json:"prefix"`
	}
	if err != nil || json.Unmarshal(output, &location) != nil ||
		filepath.Clean(location.Path) != beadsDir || location.Prefix == "" {
		return nil
	}
	tracker.identity = taskIdentity{Name: filepath.Base(workspace), Prefix: location.Prefix}
	return tracker
}

func (t *taskTracker) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, t.executable, append([]string{"--readonly", "--sandbox", "--json"}, args...)...)
	cmd.Dir = t.workspace
	for _, value := range cmd.Environ() {
		key, _, _ := strings.Cut(value, "=")
		key = strings.ToUpper(key)
		if !strings.HasPrefix(key, "BEADS_") && !strings.HasPrefix(key, "BD_") {
			cmd.Env = append(cmd.Env, value)
		}
	}
	cmd.Env = append(cmd.Env, "BEADS_DIR="+filepath.Join(t.workspace, ".beads"))
	return cmd
}

type taskReference struct {
	ID     string `json:"id"`
	Title  string `json:"title,omitempty"`
	Status string `json:"status,omitempty"`
	Type   string `json:"issue_type,omitempty"`
}

type epicProgress struct {
	Done  int `json:"done"`
	Total int `json:"total"`
}

type taskRow struct {
	taskReference
	EpicProgress         *epicProgress   `json:"epic_progress,omitempty"`
	CreatedAt            *time.Time      `json:"created_at,omitempty"`
	ClosedAt             *time.Time      `json:"closed_at,omitempty"`
	BlockedBy            []string        `json:"blocked_by,omitempty"`
	Blockers             []taskReference `json:"blockers,omitempty"`
	ReadyPrerequisites   []taskReference `json:"ready_prerequisites,omitempty"`
	NeededBy             []taskReference `json:"needed_by,omitempty"`
	ReadinessUnavailable bool            `json:"readiness_unavailable,omitempty"`
}

type taskChild struct {
	taskRow
	Parent       string             `json:"parent"`
	Dependencies []taskPrerequisite `json:"dependencies"`
}

type taskPrerequisite struct {
	ID   string `json:"depends_on_id"`
	Type string `json:"type"`
}

type taskRelation struct {
	taskReference
	DependencyType string `json:"dependency_type"`
}

type taskDetail struct {
	taskRow
	Description  string         `json:"description,omitempty"`
	Notes        string         `json:"notes,omitempty"`
	CloseReason  string         `json:"close_reason,omitempty"`
	Parent       string         `json:"parent,omitempty"`
	Dependencies []taskRelation `json:"dependencies,omitempty"`
	Dependents   []taskRelation `json:"dependents,omitempty"`
}

func readTaskRows[T any](ctx context.Context, t *taskTracker, args ...string) ([]T, error) {
	output, err := t.read(ctx, args...)
	if err != nil {
		return nil, err
	}
	rows := []T{}
	err = json.Unmarshal(output, &rows)
	if rows == nil {
		rows = []T{}
	}
	return rows, err
}

func (t *taskTracker) list(w http.ResponseWriter, r *http.Request) {
	if !t.canRead(w, r) {
		return
	}
	ctx := r.Context()
	query := r.URL.Query()
	view := query.Get("view")
	var args []string
	if text := strings.TrimSpace(query.Get("query")); text != "" {
		args = []string{"search", "--limit=0", "--query=" + text}
		view = ""
	} else {
		switch view {
		case "", "outstanding":
			args = []string{"list", "--limit=0", "--status=open,in_progress,blocked,deferred"}
		case "ready":
			args = []string{"ready", "--limit=0"}
		case "blocked":
			args = []string{"blocked"}
		case "epics":
			rows, err := t.epics(ctx)
			if err != nil {
				writeTaskReadFailure(w)
				return
			}
			writeJSON(w, map[string]any{"issues": rows})
			return
		case "closed", "recently_closed":
			view = "closed"
			args = []string{"list", "--limit=0", "--status=closed"}
		default:
			writeError(w, http.StatusBadRequest, factile.NewError("invalid_task_view", "Unknown task view."))
			return
		}
	}

	rawRows, err := readTaskRows[taskChild](ctx, t, args...)
	if err != nil {
		writeTaskReadFailure(w)
		return
	}
	var rows []taskRow
	if view == "closed" {
		rows = make([]taskRow, len(rawRows))
		for i, row := range rawRows {
			rows[i] = row.taskRow
		}
		closedAt := func(row taskRow) time.Time {
			if row.ClosedAt == nil {
				return time.Time{}
			}
			return *row.ClosedAt
		}
		slices.SortStableFunc(rows, func(a, b taskRow) int {
			return closedAt(b).Compare(closedAt(a))
		})
	} else {
		rows = orderTaskRows(rawRows)
		switch view {
		case "blocked":
			t.describeBlockers(ctx, rows, rows)
		case "ready":
			blocked, err := readTaskRows[taskRow](ctx, t, "blocked")
			neededBy := make(map[string][]taskReference)
			for _, issue := range blocked {
				for _, id := range issue.BlockedBy {
					neededBy[id] = append(neededBy[id], issue.taskReference)
				}
			}
			for i := range rows {
				rows[i].NeededBy = neededBy[rows[i].ID]
				rows[i].ReadinessUnavailable = err != nil
			}
			if query.Get("filter") == "needed" {
				if err != nil {
					writeTaskReadFailure(w)
					return
				}
				rows = slices.DeleteFunc(rows, func(row taskRow) bool { return len(row.NeededBy) == 0 })
			}
		}
	}
	writeJSON(w, map[string]any{"issues": rows})
}

// epics counts direct children in one workspace read. The selected epic loads its own task list.
func (t *taskTracker) epics(ctx context.Context) ([]taskRow, error) {
	issues, err := readTaskRows[taskChild](ctx, t, "list", "--all", "--limit=0", "--brief")
	if err != nil {
		return nil, err
	}
	progress := make(map[string]epicProgress)
	epics := []taskChild{}
	for _, issue := range issues {
		if !t.localID(issue.ID) {
			continue
		}
		if issue.Type == "epic" {
			epics = append(epics, issue)
		}
		if issue.Parent != "" {
			count := progress[issue.Parent]
			count.Total++
			if issue.Status == "closed" {
				count.Done++
			}
			progress[issue.Parent] = count
		}
	}
	for i := range epics {
		count := progress[epics[i].ID]
		epics[i].EpicProgress = &count
	}
	return orderTaskRows(epics), nil
}

var taskIDPattern = regexp.MustCompile(`^[[:alnum:]_-]+(\.[[:alnum:]_-]+)*$`)

func (t *taskTracker) localID(id string) bool {
	return taskIDPattern.MatchString(id) && strings.HasPrefix(id, t.identity.Prefix+"-")
}

// describeBlockers uses Beads for both active blocker edges and claimable work.
func (t *taskTracker) describeBlockers(ctx context.Context, rows, blocked []taskRow) {
	ready, err := readTaskRows[taskRow](ctx, t, "ready", "--limit=0")
	references := make(map[string]taskReference)
	readyByID := make(map[string]taskReference)
	for _, issue := range ready {
		if t.localID(issue.ID) {
			readyByID[issue.ID] = issue.taskReference
			references[issue.ID] = issue.taskReference
		}
	}
	edges := make(map[string][]string)
	for _, issue := range blocked {
		if t.localID(issue.ID) {
			edges[issue.ID] = issue.BlockedBy
			references[issue.ID] = issue.taskReference
		}
	}

	var missing []string
	seen := make(map[string]bool)
	for _, row := range rows {
		for _, id := range edges[row.ID] {
			if t.localID(id) && references[id].ID == "" && !seen[id] {
				seen[id] = true
				missing = append(missing, id)
			}
		}
	}
	if len(missing) > 0 {
		resolved, lookupErr := readTaskRows[taskRow](ctx, t, "list", "--all", "--limit=0", "--id="+strings.Join(missing, ","))
		if lookupErr == nil {
			for _, issue := range resolved {
				if seen[issue.ID] {
					references[issue.ID] = issue.taskReference
				}
			}
		}
	}

	for i := range rows {
		row := &rows[i]
		row.BlockedBy = edges[row.ID]
		row.ReadinessUnavailable = err != nil
		for _, id := range row.BlockedBy {
			ref := references[id]
			ref.ID = id
			row.Blockers = append(row.Blockers, ref)
		}
		if err == nil {
			row.ReadyPrerequisites = readyPrerequisites(row.ID, edges, readyByID)
		}
	}
}

func readyPrerequisites(id string, edges map[string][]string, ready map[string]taskReference) []taskReference {
	queue := []string{id}
	seen := map[string]bool{id: true}
	var results []taskReference
	for len(queue) != 0 {
		next := queue[0]
		queue = queue[1:]
		for _, blocker := range edges[next] {
			if seen[blocker] {
				continue
			}
			seen[blocker] = true
			if issue, found := ready[blocker]; found {
				results = append(results, issue)
			} else {
				queue = append(queue, blocker)
			}
		}
	}
	return results
}

func (t *taskTracker) issue(w http.ResponseWriter, r *http.Request) (taskDetail, bool) {
	id := r.URL.Query().Get("id")
	if !taskIDPattern.MatchString(id) || strings.HasPrefix(id, "-") {
		writeError(w, http.StatusBadRequest, factile.NewError("invalid_task_id", "A valid Bead ID is required."))
		return taskDetail{}, false
	}
	if !t.localID(id) {
		writeTaskNotFound(w)
		return taskDetail{}, false
	}

	output, err := t.read(r.Context(), "show", "--brief-deps", "--include-dependents", "--id="+id)
	if err != nil {
		var failure struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(output, &failure) == nil && failure.Error == "no issues found matching the provided IDs" {
			writeTaskNotFound(w)
		} else {
			writeTaskReadFailure(w)
		}
		return taskDetail{}, false
	}
	var issues []taskDetail
	if json.Unmarshal(output, &issues) != nil {
		writeTaskReadFailure(w)
		return taskDetail{}, false
	}
	for _, issue := range issues {
		if issue.ID == id {
			for _, relations := range [][]taskRelation{issue.Dependencies, issue.Dependents} {
				for i := range relations {
					if !t.localID(relations[i].ID) {
						relations[i].Title = ""
					}
				}
			}
			return issue, true
		}
	}
	writeTaskNotFound(w)
	return taskDetail{}, false
}

func (t *taskTracker) show(w http.ResponseWriter, r *http.Request) {
	if !t.canRead(w, r) {
		return
	}
	issue, ok := t.issue(w, r)
	if !ok {
		return
	}
	if issue.Status != "closed" {
		ctx := r.Context()
		blocked, err := readTaskRows[taskRow](ctx, t, "blocked")
		if err != nil {
			issue.ReadinessUnavailable = true
		} else {
			for _, row := range blocked {
				if row.ID == issue.ID {
					rows := []taskRow{issue.taskRow}
					t.describeBlockers(ctx, rows, blocked)
					issue.taskRow = rows[0]
					break
				}
			}
		}
	}
	writeJSON(w, map[string]any{"issue": issue})
}

func (t *taskTracker) epic(w http.ResponseWriter, r *http.Request) {
	if !t.canRead(w, r) {
		return
	}
	issue, ok := t.issue(w, r)
	if !ok {
		return
	}
	if issue.Type != "epic" {
		writeTaskNotFound(w)
		return
	}
	ctx := r.Context()
	children, childErr := readTaskRows[taskChild](ctx, t, "list", "--all", "--limit=0", "--parent="+issue.ID)
	ready, readyErr := readTaskRows[taskRow](ctx, t, "ready", "--limit=0", "--parent="+issue.ID)
	if childErr != nil || readyErr != nil {
		writeTaskReadFailure(w)
		return
	}
	readyByID := make(map[string]bool)
	for _, row := range ready {
		readyByID[row.ID] = true
	}
	direct := slices.DeleteFunc(children, func(child taskChild) bool {
		return child.Parent != issue.ID || !t.localID(child.ID)
	})
	ordered := orderTaskRows(direct)
	readyIDs := []string{}
	for _, child := range ordered {
		if readyByID[child.ID] {
			readyIDs = append(readyIDs, child.ID)
		}
	}
	writeJSON(w, map[string]any{"epic": issue, "children": ordered, "ready_ids": readyIDs})
}

func compareCreatedAt(a, b *time.Time) int {
	aDated := a != nil && !a.IsZero()
	bDated := b != nil && !b.IsZero()
	switch {
	case aDated && bDated:
		return a.Compare(*b)
	case aDated:
		return -1
	case bDated:
		return 1
	default:
		return 0
	}
}

func orderTaskRows(items []taskChild) []taskRow {
	sorted := slices.Clone(items)
	slices.SortStableFunc(sorted, func(a, b taskChild) int {
		return compareCreatedAt(a.CreatedAt, b.CreatedAt)
	})

	index := make(map[string]int, len(sorted))
	for i, item := range sorted {
		if _, exists := index[item.ID]; !exists {
			index[item.ID] = i
		}
	}
	pending := make([]int, len(sorted))
	dependents := make([][]int, len(sorted))
	for i, item := range sorted {
		seen := make(map[int]bool)
		addPrerequisite := func(id string) {
			prerequisite, exists := index[id]
			if !exists || seen[prerequisite] {
				return
			}
			seen[prerequisite] = true
			pending[i]++
			dependents[prerequisite] = append(dependents[prerequisite], i)
		}
		for _, relation := range item.Dependencies {
			if relation.Type == "blocks" {
				addPrerequisite(relation.ID)
			}
		}
		for _, id := range item.BlockedBy {
			addPrerequisite(id)
		}
	}

	// Pick the earliest-created unblocked row at each step.
	ordered := make([]taskRow, 0, len(sorted))
	for i := slices.Index(pending, 0); i >= 0; i = slices.Index(pending, 0) {
		ordered = append(ordered, sorted[i].taskRow)
		pending[i] = -1
		for _, dependent := range dependents[i] {
			pending[dependent]--
		}
	}
	// Keep every row visible in deterministic oldest-first order if a cycle exists.
	for i, count := range pending {
		if count > 0 {
			ordered = append(ordered, sorted[i].taskRow)
		}
	}
	return ordered
}

func (t *taskTracker) canRead(w http.ResponseWriter, r *http.Request) bool {
	if !requireGet(w, r) {
		return false
	}
	if t == nil {
		writeError(w, http.StatusNotFound, factile.NewError("tasks_unavailable", "This workspace has no available Beads tracker."))
		return false
	}
	return true
}

func (t *taskTracker) read(ctx context.Context, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return t.command(ctx, args...).Output()
}

func writeTaskReadFailure(w http.ResponseWriter) {
	writeError(w, http.StatusBadGateway, factile.NewError("task_read_failed", "Could not read the workspace's Beads tracker."))
}

func writeTaskNotFound(w http.ResponseWriter) {
	writeError(w, http.StatusNotFound, factile.NewError("task_not_found", "Bead not found in this workspace."))
}
