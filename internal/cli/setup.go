package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"

	clirender "github.com/factile/factile/internal/cli/render"
	"github.com/factile/factile/pkg/cloudauth"
	"github.com/factile/factile/pkg/factile"
	"github.com/factile/factile/pkg/skill"
	"github.com/factile/factile/pkg/vfs"
)

const setupUsage = `factile setup codex [--check | --offline] [--json]
factile setup codex --sign-in-only

Install or update the factile-onboard skill for your user. No workspace
required. This leaves the project, reader/curator skill and MCP settings alone.

--check reports missing, outdated or edited files without installing.
--check, --offline, --json, --quiet and redirected streams skip Cloud.

Open Codex in a project and say "Onboard this project to Factile."
In a checkout with factile.project.toml, say "Get me started with this project."
Codex can start sign-in and wait for private browser approval. Linux
terminal sessions use xdg-open. No browser automation is needed.

Agents should check factile version and run factile setup codex --check --json.
When installation is requested, run factile setup codex --json. Preserve
local edits. Read the verified skill_path in this session. Restart Codex
only if the host cannot discover the new skill or updated executable.
For authorized Cloud discovery use factile auth login --agent --json.
Wait for the CLI and verify identity and membership before resuming.
Never capture ordinary login output. Always preview project changes and
get separate approval before connecting, editing or uploading.

If no private browser is available, for example on headless SSH, run
factile setup codex --sign-in-only yourself in a private terminal on the
same host. This skips skill installation, including checks for local edits.
Follow the link on any device. Keep the link and code private.
Press Ctrl+C to skip.`

type setupResult struct {
	Ready     bool               `json:"ready"`
	SkillPath string             `json:"skill_path"`
	Files     []skill.FileChange `json:"files"`
	Cloud     string             `json:"cloud"`
	Next      string             `json:"next"`
}

func runSetup(ctx context.Context, args []string, global globals, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	if hasHelp(args) || len(args) == 3 && args[2] == "help" {
		return showUsage(stdout, setupUsage)
	}
	if len(args) == 3 && args[1] == "codex" && args[2] == "--sign-in-only" {
		if global.structuredOutput() || global.Quiet || !initTerminal(stdin, stdout) || !initTerminal(stdin, stderr) {
			return 2, factile.NewError(factile.ErrInvalidPath, "Use --sign-in-only in your own private terminal without redirection, --json or --quiet.")
		}
		renderer, err := newRenderer(global, stdout)
		if err != nil {
			return 0, err
		}
		message, signedIn := setupCloud(ctx, stderr, renderer.Styles())
		_, err = fmt.Fprintln(stdout, message)
		if !signedIn {
			return 1, err
		}
		return 0, err
	}
	check := len(args) == 3 && args[2] == "--check"
	if len(args) < 2 || args[1] != "codex" || len(args) > 3 || len(args) == 3 && args[2] != "--offline" && !check {
		return usage(global, stdout, setupUsage)
	}

	setup := skill.InstallOnboarding
	if check {
		setup = skill.CheckOnboarding
	}
	path, files, err := setup()
	if err != nil {
		return 0, err
	}
	result := setupResult{
		Ready: true, SkillPath: path, Files: files, Cloud: "not_checked",
		Next: "Read skill_path in this session. For authorized Cloud discovery follow the skill and use factile auth login --agent --json. Wait for verified access. Never request login output.",
	}
	if check {
		for _, file := range files {
			if file.Action != "unchanged" {
				result.Ready = false
				result.Next = "Onboarding skill missing or outdated. Only if installation was requested, run factile setup codex --json."
				break
			}
		}
	}
	if global.structuredOutput() {
		return writeResult(stdout, global, result)
	}
	if global.Quiet {
		return 0, nil
	}
	if check {
		for _, file := range files {
			fmt.Fprintln(stdout, file.Action, file.Path)
		}
		return 0, nil
	}
	renderer, err := newRenderer(global, stdout)
	if err != nil {
		return 0, err
	}
	styles := renderer.Styles()
	fmt.Fprintln(stdout, styles.Success.Render("✓ Factile is ready for Codex"))
	if len(args) == 2 {
		if initTerminal(stdin, stdout) && initTerminal(stdin, stderr) {
			message, _ := setupCloud(ctx, stderr, styles)
			fmt.Fprintln(stdout, message)
		} else {
			fmt.Fprintln(stdout, "For private Cloud sign-in from Codex, see factile auth login --help.")
		}
	}
	prompt := "Onboard this project to Factile."
	if info, err := os.Lstat(vfs.ProjectFilename); err == nil && info.Mode().IsRegular() {
		prompt = "Get me started with this project."
	}
	_, err = fmt.Fprintf(stdout, "\nOpen Codex in your project and say\n  %s\n", styles.Heading.Render("“"+prompt+"”"))
	return 0, err
}

// Only called with all three streams attached to a terminal. Keep device
// prompts there and never echo a server error or credential into a receipt.
func setupCloud(ctx context.Context, stderr io.Writer, styles clirender.Styles) (string, bool) {
	unavailable := styles.Warning.Render("Cloud unavailable. Continue locally or retry factile setup codex --sign-in-only.")
	if strings.TrimSpace(os.Getenv("FACTILE_TOKEN")) != "" {
		return "FACTILE_TOKEN is set. Check your account with factile auth status.", false
	}
	client, err := newCloudAuthClient()
	if err != nil {
		return unavailable, false
	}
	status, err := client.Status(ctx, cloudauth.StatusOptions{Unscoped: true})
	if err != nil && factile.ErrorCode(factile.NormalizeError(err)) == "account_mismatch" {
		return styles.Warning.Render(accountRecovery), false
	}
	if err != nil || status.State == "unreachable" {
		return unavailable, false
	}
	if status.State == "permission_denied" {
		return styles.Warning.Render("Access denied. You can continue locally."), false
	}
	server := status.Server
	if server == cloudauth.DefaultServerURL {
		server = "Factile Cloud"
	}
	signedIn := styles.Success.Render("✓ Signed in to " + server)
	if status.Authenticated && status.State == "authenticated" {
		if err := status.CheckAccount("", ""); err != nil {
			return styles.Warning.Render(err.Error()), false
		}
		return signedIn, true
	}

	loginCtx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	_, err = client.Login(loginCtx, cloudauth.LoginOptions{
		Server: status.Server, ExpectedPrincipalID: status.PrincipalID, DeferOrganization: true,
	}, func(auth cloudauth.DeviceAuthorization) {
		fmt.Fprintf(stderr, "\nClick the link to sign in to %s\n", server)
		if auth.VerificationURIComplete != "" {
			fmt.Fprintln(stderr, "  "+styles.Link.Render(auth.VerificationURIComplete))
		} else {
			fmt.Fprintln(stderr, "  "+styles.Link.Render(auth.VerificationURI))
			fmt.Fprintln(stderr, "  Enter code", styles.Heading.Render(auth.UserCode))
		}
		fmt.Fprintln(stderr, styles.Muted.Render("Waiting for approval · Ctrl+C to skip"))
		fmt.Fprintln(stderr)
	})
	if err == nil {
		return signedIn, true
	}
	if loginCtx.Err() != nil {
		return "\nSign-in skipped.", false
	}
	switch factile.ErrorCode(factile.NormalizeError(err)) {
	case "auth_denied":
		return styles.Warning.Render("Sign-in denied. You can continue locally."), false
	case "auth_expired":
		return styles.Warning.Render("Sign-in expired. You can continue locally."), false
	case "account_mismatch":
		return styles.Warning.Render(accountRecovery), false
	case "organization_unavailable":
		return styles.Warning.Render("Sign-in failed. Check your account and organization membership."), false
	}
	return styles.Warning.Render("Sign-in failed. Retry with factile setup codex --sign-in-only."), false
}
