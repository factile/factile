package cli

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/factile/factile/pkg/cloudauth"
	"github.com/factile/factile/pkg/factile"
	"github.com/factile/factile/pkg/skill"
)

const setupUsage = `factile setup codex [--offline] [--json]

Install or update the factile-onboard skill for your user. No workspace
required. This leaves the project, reader/curator skill and MCP settings alone.

In a private terminal, setup checks your configured Factile Cloud session
and offers sign-in if needed. Approve on any device. Keep the link and code
private. --offline, --json, --quiet and redirected streams skip Cloud entirely.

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
	fmt.Fprintf(stdout, "Factile onboarding files ready at %s\n", path)
	if len(args) == 2 && initTerminal(stdin, stdout) && initTerminal(stdin, stderr) {
		fmt.Fprintln(stdout, setupCloud(ctx, stdin, stdout, stderr))
	} else {
		fmt.Fprintln(stdout, "Cloud skipped. For sign-in, run factile setup codex in your private terminal.")
	}
	_, err = fmt.Fprintln(stdout, `Open Codex in your project and say "Onboard this project to Factile."
Already connected? Say "Get me started with this project."
If Codex is already open, ask it to read the skill file above.`)
	return 0, err
}

// Only called with all three streams attached to a terminal. Keep device
// prompts there and never echo a server error or credential into a receipt.
func setupCloud(ctx context.Context, stdin io.Reader, stdout, stderr io.Writer) string {
	const unavailable = "Could not check Factile Cloud. Continue locally or retry factile setup codex later."
	if strings.TrimSpace(os.Getenv("FACTILE_TOKEN")) != "" {
		return "FACTILE_TOKEN is set. Check the intended account with factile auth status before Cloud discovery."
	}
	client, err := newCloudAuthClient()
	if err != nil {
		return unavailable
	}
	status, err := client.Status(ctx, cloudauth.StatusOptions{})
	if err != nil || status.State == "unreachable" {
		return unavailable
	}
	if status.Authenticated && status.State == "authenticated" {
		return "Already signed in to " + status.Server + "."
	}
	question := "Sign in to Factile Cloud (" + status.Server + ") now?"
	yes, _, err := promptConfirmation(bufio.NewReader(stdin), stdout, question, false)
	if err != nil || !yes {
		return "Continuing locally. Rerun factile setup codex to sign in later."
	}
	fmt.Fprintln(stderr, "Use any device to approve. Keep the link and code private.")
	_, err = client.Login(ctx, cloudauth.LoginOptions{Server: status.Server, DeferOrganization: true}, loginPrompt(globals{}, stdout, stderr, true))
	if err != nil {
		if factile.ErrorCode(factile.NormalizeError(err)) == "auth_denied" {
			return "Sign-in denied. Continue locally or rerun factile setup codex later."
		}
		return "Sign-in did not complete. Continue locally or retry factile setup codex later."
	}
	return "Signed in to " + status.Server + "."
}
