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

const setupUsage = `factile setup codex [--offline] [--json]

Install or update the factile-onboard skill for your user. No workspace
required. This leaves the project, reader/curator skill and MCP settings alone.

In a private terminal, setup shows a sign-in link if needed. Open it on
any device or press Ctrl+C to skip. Keep the link and code private.
--offline, --json, --quiet and redirected streams skip Cloud entirely.

Open Codex in a project and say "Onboard this project to Factile."
In a checkout with factile.project.toml, say "Get me started with this project."

Agents asked "Install Factile and onboard this project" can run
  factile setup codex --json
Read the returned skill_path ($HOME/.agents/skills/factile-onboard/SKILL.md)
in the current session and follow it. Leave sign-in to the person in their
own terminal. Inspect first and get approval before setup or connection
in the project, edits or uploads.`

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
	if len(args) < 2 || args[1] != "codex" || len(args) > 3 || len(args) == 3 && args[2] != "--offline" {
		return usage(global, stdout, setupUsage)
	}

	path, files, err := skill.InstallOnboarding()
	if err != nil {
		return 0, err
	}
	if global.structuredOutput() {
		return writeResult(stdout, global, setupResult{
			Ready: true, SkillPath: path, Files: files, Cloud: "not_checked",
			Next: "Read skill_path in this session and follow it. Leave sign-in to the user in a private terminal.",
		})
	}
	if global.Quiet {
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
			fmt.Fprintln(stdout, setupCloud(ctx, stderr, styles))
		} else {
			fmt.Fprintln(stdout, "To sign in, run factile setup codex in a private terminal.")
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
func setupCloud(ctx context.Context, stderr io.Writer, styles clirender.Styles) string {
	unavailable := styles.Warning.Render("Cloud unavailable. Continue locally or retry factile setup codex.")
	if strings.TrimSpace(os.Getenv("FACTILE_TOKEN")) != "" {
		return "FACTILE_TOKEN is set. Check your account with factile auth status."
	}
	client, err := newCloudAuthClient()
	if err != nil {
		return unavailable
	}
	status, err := client.Status(ctx, cloudauth.StatusOptions{})
	if err != nil || status.State == "unreachable" {
		return unavailable
	}
	server := status.Server
	if server == cloudauth.DefaultServerURL {
		server = "Factile Cloud"
	}
	signedIn := styles.Success.Render("✓ Signed in to " + server)
	if status.Authenticated && status.State == "authenticated" {
		return signedIn
	}

	loginCtx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	_, err = client.Login(loginCtx, cloudauth.LoginOptions{Server: status.Server, DeferOrganization: true}, func(auth cloudauth.DeviceAuthorization) {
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
		return signedIn
	}
	if loginCtx.Err() != nil {
		return "\nSign-in skipped."
	}
	if factile.ErrorCode(factile.NormalizeError(err)) == "auth_denied" {
		return styles.Warning.Render("Sign-in denied. You can continue locally.")
	}
	return styles.Warning.Render("Sign-in failed. Retry with factile setup codex.")
}
