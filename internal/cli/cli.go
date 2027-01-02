package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/x/term"
	clirender "github.com/factile/factile/internal/cli/render"
	"github.com/factile/factile/internal/selfupdate"
	"github.com/factile/factile/pkg/bootstrap"
	"github.com/factile/factile/pkg/factile"
	"github.com/factile/factile/pkg/mcpserver"
	"github.com/factile/factile/pkg/okf"
	"github.com/factile/factile/pkg/profile"
	"github.com/factile/factile/pkg/skill"
	"github.com/factile/factile/pkg/trace"
	"github.com/factile/factile/pkg/uibridge"
	"github.com/factile/factile/pkg/version"
	"github.com/factile/factile/pkg/vfs"
)

type globals struct {
	Workspace string
	OKFBundle string
	Format    string
	Color     clirender.ColorMode
	Quiet     bool
	Help      bool
	Version   bool
}

type stringListFlag []string

func (f *stringListFlag) String() string {
	return strings.Join(*f, ",")
}

func (f *stringListFlag) Set(value string) error {
	*f = append(*f, value)
	return nil
}

const (
	formatText = "text"
	formatJSON = "json"
)

func (g globals) structuredOutput() bool {
	return g.Format == formatJSON
}

func Run(ctx context.Context, args []string, stdin io.Reader, stdout io.Writer, stderr io.Writer) int {
	started := time.Now()
	// Desktop launchers must deliver exactly one URL, never extra CLI flags.
	if len(args) > 0 && args[0] == "open-url" {
		if len(args) != 2 || !strings.HasPrefix(args[1], factile.DesktopScheme) {
			return writeError(stderr, globals{}, factile.NewError(factile.ErrInvalidPath, "Expected one factile-open URL."))
		}
		args = []string{"open", args[1]}
	}
	global, rest, err := parseGlobals(args)
	if err != nil {
		if structuredErrorOutputRequested(args) {
			global.Format = formatJSON
		}
		if _, ok := err.(*factile.AppError); !ok {
			err = factile.NewError(factile.ErrInvalidPath, err.Error())
		}
		code := writeError(stderr, global, err)
		traceCLI(rest, code, started)
		return code
	}
	if global.Version {
		code, err := writeVersionResult(stdout, global)
		if err != nil {
			code = writeError(stderr, global, err)
			traceCLI(rest, code, started)
			return code
		}
		traceCLI(rest, code, started)
		return code
	}
	if global.Help {
		if err := writeHelp(stdout, global); err != nil {
			code := writeError(stderr, global, err)
			traceCLI(rest, code, started)
			return code
		}
		traceCLI(rest, 0, started)
		return 0
	}
	if global.Format == "" {
		global.Format = formatText
	}
	ws := factile.NewWorkspace(factile.WorkspaceOptions{Workspace: global.Workspace, OKFBundle: global.OKFBundle})
	if len(rest) == 0 || strings.HasPrefix(rest[0], "/") {
		_ = ws.Remember()
	} else if !hasHelp(rest) {
		switch rest[0] {
		case "status", "ui", "link", "read", "list", "stat":
			_ = ws.Remember()
		}
	}
	if len(rest) == 0 {
		result, err := ws.Summary(ctx)
		if err != nil {
			code := writeError(stderr, global, err)
			if !global.structuredOutput() && !global.Quiet && factile.ErrorCode(factile.NormalizeError(err)) == factile.ErrNoActiveWorkspace {
				fmt.Fprintln(stderr, "For Codex onboarding, run factile setup codex. Agents can start with factile setup --help.")
			}
			traceCLI(rest, code, started)
			return code
		}
		code, err := writeSummaryResult(stdout, global, result)
		if err != nil {
			code = writeError(stderr, global, err)
			traceCLI(rest, code, started)
			return code
		}
		writeSkillWarnings(stderr, global, rest)
		traceCLI(rest, code, started)
		return code
	}
	code, err := runCommand(ctx, ws, rest, global, stdin, stdout, stderr)
	if err != nil {
		code = writeError(stderr, global, err)
		traceCLI(rest, code, started)
		return code
	}
	if code == 0 {
		writeSkillWarnings(stderr, global, rest)
	}
	traceCLI(rest, code, started)
	return code
}

func runCommand(ctx context.Context, ws *factile.LocalWorkspace, args []string, global globals, stdin io.Reader, stdout io.Writer, stderr io.Writer) (int, error) {
	if global.OKFBundle != "" && !strings.HasPrefix(args[0], "/") {
		switch args[0] {
		case "list", "read", "stat", "search", "graph", "context", "validate", "mcp":
		default:
			return 2, factile.NewError(factile.ErrUnsupportedCommand, "--okf-bundle supports read-only knowledge commands and MCP")
		}
	}
	if len(args) == 2 && args[1] == "help" {
		args = append([]string{}, args...)
		args[1] = "--help"
	}
	if isPathShortcut(args) {
		return runPathShortcut(ctx, ws, args[0], global, stdout)
	}
	switch args[0] {
	case "help":
		if len(args) == 1 || len(args) == 2 && isHelpArg(args[1]) {
			return 0, writeHelp(stdout, global)
		}
		return runCommand(ctx, ws, append(append([]string{}, args[1:]...), "--help"), global, stdin, stdout, stderr)
	case "--help", "-h":
		return 0, writeHelp(stdout, global)
	case "update":
		const help = "factile update [--json]\nUpdate the installed Factile CLI to the latest published stable release."
		if hasHelp(args) {
			return showUsage(stdout, help)
		}
		if len(args) != 1 {
			return usage(global, stdout, help)
		}
		if os.Getenv("FACTILE_NPM_LAUNCHER") == "1" {
			// The npm launcher takes over after the native executable exits.
			return 80, nil
		}
		result, err := selfupdate.Run(ctx, version.Current().Version)
		if err != nil {
			return 1, factile.NewError("update_failed", "update Factile: "+err.Error())
		}
		if global.structuredOutput() {
			return writeResult(stdout, global, result)
		}
		if !global.Quiet {
			if result.Updated {
				_, err = fmt.Fprintf(stdout, "Updated Factile from %s to %s.\n", result.Installed, result.Target)
			} else {
				_, err = fmt.Fprintf(stdout, "Factile %s is up to date (latest release %s).\n", result.Installed, result.Target)
			}
		}
		return 0, err
	case "version":
		if hasHelp(args) {
			return showUsage(stdout, "factile version")
		}
		if len(args) != 1 {
			return usage(global, stdout, "factile version")
		}
		return writeVersionResult(stdout, global)
	case "status":
		if hasHelp(args) {
			return showUsage(stdout, "factile status\nInspect local changes, revision checks and selected sources. Project access does not establish freshness or coverage for a task.\nWhen Cloud is unavailable, project_check.scope is local and required access is unknown.")
		}
		if len(args) != 1 {
			return usage(global, stdout, "factile status")
		}
		result, err := ws.Summary(ctx)
		if err != nil {
			return 0, err
		}
		return writeSummaryResult(stdout, global, result)
	case "link":
		return runLink(ctx, ws, args, global, stdout)
	case "open":
		return runOpen(ctx, ws, args, global, stdout)
	case "setup":
		return runSetup(ctx, args, global, stdin, stdout, stderr)
	case "catalog":
		return runCatalog(ctx, args, global, stdout)
	case "project":
		return runProjectSetup(ctx, args, global, stdin, stdout)
	case "connect":
		return runConnect(ctx, args, global, stdout, stderr)
	case "propose":
		return runPropose(ctx, ws, args, global, stdin, stdout)
	case "init":
		return runInit(ctx, args, global, stdin, stdout)
	case "migrate":
		return migrateOKF(ctx, args, global, stdout)
	case "list":
		if hasHelp(args) {
			return showUsage(stdout, "factile list [path] [--brief] [--view <id>]")
		}
		fs := flag.NewFlagSet("list", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		brief := fs.Bool("brief", false, "")
		view := fs.String("view", "", "")
		ordered, orderErr := reorderFlags(args[1:], map[string]bool{"--brief": false, "--view": true})
		if orderErr != nil {
			return 2, orderErr
		}
		if err := fs.Parse(ordered); err != nil {
			return 2, err
		}
		if fs.NArg() > 1 {
			return usage(global, stdout, "factile list [path] [--brief] [--view <id>]")
		}
		path := "/"
		if fs.NArg() == 1 {
			path = fs.Arg(0)
		}
		target, err := readerTarget(ctx, ws, path, global)
		if err != nil {
			return 0, err
		}
		defer target.Close()
		result, err := target.Workspace.List(ctx, target.Path, factile.ListOptions{Brief: *brief, View: *view})
		if err != nil {
			return 0, err
		}
		return writeListResult(stdout, global, result)
	case "stat":
		if hasHelp(args) {
			return showUsage(stdout, "factile stat <path>")
		}
		if len(args) != 2 {
			return usage(global, stdout, "factile stat <path>")
		}
		target, err := readerTarget(ctx, ws, args[1], global)
		if err != nil {
			return 0, err
		}
		defer target.Close()
		result, err := target.Workspace.Stat(ctx, target.Path, factile.StatOptions{})
		if err != nil {
			return 0, err
		}
		return writeStatResult(stdout, global, result)
	case "read":
		if hasHelp(args) {
			return showUsage(stdout, "factile read <document-path> [--include-review] [--evaluated-at <datetime>]")
		}
		fs := flag.NewFlagSet("read", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		include := fs.Bool("include-review", false, "")
		at := fs.String("evaluated-at", "", "")
		ordered, err := reorderFlags(args[1:], map[string]bool{"--include-review": false, "--evaluated-at": true})
		if err != nil {
			return 2, err
		}
		if err := fs.Parse(ordered); err != nil {
			return 2, err
		}
		if fs.NArg() != 1 {
			return usage(global, stdout, "factile read <document-path>")
		}
		target, err := readerTarget(ctx, ws, fs.Arg(0), global)
		if err != nil {
			return 0, err
		}
		defer target.Close()
		result, err := target.Workspace.Read(ctx, target.Path, factile.ReadOptions{IncludeReview: *include, EvaluatedAt: *at})
		if err != nil {
			return 0, err
		}
		return writeReadResult(stdout, global, result)
	case "search":
		if hasHelp(args) {
			return showUsage(stdout, "factile search <path> <query> [--view <id>] [--include-review] [--evaluated-at <datetime>] [--status <draft|stable|deprecated>] [--review-tier <tier>] [--stale <true|false>] [--changed-since-review <true|false>]")
		}
		fs := flag.NewFlagSet("search", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		view := fs.String("view", "", "")
		include := fs.Bool("include-review", false, "")
		at := fs.String("evaluated-at", "", "")
		status := fs.String("status", "", "")
		tier := fs.String("review-tier", "", "")
		stale := fs.String("stale", "", "")
		changed := fs.String("changed-since-review", "", "")
		ordered, orderErr := reorderFlags(args[1:], map[string]bool{"--view": true, "--include-review": false, "--evaluated-at": true, "--status": true, "--review-tier": true, "--stale": true, "--changed-since-review": true})
		if orderErr != nil {
			return 2, orderErr
		}
		if err := fs.Parse(ordered); err != nil {
			return 2, err
		}
		if fs.NArg() != 2 {
			return usage(global, stdout, "factile search <path> <query> [--view <id>] [--include-review] [--evaluated-at <datetime>] [--status <draft|stable|deprecated>] [--review-tier <tier>] [--stale <true|false>] [--changed-since-review <true|false>]")
		}
		staleFilter, err := optionalReviewBool(*stale)
		if err != nil {
			return 2, err
		}
		changedFilter, err := optionalReviewBool(*changed)
		if err != nil {
			return 2, err
		}
		result, err := ws.Search(ctx, fs.Arg(0), fs.Arg(1), factile.SearchOptions{View: *view, IncludeReview: *include, EvaluatedAt: *at, Status: *status, ReviewTier: *tier, Stale: staleFilter, ChangedSinceReview: changedFilter})
		if err != nil {
			return 0, err
		}
		return writeSearchResult(stdout, global, result)
	case "context":
		return runContext(ctx, ws, args, global, stdout)
	case "graph":
		return runGraph(ctx, ws, args, global, stdout)
	case "validate":
		if hasHelp(args) {
			return showUsage(stdout, "factile validate <path> [--view <id>]\nValidate base OKF and optional bundle-local Concept Schema v1 profiles.\nChecks frontmatter only; unknown types remain unprofiled. Writes do not enforce profiles.\nJSON separates okf and concept_schemas, with scope and field diagnostics.\nFor connected workspaces, check project_check.scope. A valid local or partial result does not validate the whole project.\nExit 3 reports validation failures; resource limits abort the operation.")
		}
		fs := flag.NewFlagSet("validate", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		view := fs.String("view", "", "")
		ordered, orderErr := reorderFlags(args[1:], map[string]bool{"--view": true})
		if orderErr != nil {
			return 2, orderErr
		}
		if err := fs.Parse(ordered); err != nil {
			return 2, err
		}
		if fs.NArg() != 1 {
			return usage(global, stdout, "factile validate <path> [--view <id>]")
		}
		result, err := ws.Validate(ctx, fs.Arg(0), factile.ValidateOptions{View: *view})
		if err != nil {
			return 0, err
		}
		if _, err := writeValidationResult(stdout, global, result); err != nil {
			return 1, err
		}
		if !result.Valid {
			return 3, nil
		}
		return 0, nil
	case "ui":
		return runUI(ctx, ws, args, global, stdout)
	case "mkdir":
		return runMkdir(ctx, ws, args, global, stdout)
	case "create":
		return runCreate(ctx, ws, args, global, stdin, stdout)
	case "adopt":
		return runAdopt(ws, args, global, stdout)
	case "history":
		return runHistory(ctx, ws, args, global, stdout)
	case "write":
		return runWrite(ctx, ws, args, global, stdin, stdout)
	case "patch":
		return runPatch(ctx, ws, args, global, stdin, stdout)
	case "rename":
		return runRename(ctx, ws, args, global, stdout)
	case "delete":
		return runDelete(ctx, ws, args, global, stdout)
	case "review":
		return runReview(ctx, ws, args, global, stdout)
	case "deprecate":
		return runDeprecate(ctx, ws, args, global, stdout)
	case "mount":
		return runMount(ctx, ws, args, global, stdout)
	case "unmount":
		return runUnmount(ctx, ws, args, global, stdout)
	case "mounts":
		return runMounts(ctx, ws, args, global, stdout)
	case "refresh":
		return runRefresh(ctx, ws, args, global, stdout)
	case "bundle":
		return runBundle(ctx, ws, args[1:], global, stdout)
	case "view":
		return runView(ctx, ws, args[1:], global, stdout)
	case "auth":
		return runAuth(ctx, args[1:], global, stdout, stderr)
	case "material":
		return runMaterial(ctx, ws, args[1:], global, stdin, stdout)
	case "publish":
		return runPublish(ctx, args, global, stdout)
	case "skill":
		return runSkill(ctx, args[1:], global, stdout)
	case "mcp":
		return runMCP(ctx, global, args[1:], stdin, stdout)
	default:
		return 0, factile.NewError(factile.ErrUnsupportedCommand, "Unsupported command: "+args[0])
	}
}

func isPathShortcut(args []string) bool {
	return len(args) == 1 && strings.HasPrefix(args[0], "/")
}

func runPathShortcut(ctx context.Context, ws factile.Workspace, path string, global globals, stdout io.Writer) (int, error) {
	readResult, err := ws.Read(ctx, path, factile.ReadOptions{})
	if err == nil {
		return writeReadResult(stdout, global, readResult)
	}
	if factile.ErrorCode(err) != factile.ErrConceptNotFound {
		return 0, err
	}
	listResult, listErr := ws.List(ctx, path, factile.ListOptions{})
	if listErr != nil {
		return 0, listErr
	}
	return writeListResult(stdout, global, listResult)
}

type initCommandIO struct {
	stdin       io.Reader
	stdout      io.Writer
	interactive bool
}

func runInit(ctx context.Context, args []string, global globals, stdin io.Reader, stdout io.Writer) (int, error) {
	return runInitWithIO(ctx, args, global, initCommandIO{
		stdin:       stdin,
		stdout:      stdout,
		interactive: initTerminal(stdin, stdout),
	})
}

func runInitWithIO(ctx context.Context, args []string, global globals, commandIO initCommandIO) (int, error) {
	const usageText = `factile init [--workspace <directory>] [--root <directory>] [--name <name>] [--title <title>] [--description <text>] [--agent auto|codex|none] [--yes]

Set up or reconcile a Factile workspace.

Without --workspace, init uses the nearest workspace in the current directory
or its parents; if none exists, it creates one in the current directory.
--workspace <directory> targets exactly that existing directory, creating a
workspace there if needed without searching its parents.
--root <directory> selects the bundle directory relative to the selected
workspace. It does not choose the workspace itself.

From inside a subrepo, create its own workspace with documentation in docs/:
  factile --workspace . init --root docs

To select another existing directory explicitly:
  factile --workspace ./subrepo init --root docs

Add --assign-id to give an existing bundle a permanent reference ID.
Add --yes to accept defaults without prompting. Global options may appear
before or after the command.`
	if hasHelp(args) {
		return showUsage(commandIO.stdout, usageText)
	}
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	agent := fs.String("agent", bootstrap.AgentAuto, "")
	root := fs.String("root", "", "")
	name := fs.String("name", "", "")
	title := fs.String("title", "", "")
	description := fs.String("description", "", "")
	assignID := fs.Bool("assign-id", false, "")
	yes := fs.Bool("yes", false, "")
	ordered, orderErr := reorderFlags(args[1:], map[string]bool{"--assign-id": false, "--agent": true, "--root": true, "--name": true, "--title": true, "--description": true, "--yes": false})
	if orderErr != nil {
		return 0, factile.NewError(factile.ErrInvalidPath, orderErr.Error())
	}
	if err := fs.Parse(ordered); err != nil {
		return 0, factile.NewError(factile.ErrInvalidPath, err.Error())
	}
	if fs.NArg() != 0 {
		return usage(global, commandIO.stdout, usageText)
	}
	explicit := map[string]bool{}
	fs.Visit(func(item *flag.Flag) {
		explicit[item.Name] = true
	})
	opts := bootstrap.Options{
		AssignID:            *assignID,
		Workspace:           global.Workspace,
		Root:                *root,
		RootExplicit:        explicit["root"],
		Name:                *name,
		NameExplicit:        explicit["name"],
		Title:               *title,
		TitleExplicit:       explicit["title"],
		Description:         *description,
		DescriptionExplicit: explicit["description"],
		Agent:               *agent,
	}
	plan, err := bootstrap.Prepare(opts)
	if err != nil {
		return 0, err
	}
	complete := explicit["root"] && explicit["name"] && explicit["title"] && explicit["description"] && explicit["agent"]
	shouldPrompt := commandIO.interactive && !*yes && !global.structuredOutput() && !complete
	if shouldPrompt && plan.NewWorkspace {
		var proceed bool
		opts, plan, proceed, err = promptNewInit(commandIO, opts, plan, explicit)
		if err != nil {
			return 1, err
		}
		if !proceed {
			return cancelInit(commandIO.stdout)
		}
	} else if shouldPrompt && opts.RootExplicit && plan.RootChanged {
		if err := writeInitPlan(commandIO.stdout, plan); err != nil {
			return 1, err
		}
		proceed, answered, err := promptConfirmation(bufio.NewReader(commandIO.stdin), commandIO.stdout, "Change the workspace root bundle?", false)
		if err != nil {
			return 1, err
		}
		if !answered || !proceed {
			return cancelInit(commandIO.stdout)
		}
	}
	result, err := bootstrap.Apply(ctx, plan)
	if err != nil {
		return 0, err
	}
	var code int
	if !global.structuredOutput() {
		code, err = writeInitResult(commandIO.stdout, global, result)
	} else {
		code, err = writeResult(commandIO.stdout, global, result)
	}
	if err != nil {
		return code, err
	}
	_ = factile.NewWorkspace(factile.WorkspaceOptions{Workspace: global.Workspace}).Remember()
	if !result.Health.OK {
		return 3, nil
	}
	return code, nil
}

func promptNewInit(commandIO initCommandIO, opts bootstrap.Options, plan bootstrap.InitPlan, explicit map[string]bool) (bootstrap.Options, bootstrap.InitPlan, bool, error) {
	if _, err := fmt.Fprintln(commandIO.stdout, "Configure Factile workspace\n\nPress Enter to accept each default."); err != nil {
		return opts, plan, false, err
	}
	reader := bufio.NewReader(commandIO.stdin)
	questions := []struct {
		explicit bool
		label    string
		value    func(bootstrap.InitPlan) string
		set      func(*bootstrap.Options, string)
	}{
		{
			explicit: explicit["root"],
			label:    "Root bundle directory",
			value:    func(plan bootstrap.InitPlan) string { return plan.RootBundlePath },
			set: func(opts *bootstrap.Options, value string) {
				opts.Root = value
				opts.RootExplicit = true
			},
		},
		{
			explicit: explicit["title"],
			label:    "Bundle title",
			value:    func(plan bootstrap.InitPlan) string { return plan.Bundle.Title },
			set: func(opts *bootstrap.Options, value string) {
				opts.Title = value
				opts.TitleExplicit = true
			},
		},
		{
			explicit: explicit["description"],
			label:    "Description",
			value:    func(plan bootstrap.InitPlan) string { return plan.Bundle.Description },
			set: func(opts *bootstrap.Options, value string) {
				opts.Description = value
				opts.DescriptionExplicit = true
			},
		},
	}
	for _, question := range questions {
		if question.explicit {
			continue
		}
		for {
			answer, answered, err := promptInitLine(reader, commandIO.stdout, question.label, question.value(plan))
			if err != nil {
				return opts, plan, false, err
			}
			if !answered {
				return opts, plan, false, nil
			}
			candidate := opts
			question.set(&candidate, answer)
			candidatePlan, err := bootstrap.Prepare(candidate)
			if err != nil {
				if _, writeErr := fmt.Fprintf(commandIO.stdout, "Invalid value: %s\n", err); writeErr != nil {
					return opts, plan, false, writeErr
				}
				continue
			}
			opts = candidate
			plan = candidatePlan
			break
		}
	}
	if err := writeInitPlan(commandIO.stdout, plan); err != nil {
		return opts, plan, false, err
	}
	proceed, answered, err := promptConfirmation(reader, commandIO.stdout, "Initialize this workspace?", true)
	if err != nil {
		return opts, plan, false, err
	}
	return opts, plan, answered && proceed, nil
}

func promptInitLine(reader *bufio.Reader, stdout io.Writer, label, defaultValue string) (string, bool, error) {
	if _, err := fmt.Fprintf(stdout, "%s [%s]: ", label, defaultValue); err != nil {
		return "", false, err
	}
	line, err := reader.ReadString('\n')
	if err != nil && err != io.EOF {
		return "", false, err
	}
	if err == io.EOF && line == "" {
		return "", false, nil
	}
	value := strings.TrimSpace(line)
	if value == "" {
		value = defaultValue
	}
	return value, true, nil
}

func promptConfirmation(reader *bufio.Reader, stdout io.Writer, question string, defaultYes bool) (bool, bool, error) {
	suffix := "[y/N]"
	if defaultYes {
		suffix = "[Y/n]"
	}
	for {
		if _, err := fmt.Fprintf(stdout, "%s %s ", question, suffix); err != nil {
			return false, false, err
		}
		line, err := reader.ReadString('\n')
		if err != nil && err != io.EOF {
			return false, false, err
		}
		if err == io.EOF && line == "" {
			return false, false, nil
		}
		switch strings.ToLower(strings.TrimSpace(line)) {
		case "":
			return defaultYes, true, nil
		case "y", "yes":
			return true, true, nil
		case "n", "no":
			return false, true, nil
		default:
			if _, err := fmt.Fprintln(stdout, "Please answer yes or no."); err != nil {
				return false, false, err
			}
		}
	}
}

func writeInitPlan(stdout io.Writer, plan bootstrap.InitPlan) error {
	agent := "none detected"
	if plan.AgentSelection == bootstrap.AgentNone {
		agent = "skipped (--agent none)"
	} else if plan.Agent != nil {
		agent = "Codex " + plan.Agent.Mode + " mode"
		if plan.Agent.Profile != "" {
			agent += ", " + plan.Agent.Profile + " profile"
		}
		if plan.Agent.Detected {
			agent += " (detected)"
		}
	}
	if _, err := fmt.Fprintln(stdout, "\nPlan:"); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(stdout, "  Workspace:      %s\n  Root bundle:    %s\n  Bundle name:    %s\n  Title:          %s\n  Description:    %s\n  Agent guidance: %s\n\n", plan.WorkspacePath, plan.RootBundlePath, plan.Bundle.Name, plan.Bundle.Title, plan.Bundle.Description, agent); err != nil {
		return err
	}
	if plan.RootChanged {
		_, err := fmt.Fprintf(stdout, "  Root change:    %s -> %s\n\n", plan.PreviousRoot, plan.RootBundlePath)
		return err
	}
	return nil
}

func cancelInit(stdout io.Writer) (int, error) {
	_, err := fmt.Fprintln(stdout, "\nInitialization cancelled; no changes made.")
	return 0, err
}

func initTerminal(stdin io.Reader, stdout io.Writer) bool {
	in, ok := stdin.(*os.File)
	if !ok {
		return false
	}
	out, ok := stdout.(*os.File)
	if !ok {
		return false
	}
	return term.IsTerminal(in.Fd()) && term.IsTerminal(out.Fd())
}

func runUI(ctx context.Context, ws factile.Workspace, args []string, global globals, stdout io.Writer) (int, error) {
	if hasHelp(args) {
		return showUsage(stdout, "factile ui [--port <port>] [--no-open] [--dev-assets <url>] [--curator]")
	}
	fs := flag.NewFlagSet("ui", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	port := fs.Int("port", 0, "")
	noOpen := fs.Bool("no-open", false, "")
	devAssets := fs.String("dev-assets", "", "")
	curator := fs.Bool("curator", false, "")
	ordered, orderErr := reorderFlags(args[1:], map[string]bool{"--port": true, "--no-open": false, "--dev-assets": true, "--curator": false})
	if orderErr != nil {
		return 2, orderErr
	}
	if err := fs.Parse(ordered); err != nil {
		return 2, err
	}
	if fs.NArg() != 0 {
		return usage(global, stdout, "factile ui [--port <port>] [--no-open] [--dev-assets <url>] [--curator]")
	}
	if err := requireCLIWorkspace(global); err != nil {
		return 0, err
	}
	return serveReader(ctx, ws, uibridge.Options{Port: *port, DevAssets: *devAssets, Curator: *curator}, *noOpen, "", "", global, stdout)
}

func serveReader(ctx context.Context, ws factile.Workspace, opts uibridge.Options, noOpen bool, path, section string, global globals, stdout io.Writer) (int, error) {
	server, err := uibridge.Start(ws, opts)
	if err != nil {
		return 0, err
	}
	result := server.Result()
	if path != "" {
		result.URL = strings.TrimSuffix(result.URL, "/") + (&url.URL{Path: path, Fragment: section}).String()
	}
	if global.structuredOutput() {
		if _, err := printResult(stdout, global, result); err != nil {
			return 1, err
		}
	} else if !global.Quiet {
		_, _ = fmt.Fprintf(stdout, "Factile UI: %s\n", result.URL)
		_, _ = fmt.Fprintf(stdout, "Local API:  %s\n", result.API)
		if result.DevAssets != "" {
			_, _ = fmt.Fprintf(stdout, "Dev assets: %s\n", result.DevAssets)
		}
		if result.Mode == "curator" {
			_, _ = fmt.Fprintln(stdout, "Mode:       curator")
		} else {
			_, _ = fmt.Fprintln(stdout, "Mode:       reader")
		}
	}
	if !noOpen {
		_ = uibridge.OpenBrowser(result.URL)
	}
	if err := server.Serve(ctx); err != nil {
		return 0, err
	}
	return 0, nil
}

func runContext(ctx context.Context, ws factile.Workspace, args []string, global globals, stdout io.Writer) (int, error) {
	const syntax = "factile context <path> <query> [--max-tokens <n>] [--depth 0|1] [--view <id>] [--evaluated-at <datetime>] [--passages] [--current-only]"
	if hasHelp(args) {
		return showUsage(stdout, syntax)
	}
	fs := flag.NewFlagSet("context", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	maxTokens := fs.Int("max-tokens", 4000, "")
	depth := fs.Int("depth", 1, "")
	view := fs.String("view", "", "")
	at := fs.String("evaluated-at", "", "")
	passages := fs.Bool("passages", false, "")
	currentOnly := fs.Bool("current-only", false, "")
	ordered, orderErr := reorderFlags(args[1:], map[string]bool{"--max-tokens": true, "--depth": true, "--view": true, "--evaluated-at": true, "--passages": false, "--current-only": false})
	if orderErr != nil {
		return 2, orderErr
	}
	if err := fs.Parse(ordered); err != nil {
		return 2, err
	}
	if fs.NArg() != 2 {
		return usage(global, stdout, syntax)
	}
	result, err := ws.Context(ctx, fs.Arg(0), fs.Arg(1), factile.ContextOptions{MaxTokens: *maxTokens, Depth: *depth, View: *view, EvaluatedAt: *at, Passages: *passages, CurrentOnly: *currentOnly})
	if err != nil {
		return 0, err
	}
	return writeContextResult(stdout, global, result)
}

func runGraph(ctx context.Context, ws factile.Workspace, args []string, global globals, stdout io.Writer) (int, error) {
	if hasHelp(args) {
		return showUsage(stdout, "factile graph <path> [--depth 0|1] [--view <id>]")
	}
	fs := flag.NewFlagSet("graph", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	depth := fs.Int("depth", 1, "")
	view := fs.String("view", "", "")
	ordered, orderErr := reorderFlags(args[1:], map[string]bool{"--depth": true, "--view": true})
	if orderErr != nil {
		return 2, orderErr
	}
	if err := fs.Parse(ordered); err != nil {
		return 2, err
	}
	if fs.NArg() != 1 {
		return usage(global, stdout, "factile graph <path> [--depth 0|1] [--view <id>]")
	}
	result, err := ws.Graph(ctx, fs.Arg(0), factile.GraphOptions{Depth: *depth, View: *view})
	if err != nil {
		return 0, err
	}
	return writeGraphResult(stdout, global, result)
}

func runMkdir(ctx context.Context, ws factile.Workspace, args []string, global globals, stdout io.Writer) (int, error) {
	if hasHelp(args) {
		return showUsage(stdout, "factile mkdir <path> [--title <title>] [--log] [--overview] [--bundle]")
	}
	fs := flag.NewFlagSet("mkdir", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	title := fs.String("title", "", "")
	log := fs.Bool("log", false, "")
	overview := fs.Bool("overview", false, "")
	bundle := fs.Bool("bundle", false, "")
	ordered, orderErr := reorderFlags(args[1:], map[string]bool{"--title": true, "--log": false, "--overview": false, "--bundle": false})
	if orderErr != nil {
		return 2, orderErr
	}
	if err := fs.Parse(ordered); err != nil {
		return 2, err
	}
	if fs.NArg() != 1 {
		return usage(global, stdout, "factile mkdir <path> [--title <title>] [--log] [--overview] [--bundle]")
	}
	result, err := ws.Mkdir(ctx, fs.Arg(0), factile.MkdirOptions{Title: *title, Log: *log, Overview: *overview, Bundle: *bundle})
	if err != nil {
		return 0, err
	}
	return writeMkdirResult(stdout, global, result)
}

func readContent(filename string, stdin io.Reader) ([]byte, error) {
	if filename != "-" {
		return os.ReadFile(filename)
	}
	if stdin == nil {
		return nil, fmt.Errorf("standard input is unavailable")
	}
	return io.ReadAll(stdin)
}

func runCreate(ctx context.Context, ws factile.Workspace, args []string, global globals, stdin io.Reader, stdout io.Writer) (int, error) {
	if hasHelp(args) {
		return showUsage(stdout, createUsage)
	}
	fs := flag.NewFlagSet("create", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	typeValue := fs.String("type", "", "")
	title := fs.String("title", "", "")
	bodyFile := fs.String("body", "", "")
	templateID := fs.String("template", "", "")
	ordered, orderErr := reorderFlags(args[1:], map[string]bool{"--type": true, "--title": true, "--body": true, "--template": true})
	if orderErr != nil {
		return 2, orderErr
	}
	if err := fs.Parse(ordered); err != nil {
		return 2, err
	}
	if fs.NArg() != 1 || *title == "" {
		return usage(global, stdout, "factile create <document-path> --type <type> --title <title> --body <file|->")
	}
	input := factile.CreateConceptInput{Type: *typeValue, Title: *title}
	if *templateID != "" {
		if *typeValue != "" || *bodyFile != "" {
			return 2, factile.NewError(factile.ErrInvalidPath, "--template supplies the type and body. Use it with --title.")
		}
		bundled, err := profile.BundledTemplate(*templateID)
		if err != nil {
			return 2, factile.NewError(factile.ErrInvalidPath, err.Error())
		}
		doc, err := okf.ParseConcept(*templateID, bundled)
		if err != nil {
			return 0, err
		}
		input.Type = okf.StringField(doc.Frontmatter, "type")
		input.Tags = okf.StringSliceField(doc.Frontmatter, "tags")
		input.Description = okf.StringField(doc.Frontmatter, "description")
		if strings.HasPrefix(input.Description, "<") && strings.HasSuffix(input.Description, ">") {
			input.Description = ""
		}
		placeholder := okf.StringField(doc.Frontmatter, "title")
		input.Markdown = strings.Replace(doc.Markdown, "# "+placeholder, "# "+strings.Join(strings.Fields(input.Title), " "), 1)
	} else {
		if *typeValue == "" || *bodyFile == "" {
			return usage(global, stdout, "factile create <document-path> --type <type> --title <title> --body <file|->")
		}
		body, err := readContent(*bodyFile, stdin)
		if err != nil {
			return 0, err
		}
		input.Markdown = string(body)
	}
	result, err := ws.Create(ctx, fs.Arg(0), input)
	if err != nil {
		return 0, err
	}
	return writeConceptConfirmation(stdout, global, "Created", result)
}

func runWrite(ctx context.Context, ws factile.Workspace, args []string, global globals, stdin io.Reader, stdout io.Writer) (int, error) {
	if hasHelp(args) {
		return showUsage(stdout, writeUsage)
	}
	fs := flag.NewFlagSet("write", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	rev := fs.String("rev", "", "")
	bodyFile := fs.String("body", "", "")
	ordered, orderErr := reorderFlags(args[1:], map[string]bool{"--rev": true, "--body": true})
	if orderErr != nil {
		return 2, orderErr
	}
	if err := fs.Parse(ordered); err != nil {
		return 2, err
	}
	if fs.NArg() != 1 || *bodyFile == "" {
		return usage(global, stdout, "factile write <document-path> --rev <rev> --body <file|->")
	}
	body, err := readContent(*bodyFile, stdin)
	if err != nil {
		return 0, err
	}
	result, err := ws.Write(ctx, fs.Arg(0), factile.WriteConceptInput{ExpectedRevision: *rev, Markdown: string(body)})
	if err != nil {
		return 0, err
	}
	return writeConceptConfirmation(stdout, global, "Wrote", result)
}

const createUsage = `factile create <document-path> --type <type> --title <title> --body <file|->
factile create <document-path> --template <id> --title <title>
Create a new typed OKF document. --body supplies Markdown, without frontmatter;
use - for stdin. --template uses a bundled software profile template.
Existing paths are rejected.
Example: printf '# Note\n' | factile create /note --type Note --title Note --body - --json`

const writeUsage = `factile write <document-path> --rev <rev> --body <file|->
Replace the whole Markdown body and preserve frontmatter. Use patch for smaller edits.
--body - reads stdin; an empty body clears the body. --rev must come from a read
or the preceding successful mutation. Plain index/log documents are supported.
Example: factile write /note --rev <observed-revision> --body ./body.md --json`

const renameUsage = `factile rename <old-path> <new-path> --rev <rev>
factile rename <old-path> <new-path> --preview [--keep-old]
factile rename <old-path> <new-path> --apply-plan <plan> [--keep-old]
Preview and apply a move with link repairs. Use --keep-old in both commands
to retain a deprecated concept at the old path in an OKF 0.3 bundle.`

const deleteUsage = `factile delete <document-path> --rev <rev>
Delete one document using its observed revision. Use deprecate to retain the
document with a transition notice.`

const deprecateUsage = `factile deprecate <document-path> --rev <rev> --reason <text> [--replacement <path>]
Set status: deprecated and append the reason to a Deprecation section.
Use --replacement to point to another concept in the same OKF 0.3 bundle.
Use the revision from a read or the preceding successful mutation.`

const patchUsage = `factile patch <document-path> --rev <rev> [patch options]
Apply ordered edits atomically to one document; preserve unrelated bytes.

Edit flags (repeatable, applied in command-line order):
  --replace-text <old> <new>       Replace exactly one body-text match; '' deletes it
  --set <key=value>               Set one frontmatter value
  --delete-key <key>              Remove one frontmatter entry
  --replace-section <heading> <file|->  Replace a section body and nested sections
  --append-section <heading> <file|->   Append to a section, creating it if missing
  --replace-body <file|->         Replace the whole Markdown body
  --input <file|->                JSON patch object, instead of edit flags

Output: --brief returns path, revision, changed, summary, and validation.
        --diff adds a unified diff. Use --json for agent-readable results.
At most one patch content operand may be -. Use --input - for multiple inline edits.

Use an observed --rev from read or the preceding mutation. Text matches must be
unique; section matching ignores fenced code and rejects duplicate headings.
Any failure leaves the document unchanged. Receipts validate document frontmatter,
not Markdown syntax or bundle links. Plain index/log documents are supported.

One edit:
  factile read /guide --json
  factile patch /guide --rev <observed-revision> --replace-text 'An old sentence.' 'A new sentence.' --brief --json

Batch several edits to that document:
  factile patch /guide --rev <observed-revision> --input - --brief --json <<'JSON'
{"operations":[{"op":"replace_text","old":"An old sentence.","new":"A new sentence."},{"op":"set","key":"status","value":"stable"}]}
JSON
JSON operations: replace_text (old/new), set (key/value), delete_key (key),
replace_section or append_section (heading/markdown), replace_body (markdown).
JSON also accepts expected_revision, brief, diff, and the legacy set, delete_keys,
replace_sections, append_sections, replace_body fields. Legacy fields run first
in that order; section maps use sorted headings. A JSON revision must agree with --rev.
Batching covers one document; edit each document with its own revision.`

func runPatch(ctx context.Context, ws factile.Workspace, args []string, global globals, stdin io.Reader, stdout io.Writer) (int, error) {
	if hasHelp(args) {
		return showUsage(stdout, patchUsage)
	}
	if len(args) < 2 {
		return usage(global, stdout, patchUsage)
	}
	input := factile.PatchConceptInput{}
	type contentOperand struct {
		operation int
		filename  string
	}
	var content []contentOperand
	inputFile := ""
	stdinOperands := 0
	for i := 2; i < len(args); i++ {
		option := args[i]
		count := 1
		switch option {
		case "--brief":
			input.Brief = true
			continue
		case "--diff":
			input.Diff = true
			continue
		case "--replace-text", "--replace-section", "--append-section":
			count = 2
		case "--rev", "--set", "--delete-key", "--replace-body", "--input":
		default:
			return 2, factile.NewError(factile.ErrInvalidPatch, fmt.Sprintf("unknown patch option: %s", option))
		}
		if i+count >= len(args) {
			return 2, factile.NewError(factile.ErrInvalidPatch, fmt.Sprintf("%s requires %d value(s)", option, count))
		}
		value := args[i+1]
		switch option {
		case "--rev":
			input.ExpectedRevision = value
		case "--input":
			if inputFile != "" {
				return 2, factile.NewError(factile.ErrInvalidPatch, fmt.Sprintf("--input may appear only once"))
			}
			inputFile = value
			if value == "-" {
				stdinOperands++
			}
		case "--set":
			parts := strings.SplitN(value, "=", 2)
			if len(parts) != 2 || parts[0] == "" {
				return 2, factile.NewError(factile.ErrInvalidPatch, fmt.Sprintf("--set requires key=value"))
			}
			parsed, err := okf.ParseValue(parts[1])
			if err != nil {
				return 2, err
			}
			input.Operations = append(input.Operations, factile.PatchOperation{Op: "set", Key: parts[0], Value: parsed})
		case "--delete-key":
			input.Operations = append(input.Operations, factile.PatchOperation{Op: "delete_key", Key: value})
		case "--replace-text":
			input.Operations = append(input.Operations, factile.PatchOperation{Op: "replace_text", Old: value, New: args[i+2]})
		default:
			op := factile.PatchOperation{Op: strings.ReplaceAll(strings.TrimPrefix(option, "--"), "-", "_")}
			filename := value
			if count == 2 {
				op.Heading = value
				filename = args[i+2]
			}
			content = append(content, contentOperand{len(input.Operations), filename})
			input.Operations = append(input.Operations, op)
			if filename == "-" {
				stdinOperands++
			}
		}
		i += count
	}
	if stdinOperands > 1 {
		return usage(global, stdout, "At most one patch content operand may be -")
	}
	if inputFile != "" {
		if len(input.Operations) > 0 {
			return 2, factile.NewError(factile.ErrInvalidPatch, fmt.Sprintf("--input cannot be combined with edit flags"))
		}
		data, err := readContent(inputFile, stdin)
		if err != nil {
			return 0, err
		}
		var decoded *factile.PatchConceptInput
		decoder := json.NewDecoder(strings.NewReader(string(data)))
		decoder.UseNumber()
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&decoded); err != nil {
			return 2, factile.NewError(factile.ErrInvalidPatch, "Invalid patch input: "+err.Error())
		}
		if decoded == nil {
			return 2, factile.NewError(factile.ErrInvalidPatch, "Patch input must be a JSON object")
		}
		if err := decoder.Decode(new(any)); err != io.EOF {
			return 2, factile.NewError(factile.ErrInvalidPatch, "Patch input must contain one JSON object")
		}
		if input.ExpectedRevision != "" {
			if decoded.ExpectedRevision != "" && decoded.ExpectedRevision != input.ExpectedRevision {
				return 2, factile.NewError(factile.ErrInvalidPatch, fmt.Sprintf("--rev conflicts with input expected_revision"))
			}
			decoded.ExpectedRevision = input.ExpectedRevision
		}
		decoded.Brief = decoded.Brief || input.Brief
		decoded.Diff = decoded.Diff || input.Diff
		input = *decoded
	}
	for _, operand := range content {
		data, err := readContent(operand.filename, stdin)
		if err != nil {
			return 0, err
		}
		input.Operations[operand.operation].Markdown = string(data)
	}
	result, err := ws.Patch(ctx, args[1], input)
	if err != nil {
		return 0, err
	}
	if input.Brief {
		return writeResult(stdout, global, result.Receipt)
	}
	if input.Diff && !global.structuredOutput() {
		return writeResult(stdout, global, result)
	}
	return writeConceptConfirmation(stdout, global, "Patched", result)
}

func runRename(ctx context.Context, ws factile.Workspace, args []string, global globals, stdout io.Writer) (int, error) {
	if hasHelp(args) {
		return showUsage(stdout, renameUsage)
	}
	fs := flag.NewFlagSet("rename", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	rev := fs.String("rev", "", "")
	preview := fs.Bool("preview", false, "")
	applyPlan := fs.String("apply-plan", "", "")
	keepOld := fs.Bool("keep-old", false, "")
	ordered, orderErr := reorderFlags(args[1:], map[string]bool{"--rev": true, "--preview": false, "--apply-plan": true, "--keep-old": false})
	if orderErr != nil {
		return 2, orderErr
	}
	if err := fs.Parse(ordered); err != nil {
		return 2, err
	}
	if fs.NArg() != 2 {
		return usage(global, stdout, "factile rename <old-path> <new-path> --rev <rev>")
	}
	if *preview || *applyPlan != "" {
		if *rev != "" || (*preview && *applyPlan != "") {
			return usage(global, stdout, renameUsage)
		}
		return runMoveWithLinks(ws, fs.Arg(0), fs.Arg(1), *applyPlan, *keepOld, global, stdout)
	}
	if *keepOld {
		return usage(global, stdout, renameUsage)
	}
	result, err := ws.Rename(ctx, fs.Arg(0), fs.Arg(1), factile.RenameOptions{ExpectedRevision: *rev})
	if err != nil {
		return 0, err
	}
	return writeRenameResult(stdout, global, result)
}

func runDelete(ctx context.Context, ws factile.Workspace, args []string, global globals, stdout io.Writer) (int, error) {
	if hasHelp(args) {
		return showUsage(stdout, deleteUsage)
	}
	fs := flag.NewFlagSet("delete", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	rev := fs.String("rev", "", "")
	ordered, orderErr := reorderFlags(args[1:], map[string]bool{"--rev": true})
	if orderErr != nil {
		return 2, orderErr
	}
	if err := fs.Parse(ordered); err != nil {
		return 2, err
	}
	if fs.NArg() != 1 {
		return usage(global, stdout, "factile delete <document-path> --rev <rev>")
	}
	result, err := ws.Delete(ctx, fs.Arg(0), factile.DeleteOptions{ExpectedRevision: *rev})
	if err != nil {
		return 0, err
	}
	return writeDeleteResult(stdout, global, result)
}

func runDeprecate(ctx context.Context, ws factile.Workspace, args []string, global globals, stdout io.Writer) (int, error) {
	if hasHelp(args) {
		return showUsage(stdout, deprecateUsage)
	}
	fs := flag.NewFlagSet("deprecate", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	rev := fs.String("rev", "", "")
	reason := fs.String("reason", "", "")
	replacement := fs.String("replacement", "", "")
	ordered, orderErr := reorderFlags(args[1:], map[string]bool{"--rev": true, "--reason": true, "--replacement": true})
	if orderErr != nil {
		return 2, orderErr
	}
	if err := fs.Parse(ordered); err != nil {
		return 2, err
	}
	if fs.NArg() != 1 {
		return usage(global, stdout, "factile deprecate <document-path> --rev <rev> --reason <text>")
	}
	result, err := ws.Deprecate(ctx, fs.Arg(0), factile.DeprecateOptions{ExpectedRevision: *rev, Reason: *reason, Replacement: *replacement})
	if err != nil {
		return 0, err
	}
	return writeConceptConfirmation(stdout, global, "Deprecated", result)
}

func runMount(ctx context.Context, ws factile.Workspace, args []string, global globals, stdout io.Writer) (int, error) {
	if hasHelp(args) {
		return showUsage(stdout, "factile mount <source> <mount-path> [--ref <ref|channel> | --revision <revision>] [--writable] [--read-only] [--title <title>] [--description <text>]\n\nSupports local bundle directories, Git remotes, and hosted Factile sources (factile://<publisher>/<source>).\nHosted Factile and Git mounts are always read-only. For private Factile sources, run 'factile auth login' first. Private reads require online access checks, including pinned revisions.\nGit authentication uses your configured HTTPS credential helper or SSH key.")
	}
	fs := flag.NewFlagSet("mount", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	writable := fs.Bool("writable", false, "")
	readOnly := fs.Bool("read-only", false, "")
	title := fs.String("title", "", "")
	description := fs.String("description", "", "")
	ref := fs.String("ref", "", "")
	revision := fs.String("revision", "", "")
	ordered, orderErr := reorderFlags(args[1:], map[string]bool{"--writable": false, "--read-only": false, "--title": true, "--description": true, "--ref": true, "--revision": true})
	if orderErr != nil {
		return 2, orderErr
	}
	if err := fs.Parse(ordered); err != nil {
		return 2, err
	}
	if fs.NArg() != 2 {
		return usage(global, stdout, "factile mount <source> <mount-path> [--ref <ref|channel> | --revision <revision>] [--writable] [--read-only] [--title <title>] [--description <text>]")
	}
	if *writable && *readOnly {
		return 0, factile.NewError(factile.ErrValidationFailed, "--writable and --read-only cannot be combined")
	}
	refSet := false
	revisionSet := false
	fs.Visit(func(flag *flag.Flag) {
		switch flag.Name {
		case "ref":
			refSet = true
		case "revision":
			revisionSet = true
		}
	})
	if refSet && revisionSet {
		if strings.HasPrefix(fs.Arg(0), "factile://") {
			return 0, factile.NewError(factile.ErrInvalidSourceSelector, "--ref and --revision cannot be combined")
		}
		return 0, factile.NewError(factile.ErrValidationFailed, "--ref and --revision cannot be combined")
	}
	result, err := ws.Mount(ctx, fs.Arg(0), fs.Arg(1), factile.MountOptions{
		Writable:    *writable,
		Title:       *title,
		Description: *description,
		Ref:         *ref,
		Revision:    *revision,
		RefSet:      refSet,
		RevisionSet: revisionSet,
	})
	if err != nil {
		return 0, err
	}
	return writeMountResult(stdout, global, result)
}

func runRefresh(ctx context.Context, ws factile.Workspace, args []string, global globals, stdout io.Writer) (int, error) {
	if hasHelp(args) {
		return showUsage(stdout, "factile refresh <mount-path>\n\nRefresh a Git or hosted Factile source immediately, including after fixing credentials or network access.")
	}
	if len(args) != 2 {
		return usage(global, stdout, "factile refresh <mount-path>")
	}
	result, err := ws.Refresh(ctx, args[1])
	if err != nil {
		return 0, err
	}
	return writeRefreshResult(stdout, global, result)
}

func runUnmount(ctx context.Context, ws factile.Workspace, args []string, global globals, stdout io.Writer) (int, error) {
	if hasHelp(args) {
		return showUsage(stdout, "factile unmount <mount-path>")
	}
	if len(args) != 2 {
		return usage(global, stdout, "factile unmount <mount-path>")
	}
	result, err := ws.Unmount(ctx, args[1], factile.UnmountOptions{})
	if err != nil {
		return 0, err
	}
	return writeUnmountResult(stdout, global, result)
}

func runMounts(ctx context.Context, ws factile.Workspace, args []string, global globals, stdout io.Writer) (int, error) {
	if hasHelp(args) {
		return showUsage(stdout, "factile mounts")
	}
	if len(args) != 1 {
		return usage(global, stdout, "factile mounts")
	}
	result, err := ws.ListMounts(ctx)
	if err != nil {
		return 0, err
	}
	return writeMountList(stdout, global, result)
}

func runBundle(ctx context.Context, ws factile.Workspace, args []string, global globals, stdout io.Writer) (int, error) {
	if len(args) == 1 && isHelpArg(args[0]) {
		return showUsage(stdout, "factile bundle find|inspect")
	}
	if len(args) == 0 {
		return usage(global, stdout, "factile bundle find|inspect")
	}
	switch args[0] {
	case "inspect":
		if hasHelp(args) {
			return showUsage(stdout, "factile bundle inspect <directory|factile://publisher/source>")
		}
		if len(args) != 2 {
			return usage(global, stdout, "factile bundle inspect <directory|factile://publisher/source>")
		}
		result, err := ws.InspectBundle(ctx, args[1])
		if err != nil {
			return 0, err
		}
		return writeBundleInspect(stdout, global, result)
	case "find":
		if hasHelp(args) {
			return showUsage(stdout, "factile bundle find [path]")
		}
		start := "."
		if len(args) > 2 {
			return usage(global, stdout, "factile bundle find [path]")
		}
		if len(args) == 2 {
			start = args[1]
		}
		result, err := ws.FindBundles(ctx, start)
		if err != nil {
			return 0, err
		}
		return writeBundleFind(stdout, global, result)
	default:
		return 0, factile.NewError(factile.ErrUnsupportedCommand, "Unsupported bundle command: "+args[0])
	}
}

func runView(ctx context.Context, ws factile.Workspace, args []string, global globals, stdout io.Writer) (int, error) {
	if len(args) == 1 && isHelpArg(args[0]) {
		return showUsage(stdout, "factile view list|inspect|set|delete")
	}
	if len(args) == 0 {
		return usage(global, stdout, "factile view list|inspect|set|delete")
	}
	switch args[0] {
	case "list":
		if hasHelp(args) {
			return showUsage(stdout, "factile view list")
		}
		if len(args) != 1 {
			return usage(global, stdout, "factile view list")
		}
		result, err := ws.ListViews(ctx)
		if err != nil {
			return 0, err
		}
		return writeViewList(stdout, global, result)
	case "inspect":
		if hasHelp(args) {
			return showUsage(stdout, "factile view inspect <id>")
		}
		if len(args) != 2 {
			return usage(global, stdout, "factile view inspect <id>")
		}
		result, err := ws.InspectView(ctx, args[1])
		if err != nil {
			return 0, err
		}
		return writeView(stdout, global, result)
	case "set":
		if hasHelp(args) {
			return showUsage(stdout, "factile view set <id> --title <title> --path <path> [--description <text>]")
		}
		fs := flag.NewFlagSet("view set", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		title := fs.String("title", "", "")
		description := fs.String("description", "", "")
		status := fs.String("status", "", "")
		var paths stringListFlag
		fs.Var(&paths, "path", "")
		ordered, orderErr := reorderFlags(args[1:], map[string]bool{"--title": true, "--description": true, "--status": true, "--path": true})
		if orderErr != nil {
			return 2, orderErr
		}
		if err := fs.Parse(ordered); err != nil {
			return 2, err
		}
		if fs.NArg() != 1 || len(paths) == 0 {
			return usage(global, stdout, "factile view set <id> --title <title> --path <path> [--description <text>]")
		}
		result, err := ws.SetView(ctx, fs.Arg(0), factile.ViewInput{
			Title:       *title,
			Description: *description,
			Status:      *status,
			Paths:       []string(paths),
		})
		if err != nil {
			return 0, err
		}
		return writeView(stdout, global, result)
	case "delete":
		if hasHelp(args) {
			return showUsage(stdout, "factile view delete <id>")
		}
		if len(args) != 2 {
			return usage(global, stdout, "factile view delete <id>")
		}
		result, err := ws.DeleteView(ctx, args[1])
		if err != nil {
			return 0, err
		}
		return writeViewDelete(stdout, global, result)
	default:
		return 0, factile.NewError(factile.ErrUnsupportedCommand, "Unsupported view command: "+args[0])
	}
}

func runSkill(ctx context.Context, args []string, global globals, stdout io.Writer) (int, error) {
	if len(args) == 1 && isHelpArg(args[0]) {
		return showUsage(stdout, "factile skill list|inspect|install|uninstall|doctor")
	}
	if len(args) == 0 {
		return usage(global, stdout, "factile skill list|inspect|install|uninstall|doctor")
	}
	switch args[0] {
	case "list":
		if hasHelp(args) {
			return showUsage(stdout, "factile skill list")
		}
		if len(args) != 1 {
			return usage(global, stdout, "factile skill list")
		}
		return writeSkillList(stdout, global, skill.List())
	case "inspect":
		if hasHelp(args) {
			return showUsage(stdout, "factile skill inspect codex")
		}
		if len(args) != 2 {
			return usage(global, stdout, "factile skill inspect codex")
		}
		result, err := skill.Inspect(args[1])
		if err != nil {
			return 0, err
		}
		return writeSkillInspect(stdout, global, result)
	case "install":
		if hasHelp(args) {
			return showUsage(stdout, "factile skill install codex --scope repo|user [--mode reader|curator] [--profile software]")
		}
		fs := flag.NewFlagSet("skill install", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		scope := fs.String("scope", "repo", "")
		mode := fs.String("mode", "", "")
		profile := fs.String("profile", "", "")
		ordered, orderErr := reorderFlags(args[1:], map[string]bool{"--scope": true, "--mode": true, "--profile": true})
		if orderErr != nil {
			return 2, orderErr
		}
		if err := fs.Parse(ordered); err != nil {
			return 2, err
		}
		if fs.NArg() != 1 {
			return usage(global, stdout, "factile skill install codex --scope repo|user [--mode reader|curator] [--profile software]")
		}
		result, err := skill.Install(fs.Arg(0), skill.InstallOptions{Scope: *scope, WorkDir: global.Workspace, Mode: *mode, Profile: *profile})
		if err != nil {
			return 0, err
		}
		return writeSkillInstall(stdout, global, result)
	case "uninstall":
		if hasHelp(args) {
			return showUsage(stdout, "factile skill uninstall codex --scope repo|user")
		}
		fs := flag.NewFlagSet("skill uninstall", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		scope := fs.String("scope", "repo", "")
		ordered, orderErr := reorderFlags(args[1:], map[string]bool{"--scope": true})
		if orderErr != nil {
			return 2, orderErr
		}
		if err := fs.Parse(ordered); err != nil {
			return 2, err
		}
		if fs.NArg() != 1 {
			return usage(global, stdout, "factile skill uninstall codex --scope repo|user")
		}
		result, err := skill.Uninstall(fs.Arg(0), skill.InstallOptions{Scope: *scope, WorkDir: global.Workspace})
		if err != nil {
			return 0, err
		}
		return writeSkillUninstall(stdout, global, result)
	case "doctor":
		if hasHelp(args) {
			return showUsage(stdout, "factile skill doctor codex")
		}
		if len(args) != 2 {
			return usage(global, stdout, "factile skill doctor codex")
		}
		result, err := skill.Doctor(ctx, args[1], skill.DoctorOptions{WorkDir: global.Workspace})
		if err != nil {
			return 0, err
		}
		return writeSkillDoctor(stdout, global, result)
	default:
		return 0, factile.NewError(factile.ErrUnsupportedCommand, "Unsupported skill command: "+args[0])
	}
}

func runMCP(ctx context.Context, global globals, args []string, stdin io.Reader, stdout io.Writer) (int, error) {
	if len(args) == 0 || hasHelp(args) {
		return showUsage(stdout, "factile mcp serve --stdio [--read-only]")
	}
	if len(args) < 2 || args[0] != "serve" {
		return 0, factile.NewError(factile.ErrUnsupportedCommand, "Unsupported MCP command")
	}
	readOnly := global.OKFBundle != ""
	stdio := false
	for _, arg := range args[1:] {
		switch arg {
		case "--stdio":
			stdio = true
		case "--read-only":
			readOnly = true
		default:
			return 2, fmt.Errorf("unknown MCP option: %s", arg)
		}
	}
	if !stdio {
		return 2, fmt.Errorf("MCP serve requires --stdio")
	}
	if global.OKFBundle == "" {
		workspace, err := vfs.ResolveWorkspace(vfs.ResolveWorkspaceOptions{Workspace: global.Workspace})
		if err != nil {
			return 0, factile.NormalizeError(err)
		}
		project, err := vfs.LoadProject(workspace.WorkspaceDir)
		if err != nil {
			return 0, factile.NormalizeError(err)
		}
		if project != nil && !readOnly {
			// Preserve deliberate curator installs. Other connected sessions
			// have the same reader default as the generated configuration.
			install := skill.InspectRepoInstall(workspace.WorkspaceDir)
			readOnly = !(install.MCPCurrent && install.Mode == skill.ModeCurator)
		}
	}
	ws := factile.NewWorkspace(factile.WorkspaceOptions{Workspace: global.Workspace, OKFBundle: global.OKFBundle})
	return 0, mcpserver.Serve(ctx, ws, stdin, stdout, mcpserver.Options{ReadOnly: readOnly})
}

func requireCLIWorkspace(global globals) error {
	_, err := vfs.ResolveWorkspace(vfs.ResolveWorkspaceOptions{Workspace: global.Workspace})
	return factile.NormalizeError(err)
}

func parseGlobals(args []string) (globals, []string, error) {
	global := globals{Format: formatText, Color: clirender.ColorAuto}
	formatSet := false
	jsonSet := false
	command := invocationCommand(args)
	var legacyErr error
	var initRoot []string
	var rest []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "--okf-bundle":
			value, next, ok := optionValue(args, i)
			if !ok || value == "" {
				return global, nil, fmt.Errorf("--okf-bundle requires a directory")
			}
			i = next
			if global.OKFBundle != "" && global.OKFBundle != value {
				return global, nil, fmt.Errorf("--okf-bundle may select only one directory")
			}
			global.OKFBundle = value
		case "--workspace":
			value, next, ok := optionValue(args, i)
			if !ok {
				return global, nil, fmt.Errorf("--workspace requires a directory")
			}
			i = next
			if global.Workspace != "" && global.Workspace != value {
				return global, nil, fmt.Errorf("--workspace may select only one directory")
			}
			global.Workspace = value
		case "--root":
			if command == "init" {
				value, next, ok := optionValue(args, i)
				if !ok {
					return global, nil, fmt.Errorf("--root requires a directory")
				}
				i = next
				initRoot = append(initRoot, "--root", value)
				continue
			}
			if _, next, ok := optionValue(args, i); ok {
				i = next
			}
			if legacyErr == nil {
				legacyErr = factile.NewError(factile.ErrUnsupportedCommand, "--root is an init option; use --workspace <directory> to select an existing workspace for other commands.")
			}
		case "--mount-file":
			if _, next, ok := optionValue(args, i); ok {
				i = next
			}
			if legacyErr == nil {
				legacyErr = factile.NewError(factile.ErrUnsupportedCommand, "--mount-file is no longer supported; migrate entries to <name>.mount.toml descriptors in the workspace root bundle.")
			}
		case "--format":
			value, next, ok := optionValue(args, i)
			if !ok {
				return global, nil, fmt.Errorf("--format requires text or json")
			}
			i = next
			if value != formatText && value != formatJSON {
				return global, nil, fmt.Errorf("unsupported format: %s", value)
			}
			if jsonSet && value == formatText {
				return global, nil, fmt.Errorf("--json cannot be combined with --format text")
			}
			if formatSet && value != global.Format {
				return global, nil, fmt.Errorf("conflicting output formats: %s and %s", global.Format, value)
			}
			global.Format = value
			formatSet = true
		case "--json":
			if formatSet && global.Format == formatText {
				return global, nil, fmt.Errorf("--json cannot be combined with --format text")
			}
			global.Format = formatJSON
			jsonSet = true
		case "--color":
			value, next, ok := optionValue(args, i)
			if !ok {
				return global, nil, fmt.Errorf("--color requires auto, always, or never")
			}
			i = next
			color, err := clirender.ParseColorMode(value)
			if err != nil {
				return global, nil, err
			}
			global.Color = color
		case "--quiet":
			global.Quiet = true
		case "--version":
			global.Version = true
		case "--help", "-h":
			if len(args) == 1 {
				global.Help = true
			} else {
				rest = append(rest, arg)
			}
		default:
			rest = append(rest, arg)
		}
	}
	if legacyErr != nil {
		return global, rest, legacyErr
	}
	if global.Workspace != "" && global.OKFBundle != "" {
		return global, nil, fmt.Errorf("--okf-bundle cannot be combined with --workspace")
	}
	rest = append(rest, initRoot...)
	return global, rest, nil
}

func invocationCommand(args []string) string {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if isRecognizedOption(arg) {
			if optionNeedsValue(arg) && i+1 < len(args) && !isRecognizedOption(args[i+1]) {
				i++
			}
			continue
		}
		return arg
	}
	return ""
}

func isGlobalOption(arg string) bool {
	switch arg {
	case "--workspace", "--okf-bundle", "--format", "--json", "--color", "--quiet", "--version", "--help", "-h":
		return true
	default:
		return false
	}
}

func isInitOption(arg string) bool {
	switch arg {
	case "--root", "--name", "--title", "--description", "--agent", "--yes", "--assign-id":
		return true
	default:
		return false
	}
}

func isRecognizedOption(arg string) bool {
	return isGlobalOption(arg) || isInitOption(arg) || arg == "--mount-file"
}

func optionNeedsValue(arg string) bool {
	switch arg {
	case "--workspace", "--okf-bundle", "--format", "--color", "--root", "--name", "--title", "--description", "--agent", "--mount-file":
		return true
	default:
		return false
	}
}

func optionValue(args []string, index int) (string, int, bool) {
	next := index + 1
	if next >= len(args) || isRecognizedOption(args[next]) {
		return "", index, false
	}
	return args[next], next, true
}

func structuredErrorOutputRequested(args []string) bool {
	for i, arg := range args {
		if arg == "--json" || arg == "--format" && i+1 < len(args) && args[i+1] == formatJSON {
			return true
		}
	}
	return false
}

func usage(global globals, stdout io.Writer, text string) (int, error) {
	if global.structuredOutput() {
		return 2, factile.NewError(factile.ErrInvalidPath, text)
	}
	_, _ = fmt.Fprintln(stdout, text)
	return 2, nil
}

func showUsage(stdout io.Writer, text string) (int, error) {
	_, _ = fmt.Fprintln(stdout, text)
	return 0, nil
}

func hasHelp(args []string) bool {
	if len(args) == 2 && args[1] == "help" {
		return true
	}
	for _, arg := range args {
		if isHelpArg(arg) {
			return true
		}
	}
	return false
}

func isHelpArg(arg string) bool {
	return arg == "--help" || arg == "-h"
}

func reorderFlags(args []string, known map[string]bool) ([]string, error) {
	var flags []string
	var positionals []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if strings.HasPrefix(arg, "--") {
			needsValue, ok := known[arg]
			if !ok {
				return nil, fmt.Errorf("unknown option: %s", arg)
			}
			flags = append(flags, arg)
			if needsValue {
				i++
				if i >= len(args) || optionRecognizedBy(args[i], known) {
					return nil, fmt.Errorf("%s requires a value", arg)
				}
				flags = append(flags, args[i])
			}
			continue
		}
		positionals = append(positionals, arg)
	}
	return append(flags, positionals...), nil
}

func optionRecognizedBy(arg string, known map[string]bool) bool {
	_, ok := known[arg]
	return ok || isRecognizedOption(arg)
}

func writeResult(stdout io.Writer, global globals, value any) (int, error) {
	if _, err := printResult(stdout, global, value); err != nil {
		return 1, err
	}
	return 0, nil
}

func writeVersionResult(stdout io.Writer, global globals) (int, error) {
	info := version.Current()
	if global.structuredOutput() {
		return writeResult(stdout, global, info)
	}
	if global.Quiet {
		return 0, nil
	}
	if _, err := fmt.Fprintln(stdout, info.String()); err != nil {
		return 1, err
	}
	return 0, nil
}

func writeInitResult(stdout io.Writer, global globals, result bootstrap.Result) (int, error) {
	if global.structuredOutput() {
		return writeResult(stdout, global, result)
	}
	return writeRendered(stdout, global, func(renderer *clirender.Renderer) error {
		return renderer.RenderInit(stdout, result, initHandoffWorkspace(result))
	})
}

func initHandoffWorkspace(result bootstrap.Result) string {
	selected, err := vfs.ResolveWorkspace(vfs.ResolveWorkspaceOptions{Workspace: filepath.FromSlash(result.WorkspacePath)})
	if err != nil {
		return result.WorkspacePath
	}
	discovered, err := vfs.ResolveWorkspace(vfs.ResolveWorkspaceOptions{})
	if err != nil || discovered.WorkspaceDir != selected.WorkspaceDir {
		return result.WorkspacePath
	}
	return ""
}

func writeSummaryResult(stdout io.Writer, global globals, result factile.SummaryResult) (int, error) {
	if global.structuredOutput() {
		return writeResult(stdout, global, result)
	}
	return writeRendered(stdout, global, func(renderer *clirender.Renderer) error {
		return renderer.RenderSummary(stdout, result)
	})
}

func writeListResult(stdout io.Writer, global globals, result factile.ListResult) (int, error) {
	if global.structuredOutput() {
		return writeResult(stdout, global, result)
	}
	return writeRendered(stdout, global, func(renderer *clirender.Renderer) error {
		return renderer.RenderList(stdout, result)
	})
}

func writeStatResult(stdout io.Writer, global globals, result factile.StatResult) (int, error) {
	if global.structuredOutput() {
		return writeResult(stdout, global, result)
	}
	return writeRendered(stdout, global, func(renderer *clirender.Renderer) error {
		return renderer.RenderStat(stdout, result)
	})
}

func writeReadResult(stdout io.Writer, global globals, result factile.ConceptResult) (int, error) {
	if global.structuredOutput() {
		return writeResult(stdout, global, result)
	}
	return writeRendered(stdout, global, func(renderer *clirender.Renderer) error {
		return renderer.RenderRead(stdout, result)
	})
}

func writeSearchResult(stdout io.Writer, global globals, result factile.SearchResults) (int, error) {
	if global.structuredOutput() {
		return writeResult(stdout, global, result)
	}
	return writeRendered(stdout, global, func(renderer *clirender.Renderer) error {
		return renderer.RenderSearch(stdout, result)
	})
}

func writeContextResult(stdout io.Writer, global globals, result factile.ContextPack) (int, error) {
	if global.structuredOutput() {
		return writeResult(stdout, global, result)
	}
	return writeRendered(stdout, global, func(renderer *clirender.Renderer) error {
		return renderer.RenderContext(stdout, result)
	})
}

func writeGraphResult(stdout io.Writer, global globals, result factile.GraphResult) (int, error) {
	if global.structuredOutput() {
		return writeResult(stdout, global, result)
	}
	return writeRendered(stdout, global, func(renderer *clirender.Renderer) error {
		return renderer.RenderGraph(stdout, result)
	})
}

func writeValidationResult(stdout io.Writer, global globals, result factile.ValidationResult) (int, error) {
	if global.structuredOutput() {
		return printResult(stdout, global, result)
	}
	return writeRendered(stdout, global, func(renderer *clirender.Renderer) error {
		return renderer.RenderValidation(stdout, result)
	})
}

func writeConceptConfirmation(stdout io.Writer, global globals, verb string, result factile.ConceptResult) (int, error) {
	if global.structuredOutput() {
		return writeResult(stdout, global, result)
	}
	return writeRendered(stdout, global, func(renderer *clirender.Renderer) error {
		return renderer.RenderConceptConfirmation(stdout, verb, result)
	})
}

func writeMkdirResult(stdout io.Writer, global globals, result factile.DirectoryResult) (int, error) {
	if global.structuredOutput() {
		return writeResult(stdout, global, result)
	}
	return writeRendered(stdout, global, func(renderer *clirender.Renderer) error {
		return renderer.RenderMkdir(stdout, result)
	})
}

func writeRenameResult(stdout io.Writer, global globals, result factile.RenameResult) (int, error) {
	if global.structuredOutput() {
		return writeResult(stdout, global, result)
	}
	return writeRendered(stdout, global, func(renderer *clirender.Renderer) error {
		return renderer.RenderRename(stdout, result)
	})
}

func writeDeleteResult(stdout io.Writer, global globals, result factile.DeleteResult) (int, error) {
	if global.structuredOutput() {
		return writeResult(stdout, global, result)
	}
	return writeRendered(stdout, global, func(renderer *clirender.Renderer) error {
		return renderer.RenderDelete(stdout, result)
	})
}

func writeViewList(stdout io.Writer, global globals, result factile.ViewListResult) (int, error) {
	if global.structuredOutput() {
		return writeResult(stdout, global, result)
	}
	return writeRendered(stdout, global, func(renderer *clirender.Renderer) error {
		return renderer.RenderViewList(stdout, result)
	})
}

func writeView(stdout io.Writer, global globals, result factile.ViewResult) (int, error) {
	if global.structuredOutput() {
		return writeResult(stdout, global, result)
	}
	return writeRendered(stdout, global, func(renderer *clirender.Renderer) error {
		return renderer.RenderView(stdout, result)
	})
}

func writeViewDelete(stdout io.Writer, global globals, result factile.ViewDeleteResult) (int, error) {
	if global.structuredOutput() {
		return writeResult(stdout, global, result)
	}
	return writeRendered(stdout, global, func(renderer *clirender.Renderer) error {
		return renderer.RenderViewDelete(stdout, result)
	})
}

func writeMountResult(stdout io.Writer, global globals, result factile.MountResult) (int, error) {
	if global.structuredOutput() {
		return writeResult(stdout, global, result)
	}
	return writeRendered(stdout, global, func(renderer *clirender.Renderer) error {
		return renderer.RenderMount(stdout, result)
	})
}

func writeUnmountResult(stdout io.Writer, global globals, result factile.UnmountResult) (int, error) {
	if global.structuredOutput() {
		return writeResult(stdout, global, result)
	}
	return writeRendered(stdout, global, func(renderer *clirender.Renderer) error {
		return renderer.RenderUnmount(stdout, result)
	})
}

func writeMountList(stdout io.Writer, global globals, result factile.MountListResult) (int, error) {
	if global.structuredOutput() {
		return writeResult(stdout, global, result)
	}
	return writeRendered(stdout, global, func(renderer *clirender.Renderer) error {
		return renderer.RenderMountList(stdout, result)
	})
}

func writeRefreshResult(stdout io.Writer, global globals, result factile.RefreshResult) (int, error) {
	if global.structuredOutput() {
		return writeResult(stdout, global, result)
	}
	return writeRendered(stdout, global, func(renderer *clirender.Renderer) error {
		return renderer.RenderRefresh(stdout, result)
	})
}

func writeBundleInspect(stdout io.Writer, global globals, result factile.BundleInspectResult) (int, error) {
	if global.structuredOutput() {
		return writeResult(stdout, global, result)
	}
	return writeRendered(stdout, global, func(renderer *clirender.Renderer) error {
		return renderer.RenderBundleInspect(stdout, result)
	})
}

func writeBundleFind(stdout io.Writer, global globals, result factile.BundleFindResult) (int, error) {
	if global.structuredOutput() {
		return writeResult(stdout, global, result)
	}
	return writeRendered(stdout, global, func(renderer *clirender.Renderer) error {
		return renderer.RenderBundleFind(stdout, result)
	})
}

func writeSkillList(stdout io.Writer, global globals, result skill.ListResult) (int, error) {
	if global.structuredOutput() {
		return writeResult(stdout, global, result)
	}
	return writeRendered(stdout, global, func(renderer *clirender.Renderer) error {
		return renderer.RenderSkillList(stdout, result)
	})
}

func writeSkillInspect(stdout io.Writer, global globals, result skill.InspectResult) (int, error) {
	if global.structuredOutput() {
		return writeResult(stdout, global, result)
	}
	return writeRendered(stdout, global, func(renderer *clirender.Renderer) error {
		return renderer.RenderSkillInspect(stdout, result)
	})
}

func writeSkillInstall(stdout io.Writer, global globals, result skill.InstallResult) (int, error) {
	if global.structuredOutput() {
		return writeResult(stdout, global, result)
	}
	return writeRendered(stdout, global, func(renderer *clirender.Renderer) error {
		return renderer.RenderSkillInstall(stdout, result)
	})
}

func writeSkillUninstall(stdout io.Writer, global globals, result skill.UninstallResult) (int, error) {
	if global.structuredOutput() {
		return writeResult(stdout, global, result)
	}
	return writeRendered(stdout, global, func(renderer *clirender.Renderer) error {
		return renderer.RenderSkillUninstall(stdout, result)
	})
}

func writeSkillDoctor(stdout io.Writer, global globals, result skill.DoctorResult) (int, error) {
	if global.structuredOutput() {
		if _, err := printResult(stdout, global, result); err != nil {
			return 1, err
		}
		if !result.OK {
			return 1, nil
		}
		return 0, nil
	}
	code, err := writeRendered(stdout, global, func(renderer *clirender.Renderer) error {
		return renderer.RenderSkillDoctor(stdout, result)
	})
	if err != nil {
		return code, err
	}
	if !result.OK {
		return 1, nil
	}
	return code, nil
}

func writeRendered(stdout io.Writer, global globals, render func(*clirender.Renderer) error) (int, error) {
	if global.Quiet {
		return 0, nil
	}
	renderer, err := newRenderer(global, stdout)
	if err != nil {
		return 1, err
	}
	if err := render(renderer); err != nil {
		return 1, err
	}
	return 0, nil
}

func newRenderer(global globals, stdout io.Writer) (*clirender.Renderer, error) {
	return clirender.New(clirender.Options{
		ColorMode:        global.Color,
		StdoutIsTerminal: clirender.IsTerminal(stdout),
		Env: map[string]string{
			"NO_COLOR": os.Getenv("NO_COLOR"),
			"TERM":     os.Getenv("TERM"),
		},
	})
}

func printResult(stdout io.Writer, global globals, value any) (int, error) {
	if global.structuredOutput() {
		data, err := json.MarshalIndent(value, "", "  ")
		if err != nil {
			return 0, err
		}
		_, err = fmt.Fprintln(stdout, string(data))
		return 0, err
	}
	if global.Quiet {
		return 0, nil
	}
	switch v := value.(type) {
	case factile.ConceptResult:
		_, _ = fmt.Fprintln(stdout, v.Concept.Path)
	case factile.ListResult:
		if len(v.Cards) > 0 {
			for _, card := range v.Cards {
				if card.Title != "" {
					_, _ = fmt.Fprintf(stdout, "%s %s\n", card.Path, card.Title)
				} else {
					_, _ = fmt.Fprintln(stdout, card.Path)
				}
			}
		} else {
			data, _ := json.MarshalIndent(value, "", "  ")
			_, _ = fmt.Fprintln(stdout, string(data))
		}
	case factile.StatResult:
		if v.Card.Title != "" {
			_, _ = fmt.Fprintf(stdout, "%s %s\n", v.Card.Path, v.Card.Title)
		} else {
			_, _ = fmt.Fprintln(stdout, v.Card.Path)
		}
	case factile.SearchResults:
		for _, result := range v.Results {
			_, _ = fmt.Fprintf(stdout, "%.1f %s\n", result.Score, result.Concept.Path)
		}
	case factile.ValidationResult:
		if v.Valid {
			_, _ = fmt.Fprintln(stdout, "valid")
		} else {
			_, _ = fmt.Fprintln(stdout, "invalid")
		}
	default:
		data, _ := json.MarshalIndent(value, "", "  ")
		_, _ = fmt.Fprintln(stdout, string(data))
	}
	return 0, nil
}

func writeError(stderr io.Writer, global globals, err error) int {
	normalized := factile.NormalizeError(err)
	app, ok := normalized.(*factile.AppError)
	if !ok {
		app = factile.NewError("general_failure", normalized.Error())
	}
	if global.structuredOutput() {
		_ = json.NewEncoder(stderr).Encode(map[string]any{"error": app})
	} else {
		_, _ = fmt.Fprintln(stderr, app.Message)
		if migration, ok := app.Details["migration"].(string); ok && migration != "" {
			_, _ = fmt.Fprintln(stderr, "Migration: "+migration)
		}
	}
	return exitCode(app.Code)
}

func traceCLI(args []string, code int, started time.Time) {
	command, path, query := traceCLIArgs(args)
	if factile.IsReference(path) {
		path = ""
	}
	trace.Append(trace.Event{
		Surface:     "cli",
		Command:     command,
		Path:        path,
		Query:       query,
		ExitCode:    code,
		DurationMS:  time.Since(started).Milliseconds(),
		ResultCount: 0,
	})
}

func traceCLIArgs(args []string) (string, string, string) {
	if len(args) == 0 {
		return "help", "", ""
	}
	command := args[0]
	switch command {
	case "list":
		commandName := command
		for _, arg := range args[1:] {
			if arg == "--brief" {
				commandName = "list --brief"
				break
			}
		}
		for _, arg := range args[1:] {
			if !strings.HasPrefix(arg, "--") {
				return commandName, arg, ""
			}
		}
		return commandName, "/", ""
	case "read", "graph", "validate", "stat", "mkdir", "refresh":
		if len(args) > 1 {
			return command, args[1], ""
		}
	case "search", "context":
		if len(args) > 2 {
			return command, args[1], args[2]
		}
	case "bundle":
		if len(args) > 1 {
			command = "bundle " + args[1]
		}
		if len(args) > 2 {
			return command, args[len(args)-1], ""
		}
	case "auth":
		if len(args) > 1 {
			return "auth " + args[1], "", ""
		}
	case "skill":
		if len(args) > 1 {
			return "skill " + args[1], "", ""
		}
	case "mcp":
		if len(args) > 1 {
			return "mcp " + args[1], "", ""
		}
	}
	return command, "", ""
}

func exitCode(code string) int {
	switch code {
	case "invalid_request":
		return 2
	case "association_mismatch":
		return 3
	case "material_unavailable":
		return 4
	case "material_version_mismatch":
		return 5
	case "authentication_unavailable":
		return 6
	case factile.ErrInvalidPath, factile.ErrUnsupportedCommand, factile.ErrInvalidPatch:
		return 2
	case factile.ErrValidationFailed, factile.ErrOKFParse, "okf_validation_failed", "secret_detected", "unsafe_symlink", "unsafe_archive_path", "unsupported_artifact", "invalid_visibility_transition", "revision_not_ready":
		return 3
	case factile.ErrMountNotFound, factile.ErrNoActiveWorkspace, factile.ErrInvalidWorkspace, factile.ErrInvalidBundle, factile.ErrAmbiguousTarget, factile.ErrConceptNotFound, factile.ErrPathIsNotBundle, factile.ErrPathIsNotConcept, "publisher_not_found", "bundle_not_found", "revision_not_found":
		return 4
	case factile.ErrConceptAlreadyExist, factile.ErrPathAlreadyExists, factile.ErrRevisionRequired, factile.ErrRevisionMismatch, factile.ErrChannelMismatch, factile.ErrBundleLinkMismatch, factile.ErrSectionNotFound, factile.ErrSectionAmbiguous, factile.ErrTextNotFound, factile.ErrTextAmbiguous, "publisher_already_exists", "bundle_already_exists", "idempotency_key_conflict":
		return 5
	case factile.ErrSourceReadOnly, factile.ErrUnsafeSourcePath, factile.ErrUnsupportedSource, factile.ErrRemoteSourceUnavailable, factile.ErrRevisionNotAvailable, factile.ErrAuthRequired, factile.ErrPermissionDenied, factile.ErrEntitlementDenied, factile.ErrRateLimited, factile.ErrSourceNotFound, factile.ErrAmbiguousSource, factile.ErrInvalidSourceURI, factile.ErrInvalidSourceSelector, factile.ErrCacheMiss:
		return 6
	case factile.ErrPartialFailure:
		return 7
	case factile.ErrLockTimeout:
		return 8
	default:
		return 1
	}
}

func writeHelp(stdout io.Writer, global globals) error {
	renderer, err := newRenderer(global, stdout)
	if err != nil {
		return err
	}
	return renderer.RenderHelp(stdout)
}
