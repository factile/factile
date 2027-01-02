package render

import (
	"fmt"
	"io"
	"strings"
)

type helpItem struct {
	command     string
	description string
}

func (r *Renderer) RenderHelp(w io.Writer) error {
	if _, err := fmt.Fprintln(w, r.helpTitle("Factile local-first OKF tool")); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(w, "Local and read-only Git knowledge as paths. Read by default; curate only when you mean to change mounts, views, or documents."); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(w); err != nil {
		return err
	}
	if err := r.renderHelpSection(w, "Start here", []helpItem{
		{command: "factile setup codex [--check]", description: "Check or install the onboarding skill for this user. Agents see factile setup --help"},
		{command: "factile connect [organization/project]", description: "Connect or refresh a Cloud project and its read-only knowledge"},
		{command: "factile init", description: "Set up or reconcile a Factile workspace"},
		{command: "factile", description: "Show this workspace summary"},
		{command: "factile status", description: "Show this workspace summary"},
		{command: "factile /", description: "Browse or read from a path"},
		{command: "factile list /", description: "Browse available knowledge"},
		{command: "factile list / --brief", description: "Show compact reader cards"},
		{command: "factile context / \"what should I know?\"", description: "Gather task context"},
		{command: "factile ui", description: "Open the local browser reader"},
		{command: "factile update", description: "Update the installed CLI to the latest stable release"},
		{command: "factile version", description: "Show build version"},
		{command: "factile help <command>", description: "Show command options and examples"},
	}); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(w); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(w, r.helpTitle("Usage")); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(w, "  factile [global options] (<command> [args] | <path>)"); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(w, "  global options: --workspace <directory>, --okf-bundle <directory>, --json, --format text|json, --color auto|always|never, --quiet, --version"); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(w, "  Global options may appear before or after the command."); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(w); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(w, r.helpTitle("Workspace selection")); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(w, `  By default, Factile searches the current directory and its parents for a workspace.
  --workspace <directory> selects an existing workspace at exactly that directory.
  --okf-bundle <directory> reads exactly that portable bundle without a workspace manifest.
  With init, it can create a workspace there without selecting a parent workspace.
  From inside a subrepo, create its own workspace with:
    factile --workspace . init --root docs
  --root docs selects the bundle directory within that workspace.`); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(w); err != nil {
		return err
	}
	for _, section := range []struct {
		title string
		items []helpItem
	}{
		{title: "Reader commands", items: []helpItem{
			{command: "link <path> [--section <anchor>] [--source] [--permalink]", description: "Print a portable reference to a bundle, directory or document"},
			{command: "open <reference> [--no-open]", description: "Open a Factile reference in the local reader"},
			{command: "open [--register]", description: "Register the desktop link handler for this user"},
			{command: "status", description: "Show workspace knowledge, views, sources, and next commands"},
			{command: "list [path] [--brief] [--view <id>]", description: "Browse folders and documents"},
			{command: "stat <path>", description: "Show one compact card"},
			{command: "read <document-path> [--include-review] [--evaluated-at <datetime>]", description: "Read a document by path, #bundle/path or HTTPS reference"},
			{command: "search <path> <query> [--view <id>]", description: "Search OKF documents"},
			{command: "context <path> <query> [--depth 0|1] [--view <id>] [--passages]", description: "Assemble relevant context"},
			{command: "graph <path> [--depth 0|1] [--view <id>]", description: "Inspect Markdown links"},
			{command: "validate <path> [--view <id>]", description: "Validate base OKF and optional bundle-local concept schemas"},
			{command: "review list [path]", description: "List documents that need review"},
			{command: "history <document-path> [--diff <commit>]", description: "Inspect local Git history for a document"},
			{command: "ui [--port <port>] [--no-open] [--dev-assets <url>]", description: "Serve the local browser reader"},
		}},
		{title: "Curator commands", items: []helpItem{
			{command: "mount <source> <mount-path> [--ref <ref|channel> | --revision <revision>] [--writable] [--read-only]", description: "Mount a local path, Git remote, or hosted factile:// source read-only by default"},
			{command: "refresh <mount-path>", description: "Immediately check and refresh one Git or hosted Factile mount"},
			{command: "unmount <mount-path>", description: "Remove a path mount descriptor"},
			{command: "mounts", description: "List mounts and cached remote source status"},
			{command: "view list", description: "List views"},
			{command: "view inspect <id>", description: "Inspect a view"},
			{command: "view set <id> --title <title> --path <path>", description: "Create or replace a view"},
			{command: "view delete <id>", description: "Delete a view"},
		}},
		{title: "Write commands", items: []helpItem{
			{command: "mkdir <path> [--title <title>] [--log] [--overview] [--bundle]", description: "Create a directory scaffold"},
			{command: "create <document-path> --type <type> --title <title> --body <file|->", description: "Create a document"},
			{command: "adopt <document-path>... --type <type> [--apply]", description: "Add frontmatter to existing Markdown"},
			{command: "propose <document-path> --link <bundle-link-id> --rev <source-revision> --channel <name|@revision> --reason <text> --evidence <text> --body <file|->", description: "Submit a correction. Use propose --input for agent contributions"},
			{command: "write <document-path> --rev <rev> --body <file|->", description: "Replace the whole body; preserve frontmatter"},
			{command: "patch <document-path> --rev <rev> [options]", description: "Exact text, metadata, sections, or ordered edits via --input -"},
			{command: "rename <old-path> <new-path> --rev <rev>", description: "Move one document"},
			{command: "delete <document-path> --rev <rev>", description: "Delete one document"},
			{command: "review <document-path> --rev <rev>", description: "Record a Factile process review with the observed revision"},
			{command: "deprecate <document-path> --rev <rev> --reason <text>", description: "Mark a document deprecated"},
		}},
		{title: "Bundle admin", items: []helpItem{
			{command: "migrate <physical-bundle-directory> [--apply]", description: "Preview or apply an upgrade to OKF 0.3"},
			{command: "bundle find [path]", description: "Find local OKF bundles"},
			{command: "bundle inspect <directory>", description: "Inspect one physical bundle"},
		}},
		{title: "Cloud and authentication", items: []helpItem{
			{command: "auth login [--server <url>] [--org <slug>] [--no-browser]", description: "Sign in to Factile Cloud using Device Flow"},
			{command: "auth login --agent --json", description: "Verify CLI access or wait for private approval in the user's browser"},
			{command: "auth status [--server <url>]", description: "Show current Factile Cloud login status"},
			{command: "auth logout [--server <url>]", description: "Revoke session and remove stored credentials"},
			{command: "catalog --org <slug>", description: "List visible projects, knowledge bases and defaults without a workspace"},
			{command: "project setup <org/project> --input <file|-> --json", description: "Preview or apply a reviewed project and knowledge selection"},
			{command: "publish [bundle-dir] --to factile://<pub>/<bundle>", description: "Validate, package, and publish a bundle to Factile Cloud"},
			{command: "material stage|accept|lookup|fetch", description: "Capture private evidence, locate a record or save one exact original"},
		}},
		{title: "Agents and MCP", items: []helpItem{
			{command: "skill install codex --scope repo|user", description: "Advanced agent guidance reconfiguration"},
			{command: "skill doctor codex", description: "Diagnose agent setup"},
			{command: "mcp serve --stdio [--read-only]", description: "Run the local MCP server"},
		}},
	} {
		if err := r.renderHelpSection(w, section.title, section.items); err != nil {
			return err
		}
		if _, err := fmt.Fprintln(w); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintln(w, `Agent editing: read <path> --json, then use its revision with:
  factile patch <path> --rev <rev> --replace-text 'old' 'new' --brief --json
  Batch edits to one document with --input -; add --diff when needed.
  create/write --body - reads stdin; patch allows at most one content operand to use -.`); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(w, "Use --json for scripts and agents. Use 'factile help <command>' or '<command> --help' for details."); err != nil {
		return err
	}
	return nil
}

func (r *Renderer) renderHelpSection(w io.Writer, title string, items []helpItem) error {
	if _, err := fmt.Fprintln(w, r.helpTitle(title)); err != nil {
		return err
	}
	columns := make([]helpCommandColumns, 0, len(items))
	commandWidth := 0
	argsWidth := 0
	for _, item := range items {
		command, args := splitHelpCommand(item.command)
		columns = append(columns, helpCommandColumns{command: command, args: args})
		if len(command) > commandWidth {
			commandWidth = len(command)
		}
		if len(args) > argsWidth {
			argsWidth = len(args)
		}
	}
	for i, item := range items {
		parts := columns[i]
		command := fmt.Sprintf("%-*s", commandWidth, parts.command)
		if argsWidth > 0 {
			command += " " + fmt.Sprintf("%-*s", argsWidth, parts.args)
		}
		description := item.description
		if r.colorEnabled {
			command = r.styles.Value.Render(command)
			description = r.styles.Muted.Render(description)
		}
		if _, err := fmt.Fprintf(w, "  %s  %s\n", command, description); err != nil {
			return err
		}
	}
	return nil
}

type helpCommandColumns struct {
	command string
	args    string
}

func splitHelpCommand(command string) (string, string) {
	idx := -1
	for _, marker := range []string{" <", " ["} {
		if found := strings.Index(command, marker); found >= 0 && (idx < 0 || found < idx) {
			idx = found
		}
	}
	if idx < 0 {
		return command, ""
	}
	return command[:idx], strings.TrimSpace(command[idx:])
}

func (r *Renderer) helpTitle(value string) string {
	if !r.colorEnabled {
		return value
	}
	return r.styles.Heading.Render(value)
}
