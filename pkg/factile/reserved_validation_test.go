package factile_test

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/factile/factile/pkg/factile"
)

func TestReservedValidationMatchesPhysicalBundle(t *testing.T) {
	for _, version := range []string{"", "0.1", "0.2", "0.3"} {
		t.Run("version="+version, func(t *testing.T) {
			root := t.TempDir()
			writeRootConfig(t, root)
			fields := "title: Knowledge\nx-extra: preserved\n"
			if version != "" {
				fields += "okf_version: " + strconv.Quote(version) + "\n"
			}
			mustWriteWorkspace(t, filepath.Join(root, "index.md"), "---\n"+fields+"---\n# Index\n")
			mustWriteWorkspace(t, filepath.Join(root, "log.md"), "# History\n\n## 2026-02-29\n## **2026-02-28**\n## 2026-02-27 Update\n")
			mustWriteWorkspace(t, filepath.Join(root, "sub", "log.md"), "---\ntitle: Log\n---\n# History\n")
			mustWriteWorkspace(t, filepath.Join(root, "sub", "index.md"), "---\ntitle: Navigation\n---\n")
			ctx := context.Background()
			ws := factile.NewWorkspace(factile.WorkspaceOptions{Workspace: root})
			portable := factile.NewWorkspace(factile.WorkspaceOptions{OKFBundle: root})
			report, err := ws.Validate(ctx, "/", factile.ValidateOptions{})
			if err != nil || report.Valid || report.OKF.Valid || len(report.Issues) != 5 {
				t.Fatalf("workspace validation: %+v, %v", report, err)
			}
			standalone, err := portable.Validate(ctx, "/", factile.ValidateOptions{})
			if err != nil || !reflect.DeepEqual(report.OKF, standalone.OKF) {
				t.Fatalf("workspace %+v, standalone %+v, %v", report.OKF, standalone.OKF, err)
			}
			for _, heading := range []string{"2026-02-29", "**2026-02-28**", "2026-02-27 Update"} {
				if !hasValidationIssue(report.Issues, "error", "invalid_reserved_file", "/log", heading) {
					t.Errorf("missing bad heading %q in %+v", heading, report.Issues)
				}
			}
			for _, path := range []string{"/sub/log", "/sub/index"} {
				if !hasValidationIssue(report.Issues, "error", "invalid_reserved_file", path, "frontmatter") {
					t.Errorf("missing frontmatter error for %s in %+v", path, report.Issues)
				}
			}
		})
	}
}

func TestWorkspaceLogValidationKeepsReadAndEditAccess(t *testing.T) {
	root := t.TempDir()
	writeRootConfig(t, root)
	mustWriteWorkspace(t, filepath.Join(root, "index.md"), "---\nokf_version: \"0.2\"\n---\n")
	const original = "# History\n\n## Previous changes\n\n- Keep this entry.\n"
	log := filepath.Join(root, "log.md")
	mustWriteWorkspace(t, log, original)
	ws := factile.NewWorkspace(factile.WorkspaceOptions{Workspace: root})
	ctx := context.Background()
	report, err := ws.Validate(ctx, "/log", factile.ValidateOptions{})
	if err != nil || report.Valid || !hasValidationIssue(report.Issues, "error", "invalid_reserved_file", "/log", "## 2026-09-11") {
		t.Fatalf("missing actionable error: %+v, %v", report, err)
	}
	if data, err := os.ReadFile(log); err != nil || string(data) != original {
		t.Fatalf("validation modified log: %q, %v", data, err)
	}
	read, err := ws.Read(ctx, "/log", factile.ReadOptions{})
	if err != nil || read.Concept.Markdown != original {
		t.Fatalf("read log: %+v, %v", read, err)
	}
	fixed := strings.Replace(original, "Previous changes", "2026-09-11", 1) +
		"\n```md\n## Example\n```\n\n### Details\n\n## 2026-09-12\n"
	if _, err := ws.Write(ctx, "/log", factile.WriteConceptInput{ExpectedRevision: read.Concept.Revision, Markdown: fixed}); err != nil {
		t.Fatal(err)
	}
	report, err = ws.Validate(ctx, "/", factile.ValidateOptions{})
	if err != nil || !report.Valid || len(report.Issues) != 1 || !hasValidationIssue(report.Issues, "warning", "invalid_log_order", "/log", "") {
		t.Fatalf("only date order should warn: %+v, %v", report, err)
	}
}

func TestValidationRejectsMalformedMarkdownInBothModes(t *testing.T) {
	root := t.TempDir()
	writeRootConfig(t, root)
	mustWriteWorkspace(t, filepath.Join(root, "index.md"), "---\ntitle: [\n---\n")
	mustWriteWorkspace(t, filepath.Join(root, "log.md"), "---\ntitle: [\n---\n")
	mustWriteWorkspace(t, filepath.Join(root, "broken.md"), "---\ntype: Note\n")
	mustWriteWorkspace(t, filepath.Join(root, "encoding.md"), "\xff")
	for _, opts := range []factile.WorkspaceOptions{{Workspace: root}, {OKFBundle: root}} {
		report, err := factile.NewWorkspace(opts).Validate(context.Background(), "/", factile.ValidateOptions{})
		if err != nil || report.Valid ||
			!hasValidationIssue(report.Issues, "error", "invalid_reserved_file", "/index", "") ||
			!hasValidationIssue(report.Issues, "error", "invalid_reserved_file", "/log", "frontmatter") ||
			!hasValidationIssue(report.Issues, "error", factile.ErrOKFParse, "/broken", "") ||
			!hasValidationIssue(report.Issues, "error", factile.ErrOKFParse, "/encoding", "UTF-8") {
			t.Errorf("%+v: %+v, %v", opts, report, err)
		}
	}
}
