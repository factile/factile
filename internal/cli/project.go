package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	clirender "github.com/factile/factile/internal/cli/render"
	"github.com/factile/factile/pkg/bootstrap"
	"github.com/factile/factile/pkg/cloudauth"
	"github.com/factile/factile/pkg/factile"
	"github.com/factile/factile/pkg/remotesource"
	"github.com/factile/factile/pkg/skill"
	"github.com/factile/factile/pkg/vfs"
)

const connectUsage = `factile connect [organization/project] [--no-browser] [--json]

Connect a checkout, preserving existing setup. A new workspace gets local
docs and read-only Codex integration. Use your own Factile session or
FACTILE_SERVER and FACTILE_TOKEN. Use --no-browser only in a private terminal.

Share a reviewed factile.project.toml only if every repository reader may see
the project name and stable ID. Otherwise send the project link privately to
authorized teammates. Never share .factile/, caches, credentials or personal
settings.

From the reviewed checkout root with a binding, ask Codex
"Get me started with this project." Or, after approval, run
  factile --workspace . connect --quiet --json
Without a binding, preview with the confirmed ID on stdin, for example
{"project_id":"project_123"}. Use the trusted organization and project slugs.
  factile --workspace . project setup ORG/SLUG --input - --json
After approval, repeat with the same input and --apply <approval> using
the value returned in the preview.
If unsupported, obtain a reviewed binding or defer connection. A slug
alone cannot verify the intended project ID.

Protected reads check access online. For offline work, read independently
permitted local files directly or use --okf-bundle. Run factile status to
inspect revisions, pins and missing sources. In MCP, use factile_refresh
after a revision change and re-read affected evidence.`

const proposeUsage = `factile propose <document-path> --link <bundle-link-id> --rev <source-revision> --channel <name|@revision> --reason <text> --evidence <text> --body <file|-> [--json]

Submit the proposed Markdown body for review or get Git or publisher handoff
instructions. Run factile read <path> --json and use all three observed values.
  --link     concept.origin.bundle_link_id
  --rev      concept.origin.revision
  --channel  concept.origin.channel (use @revision for a direct revision link)
Re-read the document if the revision or destination changes.
The proposal leaves the local snapshot and the authoritative document unchanged.

factile propose --input <file|-> [--json]
Submit a policy-authorized contribution without prompting. Use status --json
for project.project.project_id, agent_proposals_enabled and project.sources.
Supply project_id, source_uri, expected_origin, bundle_link_id, expected_revision,
expected_channel, path (full workspace path), reason, evidence, impact, uncertainty,
trigger (instruction, decision, discovery, implementation or incident) and kind:
  correction    Include proposed_markdown. For creation include title and type.
                Optional related array: up to nine more changes under this link
                with path, proposed_markdown and, for creation, title and type.
  gap, contradiction, review    Investigation only. Omit all changes.
Use only evidence suitable for this audience. Follow sources only. A duplicate
or unchanged result creates no new work. Only a human can approve a correction.`

func runConnect(ctx context.Context, args []string, global globals, stdout, stderr io.Writer) (int, error) {
	if hasHelp(args) {
		return showUsage(stdout, connectUsage)
	}
	flags := flag.NewFlagSet("connect", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	noBrowser := flags.Bool("no-browser", false, "")
	ordered, err := reorderFlags(args[1:], map[string]bool{"--no-browser": false})
	if err != nil {
		return 2, factile.NewError(factile.ErrInvalidPath, err.Error())
	}
	if err := flags.Parse(ordered); err != nil || flags.NArg() > 1 {
		return usage(global, stdout, connectUsage)
	}
	name := flags.Arg(0)
	if flags.NArg() == 1 && !vfs.ValidProjectName(name) {
		return 2, factile.NewError(factile.ErrInvalidPath, "Expected organization/project.")
	}
	dir := global.Workspace
	if dir == "" {
		dir = "."
		// Only reconnect searches ancestors. A first connection must never
		// accidentally initialize or change an enclosing workspace.
		if _, statErr := os.Lstat(vfs.ProjectFilename); name == "" && os.IsNotExist(statErr) {
			if ws, err := vfs.ResolveWorkspace(vfs.ResolveWorkspaceOptions{}); err == nil {
				dir = ws.WorkspaceDir
			}
		}
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return 0, err
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return 0, err
	}
	ref, err := vfs.LoadProject(dir)
	if err != nil {
		return 0, err
	}
	if ref == nil {
		if name == "" {
			return 0, factile.NewError(factile.ErrInvalidWorkspace, "No factile.project.toml found. Check the checkout root. Use a reviewed binding or select by stable project ID. See factile project setup --help.")
		}
		ref = &vfs.ProjectReference{Name: name}
	} else if name != "" && ref.Name != name {
		return 0, factile.NewError(factile.ErrInvalidWorkspace, "Workspace is already connected to a different project. Check factile.project.toml.")
	}
	auth, err := newCloudAuthClient()
	if err != nil {
		return 0, err
	}
	remote := &remotesource.Client{Auth: auth}
	session, detail, err := remote.Project(ctx, *ref)
	if factile.ErrorCode(factile.NormalizeError(err)) == factile.ErrAuthRequired && strings.TrimSpace(os.Getenv("FACTILE_TOKEN")) == "" && !global.Quiet && (*noBrowser || clirender.IsTerminal(stderr)) {
		org, _, _ := strings.Cut(ref.Name, "/")
		if _, err = auth.Login(ctx, cloudauth.LoginOptions{Org: org}, loginPrompt(global, stdout, stderr, *noBrowser)); err != nil {
			return 0, err
		}
		session, detail, err = remote.Project(ctx, *ref)
	}
	if err != nil {
		return 0, err
	}
	result, agent, err := connectVerifiedProject(ctx, dir, session, detail)
	if err != nil {
		return 0, err
	}
	if global.structuredOutput() {
		return writeResult(stdout, global, struct {
			remotesource.ProjectDetail
			Agent string `json:"agent"`
		}{result, agent})
	}
	if !global.Quiet {
		fmt.Fprintf(stdout, "Connected %s (%s)\n", ref.Name, result.Project.ID)
		for _, src := range result.Sources {
			fmt.Fprintf(stdout, "  %s  %s  %s  %s  %s  %s\n", src.MountPath, src.SourceURI, src.Origin, src.Policy, src.Channel(), src.Revision)
		}
		for _, issue := range result.Issues {
			fmt.Fprintf(stdout, "Warning: %s\n", issue.Message)
		}
		if agent == "unconfigured" {
			fmt.Fprintln(stdout, "Preserved existing setup. Start a reader with factile mcp serve --stdio --read-only from this checkout.")
		}
	}
	return 0, nil
}

func connectVerifiedProject(ctx context.Context, dir string, session *remotesource.Client, detail remotesource.ProjectDetail) (remotesource.ProjectDetail, string, error) {
	var result remotesource.ProjectDetail
	if err := factile.CheckProjectCoverage(detail); err != nil {
		return result, "", err
	}
	// Do not reconcile an existing workspace or rewrite custom agent setup.
	var reader *skill.RepoInstallPlan
	if canInstallReader(dir) {
		plan, err := skill.PrepareRepoInstallAt(dir, skill.InstallOptions{Mode: skill.ModeReader, Scope: "repo"})
		if err != nil {
			return result, "", err
		}
		reader = &plan
	}
	ws := factile.NewWorkspace(factile.WorkspaceOptions{Workspace: dir})
	var err error
	if _, statErr := os.Lstat(vfs.ManifestPath(dir)); os.IsNotExist(statErr) {
		result, err = connectNewWorkspace(ctx, dir, session, detail)
	} else if statErr != nil {
		return result, "", statErr
	} else {
		result, err = ws.Connect(ctx, session, detail)
	}
	if err != nil {
		return result, "", err
	}
	if reader != nil {
		if _, err := skill.ApplyRepoInstall(*reader); err != nil {
			return result, "", err
		}
	}
	_ = ws.Remember()
	intent := skill.InspectRepoInstall(dir)
	agent := "unconfigured"
	if intent.MCPCurrent {
		agent = intent.Mode
	}
	return result, agent, nil
}

func connectNewWorkspace(ctx context.Context, dir string, client *remotesource.Client, detail remotesource.ProjectDetail) (remotesource.ProjectDetail, error) {
	var empty remotesource.ProjectDetail
	plan, err := bootstrap.Prepare(bootstrap.Options{Workspace: dir, Agent: bootstrap.AgentNone})
	if err != nil {
		return empty, err
	}
	stage, err := factile.NewProjectStage(dir)
	if err != nil {
		return empty, err
	}
	defer os.RemoveAll(stage.WorkspaceDir)
	target := vfs.WorkspaceContext{WorkspaceDir: dir, RootBundleDir: filepath.Join(dir, plan.RootBundlePath), StateDir: filepath.Join(dir, vfs.StateDirname)}
	result, err := factile.StageProject(ctx, target, stage, client, detail)
	if err != nil {
		return empty, err
	}
	if _, err := bootstrap.Apply(ctx, plan); err != nil {
		return empty, err
	}
	if err := vfs.BindProject(target, detail.Reference()); err != nil {
		return empty, err
	}
	// Reuse the warm cache only when it cannot replace existing state.
	// A subsequent read can always rebuild it from the authorized project.
	if _, err := os.Lstat(target.StateDir); os.IsNotExist(err) {
		_ = os.Rename(stage.StateDir, target.StateDir)
	}
	return result, nil
}

func canInstallReader(dir string) bool {
	// In a combined workspace a generated AGENTS.md would become a root
	// knowledge document and could break OKF searches and validation.
	if manifest, err := vfs.LoadManifest(dir); err == nil && manifest.Bundle != nil {
		return false
	}
	for _, file := range []string{"AGENTS.md", ".codex/config.toml", ".agents/skills/factile"} {
		if _, err := os.Lstat(filepath.Join(dir, file)); !os.IsNotExist(err) {
			return false
		}
	}
	return true
}

func runPropose(ctx context.Context, ws *factile.LocalWorkspace, args []string, global globals, stdin io.Reader, stdout io.Writer) (int, error) {
	if hasHelp(args) {
		return showUsage(stdout, proposeUsage)
	}
	flags := flag.NewFlagSet("propose", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var request remotesource.ProposalRequest
	input := flags.String("input", "", "")
	flags.StringVar(&request.BundleLinkID, "link", "", "")
	flags.StringVar(&request.ExpectedRevision, "rev", "", "")
	flags.StringVar(&request.ExpectedChannel, "channel", "", "")
	flags.StringVar(&request.Reason, "reason", "", "")
	flags.StringVar(&request.Evidence, "evidence", "", "")
	body := flags.String("body", "", "")
	ordered, err := reorderFlags(args[1:], map[string]bool{"--input": true, "--link": true, "--rev": true, "--channel": true, "--reason": true, "--evidence": true, "--body": true})
	if err != nil {
		return 2, factile.NewError(factile.ErrInvalidPath, err.Error())
	}
	if err := flags.Parse(ordered); err != nil {
		return usage(global, stdout, proposeUsage)
	}
	path := flags.Arg(0)
	if *input != "" {
		if flags.NArg() != 0 || flags.NFlag() != 1 {
			return usage(global, stdout, proposeUsage)
		}
		data, err := readContent(*input, stdin)
		if err != nil {
			return 0, err
		}
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		if len(data) > 1<<20 || decoder.Decode(&request) != nil || decoder.Decode(new(any)) != io.EOF || request.Kind == "" || request.Path == "" {
			return 2, factile.NewError(factile.ErrValidationFailed, "Expected one structured contribution. See factile propose --help.")
		}
		path = request.Path
	} else {
		if flags.NArg() != 1 || *body == "" {
			return usage(global, stdout, proposeUsage)
		}
		if err := factile.CheckProposalTarget(request); err != nil {
			return 0, err
		}
		data, err := readContent(*body, stdin)
		if err != nil {
			return 0, err
		}
		request.ProposedMarkdown = string(data)
	}
	result, err := ws.Propose(ctx, path, request)
	if err != nil {
		return 0, err
	}
	if result.Status == "unchanged" || result.Status == "duplicate" {
		if global.structuredOutput() {
			return writeResult(stdout, global, map[string]string{"status": result.Status})
		}
		if !global.Quiet {
			fmt.Fprintf(stdout, "No proposal created (%s).\n", result.Status)
		}
		return 0, nil
	}
	if global.structuredOutput() {
		return writeResult(stdout, global, result)
	}
	if !global.Quiet {
		fmt.Fprintf(stdout, "Proposal %s for %s (%s, link %s, %s at %s) is %s.\n", result.ID, path, result.Origin, result.BundleLinkID, result.ExpectedChannel, result.ExpectedRevision, result.Status)
		if result.Instructions != "" {
			fmt.Fprintln(stdout, result.Instructions)
		}
	}
	return 0, nil
}
