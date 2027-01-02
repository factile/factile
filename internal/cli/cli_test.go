package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/factile/factile/pkg/bootstrap"
	"github.com/factile/factile/pkg/factile"
	"github.com/factile/factile/pkg/gitsource"
	"github.com/factile/factile/pkg/okf"
	"github.com/factile/factile/pkg/skill"
	"github.com/factile/factile/pkg/storage"
	"github.com/factile/factile/pkg/version"
	"github.com/factile/factile/pkg/vfs"
)

func TestCLIHelpAndReadJSON(t *testing.T) {
	for _, args := range [][]string{{"--help"}} {
		var stdout bytes.Buffer
		code := Run(context.Background(), args, nil, &stdout, &bytes.Buffer{})
		if code != 0 {
			t.Fatalf("%v help exit code = %d", args, code)
		}
		help := stdout.String()
		if !strings.Contains(help, "Factile local-first OKF tool") || !strings.Contains(help, "Local and read-only Git knowledge as paths") {
			t.Fatalf("unexpected help for %v: %s", args, help)
		}
		for _, expected := range []string{
			"Start here",
			"factile init",
			"Set up or reconcile a Factile workspace",
			"factile status",
			"factile /",
			"factile list /",
			"factile context / \"what should I know?\"",
			"factile ui",
			"factile version",
			"Reader commands",
			"Show one compact card",
			"review list [path]",
			"Curator commands",
			"Bundle admin",
			"Preview or apply an upgrade to OKF 0.3",
			"Agents and MCP",
			"--body <file|->",
			"--replace-text",
			"--input -",
			"--brief --json",
			"--diff",
			"at most one content operand to use -",
			"Advanced agent guidance reconfiguration",
			"Diagnose agent setup",
			"Use --json for scripts and agents",
		} {
			if !strings.Contains(help, expected) {
				t.Fatalf("help for %v missing %q:\n%s", args, expected, help)
			}
		}
		for _, expected := range []string{"--workspace <directory>", "--json", "--color auto|always|never", "--quiet"} {
			if !strings.Contains(help, expected) {
				t.Fatalf("help for %v missing global option %q:\n%s", args, expected, help)
			}
		}
		for _, expected := range []string{
			"mount",
			"<source> <mount-path>",
			"Mount a local path, Git remote, or hosted factile:// source read-only by default",
			"refresh",
			"Immediately check and refresh one Git or hosted Factile mount",
			"unmount",
			"Remove a path mount descriptor",
			"mounts",
			"List mounts and cached remote source status",
			"publish",
			"Validate, package, and publish a bundle to Factile Cloud",
			"view list",
			"List views",
			"view inspect",
			"Inspect a view",
			"view set",
			"Create or replace a view",
			"view delete",
			"Delete a view",
		} {
			if !strings.Contains(help, expected) {
				t.Fatalf("help for %v missing aligned curator row %q:\n%s", args, expected, help)
			}
		}
		for _, expected := range []string{"mkdir     <path>", "Create a directory scaffold"} {
			if !strings.Contains(help, expected) {
				t.Fatalf("help for %v missing mkdir row %q:\n%s", args, expected, help)
			}
		}
		for _, stale := range []string{"kb list", "Knowledge Bases", "Bundle link", "--root <path>", "--mount-file <path>", "active Factile root"} {
			if strings.Contains(help, stale) {
				t.Fatalf("help for %v still exposes stale curator row %q:\n%s", args, stale, help)
			}
		}
		if strings.Contains(help, "--verbose") {
			t.Fatalf("help for %v still mentions --verbose:\n%s", args, help)
		}
		assertNotJSONText(t, help)
		assertNoTerminalEscapes(t, help)
	}

	fixture := cliFixtureWorkspace(t)
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	code := Run(context.Background(), []string{"--workspace", fixture, "read", "/product-docs/workflows/invoice-import", "--format", "json"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("read exit code = %d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), `"path": "/product-docs/workflows/invoice-import"`) || !strings.Contains(stdout.String(), `"revision": "sha256:`) {
		t.Fatalf("unexpected read JSON: %s", stdout.String())
	}
}

func TestCLIBareWorkspaceSummary(t *testing.T) {
	workspace := cliV2Workspace(t)
	t.Chdir(workspace)
	runCLIJSON[factile.ViewResult](t, "view", "set", "invoice", "--title", "Invoice", "--path", "/engineering/django/workflows/invoice-import", "--path", "/legacy", "--json")

	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"--color", "never"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("bare summary exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	output := stdout.String()
	for _, want := range []string{"Factile Workspace:", "Workspace:   " + workspace + " (", "Root bundle: " + workspace, "Local state: " + filepath.Join(workspace, ".factile"), "Knowledge:", "/engineering", "Views:", "invoice  Invoice", "Sources:", "/engineering/django ->", "Health:", "Next:", "factile context / \"<task>\" --view invoice"} {
		if !strings.Contains(output, want) {
			t.Fatalf("bare summary missing %q:\n%s", want, output)
		}
	}
	for _, stale := range []string{"Factile workspace:", "Path: ", "Version:", "Knowledge Views:"} {
		if strings.Contains(output, stale) {
			t.Fatalf("bare summary still contains stale label %q:\n%s", stale, output)
		}
	}
	if strings.Contains(output, "Reader commands") || strings.Contains(output, "Usage") {
		t.Fatalf("bare summary should not print full help:\n%s", output)
	}

	stdout.Reset()
	stderr.Reset()
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	code = Run(context.Background(), []string{"--color", "always"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("colored bare summary exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	colored := stdout.String()
	for _, want := range []string{"Factile Workspace:", workspace, "/engineering", "/legacy", "\x1b"} {
		if !strings.Contains(colored, want) {
			t.Fatalf("colored bare summary missing %q:\n%q", want, colored)
		}
	}

	summary := runCLIJSON[factile.SummaryResult](t, "status", "--json")
	if summary.Workspace.WorkspaceDir != workspace || summary.Workspace.RootBundleDir != workspace || summary.Workspace.StateDir != filepath.Join(workspace, ".factile") || len(summary.Knowledge) == 0 || len(summary.Views) != 1 || len(summary.Sources) == 0 || len(summary.NextCommands) == 0 {
		t.Fatalf("unexpected status JSON summary: %#v", summary)
	}
	workspaceJSON, err := json.Marshal(summary.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"workspace_dir"`, `"root_bundle_dir"`, `"state_dir"`} {
		if !strings.Contains(string(workspaceJSON), field) {
			t.Fatalf("status workspace JSON missing %s: %s", field, workspaceJSON)
		}
	}
	if strings.Contains(string(workspaceJSON), `"path"`) {
		t.Fatalf("status workspace JSON retained ambiguous path field: %s", workspaceJSON)
	}

	empty := t.TempDir()
	t.Chdir(empty)
	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"--color", "never"}, nil, &stdout, &stderr)
	if code != 4 {
		t.Fatalf("empty summary exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if stdout.Len() != 0 || !strings.HasPrefix(stderr.String(), "No active Factile workspace.\n") || !strings.Contains(stderr.String(), "factile setup codex") {
		t.Fatalf("empty summary should report no active workspace, stdout=%s stderr=%s", stdout.String(), stderr.String())
	}
}

func TestCLIVersionOutput(t *testing.T) {
	wantText := version.Current().String()
	for _, args := range [][]string{{"version"}, {"--version"}} {
		var stdout bytes.Buffer
		var stderr bytes.Buffer
		code := Run(context.Background(), args, nil, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("%v exit code = %d stderr=%s", args, code, stderr.String())
		}
		if got := strings.TrimSpace(stdout.String()); got != wantText {
			t.Fatalf("%v output = %q, want %q", args, got, wantText)
		}
	}

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	code := Run(context.Background(), []string{"--json", "version"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("version --json exit code = %d stderr=%s", code, stderr.String())
	}
	var got version.Info
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("version JSON did not parse: %v\n%s", err, stdout.String())
	}
	if got != version.Current() {
		t.Fatalf("version JSON = %#v, want %#v", got, version.Current())
	}
}

func TestCLIRejectsVerboseGlobalOption(t *testing.T) {
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	code := Run(context.Background(), []string{"--verbose", "--json"}, nil, &stdout, &stderr)
	if code == 0 {
		t.Fatalf("--verbose unexpectedly succeeded: stdout=%s stderr=%s", stdout.String(), stderr.String())
	}
	if stdout.Len() != 0 {
		t.Fatalf("--verbose wrote stdout: %s", stdout.String())
	}
	if !strings.Contains(stderr.String(), `"code":"unsupported_command"`) || !strings.Contains(stderr.String(), "Unsupported command: --verbose") {
		t.Fatalf("expected structured unsupported command error, code=%d stderr=%s", code, stderr.String())
	}
}

func TestCLISubcommandHelp(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{name: "list", args: []string{"list", "--help"}, want: "factile list [path] [--brief] [--view <id>]"},
		{name: "status", args: []string{"status", "--help"}, want: "factile status\nInspect local changes, revision checks and selected sources. Project access does not establish freshness or coverage for a task.\nWhen Cloud is unavailable, project_check.scope is local and required access is unknown."},
		{name: "search", args: []string{"search", "--help"}, want: "factile search <path> <query> [--view <id>] [--include-review] [--evaluated-at <datetime>] [--status <draft|stable|deprecated>] [--review-tier <tier>] [--stale <true|false>] [--changed-since-review <true|false>]"},
		{name: "mkdir", args: []string{"mkdir", "--help"}, want: "factile mkdir <path> [--title <title>] [--log] [--overview] [--bundle]"},
		{name: "create", args: []string{"create", "--help"}, want: createUsage},
		{name: "write", args: []string{"write", "--help"}, want: writeUsage},
		{name: "patch", args: []string{"patch", "--help"}, want: patchUsage},
		{name: "rename", args: []string{"rename", "--help"}, want: renameUsage},
		{name: "delete", args: []string{"delete", "--help"}, want: deleteUsage},
		{name: "deprecate", args: []string{"deprecate", "--help"}, want: deprecateUsage},
		{name: "context", args: []string{"context", "--help"}, want: "factile context <path> <query> [--max-tokens <n>] [--depth 0|1] [--view <id>] [--evaluated-at <datetime>] [--passages] [--current-only]"},
		{name: "graph", args: []string{"graph", "--help"}, want: "factile graph <path> [--depth 0|1] [--view <id>]"},
		{name: "validate", args: []string{"validate", "--help"}, want: "factile validate <path> [--view <id>]\nValidate base OKF and optional bundle-local Concept Schema v1 profiles.\nChecks frontmatter only; unknown types remain unprofiled. Writes do not enforce profiles.\nJSON separates okf and concept_schemas, with scope and field diagnostics.\nFor connected workspaces, check project_check.scope. A valid local or partial result does not validate the whole project.\nExit 3 reports validation failures; resource limits abort the operation."},
		{name: "ui", args: []string{"ui", "--help"}, want: "factile ui [--port <port>] [--no-open] [--dev-assets <url>] [--curator]"},
		{name: "mount", args: []string{"mount", "--help"}, want: "factile mount <source> <mount-path> [--ref <ref|channel> | --revision <revision>] [--writable] [--read-only] [--title <title>] [--description <text>]\n\nSupports local bundle directories, Git remotes, and hosted Factile sources (factile://<publisher>/<source>).\nHosted Factile and Git mounts are always read-only. For private Factile sources, run 'factile auth login' first. Private reads require online access checks, including pinned revisions.\nGit authentication uses your configured HTTPS credential helper or SSH key."},
		{name: "unmount", args: []string{"unmount", "--help"}, want: "factile unmount <mount-path>"},
		{name: "mounts", args: []string{"mounts", "--help"}, want: "factile mounts"},
		{name: "refresh", args: []string{"refresh", "--help"}, want: "factile refresh <mount-path>\n\nRefresh a Git or hosted Factile source immediately, including after fixing credentials or network access."},
		{name: "view group", args: []string{"view", "--help"}, want: "factile view list|inspect|set|delete"},
		{name: "view leaf", args: []string{"view", "set", "--help"}, want: "factile view set <id> --title <title> --path <path> [--description <text>]"},
		{name: "bundle group", args: []string{"bundle", "--help"}, want: "factile bundle find|inspect"},
		{name: "bundle leaf", args: []string{"bundle", "inspect", "--help"}, want: "factile bundle inspect <directory|factile://publisher/source>"},
		{name: "skill group", args: []string{"skill", "--help"}, want: "factile skill list|inspect|install|uninstall|doctor"},
		{name: "skill leaf", args: []string{"skill", "install", "--help"}, want: "factile skill install codex --scope repo|user [--mode reader|curator] [--profile software]"},
		{name: "mcp", args: []string{"mcp", "--help"}, want: "factile mcp serve --stdio [--read-only]"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout bytes.Buffer
			var stderr bytes.Buffer
			code := Run(context.Background(), tc.args, nil, &stdout, &stderr)
			if code != 0 {
				t.Fatalf("%v help exit code = %d stderr=%s", tc.args, code, stderr.String())
			}
			if stderr.Len() != 0 {
				t.Fatalf("%v help wrote stderr: %s", tc.args, stderr.String())
			}
			help := strings.TrimSpace(stdout.String())
			if help != tc.want {
				t.Fatalf("%v help = %q, want %q", tc.args, help, tc.want)
			}
		})
	}
}

func TestCLIInvalidUsageStillFails(t *testing.T) {
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	code := Run(context.Background(), []string{"read"}, nil, &stdout, &stderr)
	if code != 2 {
		t.Fatalf("invalid read exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if strings.TrimSpace(stdout.String()) != "factile read <document-path>" {
		t.Fatalf("unexpected invalid usage text: %s", stdout.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("invalid usage wrote stderr: %s", stderr.String())
	}
}

func TestCLICreateRequiresTitle(t *testing.T) {
	fixture := cliFixtureWorkspace(t)
	body := filepath.Join(t.TempDir(), "body.md")
	if err := os.WriteFile(body, []byte("# Untitled\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	code := Run(context.Background(), []string{"--workspace", fixture, "create", "/product-docs/workflows/untitled", "--type", "Workflow", "--body", body}, nil, &stdout, &stderr)
	if code != 2 {
		t.Fatalf("create without title exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if strings.TrimSpace(stdout.String()) != "factile create <document-path> --type <type> --title <title> --body <file|->" {
		t.Fatalf("unexpected create usage: %s", stdout.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("create without title wrote stderr: %s", stderr.String())
	}
}

func TestCLIJSONFlagMatchesFormatJSON(t *testing.T) {
	fixture := cliFixtureWorkspace(t)

	var jsonFlagOut, jsonFlagErr bytes.Buffer
	code := Run(context.Background(), []string{"--workspace", fixture, "read", "/product-docs/workflows/invoice-import", "--json"}, nil, &jsonFlagOut, &jsonFlagErr)
	if code != 0 {
		t.Fatalf("--json read exit code = %d stderr=%s", code, jsonFlagErr.String())
	}

	var formatOut, formatErr bytes.Buffer
	code = Run(context.Background(), []string{"--workspace", fixture, "read", "/product-docs/workflows/invoice-import", "--format", "json"}, nil, &formatOut, &formatErr)
	if code != 0 {
		t.Fatalf("--format json read exit code = %d stderr=%s", code, formatErr.String())
	}

	var fromJSONFlag, fromFormat any
	if err := json.Unmarshal(jsonFlagOut.Bytes(), &fromJSONFlag); err != nil {
		t.Fatalf("--json did not return JSON: %v\n%s", err, jsonFlagOut.String())
	}
	if err := json.Unmarshal(formatOut.Bytes(), &fromFormat); err != nil {
		t.Fatalf("--format json did not return JSON: %v\n%s", err, formatOut.String())
	}
	if fmtJSON(fromJSONFlag) != fmtJSON(fromFormat) {
		t.Fatalf("--json output differed from --format json:\n--json=%s\n--format=%s", jsonFlagOut.String(), formatOut.String())
	}

	var trailingGlobalOut, trailingGlobalErr bytes.Buffer
	code = Run(context.Background(), []string{"read", "/product-docs/workflows/invoice-import", "--workspace", fixture, "--json"}, nil, &trailingGlobalOut, &trailingGlobalErr)
	if code != 0 {
		t.Fatalf("trailing global options read exit code = %d stderr=%s", code, trailingGlobalErr.String())
	}
	if fmtJSONBytes(t, trailingGlobalOut.Bytes()) != fmtJSON(fromJSONFlag) {
		t.Fatalf("trailing global option output differed:\ntrailing=%s\nbefore=%s", trailingGlobalOut.String(), jsonFlagOut.String())
	}

	var coloredJSONOut, coloredJSONErr bytes.Buffer
	code = Run(context.Background(), []string{"--workspace", fixture, "read", "/product-docs/workflows/invoice-import", "--json", "--color", "always"}, nil, &coloredJSONOut, &coloredJSONErr)
	if code != 0 {
		t.Fatalf("--json --color always read exit code = %d stderr=%s", code, coloredJSONErr.String())
	}
	assertNoTerminalEscapes(t, coloredJSONOut.String())
}

func TestCLIRejectsNonCanonicalPathSeparatorsBeforeWorkspaceResolution(t *testing.T) {
	missingWorkspace := filepath.Join(t.TempDir(), "missing")
	for _, tc := range []struct {
		name    string
		message string
		args    []string
	}{
		{
			name:    "repeated slashes",
			message: "repeated slashes",
			args:    []string{"stat", "/guides//checklist"},
		},
		{
			name:    "backslash",
			message: "backslashes",
			args:    []string{"read", `/guides\checklist`},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"--workspace", missingWorkspace, "--json"}, tc.args...)
			assertCLIJSONError(t, 2, factile.ErrInvalidPath, tc.message, args...)
		})
	}
	if _, err := os.Stat(missingWorkspace); !os.IsNotExist(err) {
		t.Fatalf("CLI path rejection accessed or created the missing workspace: %v", err)
	}
}

func TestCLIPathShortcut(t *testing.T) {
	fixture := cliFixtureWorkspace(t)

	tests := []struct {
		name string
		args []string
		want []string
	}{
		{
			name: "root lists",
			args: []string{"/", "--color", "never"},
			want: []string{"/", "Folders:", "/product-docs  Product Docs"},
		},
		{
			name: "folder lists",
			args: []string{"/product-docs", "--color", "never"},
			want: []string{"/product-docs", "Folders:", "/product-docs/workflows  Workflows"},
		},
		{
			name: "document reads",
			args: []string{"/product-docs/workflows/invoice-import", "--color", "never"},
			want: []string{"/product-docs/workflows/invoice-import", "Invoice Import Workflow", "Supplier invoices are received"},
		},
		{
			name: "trailing slash document reads",
			args: []string{"/product-docs/workflows/invoice-import/", "--color", "never"},
			want: []string{"/product-docs/workflows/invoice-import", "Invoice Import Workflow", "Supplier invoices are received"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"--workspace", fixture}, tc.args...)
			var stdout, stderr bytes.Buffer
			code := Run(context.Background(), args, nil, &stdout, &stderr)
			if code != 0 {
				t.Fatalf("%s exit code = %d stdout=%s stderr=%s", tc.name, code, stdout.String(), stderr.String())
			}
			output := stdout.String()
			for _, want := range tc.want {
				if !strings.Contains(output, want) {
					t.Fatalf("%s missing %q:\n%s", tc.name, want, output)
				}
			}
			assertNotJSONText(t, output)
			assertNoTerminalEscapes(t, output)
		})
	}

	t.Run("folder json matches list shape", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := Run(context.Background(), []string{"--workspace", fixture, "/product-docs", "--json"}, nil, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("path JSON list exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
		}
		if !strings.Contains(stdout.String(), `"path": "/product-docs"`) || !strings.Contains(stdout.String(), `"folders"`) || strings.Contains(stdout.String(), `"concept"`) {
			t.Fatalf("unexpected folder shortcut JSON:\n%s", stdout.String())
		}
	})

	t.Run("document json matches read shape", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := Run(context.Background(), []string{"--workspace", fixture, "/product-docs/workflows/invoice-import", "--json"}, nil, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("path JSON read exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
		}
		if !strings.Contains(stdout.String(), `"concept"`) || !strings.Contains(stdout.String(), `"path": "/product-docs/workflows/invoice-import"`) || strings.Contains(stdout.String(), `"folders"`) {
			t.Fatalf("unexpected document shortcut JSON:\n%s", stdout.String())
		}
	})

	t.Run("missing path reports path not found", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := Run(context.Background(), []string{"--workspace", fixture, "/product-docs/missing"}, nil, &stdout, &stderr)
		if code != 4 {
			t.Fatalf("missing path exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
		}
		if !strings.Contains(stderr.String(), "Path not found: /product-docs/missing") {
			t.Fatalf("unexpected missing path error:\n%s", stderr.String())
		}
	})
}

func TestCLIJSONAliasMatrix(t *testing.T) {
	fixture := cliFixtureWorkspace(t)
	cases := []struct {
		name string
		args []string
	}{
		{name: "list", args: []string{"--workspace", fixture, "list", "/"}},
		{name: "read", args: []string{"--workspace", fixture, "read", "/product-docs/workflows/invoice-import"}},
		{name: "search", args: []string{"--workspace", fixture, "search", "/product-docs", "invoice"}},
		{name: "validate", args: []string{"--workspace", fixture, "validate", "/product-docs"}},
		{name: "skill inspect", args: []string{"skill", "inspect", "codex"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var jsonOut, jsonErr bytes.Buffer
			code := Run(context.Background(), appendOutputArgs(tc.args, "--json"), nil, &jsonOut, &jsonErr)
			if code != 0 {
				t.Fatalf("--json exit code = %d stderr=%s", code, jsonErr.String())
			}
			var formatOut, formatErr bytes.Buffer
			code = Run(context.Background(), appendOutputArgs(tc.args, "--format", "json"), nil, &formatOut, &formatErr)
			if code != 0 {
				t.Fatalf("--format json exit code = %d stderr=%s", code, formatErr.String())
			}
			var fromJSONFlag, fromFormat any
			if err := json.Unmarshal(jsonOut.Bytes(), &fromJSONFlag); err != nil {
				t.Fatalf("--json did not return JSON: %v\n%s", err, jsonOut.String())
			}
			if err := json.Unmarshal(formatOut.Bytes(), &fromFormat); err != nil {
				t.Fatalf("--format json did not return JSON: %v\n%s", err, formatOut.String())
			}
			if fmtJSON(fromJSONFlag) != fmtJSON(fromFormat) {
				t.Fatalf("JSON aliases differed:\n--json=%s\n--format=%s", jsonOut.String(), formatOut.String())
			}
			assertNoTerminalEscapes(t, jsonOut.String())
			assertNoTerminalEscapes(t, formatOut.String())
		})
	}
}

func TestCLIJSONReaderContractShapes(t *testing.T) {
	fixture := cliFixtureWorkspace(t)

	list := runCLIJSON[factile.ListResult](t, "--workspace", fixture, "list", "/", "--json")
	if list.Path != "/" || !hasFolderPath(list.Folders, "/product-docs") || !hasFolderPath(list.Folders, "/broken-docs") {
		t.Fatalf("unexpected list contract: %#v", list)
	}
	if len(list.Mounts) != 0 || len(list.Concepts) != 0 || len(list.Paths) != 0 {
		t.Fatalf("list reader JSON leaked legacy fields: %#v", list)
	}

	read := runCLIJSON[factile.ConceptResult](t, "--workspace", fixture, "read", "/product-docs/workflows/invoice-import", "--json")
	if read.Concept.Path != "/product-docs/workflows/invoice-import" ||
		read.Concept.ConceptID != "workflows/invoice-import" ||
		!strings.HasPrefix(read.Concept.Revision, "sha256:") ||
		read.Concept.Frontmatter["type"] != "Workflow" ||
		read.Concept.Frontmatter["title"] != "Invoice Import Workflow" ||
		read.Concept.Frontmatter["resource"] != "factile:test/product-docs/workflows/invoice-import" ||
		!strings.Contains(read.Concept.Markdown, "Supplier invoices are received") {
		t.Fatalf("unexpected read contract: %#v", read.Concept)
	}

	search := runCLIJSON[factile.SearchResults](t, "--workspace", fixture, "search", "/product-docs", "invoice", "--json")
	if search.Path != "/product-docs" || search.Query != "invoice" || len(search.Results) == 0 {
		t.Fatalf("unexpected search contract: %#v", search)
	}
	first := search.Results[0]
	if first.Concept.Path != "/product-docs/workflows/invoice-import" ||
		first.Concept.Type != "Workflow" ||
		first.Concept.Resource != "factile:test/product-docs/workflows/invoice-import" ||
		first.Score <= 0 ||
		!strings.Contains(first.Snippet, "Current Flow") {
		t.Fatalf("unexpected first search result: %#v", first)
	}

	contextPack := runCLIJSON[factile.ContextPack](t, "--workspace", fixture, "context", "/product-docs", "invoice import workflow", "--json")
	if contextPack.Path != "/product-docs" || contextPack.Query != "invoice import workflow" || !hasConceptPath(contextPack.Concepts, "/product-docs/workflows/invoice-import") {
		t.Fatalf("unexpected context contract: %#v", contextPack)
	}

	graph := runCLIJSON[factile.GraphResult](t, "--workspace", fixture, "graph", "/product-docs", "--json")
	if graph.Path != "/product-docs" ||
		!hasGraphNodePath(graph.Nodes, "/product-docs/workflows/invoice-import") ||
		!hasGraphEdge(graph.Edges, "/product-docs/workflows/invoice-import", "/product-docs/runbooks/ocr-failure", "markdown_link") {
		t.Fatalf("unexpected graph contract: %#v", graph)
	}

	validation := runCLIJSONWithCode[factile.ValidationResult](t, 3, "--workspace", fixture, "validate", "/broken-docs", "--json")
	if validation.Path != "/broken-docs" || validation.Valid || !hasValidationIssue(validation.Issues, "error", "missing_type", "/broken-docs/bad-frontmatter") {
		t.Fatalf("unexpected validation contract: %#v", validation)
	}

	workspace := cliV2Workspace(t)
	t.Chdir(workspace)
	brief := runCLIJSON[factile.ListResult](t, "list", "/", "--brief", "--json")
	if brief.Path != "/" || len(brief.Cards) == 0 || !hasCardPath(brief.Cards, "/engineering") || len(brief.Folders) != 0 || len(brief.Documents) != 0 {
		t.Fatalf("unexpected brief list contract: %#v", brief)
	}
	stat := runCLIJSON[factile.StatResult](t, "stat", "/engineering/django", "--json")
	if stat.Card.Type != "" {
		t.Fatal("mount card has a type", stat.Card)
	}
	for _, card := range brief.Cards {
		if card.Path == "/engineering" && card.Type != "" {
			t.Fatal("folder card has a type", card)
		}
	}
	doc := runCLIJSON[factile.StatResult](t, "stat", "/engineering/django/workflows/invoice-import", "--json")
	if doc.Card.Type != "Workflow" {
		t.Fatal(doc.Card)
	}
	if stat.Card.Path != "/engineering/django" || stat.Card.Title != "Django Product Docs" || stat.Card.WhenToUse != "Use when working on invoice import workflows or runbooks." || stat.Card.Writable == nil || !*stat.Card.Writable {
		t.Fatalf("unexpected stat contract: %#v", stat)
	}
}

func TestCLIValidateEncodesEmptyIssuesAsArray(t *testing.T) {
	fixture := cliFixtureWorkspace(t)
	var stdout, stderr bytes.Buffer
	code := Run(
		context.Background(),
		[]string{"--workspace", fixture, "validate", "/product-docs", "--json"},
		nil,
		&stdout,
		&stderr,
	)
	if code != 0 {
		t.Fatalf("validate exit code = %d stderr=%s", code, stderr.String())
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(stdout.Bytes(), &payload); err != nil {
		t.Fatalf("validate output did not parse: %v\n%s", err, stdout.String())
	}
	if string(payload["issues"]) != "[]" {
		t.Fatalf("clean validation issues = %s, want []", payload["issues"])
	}
}

func TestCLINaturalQuestionSearchPreservesOriginalQuery(t *testing.T) {
	fixture := cliFixtureWorkspace(t)
	const query = "what does invoice import?"
	results := runCLIJSON[factile.SearchResults](
		t,
		"--workspace", fixture,
		"search", "/product-docs", query,
		"--json",
	)
	if results.Query != query || len(results.Results) == 0 || results.Results[0].Concept.Path != "/product-docs/workflows/invoice-import" {
		t.Fatalf("natural question search = %#v", results)
	}
	if !strings.Contains(strings.ToLower(results.Results[0].Snippet), "invoice") {
		t.Fatalf("natural question snippet does not use a substantive term: %q", results.Results[0].Snippet)
	}
}

func TestCLITokenAwareSearchGoldenJSON(t *testing.T) {
	fixture := filepath.Join("..", "..", "testdata", "bundles", "search-relevance")
	var stdout, stderr bytes.Buffer
	code := Run(
		context.Background(),
		[]string{"--workspace", fixture, "search", "/", "CAT?", "--json"},
		nil,
		&stdout,
		&stderr,
	)
	if code != 0 || stderr.Len() != 0 {
		t.Fatalf("token-aware search exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	expected, err := os.ReadFile(filepath.Join("..", "..", "testdata", "golden", "search-token-aware.json"))
	if err != nil {
		t.Fatal(err)
	}
	if stdout.String() != string(expected) {
		t.Fatalf("token-aware search golden mismatch\nwant:\n%s\ngot:\n%s", string(expected), stdout.String())
	}
}

func TestCLICoverageRankingJSONAndText(t *testing.T) {
	fixture := filepath.Join("..", "..", "testdata", "bundles", "search-relevance")
	const query = "how should an existing repository align with shared engineering practices?"
	results := runCLIJSON[factile.SearchResults](
		t,
		"--workspace", fixture,
		"search", "/", query,
		"--json",
	)
	if results.Query != query || len(results.Results) < 3 || results.Results[0].Concept.Path != "/workflows/project-alignment" {
		t.Fatalf("coverage-ranked CLI JSON = %#v", results)
	}

	var stdout, stderr bytes.Buffer
	code := Run(
		context.Background(),
		[]string{"--workspace", fixture, "search", "/", query, "--color", "never"},
		nil,
		&stdout,
		&stderr,
	)
	if code != 0 || stderr.Len() != 0 {
		t.Fatalf("coverage-ranked CLI text exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "1. 52.00 /workflows/project-alignment") {
		t.Fatalf("coverage-ranked CLI text = %s", stdout.String())
	}
}

func TestCLIPassageRankingGoldenJSONAndText(t *testing.T) {
	fixture := filepath.Join("..", "..", "testdata", "bundles", "search-relevance")
	const query = "lumen harbor"
	var stdout, stderr bytes.Buffer
	code := Run(
		context.Background(),
		[]string{"--workspace", fixture, "search", "/", query, "--json"},
		nil,
		&stdout,
		&stderr,
	)
	if code != 0 || stderr.Len() != 0 {
		t.Fatalf("passage-ranked search exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	expected, err := os.ReadFile(filepath.Join("..", "..", "testdata", "golden", "search-passage.json"))
	if err != nil {
		t.Fatal(err)
	}
	if stdout.String() != string(expected) {
		t.Fatalf("passage-ranked search golden mismatch\nwant:\n%s\ngot:\n%s", string(expected), stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = Run(
		context.Background(),
		[]string{"--workspace", fixture, "search", "/", query, "--color", "never"},
		nil,
		&stdout,
		&stderr,
	)
	if code != 0 || stderr.Len() != 0 {
		t.Fatalf("passage-ranked text exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "1. 7.00 /guides/passage-recovery") ||
		!strings.Contains(stdout.String(), "## Recovery procedure") ||
		strings.Contains(stdout.String(), "Lumen appears alone") {
		t.Fatalf("passage-ranked CLI text = %s", stdout.String())
	}
}

func TestCLIJSONWriterContractShapes(t *testing.T) {
	fixture := cliFixtureWorkspace(t)
	body := filepath.Join(t.TempDir(), "body.md")
	if err := os.WriteFile(body, []byte("# Payment Import\n\nPayments are imported.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	path := "/product-docs/workflows/payment-import"

	mkdirPath := "/product-docs/guides"
	made := runCLIJSON[factile.DirectoryResult](t, "--workspace", fixture, "mkdir", mkdirPath, "--title", "Guides", "--bundle", "--json")
	if made.Directory.Path != mkdirPath || !made.Directory.Created || !hasString(made.Directory.Files, mkdirPath+"/index.md") || !hasString(made.Directory.Files, mkdirPath+"/log.md") || !hasString(made.Directory.Files, mkdirPath+"/overview.md") {
		t.Fatalf("unexpected mkdir contract: %#v", made.Directory)
	}
	overview := runCLIJSON[factile.ConceptResult](t, "--workspace", fixture, "read", mkdirPath+"/overview", "--json")
	if overview.Concept.Path != mkdirPath+"/overview" || overview.Concept.Frontmatter["title"] != "Guides Overview" {
		t.Fatalf("unexpected mkdir overview concept: %#v", overview.Concept)
	}

	created := runCLIJSON[factile.ConceptResult](t, "--workspace", fixture, "create", path, "--type", "Workflow", "--title", "Payment Import", "--body", body, "--json")
	if created.Concept.Path != path || created.Concept.Frontmatter["type"] != "Workflow" || created.Concept.Frontmatter["title"] != "Payment Import" || !strings.HasPrefix(created.Concept.Revision, "sha256:") {
		t.Fatalf("unexpected create contract: %#v", created.Concept)
	}

	if err := os.WriteFile(body, []byte("# Payment Import\n\nPayments are settled.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	written := runCLIJSON[factile.ConceptResult](t, "--workspace", fixture, "write", path, "--rev", created.Concept.Revision, "--body", body, "--json")
	if written.Concept.Path != path || !strings.Contains(written.Concept.Markdown, "Payments are settled.") || written.Concept.Revision == created.Concept.Revision {
		t.Fatalf("unexpected write contract: %#v", written.Concept)
	}

	patched := runCLIJSON[factile.ConceptResult](t, "--workspace", fixture, "patch", path, "--rev", written.Concept.Revision, "--set", "status=draft", "--json")
	if patched.Concept.Path != path || patched.Concept.Frontmatter["status"] != "draft" || patched.Concept.Revision == written.Concept.Revision {
		t.Fatalf("unexpected patch contract: %#v", patched.Concept)
	}

	deleted := runCLIJSON[factile.DeleteResult](t, "--workspace", fixture, "delete", path, "--rev", patched.Concept.Revision, "--json")
	if deleted.Path != path || !deleted.Deleted {
		t.Fatalf("unexpected delete contract: %#v", deleted)
	}
}

func TestCLICreateAndWriteBodiesFromStdin(t *testing.T) {
	fixture := cliFixtureWorkspace(t)
	path := "/product-docs/workflows/piped-input"
	created := runCLIJSONWithInput[factile.ConceptResult](
		t,
		strings.NewReader("# Piped Input\n\nCreated from standard input.\n"),
		"--workspace", fixture,
		"create", path,
		"--type", "Workflow",
		"--title", "Piped Input",
		"--body", "-",
		"--json",
	)
	if created.Concept.Path != path || !strings.Contains(created.Concept.Markdown, "Created from standard input.") || created.Concept.Revision == "" {
		t.Fatalf("stdin create = %#v", created.Concept)
	}

	written := runCLIJSONWithInput[factile.ConceptResult](
		t,
		strings.NewReader("# Piped Input\n\nReplaced from standard input.\n"),
		"--workspace", fixture,
		"write", path,
		"--rev", created.Concept.Revision,
		"--body", "-",
		"--json",
	)
	if !strings.Contains(written.Concept.Markdown, "Replaced from standard input.") || written.Concept.Revision == created.Concept.Revision {
		t.Fatalf("stdin write = %#v", written.Concept)
	}

	emptied := runCLIJSONWithInput[factile.ConceptResult](
		t,
		strings.NewReader(""),
		"--workspace", fixture,
		"write", path,
		"--rev", written.Concept.Revision,
		"--body", "-",
		"--json",
	)
	if strings.TrimSpace(emptied.Concept.Markdown) != "" || emptied.Concept.Revision == written.Concept.Revision {
		t.Fatalf("empty stdin write = %#v", emptied.Concept)
	}

	emptyCreated := runCLIJSONWithInput[factile.ConceptResult](
		t,
		strings.NewReader(""),
		"--workspace", fixture,
		"create", "/product-docs/workflows/empty-input",
		"--type", "Workflow",
		"--title", "Empty Input",
		"--body", "-",
		"--json",
	)
	if strings.TrimSpace(emptyCreated.Concept.Markdown) != "" || emptyCreated.Concept.Revision == "" {
		t.Fatalf("empty stdin create = %#v", emptyCreated.Concept)
	}
}

func TestReadContentRejectsUnavailableStdin(t *testing.T) {
	if _, err := readContent("-", nil); err == nil || !strings.Contains(err.Error(), "standard input is unavailable") {
		t.Fatalf("readContent(-, nil) error = %v", err)
	}
}

func TestCLIContentInputPreservesFilesAndWriterFailures(t *testing.T) {
	fixture := cliFixtureWorkspace(t)
	bodyDir := t.TempDir()
	writeCLITestFile(t, filepath.Join(bodyDir, "-"), "# Literal Dash\n\nRead from a file.\n")
	originalDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(bodyDir)
	literal := runCLIJSONWithInput[factile.ConceptResult](
		t,
		strings.NewReader("# Wrong Source\n"),
		"--workspace", fixture,
		"create", "/product-docs/workflows/literal-dash",
		"--type", "Workflow",
		"--title", "Literal Dash",
		"--body", "./-",
		"--json",
	)
	if !strings.Contains(literal.Concept.Markdown, "Read from a file.") || strings.Contains(literal.Concept.Markdown, "Wrong Source") {
		t.Fatalf("literal ./- input = %#v", literal.Concept)
	}
	t.Chdir(originalDir)

	for _, tc := range []struct {
		name string
		path string
		body string
		exit int
		code string
	}{
		{name: "missing", path: "/product-docs/workflows/missing-body", body: filepath.Join(bodyDir, "missing.md"), exit: 4, code: factile.ErrConceptNotFound},
		{name: "unreadable", path: "/product-docs/workflows/unreadable-body", body: bodyDir, exit: 1, code: "general_failure"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertCLIJSONErrorWithInput(
				t,
				strings.NewReader("# Ignored\n"),
				tc.exit,
				tc.code,
				"",
				"--workspace", fixture,
				"create", tc.path,
				"--type", "Workflow",
				"--title", "Rejected",
				"--body", tc.body,
				"--json",
			)
			ws := factile.NewWorkspace(factile.WorkspaceOptions{Workspace: fixture})
			if _, err := ws.Read(context.Background(), tc.path, factile.ReadOptions{}); factile.ErrorCode(err) != factile.ErrConceptNotFound {
				t.Fatalf("rejected content input created %s: %v", tc.path, err)
			}
		})
	}

	existingPath := "/product-docs/workflows/invoice-import"
	before := runCLIJSON[factile.ConceptResult](t, "--workspace", fixture, "read", existingPath, "--json")
	assertCLIJSONErrorWithInput(
		t,
		strings.NewReader("# Missing Revision\n"),
		5,
		factile.ErrRevisionRequired,
		"Expected revision is required",
		"--workspace", fixture,
		"write", existingPath,
		"--body", "-",
		"--json",
	)
	assertCLIJSONErrorWithInput(
		t,
		strings.NewReader("# Stale Revision\n"),
		5,
		factile.ErrRevisionMismatch,
		"Revision mismatch",
		"--workspace", fixture,
		"write", existingPath,
		"--rev", "sha256:stale",
		"--body", "-",
		"--json",
	)
	after := runCLIJSON[factile.ConceptResult](t, "--workspace", fixture, "read", existingPath, "--json")
	if after.Concept.Revision != before.Concept.Revision || after.Concept.Markdown != before.Concept.Markdown {
		t.Fatalf("rejected stdin write changed the document: before=%#v after=%#v", before.Concept, after.Concept)
	}

	readOnlyWorkspace := cliV2Workspace(t)
	readOnlyPath := "/engineering/common/guides/setup"
	readOnlyBefore := runCLIJSON[factile.ConceptResult](t, "--workspace", readOnlyWorkspace, "read", readOnlyPath, "--json")
	assertCLIJSONErrorWithInput(
		t,
		strings.NewReader("# Read Only Change\n"),
		6,
		factile.ErrSourceReadOnly,
		"",
		"--workspace", readOnlyWorkspace,
		"write", readOnlyPath,
		"--rev", readOnlyBefore.Concept.Revision,
		"--body", "-",
		"--json",
	)
	readOnlyAfter := runCLIJSON[factile.ConceptResult](t, "--workspace", readOnlyWorkspace, "read", readOnlyPath, "--json")
	if readOnlyAfter.Concept.Revision != readOnlyBefore.Concept.Revision || readOnlyAfter.Concept.Markdown != readOnlyBefore.Concept.Markdown {
		t.Fatalf("read-only stdin write changed the document: before=%#v after=%#v", readOnlyBefore.Concept, readOnlyAfter.Concept)
	}
}

func TestCLIPatchContentFromStdin(t *testing.T) {
	path := "/product-docs/workflows/invoice-import"
	cases := []struct {
		name  string
		input string
		args  []string
		want  string
	}{
		{
			name:  "replace body",
			input: "# Replaced Body\n\nThe complete body came from standard input.\n",
			args:  []string{"--replace-body", "-"},
			want:  "The complete body came from standard input.",
		},
		{
			name:  "replace section",
			input: "The current flow came from standard input.\n",
			args:  []string{"--replace-section", "Current Flow", "-"},
			want:  "The current flow came from standard input.",
		},
		{
			name:  "append section",
			input: "This related note came from standard input.\n",
			args:  []string{"--append-section", "Related", "-"},
			want:  "This related note came from standard input.",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fixture := cliFixtureWorkspace(t)
			before := runCLIJSON[factile.ConceptResult](t, "--workspace", fixture, "read", path, "--json")
			args := []string{"--workspace", fixture, "patch", path, "--rev", before.Concept.Revision}
			args = append(args, tc.args...)
			args = append(args, "--json")
			patched := runCLIJSONWithInput[factile.ConceptResult](t, strings.NewReader(tc.input), args...)
			if patched.Concept.Path != path || patched.Concept.Revision == before.Concept.Revision || !strings.Contains(patched.Concept.Markdown, tc.want) {
				t.Fatalf("%s stdin patch = %#v", tc.name, patched.Concept)
			}
		})
	}
}

func TestCLIPatchStdinMixesWithRepeatedOrdinaryFilesAndMetadata(t *testing.T) {
	fixture := cliFixtureWorkspace(t)
	path := "/product-docs/workflows/invoice-import"
	before := runCLIJSON[factile.ConceptResult](t, "--workspace", fixture, "read", path, "--json")

	inputDir := t.TempDir()
	writeCLITestFile(t, filepath.Join(inputDir, "-"), "Content read from the literal dash file.\n")
	t.Chdir(inputDir)

	patched := runCLIJSONWithInput[factile.ConceptResult](
		t,
		strings.NewReader("Content read from standard input.\n"),
		"--workspace", fixture,
		"patch", path,
		"--rev", before.Concept.Revision,
		"--replace-section", "Current Flow", "./-",
		"--append-section", "Related", "-",
		"--append-section", "Agent Notes", "./-",
		"--set", "status=active",
		"--delete-key", "description",
		"--json",
	)
	if patched.Concept.Revision == before.Concept.Revision ||
		!strings.Contains(patched.Concept.Markdown, "Content read from standard input.") ||
		strings.Count(patched.Concept.Markdown, "Content read from the literal dash file.") != 2 ||
		patched.Concept.Frontmatter["status"] != "active" {
		t.Fatalf("mixed stdin patch = %#v", patched.Concept)
	}
	if _, exists := patched.Concept.Frontmatter["description"]; exists {
		t.Fatalf("mixed stdin patch retained deleted description: %#v", patched.Concept.Frontmatter)
	}
}

func TestCLIPatchRejectsMultipleStdinOperandsBeforeReadingOrMutation(t *testing.T) {
	fixture := cliFixtureWorkspace(t)
	path := "/product-docs/workflows/invoice-import"
	before := runCLIJSON[factile.ConceptResult](t, "--workspace", fixture, "read", path, "--json")
	missing := filepath.Join(t.TempDir(), "missing.md")
	cases := []struct {
		name string
		args []string
	}{
		{
			name: "body and replacement",
			args: []string{"--replace-body", "-", "--replace-section", "Current Flow", "-"},
		},
		{
			name: "replacement and append",
			args: []string{"--replace-section", "Current Flow", "-", "--append-section", "Related", "-"},
		},
		{
			name: "repeated append",
			args: []string{"--append-section", "Current Flow", "-", "--append-section", "Related", "-"},
		},
		{
			name: "complete parse before files",
			args: []string{"--replace-section", "Current Flow", missing, "--append-section", "Related", "-", "--replace-body", "-"},
		},
	}
	const wantError = "{\"error\":{\"code\":\"invalid_path\",\"message\":\"At most one patch content operand may be -\"}}\n"

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stdin := strings.NewReader("This input must remain unread.\n")
			unread := stdin.Len()
			args := []string{"--workspace", fixture, "patch", path, "--rev", before.Concept.Revision}
			args = append(args, tc.args...)
			args = append(args, "--json")
			var stdout, stderr bytes.Buffer
			code := Run(context.Background(), args, stdin, &stdout, &stderr)
			if code != 2 || stdout.Len() != 0 || stderr.String() != wantError {
				t.Fatalf("multiple stdin patch code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
			}
			if stdin.Len() != unread {
				t.Fatalf("multiple stdin patch consumed %d input bytes", unread-stdin.Len())
			}
			after := runCLIJSON[factile.ConceptResult](t, "--workspace", fixture, "read", path, "--json")
			if after.Concept.Revision != before.Concept.Revision ||
				after.Concept.Markdown != before.Concept.Markdown ||
				fmtJSON(after.Concept.Frontmatter) != fmtJSON(before.Concept.Frontmatter) {
				t.Fatalf("multiple stdin patch changed the document: before=%#v after=%#v", before.Concept, after.Concept)
			}
		})
	}
}

func TestCLIJSONMountAndBundleContracts(t *testing.T) {
	tmp := t.TempDir()
	source := filepath.Join(tmp, "django-docs")
	copyTestDir(t, filepath.Join("..", "..", "testdata", "bundles", "product-docs"), source)
	writeCLIBundleManifest(t, source, "django-docs", "Django Docs")
	t.Chdir(tmp)
	writeCLICombinedWorkspace(t, ".")

	inspectBundle := runCLIJSON[factile.BundleInspectResult](t, "bundle", "inspect", source, "--json")
	if inspectBundle.Source != source || inspectBundle.Kind != "local" || !inspectBundle.PlausibleOKF || !hasConceptSummaryPath(inspectBundle.Concepts, "workflows/invoice-import") {
		t.Fatalf("unexpected bundle inspect contract: %#v", inspectBundle)
	}

	found := runCLIJSON[factile.BundleFindResult](t, "bundle", "find", tmp, "--json")
	if found.StartPath != tmp || !hasString(found.Sources, source) {
		t.Fatalf("unexpected bundle find contract: %#v", found)
	}

	pathMounted := runCLIJSON[factile.MountResult](t, "mount", source, "/docs", "--title", "Docs", "--description", "Project docs", "--json")
	if pathMounted.Mount.MountPath != "/docs" || pathMounted.Mount.Source != source || pathMounted.Mount.Writable || pathMounted.Mount.Title != "Docs" {
		t.Fatalf("unexpected mount contract: %#v", pathMounted)
	}
	descriptor, err := os.ReadFile(filepath.Join(tmp, "docs.mount.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(descriptor), `title = "Docs"`) || !strings.Contains(string(descriptor), "writable = false") {
		t.Fatalf("mount did not write descriptor metadata:\n%s", string(descriptor))
	}
	mounts := runCLIJSON[factile.MountListResult](t, "mounts", "--json")
	docsMount := findMount(mounts.Mounts, "/docs", source)
	if docsMount == nil || docsMount.Title != "Docs" || docsMount.Writable {
		t.Fatalf("unexpected mounts contract: %#v", mounts)
	}
	pathUnmounted := runCLIJSON[factile.UnmountResult](t, "unmount", "/docs", "--json")
	if pathUnmounted.MountPath != "/docs" || !pathUnmounted.Removed {
		t.Fatalf("unexpected unmount contract: %#v", pathUnmounted)
	}
	if _, err := os.Stat(filepath.Join(tmp, "docs.mount.toml")); !os.IsNotExist(err) {
		t.Fatalf("descriptor should be removed by unmount, err=%v", err)
	}

}

func TestCLIMountCapabilityFlags(t *testing.T) {
	tmp := t.TempDir()
	source := filepath.Join(tmp, "source")
	copyTestDir(t, filepath.Join("..", "..", "testdata", "bundles", "product-docs"), source)
	writeCLIBundleManifest(t, source, "source", "Source")
	t.Chdir(tmp)
	writeCLICombinedWorkspace(t, ".")

	writable := runCLIJSON[factile.MountResult](t, "mount", source, "/writable", "--writable", "--json")
	if !writable.Mount.Writable {
		t.Fatalf("--writable did not create a writable local mount: %#v", writable.Mount)
	}
	compat := runCLIJSON[factile.MountResult](t, "mount", source, "/compat", "--read-only", "--json")
	if compat.Mount.Writable {
		t.Fatalf("--read-only compatibility flag should remain read-only: %#v", compat.Mount)
	}

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	code := Run(context.Background(), []string{"mount", source, "/conflict", "--writable", "--read-only", "--json"}, nil, &stdout, &stderr)
	if code == 0 || !strings.Contains(stderr.String(), `"code":"validation_failed"`) {
		t.Fatalf("conflicting capability flags should fail stably, code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if _, err := os.Stat(filepath.Join(tmp, "conflict.mount.toml")); !os.IsNotExist(err) {
		t.Fatalf("conflicting flags wrote a descriptor: %v", err)
	}

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"mount", source, "/text"}, nil, &stdout, &stderr)
	if code != 0 || !strings.Contains(stdout.String(), "(read-only)") {
		t.Fatalf("mount text should expose the resolved capability, code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
}

func TestCLILegacyMountFileReturnsMigrationDiagnostic(t *testing.T) {
	registry := filepath.Join(t.TempDir(), "mount-registry.toml")
	assertCLIJSONError(t, 2, factile.ErrUnsupportedCommand, "--mount-file is no longer supported", "--mount-file", registry, "list", "/", "--json")
	if _, err := os.Stat(registry); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rejected legacy option changed registry: %v", err)
	}

	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"mount", "--help"}, nil, &stdout, &stderr)
	if code != 0 || stderr.Len() != 0 || strings.Contains(stdout.String(), "--mount-file") || strings.Contains(stdout.String(), "active Factile root") {
		t.Fatalf("mount help still exposes legacy composition: code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
}

func TestCLIGitMountRefreshAndStatus(t *testing.T) {
	root := t.TempDir()
	writeCLICombinedWorkspace(t, root)
	remote := cliGitRemote(t)
	httpsSource := "https://github.com/senseware/coding-practice.git"
	scpSource := "git@github.com:senseware/coding-practice.git"
	configureCLIURLRewrites(t, remote, httpsSource, scpSource)
	t.Chdir(root)

	httpsMount := runCLIJSON[factile.MountResult](t, "mount", httpsSource, "/https", "--json")
	if httpsMount.Mount.Source != httpsSource || httpsMount.Mount.Kind != "git" || httpsMount.Mount.Writable {
		t.Fatalf("unexpected native HTTPS mount: %#v", httpsMount)
	}
	scpMount := runCLIJSON[factile.MountResult](t, "mount", scpSource, "/scp", "--ref", "main", "--json")
	if scpMount.Mount.Source != scpSource || scpMount.Mount.Ref != "main" || scpMount.Mount.Writable {
		t.Fatalf("unexpected SCP mount: %#v", scpMount)
	}
	revisionFields := strings.Fields(cliGitOutput(t, "", "ls-remote", remote, "HEAD"))
	if len(revisionFields) == 0 {
		t.Fatal("temporary remote has no HEAD")
	}
	pinned := runCLIJSON[factile.MountResult](t, "mount", httpsSource, "/pinned", "--revision", revisionFields[0], "--json")
	if pinned.Mount.Revision != revisionFields[0] || pinned.Mount.Writable {
		t.Fatalf("unexpected pinned Git mount: %#v", pinned)
	}
	for path, source := range map[string]string{"https.mount.toml": httpsSource, "scp.mount.toml": scpSource} {
		data, err := os.ReadFile(filepath.Join(root, path))
		if err != nil || !strings.Contains(string(data), `source = "`+source+`"`) {
			t.Fatalf("descriptor %s did not preserve %q: %s %v", path, source, data, err)
		}
	}

	mounts := runCLIJSON[factile.MountListResult](t, "mounts", "--json")
	for _, mountPath := range []string{"/https", "/scp"} {
		var status *factile.SourceStatus
		for _, mount := range mounts.Mounts {
			if mount.MountPath == mountPath {
				status = mount.SourceStatus
			}
		}
		if status == nil || !status.SnapshotAvailable || status.SelectedRevision == "" {
			t.Fatalf("%s missing source status: %#v", mountPath, mounts)
		}
	}
	refreshed := runCLIJSON[factile.RefreshResult](t, "refresh", "/https", "--json")
	if refreshed.Outcome != "unchanged" || !refreshed.Status.SnapshotAvailable {
		t.Fatalf("unexpected refresh JSON: %#v", refreshed)
	}
	summary := runCLIJSON[factile.SummaryResult](t, "status", "--json")
	if len(summary.Sources) != 3 {
		t.Fatalf("status omitted Git sources: %#v", summary.Sources)
	}

	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"mounts", "--color", "never"}, nil, &stdout, &stderr)
	if code != 0 || !strings.Contains(stdout.String(), "fresh revision=") {
		t.Fatalf("mount text omitted source status: code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"refresh", "/https", "--color", "never"}, nil, &stdout, &stderr)
	if code != 0 || !strings.Contains(stdout.String(), "Refresh /https: unchanged") || strings.Contains(stdout.String(), `{"`) {
		t.Fatalf("unexpected refresh text: code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"mount", httpsSource, "/bad", "--ref", "main", "--revision", strings.Repeat("1", 40), "--json"}, nil, &stdout, &stderr)
	if code == 0 || !strings.Contains(stderr.String(), `"code":"validation_failed"`) {
		t.Fatalf("conflicting selectors should fail: code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	for _, tc := range []struct {
		mountPath string
		flag      string
	}{
		{mountPath: "/empty-ref", flag: "--ref"},
		{mountPath: "/empty-revision", flag: "--revision"},
	} {
		stdout.Reset()
		stderr.Reset()
		code = Run(context.Background(), []string{"mount", httpsSource, tc.mountPath, tc.flag, "", "--json"}, nil, &stdout, &stderr)
		if code == 0 || !strings.Contains(stderr.String(), `"code":"validation_failed"`) {
			t.Fatalf("empty selector %s should fail: code=%d stdout=%s stderr=%s", tc.flag, code, stdout.String(), stderr.String())
		}
	}
	for _, tc := range []struct {
		mountPath string
		revision  string
	}{
		{mountPath: "/sha256-lower", revision: strings.Repeat("a", 64)},
		{mountPath: "/sha256-upper", revision: strings.Repeat("A", 64)},
	} {
		stdout.Reset()
		stderr.Reset()
		code = Run(context.Background(), []string{"mount", httpsSource, tc.mountPath, "--revision", tc.revision, "--json"}, nil, &stdout, &stderr)
		if code == 0 || !strings.Contains(stderr.String(), `"code":"validation_failed"`) {
			t.Fatalf("64-hex revision should fail: code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
		}
		descriptor := filepath.Join(root, strings.TrimPrefix(tc.mountPath, "/")+".mount.toml")
		if _, err := os.Stat(descriptor); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("64-hex revision wrote %s: %v", descriptor, err)
		}
	}
	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"mount", httpsSource, "/missing-ref", "--ref", "missing", "--json"}, nil, &stdout, &stderr)
	if code != 6 || !strings.Contains(stderr.String(), `"code":"revision_not_available"`) {
		t.Fatalf("missing ref should fail stably: code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"mount", httpsSource, "/writable-git", "--writable", "--json"}, nil, &stdout, &stderr)
	if code == 0 || !strings.Contains(stderr.String(), `"code":"source_read_only"`) {
		t.Fatalf("writable Git should fail: code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}

	bodyFile := filepath.Join(t.TempDir(), "body.md")
	if err := os.WriteFile(bodyFile, []byte("# Changed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mutationCommands := [][]string{
		{"mkdir", "/https/new", "--json"},
		{"create", "/https/new", "--type", "Guide", "--title", "New", "--body", bodyFile, "--json"},
		{"write", "/https/overview", "--rev", "sha256:unchanged", "--body", bodyFile, "--json"},
		{"patch", "/https/overview", "--rev", "sha256:unchanged", "--set", "status=draft", "--json"},
		{"rename", "/https/overview", "/https/renamed", "--rev", "sha256:unchanged", "--json"},
		{"delete", "/https/overview", "--rev", "sha256:unchanged", "--json"},
		{"deprecate", "/https/overview", "--rev", "sha256:unchanged", "--reason", "superseded", "--json"},
	}
	for _, command := range mutationCommands {
		stdout.Reset()
		stderr.Reset()
		code = Run(context.Background(), command, nil, &stdout, &stderr)
		if code == 0 || !strings.Contains(stderr.String(), `"code":"source_read_only"`) {
			t.Fatalf("Git mutation %v should fail below the CLI adapter: code=%d stdout=%s stderr=%s", command, code, stdout.String(), stderr.String())
		}
	}

	cache, err := gitsource.OpenCache(vfs.WorkspaceContext{
		WorkspaceDir: root,
		StateDir:     filepath.Join(root, vfs.StateDirname),
	}, gitsource.NewRunner())
	if err != nil {
		t.Fatal(err)
	}
	entry, err := cache.Entry("/https", httpsSource)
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
	if err := os.WriteFile(filepath.Join(root, "uncached.mount.toml"), []byte("source = \""+httpsSource+"\"\nwritable = false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"--json", "read", "/https/overview"}, nil, &stdout, &stderr)
	if code != 0 || !strings.Contains(stdout.String(), `"path": "/https/overview"`) {
		t.Fatalf("cached CLI read with missing Git failed: code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"--json", "refresh", "/https"}, nil, &stdout, &stderr)
	if code != 0 || !strings.Contains(stdout.String(), `"outcome": "stale"`) {
		t.Fatalf("cached CLI refresh with missing Git failed: code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"--json", "read", "/uncached/overview"}, nil, &stdout, &stderr)
	if code == 0 || !strings.Contains(stderr.String(), `"code":"remote_source_unavailable"`) && !strings.Contains(stderr.String(), `"code": "remote_source_unavailable"`) || strings.Contains(stderr.String(), `"code":"unsupported_source"`) || strings.Contains(stderr.String(), `"code": "unsupported_source"`) {
		t.Fatalf("uncached CLI missing-Git error is unstable: code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
}

func TestCLIGitMountTraceDoesNotExposeCredentials(t *testing.T) {
	root := t.TempDir()
	writeCLICombinedWorkspace(t, root)
	t.Chdir(root)
	tracePath := filepath.Join(t.TempDir(), "trace.jsonl")
	t.Setenv("FACTILE_TRACE_FILE", tracePath)
	source := "https://alice:correct-horse@example.test/private.git"
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"mount", source, "/private", "--json"}, nil, &stdout, &stderr)
	if code == 0 {
		t.Fatalf("credential-bearing Git source succeeded: %s", stdout.String())
	}
	traceData, err := os.ReadFile(tracePath)
	if err != nil {
		t.Fatal(err)
	}
	combined := stderr.String() + string(traceData)
	for _, secret := range []string{"alice", "correct-horse", source} {
		if strings.Contains(combined, secret) {
			t.Fatalf("CLI error or trace exposed %q: %s", secret, combined)
		}
	}
	handAuthored := source + "?token=hunter2"
	if err := os.WriteFile(filepath.Join(root, "private.mount.toml"), []byte("source = \""+handAuthored+"\"\nwritable = false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, command := range [][]string{{"mounts", "--json"}, {"status", "--json"}} {
		stdout.Reset()
		stderr.Reset()
		code = Run(context.Background(), command, nil, &stdout, &stderr)
		if code != 0 || !strings.Contains(stdout.String(), "[redacted]") || !strings.Contains(stdout.String(), `"last_error_code"`) || !strings.Contains(stdout.String(), factile.ErrValidationFailed) {
			t.Fatalf("invalid descriptor status was not safely rendered: command=%v code=%d stdout=%s stderr=%s", command, code, stdout.String(), stderr.String())
		}
		for _, secret := range []string{"alice", "correct-horse", "hunter2", handAuthored} {
			if strings.Contains(stdout.String()+stderr.String(), secret) {
				t.Fatalf("invalid descriptor status exposed %q: %s%s", secret, stdout.String(), stderr.String())
			}
		}
	}
}

func TestCLIRejectsEmptyGitURIDelimitersBeforeMutation(t *testing.T) {
	root := t.TempDir()
	writeCLICombinedWorkspace(t, root)
	t.Chdir(root)
	for _, tc := range []struct {
		mountPath string
		source    string
	}{
		{mountPath: "/native-query", source: "https://example.test/repository.git?"},
		{mountPath: "/native-fragment", source: "https://example.test/repository.git#"},
		{mountPath: "/git-plus-query", source: "git+https://example.test/repository.git?"},
		{mountPath: "/git-plus-fragment", source: "git+https://example.test/repository.git#"},
	} {
		var stdout, stderr bytes.Buffer
		code := Run(context.Background(), []string{"mount", tc.source, tc.mountPath, "--json"}, nil, &stdout, &stderr)
		if code == 0 || !strings.Contains(stderr.String(), `"code":"validation_failed"`) {
			t.Fatalf("empty URI delimiter source %q: code=%d stdout=%s stderr=%s", tc.source, code, stdout.String(), stderr.String())
		}
		descriptor := filepath.Join(root, strings.TrimPrefix(tc.mountPath, "/")+".mount.toml")
		if _, err := os.Stat(descriptor); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("empty URI delimiter wrote %s: %v", descriptor, err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, ".factile", "cache")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("empty URI delimiters initialized Git cache: %v", err)
	}
}

func TestCLIJSONViewContracts(t *testing.T) {
	workspace := cliV2Workspace(t)
	t.Chdir(workspace)
	workflowPath := "/engineering/django/workflows/invoice-import"
	runbookPath := "/engineering/django/runbooks/ocr-failure"
	legacyPath := "/legacy/notes/legacy"

	empty := runCLIJSON[factile.ViewListResult](t, "view", "list", "--json")
	if len(empty.Views) != 0 {
		t.Fatalf("unexpected initial view list: %#v", empty)
	}

	set := runCLIJSON[factile.ViewResult](t,
		"view", "set", "invoice",
		"--title", "Invoice",
		"--description", "Invoice workflow, runbooks, and legacy notes.",
		"--path", workflowPath,
		"--path", runbookPath,
		"--path", "/legacy",
		"--json",
	)
	if set.Action != "created" || set.View.ID != "invoice" || set.View.Title != "Invoice" || strings.Join(set.View.Paths, ",") != workflowPath+","+runbookPath+",/legacy" {
		t.Fatalf("unexpected view set contract: %#v", set)
	}

	inspected := runCLIJSON[factile.ViewResult](t, "view", "inspect", "invoice", "--json")
	if inspected.View.ID != "invoice" || len(inspected.View.Paths) != 3 {
		t.Fatalf("unexpected view inspect contract: %#v", inspected)
	}
	list := runCLIJSON[factile.ViewListResult](t, "view", "list", "--json")
	if len(list.Views) != 1 || list.Views[0].ID != "invoice" {
		t.Fatalf("unexpected view list contract: %#v", list)
	}

	viewList := runCLIJSON[factile.ListResult](t, "list", "/", "--view", "invoice", "--json")
	if !hasFolderPath(viewList.Folders, "/engineering") || !hasFolderPath(viewList.Folders, "/legacy") || hasFolderPath(viewList.Folders, "/support") {
		t.Fatalf("unexpected list --view contract: %#v", viewList)
	}

	search := runCLIJSON[factile.SearchResults](t, "search", "/", "legacy", "--view", "invoice", "--json")
	if !hasSearchResultPath(search.Results, legacyPath) || hasSearchResultPath(search.Results, "/engineering/common/guides/setup") {
		t.Fatalf("unexpected search --view contract: %#v", search)
	}

	contextPack := runCLIJSON[factile.ContextPack](t, "context", "/engineering", "posted", "--view", "invoice", "--json")
	if !hasConceptPath(contextPack.Concepts, workflowPath) || !hasConceptPath(contextPack.Concepts, runbookPath) || hasConceptPath(contextPack.Concepts, legacyPath) {
		t.Fatalf("unexpected context --view contract: %#v", contextPack)
	}

	graph := runCLIJSON[factile.GraphResult](t, "graph", "/engineering", "--view", "invoice", "--json")
	if !hasGraphNodePath(graph.Nodes, workflowPath) || !hasGraphNodePath(graph.Nodes, runbookPath) || !hasGraphEdge(graph.Edges, workflowPath, runbookPath, "markdown_link") || hasGraphNodePath(graph.Nodes, "/engineering/common/guides/setup") {
		t.Fatalf("unexpected graph --view contract: %#v", graph)
	}

	validated := runCLIJSON[factile.ValidationResult](t, "validate", "/engineering", "--view", "invoice", "--json")
	if !validated.Valid || len(validated.Issues) != 0 {
		t.Fatalf("unexpected validate --view contract: %#v", validated)
	}

	deleted := runCLIJSON[factile.ViewDeleteResult](t, "view", "delete", "invoice", "--json")
	if !deleted.Deleted || deleted.ID != "invoice" {
		t.Fatalf("unexpected view delete contract: %#v", deleted)
	}

	assertCLIJSONError(t, 4, factile.ErrMountNotFound, "View not found: missing", "list", "/", "--view", "missing", "--json")
	assertCLIJSONError(t, 4, factile.ErrMountNotFound, "View not found: missing", "view", "inspect", "missing", "--json")
}

func TestCLIJSONSkillContracts(t *testing.T) {
	tmp := t.TempDir()
	t.Chdir(tmp)

	list := runCLIJSON[skill.ListResult](t, "skill", "list", "--json")
	if len(list.Skills) != 1 || list.Skills[0].Target != "codex" || list.Skills[0].Name != "factile" {
		t.Fatalf("unexpected skill list contract: %#v", list)
	}

	inspect := runCLIJSON[skill.InspectResult](t, "skill", "inspect", "codex", "--json")
	if inspect.Target != "codex" || inspect.Name != "factile" || len(inspect.Files) != 3 || !hasString(inspect.Files, ".agents/skills/factile/SKILL.md") || hasString(inspect.Files, ".agents/skills/factile/scripts/factile-discover.sh") || !strings.Contains(inspect.SkillMarkdown, "Factile local knowledge workflow") || !strings.Contains(inspect.SkillMarkdown, "factile.toml` with `[workspace]") || !strings.Contains(inspect.SkillMarkdown, "<name>.mount.toml") || !strings.Contains(inspect.SkillMarkdown, "factile.views.toml") || strings.Contains(inspect.SkillMarkdown, ".factile/config.toml") {
		t.Fatalf("unexpected skill inspect contract: %#v", inspect)
	}

	installed := runCLIJSON[skill.InstallResult](t, "skill", "install", "codex", "--scope", "repo", "--json")
	if installed.Target != "codex" || installed.Scope != "repo" || installed.Mode != "reader" || installed.Message == "" || !hasFileChange(installed.Files, filepath.Join(".agents", "skills", "factile", "SKILL.md")) {
		t.Fatalf("unexpected skill install contract: %#v", installed)
	}

	binDir := filepath.Join(tmp, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeFactile := filepath.Join(binDir, "factile")
	if err := os.WriteFile(fakeFactile, []byte("#!/usr/bin/env bash\ncase \"$1\" in\nlist) echo '{\"path\":\"/\",\"mounts\":[]}' ;;\ncontext) echo '{\"path\":\"/\",\"query\":\"probe\",\"concepts\":[]}' ;;\n*) echo '{}' ;;\nesac\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	doctor := runCLIJSON[skill.DoctorResult](t, "skill", "doctor", "codex", "--json")
	if doctor.Target != "codex" || !doctor.OK || len(doctor.Checks) == 0 || !hasDoctorCheck(doctor.Checks, "factile_on_path", "pass") {
		t.Fatalf("unexpected skill doctor contract: %#v", doctor)
	}

	uninstalled := runCLIJSON[skill.UninstallResult](t, "skill", "uninstall", "codex", "--scope", "repo", "--json")
	if uninstalled.Target != "codex" || uninstalled.Scope != "repo" || !hasFileChange(uninstalled.Files, filepath.Join(".agents", "skills", "factile", "SKILL.md")) {
		t.Fatalf("unexpected skill uninstall contract: %#v", uninstalled)
	}
}

func TestCLIJSONErrorContractShapes(t *testing.T) {
	fixture := cliFixtureWorkspace(t)
	body := filepath.Join(t.TempDir(), "body.md")
	if err := os.WriteFile(body, []byte("# Updated\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	assertCLIJSONError(t, 2, factile.ErrUnsupportedCommand, "Unsupported command: --verbose", "--verbose", "--json")
	assertCLIJSONError(t, 4, factile.ErrConceptNotFound, "Concept not found: /product-docs/missing", "--workspace", fixture, "read", "/product-docs/missing", "--json")
	assertCLIJSONError(t, 5, factile.ErrRevisionRequired, "Expected revision is required", "--workspace", fixture, "write", "/product-docs/workflows/invoice-import", "--body", body, "--json")

}

func TestCLITextModeNoJSONFallbackMatrix(t *testing.T) {
	fixture := cliFixtureWorkspace(t)
	bundles := filepath.Join(filepath.Dir(fixture), "bundles")
	source := filepath.Join(bundles, "product-docs")
	cases := []struct {
		name string
		args []string
	}{
		{name: "list", args: []string{"--workspace", fixture, "list", "/", "--color", "never"}},
		{name: "brief list", args: []string{"--workspace", fixture, "list", "/", "--brief", "--color", "never"}},
		{name: "stat", args: []string{"--workspace", fixture, "stat", "/product-docs", "--color", "never"}},
		{name: "read", args: []string{"--workspace", fixture, "read", "/product-docs/workflows/invoice-import", "--color", "never"}},
		{name: "search", args: []string{"--workspace", fixture, "search", "/product-docs", "invoice", "--color", "never"}},
		{name: "context", args: []string{"--workspace", fixture, "context", "/product-docs", "invoice import", "--color", "never"}},
		{name: "graph", args: []string{"--workspace", fixture, "graph", "/product-docs", "--color", "never"}},
		{name: "validate", args: []string{"--workspace", fixture, "validate", "/product-docs", "--color", "never"}},
		{name: "bundle inspect", args: []string{"bundle", "inspect", source, "--color", "never"}},
		{name: "bundle find", args: []string{"bundle", "find", bundles, "--color", "never"}},
		{name: "skill list", args: []string{"skill", "list", "--color", "never"}},
		{name: "skill inspect", args: []string{"skill", "inspect", "codex", "--color", "never"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := Run(context.Background(), tc.args, nil, &stdout, &stderr)
			if code != 0 {
				t.Fatalf("exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
			}
			assertNotJSONText(t, stdout.String())
			assertNoTerminalEscapes(t, stdout.String())
		})
	}

	t.Run("init", func(t *testing.T) {
		tmp := t.TempDir()
		t.Chdir(tmp)
		if err := os.MkdirAll(".codex", 0o755); err != nil {
			t.Fatal(err)
		}
		var stdout, stderr bytes.Buffer
		code := Run(context.Background(), []string{"init", "--color", "never"}, nil, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("init exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
		}
		assertNotJSONText(t, stdout.String())
		assertNoTerminalEscapes(t, stdout.String())
	})
}

func TestCLIColorFlagsAffectTextOnly(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	fixture := cliFixtureWorkspace(t)

	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"--workspace", fixture, "read", "/product-docs/workflows/invoice-import", "--color", "always"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("color always read exit code = %d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "\x1b") {
		t.Fatalf("--color always text output did not contain terminal escapes:\n%s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"--workspace", fixture, "read", "/product-docs/workflows/invoice-import", "--color", "never"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("color never read exit code = %d stderr=%s", code, stderr.String())
	}
	assertNoTerminalEscapes(t, stdout.String())

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"--workspace", fixture, "read", "/product-docs/workflows/invoice-import", "--json", "--color", "always"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("json color always read exit code = %d stderr=%s", code, stderr.String())
	}
	assertNoTerminalEscapes(t, stdout.String())
}

func TestCLIOutputModeAndColorValidation(t *testing.T) {
	fixture := cliFixtureWorkspace(t)

	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"--workspace", fixture, "read", "/product-docs/workflows/invoice-import", "--format", "text"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("--format text read exit code = %d stderr=%s", code, stderr.String())
	}
	if strings.HasPrefix(strings.TrimSpace(stdout.String()), "{") {
		t.Fatalf("--format text emitted JSON:\n%s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"--workspace", fixture, "--json", "--color", "sepia", "list", "/"}, nil, &stdout, &stderr)
	if code != 2 || !strings.Contains(stderr.String(), `"code":"invalid_path"`) || !strings.Contains(stderr.String(), "unsupported color mode: sepia") {
		t.Fatalf("expected structured invalid color error, code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"--json", "--format", "text", "list", "/"}, nil, &stdout, &stderr)
	if code != 2 || !strings.Contains(stderr.String(), `"code":"invalid_path"`) || !strings.Contains(stderr.String(), "--json cannot be combined with --format text") {
		t.Fatalf("expected structured output conflict error, code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
}

func TestCLIJSONAndTextErrors(t *testing.T) {
	fixture := cliFixtureWorkspace(t)

	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"--workspace", fixture, "read", "/product-docs/missing", "--json", "--color", "always"}, nil, &stdout, &stderr)
	if code != 4 || !strings.Contains(stderr.String(), `"code":"concept_not_found"`) {
		t.Fatalf("expected structured missing concept error, code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	assertNoTerminalEscapes(t, stderr.String())

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"--workspace", fixture, "read", "/product-docs/missing"}, nil, &stdout, &stderr)
	if code != 4 || strings.Contains(stderr.String(), `"code"`) || !strings.Contains(stderr.String(), "Concept not found") {
		t.Fatalf("expected text missing concept error, code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
}

func TestCLIExitCodeMappingsAndJSONErrors(t *testing.T) {
	cases := []struct {
		code string
		want int
	}{
		{code: factile.ErrInvalidPath, want: 2},
		{code: factile.ErrUnsupportedCommand, want: 2},
		{code: factile.ErrValidationFailed, want: 3},
		{code: factile.ErrOKFParse, want: 3},
		{code: factile.ErrMountNotFound, want: 4},
		{code: factile.ErrAmbiguousTarget, want: 4},
		{code: factile.ErrConceptNotFound, want: 4},
		{code: factile.ErrPathIsNotBundle, want: 4},
		{code: factile.ErrPathIsNotConcept, want: 4},
		{code: factile.ErrConceptAlreadyExist, want: 5},
		{code: factile.ErrPathAlreadyExists, want: 5},
		{code: factile.ErrRevisionRequired, want: 5},
		{code: factile.ErrRevisionMismatch, want: 5},
		{code: factile.ErrSectionNotFound, want: 5},
		{code: factile.ErrSourceReadOnly, want: 6},
		{code: factile.ErrUnsafeSourcePath, want: 6},
		{code: factile.ErrUnsupportedSource, want: 6},
		{code: factile.ErrRemoteSourceUnavailable, want: 6},
		{code: factile.ErrRevisionNotAvailable, want: 6},
		{code: factile.ErrPartialFailure, want: 7},
		{code: factile.ErrLockTimeout, want: 8},
	}

	for _, tc := range cases {
		t.Run(tc.code, func(t *testing.T) {
			var stderr bytes.Buffer
			got := writeError(&stderr, globals{Format: formatJSON}, factile.NewError(tc.code, "message"))
			if got != tc.want {
				t.Fatalf("exitCode(%s) = %d, want %d", tc.code, got, tc.want)
			}
			var payload struct {
				Error factile.AppError `json:"error"`
			}
			if err := json.Unmarshal(stderr.Bytes(), &payload); err != nil {
				t.Fatalf("error JSON did not parse: %v\n%s", err, stderr.String())
			}
			if payload.Error.Code != tc.code || payload.Error.Message != "message" {
				t.Fatalf("unexpected error JSON: %#v", payload.Error)
			}
		})
	}
}

func TestCLINormalizedErrorExitCodeMappings(t *testing.T) {
	cases := []struct {
		name string
		err  error
		code string
		want int
	}{
		{
			name: "lock timeout",
			err:  errors.New("lock timeout while waiting for .factile.lock"),
			code: factile.ErrLockTimeout,
			want: 8,
		},
		{
			name: "storage lock timeout",
			err:  fmt.Errorf("%w: waiting for .factile.lock", storage.ErrLockTimeout),
			code: factile.ErrLockTimeout,
			want: 8,
		},
		{
			name: "unsafe source path",
			err:  fmt.Errorf("%w: ../outside", storage.ErrUnsafePath),
			code: factile.ErrUnsafeSourcePath,
			want: 6,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stderr bytes.Buffer
			got := writeError(&stderr, globals{Format: formatJSON}, tc.err)
			if got != tc.want {
				t.Fatalf("%s exit code = %d, want %d", tc.name, got, tc.want)
			}
			if !strings.Contains(stderr.String(), `"code":"`+tc.code+`"`) {
				t.Fatalf("expected %s JSON error, got %s", tc.code, stderr.String())
			}
		})
	}
}

func TestCLIWriteContractErrorExitCodes(t *testing.T) {
	fixture := cliFixtureWorkspace(t)
	body := filepath.Join(t.TempDir(), "body.md")
	if err := os.WriteFile(body, []byte("# Updated\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	path := "/product-docs/workflows/invoice-import"

	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"--workspace", fixture, "write", path, "--body", body, "--json"}, nil, &stdout, &stderr)
	if code != 5 || !strings.Contains(stderr.String(), `"code":"revision_required"`) {
		t.Fatalf("expected revision_required exit 5, code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"--workspace", fixture, "create", path, "--type", "Workflow", "--title", "Invoice Import", "--body", body, "--json"}, nil, &stdout, &stderr)
	if code != 5 || !strings.Contains(stderr.String(), `"code":"concept_already_exists"`) {
		t.Fatalf("expected concept_already_exists exit 5, code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"--workspace", fixture, "mkdir", "/product-docs/workflows", "--json"}, nil, &stdout, &stderr)
	if code != 5 || !strings.Contains(stderr.String(), `"code":"path_already_exists"`) {
		t.Fatalf("expected path_already_exists exit 5, code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}

	rev := cliRevision(t, fixture, path)
	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"--workspace", fixture, "patch", path, "--rev", rev, "--replace-section", "Does Not Exist", body, "--json"}, nil, &stdout, &stderr)
	if code != 5 || !strings.Contains(stderr.String(), `"code":"section_not_found"`) {
		t.Fatalf("expected section_not_found exit 5, code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
}

func TestCLIValidateInvalidExitsThree(t *testing.T) {
	fixture := cliFixtureWorkspace(t)
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"--workspace", fixture, "validate", "/broken-docs", "--format", "json"}, nil, &stdout, &stderr)
	if code != 3 {
		t.Fatalf("validate exit code = %d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), `"valid": false`) {
		t.Fatalf("unexpected validation JSON: %s", stdout.String())
	}
}

func TestCLIListDefaultsToRoot(t *testing.T) {
	fixture := cliFixtureWorkspace(t)
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"--workspace", fixture, "list", "--format", "json"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("list exit code = %d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), `"path": "/"`) || !strings.Contains(stdout.String(), `"folders"`) || strings.Contains(stdout.String(), `"mount_path"`) {
		t.Fatalf("unexpected list JSON: %s", stdout.String())
	}
}

func TestCLIExplicitWorkspaceAndLegacyRootDiagnostic(t *testing.T) {
	workspace := cliV2Workspace(t)
	tmp := t.TempDir()
	t.Chdir(tmp)

	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"--workspace", workspace, "list", "/", "--brief", "--json"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("explicit workspace list exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), `"/engineering"`) {
		t.Fatalf("explicit workspace list missing engineering card:\n%s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"--root", workspace, "list", "/", "--json"}, nil, &stdout, &stderr)
	if code != 2 || !strings.Contains(stderr.String(), `"code":"unsupported_command"`) || !strings.Contains(stderr.String(), "use --workspace") {
		t.Fatalf("legacy --root should not select a workspace, code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"--workspace", filepath.Join(tmp, "missing-workspace"), "list", "/", "--json"}, nil, &stdout, &stderr)
	if code != 4 || !strings.Contains(stderr.String(), `"code":"invalid_workspace"`) {
		t.Fatalf("missing explicit workspace should fail with invalid_workspace, code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"--workspace", filepath.Join(workspace, "engineering"), "list", "/", "--json"}, nil, &stdout, &stderr)
	if code != 4 || !strings.Contains(stderr.String(), `"code":"invalid_workspace"`) {
		t.Fatalf("explicit selection searched for an ancestor workspace, code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
}

func TestCLIStatusUsesOneWorkspaceBoundaryFromEveryCWD(t *testing.T) {
	workspace := filepath.Join(t.TempDir(), "workspace")
	rootBundle := filepath.Join(workspace, "docs")
	secondary := filepath.Join(workspace, "bundles", "secondary")
	writeCLIWorkspaceManifest(t, workspace, "docs")
	writeCLIBundleManifest(t, rootBundle, "docs", "Docs")
	writeCLIBundleManifest(t, secondary, "secondary", "Secondary")
	writeCLITestFile(t, filepath.Join(rootBundle, "overview.md"), `---
type: Reference
title: Workspace Overview
---

# Workspace Overview
`)

	for _, workDir := range []string{workspace, filepath.Join(rootBundle, "guides", "deep"), filepath.Join(secondary, "notes", "deep")} {
		if err := os.MkdirAll(workDir, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Run(filepath.Base(filepath.Dir(workDir))+"-"+filepath.Base(workDir), func(t *testing.T) {
			t.Chdir(workDir)
			status := runCLIJSON[factile.SummaryResult](t, "status", "--json")
			if status.Workspace.WorkspaceDir != workspace || status.Workspace.RootBundleDir != rootBundle || status.Workspace.StateDir != filepath.Join(workspace, ".factile") {
				t.Fatalf("CWD changed workspace status from %s: %#v", workDir, status.Workspace)
			}
			if !hasCardPath(status.Knowledge, "/overview") {
				t.Fatalf("CWD lost root-bundle knowledge from %s: %#v", workDir, status.Knowledge)
			}
		})
	}
	if _, err := os.Stat(filepath.Join(workspace, ".factile")); !os.IsNotExist(err) {
		t.Fatalf("read-only status created workspace state: %v", err)
	}
}

func TestCLIDetachedBundleAllowsOnlyPhysicalBundleCommands(t *testing.T) {
	bundle := t.TempDir()
	writeCLIBundleManifest(t, bundle, "detached", "Detached")
	writeCLITestFile(t, filepath.Join(bundle, "overview.md"), `---
type: Reference
title: Detached Overview
---

# Detached Overview
`)
	t.Chdir(bundle)

	inspected := runCLIJSON[factile.BundleInspectResult](t, "bundle", "inspect", ".", "--json")
	if !inspected.PlausibleOKF || len(inspected.Concepts) != 1 {
		t.Fatalf("unexpected detached bundle inspection: %#v", inspected)
	}
	found := runCLIJSON[factile.BundleFindResult](t, "bundle", "find", ".", "--json")
	if len(found.Sources) != 1 || found.Sources[0] != bundle {
		t.Fatalf("unexpected detached bundle discovery: %#v", found)
	}
	plainDirectory := t.TempDir()
	writeCLITestFile(t, filepath.Join(plainDirectory, "index.md"), "# Not a bundle\n")
	assertCLIJSONError(t, 4, factile.ErrInvalidBundle, "no valid bundle factile.toml", "bundle", "inspect", plainDirectory, "--json")
	plainFound := runCLIJSON[factile.BundleFindResult](t, "bundle", "find", plainDirectory, "--json")
	if len(plainFound.Sources) != 0 {
		t.Fatalf("bundle find accepted an index-only directory: %#v", plainFound)
	}

	body := filepath.Join(t.TempDir(), "body.md")
	if err := os.WriteFile(body, []byte("# New\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"status", "--json"},
		{"list", "/", "--json"},
		{"mount", ".", "/self", "--json"},
		{"create", "/new", "--type", "Reference", "--title", "New", "--body", body, "--json"},
		{"view", "list", "--json"},
		{"ui", "--no-open", "--json"},
		{"mcp", "serve", "--stdio", "--read-only", "--json"},
	} {
		var stdout, stderr bytes.Buffer
		code := Run(context.Background(), args, nil, &stdout, &stderr)
		if code != 4 || stdout.Len() != 0 || !strings.Contains(stderr.String(), `"code":"no_active_workspace"`) {
			t.Fatalf("detached contextual command %v: code=%d stdout=%s stderr=%s", args, code, stdout.String(), stderr.String())
		}
	}
	if _, err := os.Stat(filepath.Join(bundle, ".factile")); !os.IsNotExist(err) {
		t.Fatalf("detached operations created local state: %v", err)
	}
	if _, err := os.Stat(filepath.Join(bundle, "self.mount.toml")); !os.IsNotExist(err) {
		t.Fatalf("rejected detached mount wrote a descriptor: %v", err)
	}
}

func TestCLILegacyLayoutReportsWorkspaceMigration(t *testing.T) {
	repository := t.TempDir()
	legacy := filepath.Join(repository, "docs", ".factile", "config.toml")
	writeCLITestFile(t, legacy, "version = 1\n")
	workDir := filepath.Join(repository, "src", "deep")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(workDir)

	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"status", "--json"}, nil, &stdout, &stderr)
	if code != 4 || stdout.Len() != 0 {
		t.Fatalf("legacy status exit = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	var payload struct {
		Error factile.AppError `json:"error"`
	}
	if err := json.Unmarshal(stderr.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Error.Code != factile.ErrNoActiveWorkspace || payload.Error.Details["legacy_path"] != legacy || !strings.Contains(fmt.Sprint(payload.Error.Details["migration"]), "factile.toml") {
		t.Fatalf("legacy migration details missing: %#v", payload.Error)
	}

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"status"}, nil, &stdout, &stderr)
	if code != 4 || !strings.Contains(stderr.String(), "No active Factile workspace.") || !strings.Contains(stderr.String(), "Migration: Create") || strings.Contains(stderr.String(), "no_active_root") {
		t.Fatalf("legacy text diagnostic is not actionable: code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
}

func TestCLISkillInstallRepoIsIdempotent(t *testing.T) {
	tmp := t.TempDir()
	t.Chdir(tmp)
	if err := os.WriteFile("AGENTS.md", []byte("# Existing guidance\n\nKeep this section.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	legacyScript := filepath.Join(".agents", "skills", "factile", "scripts", "factile-discover.sh")
	if err := os.MkdirAll(filepath.Dir(legacyScript), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacyScript, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"skill", "install", "codex", "--scope", "repo", "--format", "json"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("install exit code = %d stderr=%s", code, stderr.String())
	}
	for _, filename := range []string{
		filepath.Join(".agents", "skills", "factile", "SKILL.md"),
		filepath.Join(".codex", "config.toml"),
	} {
		if _, err := os.Stat(filename); err != nil {
			t.Fatalf("expected %s: %v", filename, err)
		}
	}
	if _, err := os.Stat(legacyScript); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("retired discovery script should be removed, err=%v", err)
	}
	agents, err := os.ReadFile("AGENTS.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(agents), "Keep this section.") || strings.Count(string(agents), "<!-- factile:codex:start -->") != 1 {
		t.Fatalf("unexpected AGENTS.md after install:\n%s", string(agents))
	}
	skillFile, err := os.ReadFile(filepath.Join(".agents", "skills", "factile", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	skillDoc, err := okf.ParseConcept("SKILL", skillFile)
	if err != nil || skillDoc.Frontmatter["name"] != "factile" || skillDoc.Frontmatter["description"] != skill.Description || strings.Contains(string(skillFile), "{{") {
		t.Fatalf("installed skill metadata differs from inspect: %v", err)
	}

	if !strings.Contains(string(agents), "use the installed\n`factile` skill") || !strings.Contains(string(agents), "Mode: reader") || strings.Contains(string(agents), "factile context") || strings.Contains(string(agents), "Knowledge Base") || strings.Contains(string(agents), ".factile/mounts.toml") || strings.Contains(string(agents), ".factile/views.toml") {
		t.Fatalf("AGENTS managed block should be a concise skill router:\n%s", string(agents))
	}
	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"skill", "install", "codex", "--scope", "repo", "--format", "json"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("second install exit code = %d stderr=%s", code, stderr.String())
	}
	agents, err = os.ReadFile("AGENTS.md")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(agents), "<!-- factile:codex:start -->") != 1 {
		t.Fatalf("managed block duplicated:\n%s", string(agents))
	}
	config, err := os.ReadFile(filepath.Join(".codex", "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(config), "[mcp_servers.factile]") {
		t.Fatalf("missing MCP config:\n%s", string(config))
	}
	if !strings.Contains(string(config), `"--read-only"`) {
		t.Fatalf("default reader install should configure read-only MCP:\n%s", string(config))
	}
}

func TestCLISkillInstallCuratorModeWithProfile(t *testing.T) {
	tmp := t.TempDir()
	t.Chdir(tmp)
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"skill", "install", "codex", "--scope", "repo", "--mode", "curator", "--profile", "software", "--format", "json"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("curator install exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), `"mode": "curator"`) || !strings.Contains(stdout.String(), `"profile": "software"`) {
		t.Fatalf("curator install JSON missing mode/profile:\n%s", stdout.String())
	}
	skillFile, err := os.ReadFile(filepath.Join(".agents", "skills", "factile", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(skillFile), "Curator mode is installed") || !strings.Contains(string(skillFile), "Profile: `software`") || !strings.Contains(string(skillFile), "factile.views.toml") || strings.Contains(string(skillFile), ".factile/views.toml") {
		t.Fatalf("curator/profile guidance missing:\n%s", string(skillFile))
	}
	agents, err := os.ReadFile("AGENTS.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(agents), "Mode: curator") || !strings.Contains(string(agents), "Profile: `software`") {
		t.Fatalf("AGENTS.md curator guidance missing:\n%s", string(agents))
	}
	config, err := os.ReadFile(filepath.Join(".codex", "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(config), "--read-only") {
		t.Fatalf("curator install should not configure read-only MCP:\n%s", string(config))
	}

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"skill", "install", "codex", "--scope", "repo", "--profile", "unknown", "--format", "json"}, nil, &stdout, &stderr)
	if code != 2 || !strings.Contains(stderr.String(), `"code":"invalid_path"`) {
		t.Fatalf("expected unsupported profile failure, code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
}

func TestCLISkillTextOutput(t *testing.T) {
	tmp := t.TempDir()
	t.Chdir(tmp)

	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"skill", "list", "--color", "never"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("skill list text exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "Agent skills:") || !strings.Contains(stdout.String(), "codex/factile") {
		t.Fatalf("skill list text unexpected:\n%s", stdout.String())
	}
	assertNotJSONText(t, stdout.String())

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"skill", "inspect", "codex", "--color", "never"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("skill inspect text exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "Skill codex/factile") || !strings.Contains(stdout.String(), "Files:") || !strings.Contains(stdout.String(), "Generated content:") {
		t.Fatalf("skill inspect text unexpected:\n%s", stdout.String())
	}
	assertNotJSONText(t, stdout.String())

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"skill", "install", "codex", "--scope", "repo", "--color", "never"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("skill install text exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "Installed codex skill (repo)") || !strings.Contains(stdout.String(), "Files:") || !strings.Contains(stdout.String(), ".agents/skills/factile/SKILL.md") {
		t.Fatalf("skill install text unexpected:\n%s", stdout.String())
	}
	assertNotJSONText(t, stdout.String())

	binDir := filepath.Join(tmp, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeFactile := filepath.Join(binDir, "factile")
	if err := os.WriteFile(fakeFactile, []byte("#!/usr/bin/env bash\ncase \"$1\" in\nlist) echo '{\"path\":\"/\",\"mounts\":[]}' ;;\ncontext) echo '{\"path\":\"/\",\"query\":\"probe\",\"concepts\":[]}' ;;\n*) echo '{}' ;;\nesac\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"skill", "doctor", "codex", "--color", "never"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("skill doctor text exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	for _, want := range []string{"Skill doctor codex: OK", "Checks:", "PASS factile_on_path", "PASS factile_list_root", "factile list / returned JSON", "PASS factile_context_root"} {
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("skill doctor text missing %q:\n%s", want, stdout.String())
		}
	}
	assertNotJSONText(t, stdout.String())

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"skill", "uninstall", "codex", "--scope", "repo", "--color", "never"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("skill uninstall text exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "Uninstalled codex skill (repo)") || !strings.Contains(stdout.String(), "Files:") {
		t.Fatalf("skill uninstall text unexpected:\n%s", stdout.String())
	}
	assertNotJSONText(t, stdout.String())
}

func TestCLIInitCreatesDefaultKnowledgeAndDetectsCodex(t *testing.T) {
	tmp := t.TempDir()
	t.Chdir(tmp)
	if err := os.MkdirAll(".codex", 0o755); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"init", "--format", "json"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("init exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	for _, filename := range []string{
		".gitignore",
		"factile.toml",
		filepath.Join("docs", "factile.toml"),
		filepath.Join("docs", "index.md"),
		filepath.Join("docs", "overview.md"),
		filepath.Join(".agents", "skills", "factile", "SKILL.md"),
		filepath.Join(".codex", "config.toml"),
		"AGENTS.md",
	} {
		if _, err := os.Stat(filename); err != nil {
			t.Fatalf("expected %s: %v", filename, err)
		}
	}
	workspaceManifest, err := vfs.LoadManifest(".")
	if err != nil {
		t.Fatal(err)
	}
	bundleManifest, err := vfs.LoadManifest("docs")
	if err != nil {
		t.Fatal(err)
	}
	if workspaceManifest.Workspace == nil || workspaceManifest.Workspace.Root != "docs" || bundleManifest.Bundle == nil {
		t.Fatalf("unexpected initialized manifests: workspace=%#v bundle=%#v", workspaceManifest, bundleManifest)
	}
	ignore, err := os.ReadFile(".gitignore")
	if err != nil || !strings.Contains(string(ignore), "/.factile/") {
		t.Fatalf("workspace state ignore missing: %q, %v", ignore, err)
	}
	if _, err := os.Stat(".factile"); !os.IsNotExist(err) {
		t.Fatalf("fresh init created local state: %v", err)
	}

	var result struct {
		WorkspacePath  string `json:"workspace_path"`
		RootBundlePath string `json:"root_bundle_path"`
		Files          []struct {
			Path   string `json:"path"`
			Action string `json:"action"`
		} `json:"files"`
		Agents []struct {
			Agent string `json:"agent"`
			Mode  string `json:"mode"`
		} `json:"agents"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("init JSON did not parse: %v\n%s", err, stdout.String())
	}
	if result.WorkspacePath != "." || result.RootBundlePath != "docs" || !hasInitFile(result.Files, "factile.toml", "created") || !hasInitFile(result.Files, filepath.Join("docs", "factile.toml"), "created") || !hasInitFile(result.Files, filepath.Join("docs", "overview.md"), "created") {
		t.Fatalf("unexpected init JSON: %#v\n%s", result, stdout.String())
	}
	if len(result.Agents) != 1 || result.Agents[0].Agent != "codex" || result.Agents[0].Mode != "reader" {
		t.Fatalf("expected detected codex agent in init JSON: %#v\n%s", result.Agents, stdout.String())
	}
}

func TestCLIInitMetadataFlagsReconcileManifestAndSeedDocuments(t *testing.T) {
	workspace := t.TempDir()
	t.Chdir(workspace)
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{
		"init",
		"--name", "service-handbook",
		"--title", "Service Handbook",
		"--description", "Operational knowledge for the service.",
		"--json",
	}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("metadata init exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	manifest, err := vfs.LoadManifest(filepath.Join(workspace, "docs"))
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Bundle == nil || manifest.Bundle.Name != "service-handbook" || manifest.Bundle.Title != "Service Handbook" || manifest.Bundle.Description != "Operational knowledge for the service." {
		t.Fatalf("metadata flags were not reconciled: %#v", manifest.Bundle)
	}
	index, err := os.ReadFile(filepath.Join(workspace, "docs", "index.md"))
	if err != nil || !strings.Contains(string(index), "# Service Handbook Knowledge") || !strings.Contains(string(index), `okf_version: "0.3"`) {
		t.Fatalf("metadata did not seed index: %q, %v", index, err)
	}
}

func TestCLIInitMissingOptionValuesFailBeforeMutation(t *testing.T) {
	tests := []struct {
		name     string
		option   string
		textArgs []string
		jsonArgs []string
	}{
		{name: "workspace", option: "--workspace", textArgs: []string{"init", "--workspace", "--yes"}, jsonArgs: []string{"init", "--workspace", "--yes", "--json"}},
		{name: "root", option: "--root", textArgs: []string{"init", "--root", "--yes"}, jsonArgs: []string{"--json", "init", "--root", "--yes"}},
		{name: "name", option: "--name", textArgs: []string{"init", "--name", "--yes"}, jsonArgs: []string{"--format", "json", "init", "--name", "--yes"}},
		{name: "title", option: "--title", textArgs: []string{"init", "--title", "--yes"}, jsonArgs: []string{"init", "--title", "--format", "json", "--yes"}},
		{name: "description", option: "--description", textArgs: []string{"init", "--description", "--yes"}, jsonArgs: []string{"init", "--description", "--json", "--yes"}},
		{name: "agent", option: "--agent", textArgs: []string{"init", "--agent", "--yes"}, jsonArgs: []string{"init", "--agent", "--yes", "--format", "json"}},
	}
	for _, test := range tests {
		for _, format := range []struct {
			name string
			args []string
			json bool
		}{
			{name: "text", args: test.textArgs},
			{name: "json", args: test.jsonArgs, json: true},
		} {
			t.Run(test.name+"/"+format.name, func(t *testing.T) {
				workspace := t.TempDir()
				t.Chdir(workspace)
				var stdout, stderr bytes.Buffer
				code := Run(context.Background(), format.args, nil, &stdout, &stderr)
				if code != 2 || stdout.Len() != 0 {
					t.Fatalf("missing %s value exit = %d, want 2 with empty stdout; stdout=%s stderr=%s", test.option, code, stdout.String(), stderr.String())
				}
				if format.json {
					var payload struct {
						Error struct {
							Code    string `json:"code"`
							Message string `json:"message"`
						} `json:"error"`
					}
					if err := json.Unmarshal(stderr.Bytes(), &payload); err != nil {
						t.Fatalf("missing %s value did not emit JSON: %v\n%s", test.option, err, stderr.String())
					}
					if payload.Error.Code != factile.ErrInvalidPath || !strings.Contains(payload.Error.Message, test.option) || !strings.Contains(payload.Error.Message, "requires") {
						t.Fatalf("unexpected structured missing-value error: %#v", payload.Error)
					}
				} else if !strings.Contains(stderr.String(), test.option) || !strings.Contains(stderr.String(), "requires") || strings.HasPrefix(strings.TrimSpace(stderr.String()), "{") {
					t.Fatalf("unexpected text missing-value error: %s", stderr.String())
				}
				entries, err := os.ReadDir(workspace)
				if err != nil {
					t.Fatal(err)
				}
				if len(entries) != 0 {
					t.Fatalf("missing %s value mutated the workspace: %v", test.option, entries)
				}
			})
		}
	}
}

func TestCLIInitNonTerminalDescriptorsUseDefaults(t *testing.T) {
	type descriptorPair struct {
		stdin  io.Reader
		stdout io.Writer
		close  func()
	}
	tests := []struct {
		name string
		open func(*testing.T) descriptorPair
	}{
		{
			name: "regular files",
			open: func(t *testing.T) descriptorPair {
				in, err := os.CreateTemp(t.TempDir(), "stdin")
				if err != nil {
					t.Fatal(err)
				}
				out, err := os.CreateTemp(t.TempDir(), "stdout")
				if err != nil {
					in.Close()
					t.Fatal(err)
				}
				return descriptorPair{stdin: in, stdout: out, close: func() { in.Close(); out.Close() }}
			},
		},
		{
			name: "pipes",
			open: func(t *testing.T) descriptorPair {
				in, inWriter, err := os.Pipe()
				if err != nil {
					t.Fatal(err)
				}
				if err := inWriter.Close(); err != nil {
					t.Fatal(err)
				}
				outReader, out, err := os.Pipe()
				if err != nil {
					in.Close()
					t.Fatal(err)
				}
				return descriptorPair{stdin: in, stdout: out, close: func() { in.Close(); out.Close(); outReader.Close() }}
			},
		},
		{
			name: "dev null",
			open: func(t *testing.T) descriptorPair {
				in, err := os.Open(os.DevNull)
				if err != nil {
					t.Fatal(err)
				}
				out, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
				if err != nil {
					in.Close()
					t.Fatal(err)
				}
				return descriptorPair{stdin: in, stdout: out, close: func() { in.Close(); out.Close() }}
			},
		},
		{
			name: "mixed descriptors",
			open: func(t *testing.T) descriptorPair {
				in, err := os.Open(os.DevNull)
				if err != nil {
					t.Fatal(err)
				}
				return descriptorPair{stdin: in, stdout: &bytes.Buffer{}, close: func() { in.Close() }}
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			workspace := t.TempDir()
			t.Chdir(workspace)
			descriptors := test.open(t)
			defer descriptors.close()
			if initTerminal(descriptors.stdin, descriptors.stdout) {
				t.Fatal("non-terminal descriptors were classified as interactive")
			}
			var stderr bytes.Buffer
			code := Run(context.Background(), []string{"init", "--agent", "none", "--color", "never"}, descriptors.stdin, descriptors.stdout, &stderr)
			if code != 0 || stderr.Len() != 0 {
				t.Fatalf("non-terminal init failed: code=%d stderr=%s", code, stderr.String())
			}
			manifest, err := vfs.LoadManifest(workspace)
			if err != nil || manifest.Workspace == nil || manifest.Workspace.Root != "docs" {
				t.Fatalf("non-terminal init did not apply defaults: %#v, %v", manifest, err)
			}
		})
	}
}

func TestCLIInitExternalWorkspaceHandoffIsExplicit(t *testing.T) {
	for _, callerWorkspace := range []bool{false, true} {
		name := "outside a workspace"
		if callerWorkspace {
			name = "inside a different workspace"
		}
		t.Run(name, func(t *testing.T) {
			parent := t.TempDir()
			caller := filepath.Join(parent, "caller")
			target := filepath.Join(parent, "Target Workspace")
			for _, dir := range []string{caller, target} {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			t.Chdir(caller)
			if callerWorkspace {
				var fixtureOut, fixtureErr bytes.Buffer
				if code := Run(context.Background(), []string{"init", "--agent", "none", "--yes", "--json"}, nil, &fixtureOut, &fixtureErr); code != 0 {
					t.Fatalf("caller fixture init failed: code=%d stdout=%s stderr=%s", code, fixtureOut.String(), fixtureErr.String())
				}
			}

			var stdout, stderr bytes.Buffer
			code := Run(context.Background(), []string{"--workspace", target, "init", "--title", "External Guide", "--agent", "none", "--yes", "--color", "never"}, nil, &stdout, &stderr)
			if code != 0 || stderr.Len() != 0 {
				t.Fatalf("external init failed: code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
			}
			selection := "factile --workspace '../Target Workspace'"
			if count := strings.Count(stdout.String(), selection); count != 3 {
				t.Fatalf("each handoff command must select the initialized workspace; count=%d\n%s", count, stdout.String())
			}

			commands := [][]string{
				{"--workspace", "../Target Workspace", "list", "/", "--json"},
				{"--workspace", "../Target Workspace", "read", "/overview", "--json"},
				{"--workspace", "../Target Workspace", "context", "/", "what should I know?", "--json"},
			}
			for _, args := range commands {
				stdout.Reset()
				stderr.Reset()
				if code := Run(context.Background(), args, nil, &stdout, &stderr); code != 0 {
					t.Fatalf("handoff command %v failed: code=%d stdout=%s stderr=%s", args, code, stdout.String(), stderr.String())
				}
			}
		})
	}
}

func TestCLIInitTextFirstRunAndRepeated(t *testing.T) {
	tmp := t.TempDir()
	t.Chdir(tmp)
	if err := os.MkdirAll(".codex", 0o755); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"init", "--color", "never"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("init text exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	first := stdout.String()
	for _, want := range []string{
		"Initialized Factile workspace",
		"Workspace:          .",
		"Root bundle:        docs",
		"Bundle name:",
		"Title:",
		"Description:",
		"Ignore:             .gitignore (created)",
		"Workspace manifest: factile.toml (created)",
		"Bundle manifest:    docs/factile.toml (created)",
		"Index:              docs/index.md (created)",
		"Overview:           docs/overview.md (created)",
		"Agent guidance:     Codex reader mode (detected, installed)",
		"Health:             healthy",
		"[pass] workspace_layout:",
		"[pass] local_root_validation:",
		"Next:",
		"factile list /",
		"factile read /overview",
		"factile context / \"what should I know?\"",
	} {
		if !strings.Contains(first, want) {
			t.Fatalf("first init text missing %q:\n%s", want, first)
		}
	}
	if strings.Contains(first, "{") || strings.Contains(first, "\x1b[") {
		t.Fatalf("first init text should not be JSON or ANSI:\n%s", first)
	}

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"init", "--color", "never"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("repeated init text exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	repeated := stdout.String()
	for _, want := range []string{
		"Factile workspace is ready",
		"Workspace:          .",
		"Root bundle:        docs",
		"Ignore:             .gitignore (reused)",
		"Workspace manifest: factile.toml (reused)",
		"Bundle manifest:    docs/factile.toml (reused)",
		"Index:              docs/index.md (reused)",
		"Overview:           docs/overview.md (reused)",
		"Agent guidance:     Codex reader mode (detected, already installed)",
		"Health:             healthy",
	} {
		if !strings.Contains(repeated, want) {
			t.Fatalf("repeated init text missing %q:\n%s", want, repeated)
		}
	}
}

func TestCLIInitReusesContainingWorkspace(t *testing.T) {
	tmp := t.TempDir()
	parent := filepath.Join(tmp, "project")
	parentRoot := filepath.Join(parent, "docs")
	child := filepath.Join(parent, "src", "nested")
	authoredOverview := "---\ntype: Reference\ntitle: Parent Overview\n---\n\n# Parent\n"
	writeCLIWorkspaceManifest(t, parent, "docs")
	writeCLIBundleManifest(t, parentRoot, "parent", "Parent")
	writeCLITestFile(t, filepath.Join(parentRoot, "overview.md"), authoredOverview)
	if err := os.MkdirAll(child, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(child)

	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"init", "--color", "never"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("init from child exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	for _, filename := range []string{filepath.Join(child, ".gitignore"), filepath.Join(child, "factile.toml"), filepath.Join(child, "docs")} {
		if _, err := os.Stat(filename); !os.IsNotExist(err) {
			t.Fatalf("nested init created a competing child workspace path %s: %v", filename, err)
		}
	}
	for _, filename := range []string{filepath.Join(parent, ".gitignore"), filepath.Join(parentRoot, "index.md")} {
		if _, err := os.Stat(filename); err != nil {
			t.Fatalf("containing workspace was not reconciled at %s: %v", filename, err)
		}
	}
	data, err := os.ReadFile(filepath.Join(parentRoot, "overview.md"))
	if err != nil || string(data) != authoredOverview {
		t.Fatalf("authored parent overview was changed: %q, %v", data, err)
	}
	if !strings.Contains(stdout.String(), "Workspace:          ../..") || !strings.Contains(stdout.String(), "Root bundle:        docs") {
		t.Fatalf("nested init did not report the containing workspace:\n%s", stdout.String())
	}
}

func TestCLIInitCanTargetAnExplicitWorkspaceDirectory(t *testing.T) {
	target := t.TempDir()
	t.Chdir(t.TempDir())
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"--workspace", target, "init", "--root", ".", "--json"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("explicit init exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	manifest, err := vfs.LoadManifest(target)
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Workspace == nil || manifest.Workspace.Root != "." || manifest.Bundle == nil {
		t.Fatalf("unexpected explicit init manifest: %#v", manifest)
	}
}

func TestCLIInitRootDotAndExplicitAgent(t *testing.T) {
	tmp := t.TempDir()
	t.Chdir(tmp)

	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"init", "--root", ".", "--color", "never"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("init --root . text exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	combined := stdout.String()
	for _, want := range []string{
		"Initialized Factile workspace",
		"Workspace:          .",
		"Root bundle:        .",
		"Ignore:             .gitignore (created)",
		"Workspace manifest: factile.toml (created)",
		"Index:              index.md (created)",
		"Overview:           overview.md (created)",
		"Agent guidance:     none detected",
		"Health:             healthy with warnings",
		"[warning] agent_integration:",
	} {
		if !strings.Contains(combined, want) {
			t.Fatalf("init --root . text missing %q:\n%s", want, combined)
		}
	}
	for _, filename := range []string{
		".gitignore",
		"factile.toml",
		"index.md",
		"overview.md",
	} {
		if _, err := os.Stat(filename); err != nil {
			t.Fatalf("expected --root . file %s: %v", filename, err)
		}
	}
	if _, err := os.Stat("docs"); !os.IsNotExist(err) {
		t.Fatalf("init --root . should not create docs directory, err=%v", err)
	}
	if _, err := os.Stat(".factile"); !os.IsNotExist(err) {
		t.Fatalf("fresh v2 init --root . created local state: %v", err)
	}

	agentDir := t.TempDir()
	t.Chdir(agentDir)
	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"init", "--agent", "codex", "--color", "never"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("explicit agent init text exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	explicit := stdout.String()
	if !strings.Contains(explicit, "Agent guidance:") || !strings.Contains(explicit, "Codex reader mode (installed)") {
		t.Fatalf("explicit agent init text missing installed guidance:\n%s", explicit)
	}
}

func TestCLIInitRootDotJSONWithoutDetectedAgent(t *testing.T) {
	tmp := t.TempDir()
	t.Chdir(tmp)
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"init", "--root", ".", "--format", "json"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("init exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if _, err := os.Stat(filepath.Join(".agents", "skills", "factile", "SKILL.md")); !os.IsNotExist(err) {
		t.Fatalf("unexpected agent skill file err=%v", err)
	}
	var result struct {
		WorkspacePath  string `json:"workspace_path"`
		RootBundlePath string `json:"root_bundle_path"`
		Files          []struct {
			Path   string `json:"path"`
			Action string `json:"action"`
		} `json:"files"`
		Agents []struct {
			Agent string `json:"agent"`
		} `json:"agents"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("init JSON did not parse: %v\n%s", err, stdout.String())
	}
	if result.WorkspacePath != "." || result.RootBundlePath != "." || !hasInitFile(result.Files, "factile.toml", "created") || !hasInitFile(result.Files, ".gitignore", "created") || !hasInitFile(result.Files, "overview.md", "created") || len(result.Agents) != 0 {
		t.Fatalf("unexpected init --root . JSON: %#v\n%s", result, stdout.String())
	}
}

func TestCLIInitAgentNoneSuppressesDetectionAndUnknownAgentIsPreflighted(t *testing.T) {
	workspace := t.TempDir()
	t.Chdir(workspace)
	if err := os.MkdirAll(".codex", 0o755); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"init", "--agent", "none", "--json"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("agent none init exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if _, err := os.Stat(filepath.Join(".agents", "skills", "factile", "SKILL.md")); !os.IsNotExist(err) {
		t.Fatalf("agent none installed repo guidance: %v", err)
	}

	before, err := os.ReadFile(filepath.Join(workspace, "docs", "factile.toml"))
	if err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"init", "--agent", "unsupported", "--title", "Must Not Apply", "--json"}, nil, &stdout, &stderr)
	if code != 2 || !strings.Contains(stderr.String(), `"code":"invalid_path"`) {
		t.Fatalf("unknown agent was not rejected as usage: code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	after, err := os.ReadFile(filepath.Join(workspace, "docs", "factile.toml"))
	if err != nil || string(after) != string(before) {
		t.Fatalf("unknown agent changed bundle metadata: before=%q after=%q err=%v", before, after, err)
	}
}

func TestCLIInitJSONHealthAndFailureExit(t *testing.T) {
	t.Run("healthy stable result", func(t *testing.T) {
		workspace := t.TempDir()
		t.Chdir(workspace)
		var stdout, stderr bytes.Buffer
		code := Run(context.Background(), []string{"init", "--agent", "none", "--json"}, nil, &stdout, &stderr)
		if code != 0 || stderr.Len() != 0 {
			t.Fatalf("healthy init failed: code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
		}
		var result bootstrap.Result
		if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
			t.Fatalf("init JSON did not round-trip: %v\n%s", err, stdout.String())
		}
		if !result.Health.OK || result.Health.Status != "healthy" || result.AgentSelection != "none" || result.Bundle.Name == "" || result.Bundle.Title == "" || result.Bundle.Description == "" {
			t.Fatalf("incomplete healthy init contract: %#v", result)
		}
		wantChecks := []string{"workspace_layout", "bundle_metadata", "required_documents", "local_root_validation", "agent_integration"}
		if len(result.Health.Checks) != len(wantChecks) {
			t.Fatalf("unexpected health checks: %#v", result.Health.Checks)
		}
		for i, name := range wantChecks {
			if result.Health.Checks[i].Name != name || result.Health.Checks[i].Status != bootstrap.CheckPass {
				t.Fatalf("health check %d is unstable: %#v", i, result.Health.Checks[i])
			}
		}
	})

	t.Run("invalid knowledge returns partial result", func(t *testing.T) {
		workspace := t.TempDir()
		t.Chdir(workspace)
		var stdout, stderr bytes.Buffer
		if code := Run(context.Background(), []string{"init", "--agent", "none", "--json"}, nil, &stdout, &stderr); code != 0 {
			t.Fatalf("fixture init failed: code=%d stderr=%s", code, stderr.String())
		}
		invalid := "# Invalid authored overview\n"
		writeCLITestFile(t, filepath.Join(workspace, "docs", "overview.md"), invalid)
		stdout.Reset()
		stderr.Reset()
		code := Run(context.Background(), []string{"init", "--agent", "none", "--json"}, nil, &stdout, &stderr)
		if code != 3 || stderr.Len() != 0 {
			t.Fatalf("invalid knowledge exit = %d, want 3; stdout=%s stderr=%s", code, stdout.String(), stderr.String())
		}
		var result bootstrap.Result
		if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
			t.Fatalf("partial result was not JSON: %v\n%s", err, stdout.String())
		}
		if result.Health.OK || result.Health.Status != "failed" || cliInitHealthCheck(result.Health.Checks, "local_root_validation") == nil {
			t.Fatalf("invalid knowledge failure is not actionable: %#v", result.Health)
		}
		data, err := os.ReadFile(filepath.Join(workspace, "docs", "overview.md"))
		if err != nil || string(data) != invalid {
			t.Fatalf("failed verification changed authored knowledge: %q, %v", data, err)
		}
		stdout.Reset()
		stderr.Reset()
		code = Run(context.Background(), []string{"init", "--agent", "none", "--color", "never"}, nil, &stdout, &stderr)
		if code != 3 || !strings.Contains(stdout.String(), "Factile workspace needs attention") || !strings.Contains(stdout.String(), "Health:             failed") || !strings.Contains(stdout.String(), "[fail] local_root_validation:") {
			t.Fatalf("text failure was not explicit: code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
		}
	})

	t.Run("skipped managed drift returns partial result", func(t *testing.T) {
		workspace := t.TempDir()
		t.Chdir(workspace)
		var stdout, stderr bytes.Buffer
		if code := Run(context.Background(), []string{"init", "--agent", "codex", "--json"}, nil, &stdout, &stderr); code != 0 {
			t.Fatalf("fixture agent init failed: code=%d stderr=%s", code, stderr.String())
		}
		drifted := "drifted guidance\n"
		writeCLITestFile(t, filepath.Join(workspace, "AGENTS.md"), drifted)
		stdout.Reset()
		stderr.Reset()
		code := Run(context.Background(), []string{"init", "--agent", "none", "--json"}, nil, &stdout, &stderr)
		if code != 3 || stderr.Len() != 0 {
			t.Fatalf("managed drift exit = %d, want 3; stdout=%s stderr=%s", code, stdout.String(), stderr.String())
		}
		var result bootstrap.Result
		if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		check := cliInitHealthCheck(result.Health.Checks, "agent_integration")
		if check == nil || check.Status != bootstrap.CheckFail || !strings.Contains(check.Message, "drifted") {
			t.Fatalf("managed drift failure is not actionable: %#v", result.Health)
		}
		if data, err := os.ReadFile(filepath.Join(workspace, "AGENTS.md")); err != nil || string(data) != drifted {
			t.Fatalf("--agent none changed drifted guidance: %q, %v", data, err)
		}
	})
}

func TestCLIInitTextReportsAgentUpgrade(t *testing.T) {
	currentVersion := version.Version
	t.Cleanup(func() { version.Version = currentVersion })
	version.Version = "v0.0.1"
	workspace := t.TempDir()
	t.Chdir(workspace)
	var stdout, stderr bytes.Buffer
	if code := Run(context.Background(), []string{"init", "--agent", "codex", "--json"}, nil, &stdout, &stderr); code != 0 {
		t.Fatalf("fixture init failed: code=%d stderr=%s", code, stderr.String())
	}
	version.Version = currentVersion
	stdout.Reset()
	stderr.Reset()
	code := Run(context.Background(), []string{"init", "--color", "never"}, nil, &stdout, &stderr)
	if code != 0 || stderr.Len() != 0 {
		t.Fatalf("agent upgrade failed: code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "Agent guidance:     Codex reader mode (detected, upgraded)") || !strings.Contains(stdout.String(), "Health:             healthy") {
		t.Fatalf("agent upgrade action was not distinguished:\n%s", stdout.String())
	}
}

func TestCLIInitInteractiveNewWorkspace(t *testing.T) {
	t.Run("defaults and detected agent", func(t *testing.T) {
		workspace := filepath.Join(t.TempDir(), "Human Project")
		if err := os.MkdirAll(filepath.Join(workspace, ".codex"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Chdir(workspace)
		var stdout bytes.Buffer
		code, err := runInitWithIO(context.Background(), []string{"init"}, globals{Format: formatText}, initCommandIO{
			stdin:       strings.NewReader("\n\n\n\n"),
			stdout:      &stdout,
			interactive: true,
		})
		if err != nil || code != 0 {
			t.Fatalf("interactive init failed: code=%d err=%v\n%s", code, err, stdout.String())
		}
		for _, want := range []string{
			"Configure Factile workspace",
			"Root bundle directory [docs]:",
			"Bundle title [Human Project]:",
			"Description [Documentation and knowledge for Human Project.]:",
			"Agent guidance: Codex reader mode (detected)",
			"Initialize this workspace? [Y/n]",
			"Initialized Factile workspace",
		} {
			if !strings.Contains(stdout.String(), want) {
				t.Fatalf("interactive output missing %q:\n%s", want, stdout.String())
			}
		}
		manifest, err := vfs.LoadManifest(filepath.Join(workspace, "docs"))
		if err != nil {
			t.Fatal(err)
		}
		if manifest.Bundle == nil || manifest.Bundle.Name != "human-project" || manifest.Bundle.Title != "Human Project" || manifest.Bundle.Description != "Documentation and knowledge for Human Project." {
			t.Fatalf("defaults were not applied: %#v", manifest.Bundle)
		}
		if _, err := os.Stat(filepath.Join(workspace, ".agents", "skills", "factile", "SKILL.md")); err != nil {
			t.Fatalf("detected agent was not installed: %v", err)
		}
	})

	t.Run("edited answers and no detected agent", func(t *testing.T) {
		workspace := t.TempDir()
		t.Chdir(workspace)
		var stdout bytes.Buffer
		code, err := runInitWithIO(context.Background(), []string{"init"}, globals{Format: formatText}, initCommandIO{
			stdin:       strings.NewReader("knowledge\nTeam Guide\nShared project truth.\nyes\n"),
			stdout:      &stdout,
			interactive: true,
		})
		if err != nil || code != 0 {
			t.Fatalf("interactive edited init failed: code=%d err=%v\n%s", code, err, stdout.String())
		}
		manifest, err := vfs.LoadManifest(filepath.Join(workspace, "knowledge"))
		if err != nil {
			t.Fatal(err)
		}
		if manifest.Bundle == nil || manifest.Bundle.Title != "Team Guide" || manifest.Bundle.Description != "Shared project truth." {
			t.Fatalf("edited answers were not applied: %#v", manifest.Bundle)
		}
		if !strings.Contains(stdout.String(), "Agent guidance: none detected") {
			t.Fatalf("absent agent behavior was not shown:\n%s", stdout.String())
		}
	})
}

func TestCLIInitInteractiveCancellationLeavesNoPartialWorkspace(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{name: "decline", input: "\n\n\nno\n"},
		{name: "EOF at first question", input: ""},
		{name: "EOF at confirmation", input: "\n\n\n"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			workspace := t.TempDir()
			t.Chdir(workspace)
			var stdout bytes.Buffer
			code, err := runInitWithIO(context.Background(), []string{"init"}, globals{Format: formatText}, initCommandIO{
				stdin:       strings.NewReader(test.input),
				stdout:      &stdout,
				interactive: true,
			})
			if err != nil || code != 0 {
				t.Fatalf("cancelled init was not clean: code=%d err=%v\n%s", code, err, stdout.String())
			}
			if !strings.Contains(stdout.String(), "Initialization cancelled; no changes made.") {
				t.Fatalf("cancellation was not reported:\n%s", stdout.String())
			}
			for _, filename := range []string{".gitignore", "factile.toml", "docs", ".agents", ".codex"} {
				if _, err := os.Stat(filepath.Join(workspace, filename)); !os.IsNotExist(err) {
					t.Fatalf("cancelled init created %s: %v", filename, err)
				}
			}
		})
	}
}

func TestCLIInitInteractiveRetriesInvalidAnswers(t *testing.T) {
	workspace := t.TempDir()
	t.Chdir(workspace)
	var stdout bytes.Buffer
	code, err := runInitWithIO(context.Background(), []string{"init"}, globals{Format: formatText}, initCommandIO{
		stdin:       strings.NewReader("../outside\ndocs\nProject Guide\nUseful project knowledge.\nmaybe\ny\n"),
		stdout:      &stdout,
		interactive: true,
	})
	if err != nil || code != 0 {
		t.Fatalf("retrying init failed: code=%d err=%v\n%s", code, err, stdout.String())
	}
	if !strings.Contains(stdout.String(), "Invalid value: Root bundle must be . or a normalized relative directory inside the workspace.") || !strings.Contains(stdout.String(), "Please answer yes or no.") {
		t.Fatalf("invalid answers were not retried clearly:\n%s", stdout.String())
	}
	manifest, err := vfs.LoadManifest(workspace)
	if err != nil || manifest.Workspace == nil || manifest.Workspace.Root != "docs" {
		t.Fatalf("retry did not apply the valid root: %#v, %v", manifest, err)
	}
}

func TestCLIInitInteractiveExistingWorkspaceAndRootChange(t *testing.T) {
	t.Run("ordinary reconcile asks no questions", func(t *testing.T) {
		workspace := t.TempDir()
		t.Chdir(workspace)
		var stdout, stderr bytes.Buffer
		if code := Run(context.Background(), []string{"init", "--agent", "none", "--json"}, nil, &stdout, &stderr); code != 0 {
			t.Fatalf("fixture init failed: code=%d stderr=%s", code, stderr.String())
		}
		if err := os.Remove(filepath.Join(workspace, "docs", "index.md")); err != nil {
			t.Fatal(err)
		}
		stdout.Reset()
		code, err := runInitWithIO(context.Background(), []string{"init"}, globals{Format: formatText}, initCommandIO{
			stdin:       unexpectedInitReader{},
			stdout:      &stdout,
			interactive: true,
		})
		if err != nil || code != 0 {
			t.Fatalf("existing reconcile prompted or failed: code=%d err=%v\n%s", code, err, stdout.String())
		}
		if strings.Contains(stdout.String(), "Configure Factile workspace") || strings.Contains(stdout.String(), "Initialize this workspace?") {
			t.Fatalf("existing reconcile replayed setup questions:\n%s", stdout.String())
		}
		if _, err := os.Stat(filepath.Join(workspace, "docs", "index.md")); err != nil {
			t.Fatalf("existing workspace was not repaired: %v", err)
		}
	})

	t.Run("root change defaults to decline and can be confirmed", func(t *testing.T) {
		workspace := t.TempDir()
		t.Chdir(workspace)
		var stdout, stderr bytes.Buffer
		if code := Run(context.Background(), []string{"init", "--agent", "none", "--json"}, nil, &stdout, &stderr); code != 0 {
			t.Fatalf("fixture init failed: code=%d stderr=%s", code, stderr.String())
		}
		stdout.Reset()
		code, err := runInitWithIO(context.Background(), []string{"init", "--root", "knowledge"}, globals{Format: formatText}, initCommandIO{
			stdin:       strings.NewReader("\n"),
			stdout:      &stdout,
			interactive: true,
		})
		if err != nil || code != 0 {
			t.Fatalf("declined root change failed: code=%d err=%v\n%s", code, err, stdout.String())
		}
		manifest, err := vfs.LoadManifest(workspace)
		if err != nil || manifest.Workspace == nil || manifest.Workspace.Root != "docs" {
			t.Fatalf("declined root change changed selector: %#v, %v", manifest, err)
		}
		if _, err := os.Stat(filepath.Join(workspace, "knowledge")); !os.IsNotExist(err) {
			t.Fatalf("declined root change created target: %v", err)
		}
		for _, want := range []string{"Root change:    docs -> knowledge", "Change the workspace root bundle? [y/N]", "Initialization cancelled; no changes made."} {
			if !strings.Contains(stdout.String(), want) {
				t.Fatalf("declined root change output missing %q:\n%s", want, stdout.String())
			}
		}

		stdout.Reset()
		code, err = runInitWithIO(context.Background(), []string{"init", "--root", "knowledge"}, globals{Format: formatText}, initCommandIO{
			stdin:       strings.NewReader("yes\n"),
			stdout:      &stdout,
			interactive: true,
		})
		if err != nil || code != 0 {
			t.Fatalf("confirmed root change failed: code=%d err=%v\n%s", code, err, stdout.String())
		}
		manifest, err = vfs.LoadManifest(workspace)
		if err != nil || manifest.Workspace == nil || manifest.Workspace.Root != "knowledge" {
			t.Fatalf("confirmed root change did not update selector: %#v, %v", manifest, err)
		}
		for _, filename := range []string{filepath.Join(workspace, "docs", "factile.toml"), filepath.Join(workspace, "knowledge", "factile.toml")} {
			if _, err := os.Stat(filename); err != nil {
				t.Fatalf("root change did not preserve old and create new roots at %s: %v", filename, err)
			}
		}
	})
}

func TestCLIInitNonInteractiveModesNeverReadPrompts(t *testing.T) {
	tests := []struct {
		name        string
		args        []string
		global      globals
		interactive bool
		wantJSON    bool
		wantAgent   bool
		wantSkipped bool
	}{
		{name: "yes", args: []string{"init", "--yes", "--agent", "none"}, global: globals{Format: formatText}, interactive: true, wantSkipped: true},
		{name: "JSON", args: []string{"init"}, global: globals{Format: formatJSON}, interactive: true, wantJSON: true},
		{name: "non-terminal", args: []string{"init"}, global: globals{Format: formatText}},
		{
			name:   "complete explicit",
			args:   []string{"init", "--root", "docs", "--name", "project-guide", "--title", "Project Guide", "--description", "Project knowledge.", "--agent", "codex"},
			global: globals{Format: formatText}, interactive: true, wantAgent: true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			workspace := t.TempDir()
			t.Chdir(workspace)
			var stdout bytes.Buffer
			code, err := runInitWithIO(context.Background(), test.args, test.global, initCommandIO{
				stdin:       unexpectedInitReader{},
				stdout:      &stdout,
				interactive: test.interactive,
			})
			if err != nil || code != 0 {
				t.Fatalf("non-interactive init failed: code=%d err=%v\n%s", code, err, stdout.String())
			}
			if strings.Contains(stdout.String(), "Configure Factile workspace") || strings.Contains(stdout.String(), "Initialize this workspace?") {
				t.Fatalf("non-interactive mode emitted prompts:\n%s", stdout.String())
			}
			if test.wantJSON {
				var result bootstrap.Result
				if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
					t.Fatalf("JSON mode emitted prose: %v\n%s", err, stdout.String())
				}
			}
			if test.wantAgent {
				if _, err := os.Stat(filepath.Join(workspace, ".agents", "skills", "factile", "SKILL.md")); err != nil {
					t.Fatalf("complete explicit agent invocation did not install guidance: %v", err)
				}
			}
			if test.wantSkipped && !strings.Contains(stdout.String(), "Agent guidance:     skipped") {
				t.Fatalf("explicit agent suppression was not reported:\n%s", stdout.String())
			}
		})
	}
}

func TestCLIInitHelpUsesRootAndRejectsHere(t *testing.T) {
	retiredOption := "--" + "here"
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"init", "--help"}, nil, &stdout, &stderr)
	for _, option := range []string{"--root <directory>", "--name <name>", "--title <title>", "--description <text>", "--agent auto|codex|none", "--yes"} {
		if !strings.Contains(stdout.String(), option) {
			t.Fatalf("init help is missing %s: code=%d stdout=%s stderr=%s", option, code, stdout.String(), stderr.String())
		}
	}
	if code != 0 || strings.Contains(stdout.String(), retiredOption) {
		t.Fatalf("init help is not aligned: code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"init", retiredOption, "--json"}, nil, &stdout, &stderr)
	if code != 2 || !strings.Contains(stderr.String(), "unknown option: "+retiredOption) {
		t.Fatalf("retired init option was accepted: code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
}

func TestCLIInitRefusesLegacyAndMalformedLayoutsWithoutMutation(t *testing.T) {
	tests := []struct {
		name  string
		path  string
		setup func(*testing.T, string)
	}{
		{
			name: "legacy",
			path: filepath.Join(".factile", "config.toml"),
			setup: func(t *testing.T, workspace string) {
				writeCLITestFile(t, filepath.Join(workspace, ".factile", "config.toml"), "version = 1\n")
			},
		},
		{
			name: "malformed",
			path: "factile.toml",
			setup: func(t *testing.T, workspace string) {
				writeCLITestFile(t, filepath.Join(workspace, "factile.toml"), "not toml = [\n")
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			workspace := t.TempDir()
			tc.setup(t, workspace)
			before, err := os.ReadFile(filepath.Join(workspace, tc.path))
			if err != nil {
				t.Fatal(err)
			}
			var stdout, stderr bytes.Buffer
			code := Run(context.Background(), []string{"--workspace", workspace, "init", "--json"}, nil, &stdout, &stderr)
			if code != 4 || stdout.Len() != 0 || !strings.Contains(stderr.String(), `"code":"invalid_workspace"`) {
				t.Fatalf("rejected init was unstable: code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
			}
			if _, err := os.Stat(filepath.Join(workspace, ".gitignore")); !os.IsNotExist(err) {
				t.Fatalf("rejected init changed .gitignore: %v", err)
			}
			after, err := os.ReadFile(filepath.Join(workspace, tc.path))
			if err != nil || string(after) != string(before) {
				t.Fatalf("rejected init changed existing config: before=%q after=%q err=%v", before, after, err)
			}
		})
	}
}

func TestCLIBriefListAndStat(t *testing.T) {
	workspace := cliV2Workspace(t)
	t.Chdir(workspace)
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"list", "/", "--brief", "--format", "json"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("brief list exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), `"cards"`) || strings.Contains(stdout.String(), `"source"`) || strings.Contains(stdout.String(), `"folders"`) {
		t.Fatalf("unexpected brief list JSON:\n%s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"stat", "/engineering/django", "--format", "json"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("stat exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), `"when_to_use": "Use when working on invoice import workflows or runbooks."`) || !strings.Contains(stdout.String(), `"writable": true`) || strings.Contains(stdout.String(), `"source"`) {
		t.Fatalf("unexpected stat JSON:\n%s", stdout.String())
	}
}

func TestCLIReaderTextOutput(t *testing.T) {
	fixture := cliFixtureWorkspace(t)

	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"--workspace", fixture, "list", "/", "--color", "never"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("list text exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	listOutput := stdout.String()
	for _, want := range []string{"/", "Folders:", "/broken-docs  Broken Docs", "/product-docs  Product Docs"} {
		if !strings.Contains(listOutput, want) {
			t.Fatalf("list text missing %q:\n%s", want, listOutput)
		}
	}
	assertNotJSONText(t, listOutput)

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"--workspace", fixture, "read", "/product-docs/workflows/invoice-import", "--color", "never"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("read text exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	readOutput := stdout.String()
	for _, want := range []string{
		"/product-docs/workflows/invoice-import",
		"Title:",
		"Invoice Import Workflow",
		"Type:",
		"Workflow",
		"Tags:",
		"invoices, suppliers, ocr",
		"Rev:",
		"Supplier invoices are received",
	} {
		if !strings.Contains(readOutput, want) {
			t.Fatalf("read text missing %q:\n%s", want, readOutput)
		}
	}
	if strings.Contains(readOutput, "---") {
		t.Fatalf("read text should not include raw frontmatter:\n%s", readOutput)
	}
	if strings.Contains(readOutput, "\x1b") {
		t.Fatalf("read text should not include terminal escapes with --color never:\n%q", readOutput)
	}
	assertNotJSONText(t, readOutput)
}

func TestCLIReaderBriefStatAndMountedSourceTextOutput(t *testing.T) {
	workspace := cliV2Workspace(t)
	t.Chdir(workspace)

	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"list", "/", "--brief", "--color", "never"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("brief list text exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	briefOutput := stdout.String()
	for _, want := range []string{"/engineering", "Title:", "Engineering"} {
		if !strings.Contains(briefOutput, want) {
			t.Fatalf("brief list text missing %q:\n%s", want, briefOutput)
		}
	}
	assertNotJSONText(t, briefOutput)

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"stat", "/engineering/django", "--color", "never"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("stat text exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	statOutput := stdout.String()
	for _, want := range []string{"/engineering/django", "Title:", "Django Product Docs", "When To Use:", "Writable:", "true"} {
		if !strings.Contains(statOutput, want) {
			t.Fatalf("stat text missing %q:\n%s", want, statOutput)
		}
	}
	assertNotJSONText(t, statOutput)

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"list", "/engineering", "--color", "never"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("mounted source list text exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	groupOutput := stdout.String()
	for _, want := range []string{"/engineering/django", "/engineering/common", "/engineering/playbook"} {
		if !strings.Contains(groupOutput, want) {
			t.Fatalf("mounted source list text missing %q:\n%s", want, groupOutput)
		}
	}
	assertNotJSONText(t, groupOutput)
}

func TestCLIReaderQueryGraphValidateTextOutput(t *testing.T) {
	fixture := cliFixtureWorkspace(t)

	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"--workspace", fixture, "search", "/product-docs", "invoice", "--color", "never"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("search text exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	searchOutput := stdout.String()
	for _, want := range []string{"Search /product-docs", "Query: invoice", "1. 39.00 /product-docs/workflows/invoice-import", "Invoice Import Workflow", "Current Flow"} {
		if !strings.Contains(searchOutput, want) {
			t.Fatalf("search text missing %q:\n%s", want, searchOutput)
		}
	}
	assertNotJSONText(t, searchOutput)

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"--workspace", fixture, "context", "/product-docs", "invoice import workflow", "--color", "never"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("context text exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	contextOutput := stdout.String()
	for _, want := range []string{"Context /product-docs", "Query: invoice import workflow", "/product-docs/workflows/invoice-import", "Invoice Import Workflow", "Supplier invoices are received", "/product-docs/runbooks/ocr-failure"} {
		if !strings.Contains(contextOutput, want) {
			t.Fatalf("context text missing %q:\n%s", want, contextOutput)
		}
	}
	if strings.Contains(contextOutput, "\x1b") {
		t.Fatalf("context text should not include terminal escapes with --color never:\n%q", contextOutput)
	}
	assertNotJSONText(t, contextOutput)

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"--workspace", fixture, "graph", "/product-docs", "--color", "never"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("graph text exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	graphOutput := stdout.String()
	for _, want := range []string{"Graph /product-docs", "Nodes:", "/product-docs/workflows/invoice-import", "Edges:", "/product-docs/workflows/invoice-import -> /product-docs/runbooks/ocr-failure (markdown_link)"} {
		if !strings.Contains(graphOutput, want) {
			t.Fatalf("graph text missing %q:\n%s", want, graphOutput)
		}
	}
	assertNotJSONText(t, graphOutput)

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"--workspace", fixture, "validate", "/broken-docs", "--color", "never"}, nil, &stdout, &stderr)
	if code != 3 {
		t.Fatalf("validate text exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	validateOutput := stdout.String()
	for _, want := range []string{"invalid /broken-docs", "Errors:", "/broken-docs/bad-frontmatter", "[missing_type]", "Concept frontmatter must include non-empty type"} {
		if !strings.Contains(validateOutput, want) {
			t.Fatalf("validate text missing %q:\n%s", want, validateOutput)
		}
	}
	assertNotJSONText(t, validateOutput)
}

func TestCLIRejectsUnsupportedDepth(t *testing.T) {
	fixture := cliFixtureWorkspace(t)

	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"--workspace", fixture, "context", "/product-docs", "invoice import workflow", "--depth", "2", "--json"}, nil, &stdout, &stderr)
	if code != 2 || !strings.Contains(stderr.String(), `"code":"invalid_path"`) || !strings.Contains(stderr.String(), "Depth must be 0 or 1") {
		t.Fatalf("expected context depth rejection, code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"--workspace", fixture, "graph", "/product-docs/workflows/invoice-import", "--depth", "2", "--json"}, nil, &stdout, &stderr)
	if code != 2 || !strings.Contains(stderr.String(), `"code":"invalid_path"`) || !strings.Contains(stderr.String(), "Depth must be 0 or 1") {
		t.Fatalf("expected graph depth rejection, code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
}

func TestCLIReaderMountedSourceQueryGraphTextOutput(t *testing.T) {
	workspace := cliV2Workspace(t)
	t.Chdir(workspace)

	cases := []struct {
		name string
		args []string
		want []string
	}{
		{
			name: "search",
			args: []string{"search", "/engineering", "setup", "--color", "never"},
			want: []string{"Search /engineering", "/engineering/common/guides/setup", "/engineering/playbook/guides/setup"},
		},
		{
			name: "context",
			args: []string{"context", "/engineering", "setup", "--color", "never"},
			want: []string{"Context /engineering", "/engineering/common/guides/setup", "/engineering/playbook/guides/setup"},
		},
		{
			name: "graph",
			args: []string{"graph", "/engineering", "--color", "never"},
			want: []string{"Graph /engineering", "/engineering/django/workflows/invoice-import", "/engineering/common/guides/setup", "/engineering/playbook/guides/setup"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := Run(context.Background(), tc.args, nil, &stdout, &stderr)
			if code != 0 {
				t.Fatalf("%s text exit code = %d stdout=%s stderr=%s", tc.name, code, stdout.String(), stderr.String())
			}
			output := stdout.String()
			for _, want := range tc.want {
				if !strings.Contains(output, want) {
					t.Fatalf("%s text missing %q:\n%s", tc.name, want, output)
				}
			}
			assertNotJSONText(t, output)
		})
	}
}

func TestCLIWriteCommandTextOutput(t *testing.T) {
	fixture := cliFixtureWorkspace(t)
	tmp := t.TempDir()
	body := filepath.Join(tmp, "body.md")
	if err := os.WriteFile(body, []byte("# Payment Import\n\nPayments are imported.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	path := "/product-docs/workflows/payment-import"

	var stdout, stderr bytes.Buffer
	mkdirPath := "/product-docs/guides"
	code := Run(context.Background(), []string{"--workspace", fixture, "mkdir", mkdirPath, "--title", "Guides", "--bundle", "--color", "never"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("mkdir text exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	for _, want := range []string{"Created directory " + mkdirPath, "Files:", mkdirPath + "/index.md", mkdirPath + "/log.md", mkdirPath + "/overview.md"} {
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("mkdir text missing %q:\n%s", want, stdout.String())
		}
	}
	assertNotJSONText(t, stdout.String())

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"--workspace", fixture, "create", path, "--type", "Workflow", "--title", "Payment Import", "--body", body, "--color", "never"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("create text exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "Created "+path) || !strings.Contains(stdout.String(), "Rev: sha256:") {
		t.Fatalf("create text unexpected:\n%s", stdout.String())
	}
	assertNotJSONText(t, stdout.String())

	rev := cliRevision(t, fixture, path)
	if err := os.WriteFile(body, []byte("# Payment Import\n\nPayments are settled.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"--workspace", fixture, "write", path, "--rev", rev, "--body", body, "--color", "never"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("write text exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "Wrote "+path) {
		t.Fatalf("write text unexpected:\n%s", stdout.String())
	}
	assertNotJSONText(t, stdout.String())

	rev = cliRevision(t, fixture, path)
	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"--workspace", fixture, "patch", path, "--rev", rev, "--set", "status=draft", "--color", "never"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("patch text exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "Patched "+path) {
		t.Fatalf("patch text unexpected:\n%s", stdout.String())
	}
	assertNotJSONText(t, stdout.String())

	rev = cliRevision(t, fixture, path)
	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"--workspace", fixture, "deprecate", path, "--rev", rev, "--reason", "superseded", "--color", "never"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("deprecate text exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "Deprecated "+path) {
		t.Fatalf("deprecate text unexpected:\n%s", stdout.String())
	}
	assertNotJSONText(t, stdout.String())

	renameRev := cliRevision(t, fixture, "/product-docs/workflows/invoice-import")
	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"--workspace", fixture, "rename", "/product-docs/workflows/invoice-import", "/product-docs/workflows/invoice-import-v2", "--rev", renameRev, "--color", "never"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("rename text exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "Renamed /product-docs/workflows/invoice-import-v2") || !strings.Contains(stdout.String(), "Warnings:") {
		t.Fatalf("rename text should include warning summary:\n%s", stdout.String())
	}
	assertNotJSONText(t, stdout.String())

	rev = cliRevision(t, fixture, path)
	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"--workspace", fixture, "delete", path, "--rev", rev, "--color", "never"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("delete text exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "Deleted "+path) {
		t.Fatalf("delete text unexpected:\n%s", stdout.String())
	}
	assertNotJSONText(t, stdout.String())
}

func TestCLICuratorAndBundleTextOutput(t *testing.T) {
	tmp := t.TempDir()
	source := filepath.Join(tmp, "django-docs")
	copyTestDir(t, filepath.Join("..", "..", "testdata", "bundles", "product-docs"), source)
	writeCLIBundleManifest(t, source, "django-docs", "Django Docs")
	t.Chdir(tmp)
	writeCLICombinedWorkspace(t, ".")

	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"bundle", "inspect", source, "--color", "never"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("bundle inspect text exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "Bundle "+source) || !strings.Contains(stdout.String(), "Plausible OKF: true") || !strings.Contains(stdout.String(), "Documents:") {
		t.Fatalf("bundle inspect text unexpected:\n%s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"bundle", "find", ".", "--color", "never"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("bundle find text exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "OKF bundles under .:") || !strings.Contains(stdout.String(), source) {
		t.Fatalf("bundle find text unexpected:\n%s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"mount", source, "/docs", "--title", "Docs", "--color", "never"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("mount text exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "Mounted") || !strings.Contains(stdout.String(), "at /docs") {
		t.Fatalf("mount text unexpected:\n%s", stdout.String())
	}
	if _, err := os.Stat(filepath.Join(tmp, "docs.mount.toml")); err != nil {
		t.Fatalf("expected mount descriptor: %v", err)
	}

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"mounts", "--color", "never"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("mounts text exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "Mounts:") || !strings.Contains(stdout.String(), "/docs") {
		t.Fatalf("mounts text unexpected:\n%s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"unmount", "/docs", "--color", "never"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("unmount text exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "Unmounted /docs") {
		t.Fatalf("unmount text unexpected:\n%s", stdout.String())
	}
}

func TestCLIViewCommandsTextOutput(t *testing.T) {
	workspace := cliV2Workspace(t)
	t.Chdir(workspace)

	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"view", "set", "invoice", "--title", "Invoice", "--description", "Invoice docs", "--path", "/engineering/django/workflows/invoice-import", "--path", "/legacy", "--color", "never"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("view set text exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	for _, want := range []string{"Created View invoice", "Title:", "Invoice", "Description:", "Invoice docs", "Paths:", "/engineering/django/workflows/invoice-import", "/legacy"} {
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("view set text missing %q:\n%s", want, stdout.String())
		}
	}
	assertNotJSONText(t, stdout.String())

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"view", "list", "--color", "never"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("view list text exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "Views:") || !strings.Contains(stdout.String(), "invoice  Invoice") {
		t.Fatalf("view list text unexpected:\n%s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"view", "inspect", "invoice", "--color", "never"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("view inspect text exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "View invoice") || !strings.Contains(stdout.String(), "/legacy") {
		t.Fatalf("view inspect text unexpected:\n%s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"list", "/", "--view", "invoice", "--color", "never"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("list --view text exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "/engineering") || !strings.Contains(stdout.String(), "/legacy") || strings.Contains(stdout.String(), "/engineering/common") {
		t.Fatalf("list --view text unexpected:\n%s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"view", "delete", "invoice", "--color", "never"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("view delete text exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "Deleted View invoice") {
		t.Fatalf("view delete text unexpected:\n%s", stdout.String())
	}
}

func TestCLISkillDoctorJSON(t *testing.T) {
	tmp := t.TempDir()
	t.Chdir(tmp)
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"skill", "install", "codex", "--scope", "repo", "--format", "json"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("install exit code = %d stderr=%s", code, stderr.String())
	}
	binDir := filepath.Join(tmp, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeFactile := filepath.Join(binDir, "factile")
	if err := os.WriteFile(fakeFactile, []byte("#!/usr/bin/env bash\ncase \"$1\" in\nlist) echo '{\"path\":\"/\",\"mounts\":[]}' ;;\ncontext) echo '{\"path\":\"/\",\"query\":\"probe\",\"concepts\":[]}' ;;\n*) echo '{}' ;;\nesac\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"skill", "doctor", "codex", "--format", "json"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("doctor exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	var result struct {
		OK bool `json:"ok"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("doctor did not return JSON: %v\n%s", err, stdout.String())
	}
	if !result.OK {
		t.Fatalf("doctor result was not OK: %s", stdout.String())
	}
}

func TestCLITraceFile(t *testing.T) {
	fixture := cliFixtureWorkspace(t)
	traceFile := filepath.Join(t.TempDir(), "usage.jsonl")
	t.Setenv("FACTILE_TRACE_FILE", traceFile)
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"--workspace", fixture, "list", "/", "--format", "json"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("list exit code = %d stderr=%s", code, stderr.String())
	}
	data, err := os.ReadFile(traceFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"surface":"cli"`) || !strings.Contains(string(data), `"command":"list"`) {
		t.Fatalf("unexpected trace data: %s", string(data))
	}
	stdout.Reset()
	stderr.Reset()
	code = Run(context.Background(), []string{"--workspace", fixture, "list", "/", "--brief", "--format", "json"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("brief list exit code = %d stderr=%s", code, stderr.String())
	}
	data, err = os.ReadFile(traceFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"command":"list --brief"`) {
		t.Fatalf("brief list was not traced distinctly: %s", string(data))
	}
}

func TestCLIAdoptsExistingMarkdownInPlace(t *testing.T) {
	root, mount := t.TempDir(), t.TempDir()
	writeCLICombinedWorkspace(t, root)
	writeCLIBundleManifest(t, mount, "read-only", "Read only")
	writeCLITestFile(t, filepath.Join(root, "external.mount.toml"), fmt.Sprintf("source = %q\nwritable = false\n", mount))
	const body = "Service Checks\r\n==============\r\n\r\nPreserve this body."
	const existing = "---\ntype: Guide\n---\n[Service checks](checks.md)\n"
	filename := filepath.Join(root, "checks.md")
	writeCLITestFile(t, filename, body)
	writeCLITestFile(t, filepath.Join(root, "link.md"), existing)
	writeCLITestFile(t, filepath.Join(mount, "plain.md"), body)
	args := []string{"--workspace", root, "--json", "adopt", "/checks.md", "/link", "--type", "Guide"}
	preview := runCLIJSON[factile.AdoptResult](t, args...)
	if preview.Applied || len(preview.Files) != 1 || !strings.Contains(preview.Files[0].Frontmatter, "title: Service Checks") {
		t.Fatalf("expected the heading in the proposed frontmatter: %#v", preview)
	}
	contents, _ := os.ReadFile(filename)
	if string(contents) != body {
		t.Fatal("preview rewrote the Markdown")
	}
	applied := runCLIJSON[factile.AdoptResult](t, append(args, "--apply")...)
	if !applied.Applied || len(applied.Files) != 1 {
		t.Fatalf("adoption did not apply: %#v", applied)
	}
	read := runCLIJSON[factile.ConceptResult](t, "--workspace", root, "--json", "read", "/checks")
	if read.Concept.Markdown != body || read.Concept.Path != "/checks" || read.Concept.Frontmatter["title"] != "Service Checks" {
		t.Fatalf("adoption changed the body or path: %#v", read)
	}
	link, _ := os.ReadFile(filepath.Join(root, "link.md"))
	if string(link) != existing {
		t.Fatal("existing frontmatter or inbound link was rewritten")
	}
	valid := runCLIJSON[factile.ValidationResult](t, "--workspace", root, "--json", "validate", "/checks")
	if !valid.Valid || len(valid.Issues) != 0 {
		t.Fatalf("adoption did not validate: %#v", valid)
	}
	assertCLIJSONError(t, 6, factile.ErrSourceReadOnly, "", "--workspace", root, "--json", "adopt", "/external/plain", "--type", "Guide", "--apply")
	replayed := runCLIJSON[factile.AdoptResult](t, args...)
	if len(replayed.Files) != 0 {
		t.Fatalf("adoption was not idempotent: %#v", replayed)
	}
}

func TestCLICreateFromTemplate(t *testing.T) {
	root := t.TempDir()
	writeCLICombinedWorkspace(t, root)
	base := []string{"--workspace", root, "--json"}
	args := append(append([]string{}, base...), "create", "/runbooks/restore", "--template", "runbook", "--title", "Restore from backup")
	created := runCLIJSON[factile.ConceptResult](t, args...)
	body := created.Concept.Markdown
	if created.Concept.Frontmatter["type"] != "Runbook" || created.Concept.Frontmatter["title"] != "Restore from backup" ||
		!strings.Contains(body, "# Restore from backup") || !strings.Contains(body, "## Trigger\n\n## Checks\n\n## Steps\n\n## Escalation") {
		t.Fatalf("unexpected template result: %#v", created)
	}
	assertCLIJSONError(t, 2, factile.ErrInvalidPath, "unknown template", append(append([]string{}, base...), "create", "/unknown", "--template", "unknown", "--title", "Unknown")...)
	assertCLIJSONError(t, 5, factile.ErrConceptAlreadyExist, "", args...)
	read := runCLIJSON[factile.ConceptResult](t, append(append([]string{}, base...), "read", "/runbooks/restore")...)
	if read.Concept.Revision != created.Concept.Revision {
		t.Fatal("a rejected create changed the document")
	}
}

func TestCLIReviewList(t *testing.T) {
	root, mount := t.TempDir(), t.TempDir()
	writeCLICombinedWorkspace(t, root)
	writeCLIBundleManifest(t, mount, "mounted", "Mounted")
	writeCLITestFile(t, filepath.Join(root, "mounted.mount.toml"), fmt.Sprintf("source = %q\nwritable = false\n", mount))
	const overdue = "stale_after: '2026-06-01T00:00:00Z'\n"
	const changed = "generated: {by: 'process:fixture', at: '2026-05-01T00:00:00Z'}\nverified: {by: 'human:fixture', at: '2026-04-01T00:00:00Z'}\n"
	for name, metadata := range map[string]string{"review/overdue": overdue, "review/changed": changed, "review/both": overdue + changed, "review/current": ""} {
		writeCLITestFile(t, filepath.Join(mount, name+".md"), "---\ntype: Guide\n"+metadata+"---\n# Guide\n")
	}
	writeCLITestFile(t, filepath.Join(root, "guide.md"), "---\ntype: Guide\n---\n# Guide\n")
	args := []string{"--workspace", root, "review", "list", "/mounted/review", "--evaluated-at", "2026-06-01T00:00:00Z", "--json"}
	result := runCLIJSON[factile.ReviewListResult](t, args...)
	if len(result.Documents) != 3 {
		t.Fatalf("expected three review rows: %#v", result)
	}
	expected := map[string]string{"both": "stale,changed_since_review", "changed": "changed_since_review", "overdue": "stale"}
	for _, row := range result.Documents {
		name := filepath.Base(row.Concept.Path)
		if row.Origin["bundle_path"] != "/mounted" || strings.Join(row.Reasons, ",") != expected[name] {
			t.Fatalf("unexpected review row: %#v", row)
		}
		delete(expected, name)
	}
	if len(expected) != 0 {
		t.Fatalf("missing review rows: %#v", expected)
	}
	var stdout, stderr bytes.Buffer
	exit := Run(context.Background(), []string{"--workspace", root, "review", "list", "/guide"}, nil, &stdout, &stderr)
	if exit != 0 || !strings.Contains(stdout.String(), "No documents need review") {
		t.Fatalf("empty review result: %d %s %s", exit, &stdout, &stderr)
	}
	if Run(context.Background(), []string{"--workspace", root, "review", "list", "--since-rev", ""}, nil, &stdout, &stderr) == 0 {
		t.Fatal("an empty prior revision must not run a workspace-wide review")
	}
	guide := runCLIJSON[factile.ConceptResult](t, "--workspace", root, "--json", "read", "/guide")
	reviewed := runCLIJSON[factile.ConceptResult](t, "--workspace", root, "--json", "review", "/guide", "--rev", guide.Concept.Revision)
	if reviewed.Concept.ReviewState == nil || len(reviewed.Concept.ReviewState.Verified) != 1 {
		t.Fatalf("review command lost its behavior: %#v", reviewed)
	}
}

func cliFixtureWorkspace(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	workspace := filepath.Join(tmp, "workspace")
	rootBundle := filepath.Join(workspace, "docs")
	product := filepath.Join(tmp, "bundles", "product-docs")
	broken := filepath.Join(tmp, "bundles", "broken-docs")
	copyTestDir(t, filepath.Join("..", "..", "testdata", "bundles", "product-docs"), product)
	copyTestDir(t, filepath.Join("..", "..", "testdata", "bundles", "broken-docs"), broken)
	writeCLIBundleManifest(t, product, "product-docs", "Product Docs")
	writeCLIBundleManifest(t, broken, "broken-docs", "Broken Docs")
	writeCLIWorkspaceManifest(t, workspace, "docs")
	writeCLIBundleManifest(t, rootBundle, "fixture", "Fixture")
	writeCLITestFile(t, filepath.Join(rootBundle, "product-docs.mount.toml"), `source = "../../bundles/product-docs"
writable = true
`)
	writeCLITestFile(t, filepath.Join(rootBundle, "broken-docs.mount.toml"), `source = "../../bundles/broken-docs"
writable = true
`)
	return workspace
}

func cliV2Workspace(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	workspace := filepath.Join(tmp, "workspace")
	writeCLICombinedWorkspace(t, workspace)
	copyTestDir(t, filepath.Join("..", "..", "testdata", "bundles"), filepath.Join(tmp, "bundles"))
	writeCLIBundleManifest(t, filepath.Join(tmp, "bundles", "shared-guides"), "shared-guides", "Shared Guides")
	writeCLIBundleManifest(t, filepath.Join(tmp, "bundles", "product-docs"), "product-docs", "Product Docs")
	writeCLITestFile(t, filepath.Join(workspace, "engineering", "common.mount.toml"), `source = "../../bundles/shared-guides"
writable = false
title = "Common Engineering Guides"
description = "Shared setup and operating guides."
trust = "shared"
`)
	writeCLITestFile(t, filepath.Join(workspace, "engineering", "django.mount.toml"), `source = "../../bundles/product-docs"
writable = true
title = "Django Product Docs"
description = "Product workflow and runbook examples."
when_to_use = "Use when working on invoice import workflows or runbooks."
trust = "local"
`)
	writeCLITestFile(t, filepath.Join(workspace, "engineering", "playbook.mount.toml"), `source = "../../bundles/shared-guides"
writable = false
title = "Engineering Playbook"
description = "The same shared guides mounted at another path."
trust = "shared"
`)
	copyTestDir(t, filepath.Join("..", "..", "testdata", "bundles", "legacy-notes"), filepath.Join(workspace, "legacy"))
	return workspace
}

func writeCLITestFile(t *testing.T, filename string, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(filename), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filename, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeCLIWorkspaceManifest(t *testing.T, workspace, root string) {
	t.Helper()
	writeCLITestFile(t, filepath.Join(workspace, "factile.toml"), "version = 2\n\n[workspace]\nroot = \""+root+"\"\n")
}

func writeCLICombinedWorkspace(t *testing.T, workspace string) {
	t.Helper()
	writeCLITestFile(t, filepath.Join(workspace, "factile.toml"), `version = 2

[workspace]
root = "."

[bundle]
name = "test"
title = "Test"

[defaults]
format = "okf"
`)
}

func writeCLIBundleManifest(t *testing.T, bundle, name, title string) {
	t.Helper()
	writeCLITestFile(t, filepath.Join(bundle, "factile.toml"), `version = 2

[bundle]
name = "`+name+`"
title = "`+title+`"

[defaults]
format = "okf"
`)
}

func cliGitRemote(t *testing.T) string {
	t.Helper()
	source := filepath.Join(t.TempDir(), "source")
	writeCLIBundleManifest(t, source, "coding-practice", "Coding Practice")
	writeCLITestFile(t, filepath.Join(source, "overview.md"), `---
type: Reference
title: Coding Practice
---

# Coding Practice
`)
	cliGitRun(t, "", "init", "--", source)
	cliGitRun(t, source, "config", "--local", "--", "user.name", "Factile Test")
	cliGitRun(t, source, "config", "--local", "--", "user.email", "factile@example.test")
	cliGitRun(t, source, "add", "--", ".")
	cliGitRun(t, source, "commit", "-m", "fixture")
	cliGitRun(t, source, "branch", "-M", "main")
	remotePath := filepath.Join(t.TempDir(), "remote.git")
	cliGitRun(t, "", "clone", "--bare", "--", source, remotePath)
	absolute, err := filepath.Abs(remotePath)
	if err != nil {
		t.Fatal(err)
	}
	return (&url.URL{Scheme: "file", Path: filepath.ToSlash(absolute)}).String()
}

func configureCLIURLRewrites(t *testing.T, remote string, sources ...string) {
	t.Helper()
	config := filepath.Join(t.TempDir(), "gitconfig")
	var body strings.Builder
	fmt.Fprintf(&body, "[url %q]\n", remote)
	for _, source := range sources {
		fmt.Fprintf(&body, "\tinsteadOf = %s\n", source)
	}
	writeCLITestFile(t, config, body.String())
	t.Setenv("GIT_CONFIG_GLOBAL", config)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
}

func cliGitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	if _, err := gitsource.NewRunner().Run(context.Background(), dir, args...); err != nil {
		t.Fatalf("git %s: %v", strings.Join(args, " "), err)
	}
}

func cliGitOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()
	output, err := gitsource.NewRunner().Run(context.Background(), dir, args...)
	if err != nil {
		t.Fatalf("git %s: %v", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(output))
}

func copyTestDir(t *testing.T, src, dst string) {
	t.Helper()
	entries, err := os.ReadDir(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() == vfs.StateDirname {
			continue
		}
		from := filepath.Join(src, entry.Name())
		to := filepath.Join(dst, entry.Name())
		if entry.IsDir() {
			copyTestDir(t, from, to)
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

func fmtJSON(value any) string {
	data, _ := json.Marshal(value)
	return string(data)
}

func fmtJSONBytes(t *testing.T, data []byte) string {
	t.Helper()
	var value any
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatalf("output did not return JSON: %v\n%s", err, string(data))
	}
	return fmtJSON(value)
}

func runCLIJSON[T any](t *testing.T, args ...string) T {
	t.Helper()
	return runCLIJSONWithCode[T](t, 0, args...)
}

func runCLIJSONWithInput[T any](t *testing.T, stdin io.Reader, args ...string) T {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), args, stdin, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("%v exit code = %d, want 0 stdout=%s stderr=%s", args, code, stdout.String(), stderr.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("%v wrote stderr: %s", args, stderr.String())
	}
	assertNoTerminalEscapes(t, stdout.String())
	return decodeJSON[T](t, stdout.Bytes())
}

func runCLIJSONWithCode[T any](t *testing.T, wantCode int, args ...string) T {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), args, nil, &stdout, &stderr)
	if code != wantCode {
		t.Fatalf("%v exit code = %d, want %d stdout=%s stderr=%s", args, code, wantCode, stdout.String(), stderr.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("%v wrote stderr: %s", args, stderr.String())
	}
	assertNoTerminalEscapes(t, stdout.String())
	return decodeJSON[T](t, stdout.Bytes())
}

func assertCLIJSONError(t *testing.T, wantExit int, wantCode string, wantMessage string, args ...string) {
	t.Helper()
	assertCLIJSONErrorWithInput(t, nil, wantExit, wantCode, wantMessage, args...)
}

func assertCLIJSONErrorWithInput(t *testing.T, stdin io.Reader, wantExit int, wantCode string, wantMessage string, args ...string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), args, stdin, &stdout, &stderr)
	if code != wantExit {
		t.Fatalf("%v exit code = %d, want %d stdout=%s stderr=%s", args, code, wantExit, stdout.String(), stderr.String())
	}
	if stdout.Len() != 0 {
		t.Fatalf("%v wrote stdout on error: %s", args, stdout.String())
	}
	assertNoTerminalEscapes(t, stderr.String())
	var payload struct {
		Error factile.AppError `json:"error"`
	}
	if err := json.Unmarshal(stderr.Bytes(), &payload); err != nil {
		t.Fatalf("%v error output did not parse as JSON: %v\n%s", args, err, stderr.String())
	}
	if payload.Error.Code != wantCode || !strings.Contains(payload.Error.Message, wantMessage) {
		t.Fatalf("%v error = %#v, want code %q containing %q", args, payload.Error, wantCode, wantMessage)
	}
}

func decodeJSON[T any](t *testing.T, data []byte) T {
	t.Helper()
	var value T
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatalf("output did not match JSON contract: %v\n%s", err, string(data))
	}
	return value
}

func hasFolderPath(folders []factile.FolderSummary, path string) bool {
	for _, folder := range folders {
		if folder.Path == path {
			return true
		}
	}
	return false
}

func hasCardPath(cards []factile.CardSummary, path string) bool {
	for _, card := range cards {
		if card.Path == path {
			return true
		}
	}
	return false
}

func hasConceptPath(concepts []factile.Concept, path string) bool {
	for _, concept := range concepts {
		if concept.Path == path {
			return true
		}
	}
	return false
}

func hasConceptSummaryPath(concepts []factile.ConceptSummary, pathOrID string) bool {
	for _, concept := range concepts {
		if concept.Path == pathOrID || concept.ConceptID == pathOrID {
			return true
		}
	}
	return false
}

func hasGraphNodePath(nodes []factile.GraphNode, path string) bool {
	for _, node := range nodes {
		if node.Concept.Path == path {
			return true
		}
	}
	return false
}

func hasGraphEdge(edges []factile.GraphEdge, from string, to string, kind string) bool {
	for _, edge := range edges {
		if edge.From == from && edge.To == to && edge.Kind == kind {
			return true
		}
	}
	return false
}

func hasSearchResultPath(results []factile.SearchResult, path string) bool {
	for _, result := range results {
		if result.Concept.Path == path {
			return true
		}
	}
	return false
}

func hasValidationIssue(issues []factile.ValidationIssue, severity string, code string, path string) bool {
	for _, issue := range issues {
		if issue.Severity == severity && issue.Code == code && issue.Path == path {
			return true
		}
	}
	return false
}

func hasString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func hasMount(mounts []factile.Mount, mountPath string, source string) bool {
	return findMount(mounts, mountPath, source) != nil
}

func findMount(mounts []factile.Mount, mountPath string, source string) *factile.Mount {
	for _, mount := range mounts {
		if mount.MountPath == mountPath && mount.Source == source {
			return &mount
		}
	}
	return nil
}

func hasInitFile(files []struct {
	Path   string `json:"path"`
	Action string `json:"action"`
}, path string, action string) bool {
	for _, file := range files {
		if file.Path == filepath.ToSlash(path) && file.Action == action {
			return true
		}
	}
	return false
}

func cliInitHealthCheck(checks []bootstrap.HealthCheck, name string) *bootstrap.HealthCheck {
	for _, check := range checks {
		if check.Name == name {
			return &check
		}
	}
	return nil
}

type unexpectedInitReader struct{}

func (unexpectedInitReader) Read([]byte) (int, error) {
	return 0, errors.New("unexpected init prompt read")
}

func hasFileChange(changes []skill.FileChange, path string) bool {
	for _, change := range changes {
		if change.Path == path {
			return true
		}
	}
	return false
}

func hasDoctorCheck(checks []skill.DoctorCheck, name string, status string) bool {
	for _, check := range checks {
		if check.Name == name && check.Status == status {
			return true
		}
	}
	return false
}

func appendOutputArgs(args []string, outputArgs ...string) []string {
	combined := append([]string{}, args...)
	return append(combined, outputArgs...)
}

func assertNotJSONText(t *testing.T, output string) {
	t.Helper()
	trimmed := strings.TrimSpace(output)
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") || (strings.Contains(output, `"path":`) && !strings.Contains(output, "```json")) {
		t.Fatalf("text output looked like JSON:\n%s", output)
	}
}

func assertNoTerminalEscapes(t *testing.T, output string) {
	t.Helper()
	if strings.Contains(output, "\x1b") {
		t.Fatalf("output contained terminal escapes:\n%q", output)
	}
}

func cliRevision(t *testing.T, fixture string, path string) string {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"--workspace", fixture, "read", path, "--json"}, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("read revision exit code = %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	var result struct {
		Concept struct {
			Revision string `json:"revision"`
		} `json:"concept"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("read revision JSON parse failed: %v\n%s", err, stdout.String())
	}
	if result.Concept.Revision == "" {
		t.Fatalf("read revision missing:\n%s", stdout.String())
	}
	return result.Concept.Revision
}

func TestInspectPortableBundleMetadata(t *testing.T) {
	source := t.TempDir()
	writeCLITestFile(t, filepath.Join(source, "index.md"), "---\nokf_version: \"0.3\"\ntitle: Native title\ndescription: Native scope\nlicense: ./terms.txt\n---\n")
	writeCLITestFile(t, filepath.Join(source, "terms.txt"), "Bundle license")
	writeCLITestFile(t, filepath.Join(source, "note.md"), "---\ntype: Note\n---\n")
	result := runCLIJSON[factile.BundleInspectResult](t, "bundle", "inspect", source, "--json")
	if result.Title != "Native title" || result.Description != "Native scope" || result.Metadata == nil ||
		result.Metadata.LicensePath != "terms.txt" || result.Metadata.Origin != "index.md" || result.Metadata.LicenseKind != "file" {
		t.Fatalf("portable metadata: %#v", result)
	}
	found := runCLIJSON[factile.BundleFindResult](t, "bundle", "find", source, "--json")
	if len(found.Sources) != 1 || found.Sources[0] != source {
		t.Fatalf("portable discovery: %#v", found)
	}
	writeCLIBundleManifest(t, source, "mounted", "Manifest title")
	result = runCLIJSON[factile.BundleInspectResult](t, "bundle", "inspect", source, "--json")
	if result.Title != "Manifest title" || result.Metadata.Title != "Native title" {
		t.Fatalf("manifest precedence: %#v", result)
	}
	writeCLITestFile(t, filepath.Join(source, "index.md"), "---\nokf_version: \"0.3\"\nlicense: MIT OR Apache-2.0\n---\n")
	result = runCLIJSON[factile.BundleInspectResult](t, "bundle", "inspect", source, "--json")
	if result.Metadata.LicenseKind != "spdx" || result.Metadata.LicensePath != "" {
		t.Fatalf("SPDX metadata: %#v", result.Metadata)
	}
	writeCLITestFile(t, filepath.Join(source, "index.md"), "---\nokf_version: \"0.3\"\n---\n")
	writeCLITestFile(t, filepath.Join(source, "LICENSE"), "Repository code license")
	result = runCLIJSON[factile.BundleInspectResult](t, "bundle", "inspect", source, "--json")
	if result.Metadata.License != "" {
		t.Fatalf("repository license inferred: %#v", result.Metadata)
	}
}

func TestCLIReferenceBetweenWorkspaces(t *testing.T) {
	t.Setenv("FACTILE_CONFIG_DIR", t.TempDir())
	t.Chdir(t.TempDir())
	run := func(args ...string) string {
		t.Helper()
		var stdout, stderr bytes.Buffer
		if code := Run(context.Background(), args, nil, &stdout, &stderr); code != 0 {
			t.Fatalf("%v exited %d: %s", args, code, stderr.String())
		}
		return strings.TrimSpace(stdout.String())
	}
	dir := t.TempDir()
	run("--workspace", dir, "init", "--name", "guide", "--agent", "none", "--yes", "--json")
	raw := run("--workspace", dir, "link", "/overview", "--section", "welcome")
	ref, err := factile.ParseReference(raw)
	if err != nil || ref.ID == "" || ref.Section != "welcome" || ref.Bundle != "guide" {
		t.Fatal(raw, err)
	}
	doc := run("read", raw, "--json")
	if !strings.Contains(doc, `"path": "/overview"`) {
		t.Fatal(doc)
	}
	if data := run("--workspace", dir, "link", "/overview", "--section", "welcome", "--json"); !strings.Contains(data, ref.ID) {
		t.Fatal(data)
	}
	manifest := filepath.Join(dir, "docs", "factile.toml")
	if err := os.WriteFile(manifest, []byte("version = 2\n[bundle]\nname = \"guide\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	initArgs := []string{"--workspace", dir, "init", "--agent", "none", "--yes", "--json"}
	run(initArgs...)
	if link := run("--workspace", dir, "link", "/overview"); link != "https://factile.com/r/#guide/overview" {
		t.Fatal(link)
	}
	run(append(initArgs, "--assign-id")...)
	assigned := run("--workspace", dir, "link", "/overview")
	run(append(initArgs, "--assign-id")...)
	if !strings.Contains(assigned, "?id=") || assigned != run("--workspace", dir, "link", "/overview") {
		t.Fatalf("expected a stable ID, got %q", assigned)
	}
	for _, args := range [][]string{{"open-url", "--register"}, {"open-url", "factile-open://guide", "--register"}, {"open-url", "factile-open://guide/.."}} {
		if code := Run(context.Background(), args, nil, io.Discard, io.Discard); code == 0 {
			t.Fatalf("accepted desktop arguments %q", args)
		}
	}
}
