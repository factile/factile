package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	clirender "github.com/factile/factile/internal/cli/render"
	"github.com/factile/factile/pkg/cloudauth"
	"github.com/factile/factile/pkg/factile"
)

const (
	authUsage = `factile auth <login|status|logout> [options]

Manage authentication to Factile Cloud (OAuth 2.0 Device Authorization Flow).

Subcommands:
  factile auth login [--server <url>] [--org <slug>] [--no-browser] [--json]
  factile auth status [--server <url>] [--offline] [--json]
  factile auth logout [--server <url>] [--json]

Credentials are stored in user-scoped secure storage (OS keychain when available,
falling back to a 0600 file under ~/.config/factile/credentials.json) and never
inside workspace .factile/ or .mount.toml files.

For CI/headless pipelines, set FACTILE_TOKEN (and optionally FACTILE_SERVER and
FACTILE_ORGANIZATION_ID). Local and Git workspaces never require login.`

	authLoginUsage = `factile auth login [--server <url>] [--org <slug>] [--no-browser] [--json]

Sign in to Factile Cloud using the OAuth 2.0 Device Authorization Flow.`

	authStatusUsage = `factile auth status [--server <url>] [--offline] [--json]

Show current Factile Cloud authentication status without printing secrets.`

	authLogoutUsage = `factile auth logout [--server <url>] [--json]

Revoke the active CLI session server-side and delete local stored credentials.`
)

var newCloudAuthClient = cloudauth.NewDefaultClient
var openAuthBrowser = cloudauth.OpenBrowser

func runAuth(ctx context.Context, args []string, global globals, stdout io.Writer, stderr io.Writer) (int, error) {
	if len(args) == 0 || (len(args) == 1 && isHelpArg(args[0])) {
		if len(args) == 0 {
			return usage(global, stdout, authUsage)
		}
		return showUsage(stdout, authUsage)
	}
	if len(args) == 2 && args[1] == "help" {
		args = []string{args[0], "--help"}
	}
	switch args[0] {
	case "login":
		return runAuthLogin(ctx, args, global, stdout, stderr)
	case "status":
		return runAuthStatus(ctx, args, global, stdout)
	case "logout":
		return runAuthLogout(ctx, args, global, stdout)
	default:
		return 0, factile.NewError(factile.ErrUnsupportedCommand, "Unsupported auth command: "+args[0])
	}
}

func runAuthLogin(ctx context.Context, args []string, global globals, stdout io.Writer, stderr io.Writer) (int, error) {
	if hasHelp(args) {
		return showUsage(stdout, authLoginUsage)
	}
	fs := flag.NewFlagSet("auth login", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	server := fs.String("server", "", "")
	org := fs.String("org", "", "")
	noBrowser := fs.Bool("no-browser", false, "")
	ordered, orderErr := reorderFlags(args[1:], map[string]bool{
		"--server":     true,
		"--org":        true,
		"--no-browser": false,
	})
	if orderErr != nil {
		return 2, factile.NewError(factile.ErrInvalidPath, orderErr.Error())
	}
	if err := fs.Parse(ordered); err != nil {
		return 2, factile.NewError(factile.ErrInvalidPath, err.Error())
	}
	if fs.NArg() != 0 {
		return usage(global, stdout, authLoginUsage)
	}
	client, err := newCloudAuthClient()
	if err != nil {
		return 0, err
	}

	result, err := client.Login(ctx, cloudauth.LoginOptions{
		Server: *server,
		Org:    *org,
	}, loginPrompt(global, stdout, stderr, *noBrowser))
	if err != nil {
		return 0, err
	}
	if global.structuredOutput() {
		return writeResult(stdout, global, result)
	}
	if global.Quiet {
		return 0, nil
	}
	identity := result.Email
	if identity == "" {
		identity = result.PrincipalID
	}
	if _, err := fmt.Fprintf(stdout, "Authenticated to %s as %s\n", result.Server, identity); err != nil {
		return 1, err
	}
	if result.OrganizationSlug != "" {
		if _, err := fmt.Fprintf(stdout, "Active organization: %s (%s)\n", result.OrganizationSlug, result.OrganizationName); err != nil {
			return 1, err
		}
	}
	if result.ExpiresAt != "" {
		if _, err := fmt.Fprintf(stdout, "Access token expires: %s\n", result.ExpiresAt); err != nil {
			return 1, err
		}
	}
	if _, err := fmt.Fprintf(stdout, "Credentials stored in: %s\n", result.Storage); err != nil {
		return 1, err
	}
	return 0, nil
}

func runAuthStatus(ctx context.Context, args []string, global globals, stdout io.Writer) (int, error) {
	if hasHelp(args) {
		return showUsage(stdout, authStatusUsage)
	}
	fs := flag.NewFlagSet("auth status", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	server := fs.String("server", "", "")
	offline := fs.Bool("offline", false, "")
	ordered, orderErr := reorderFlags(args[1:], map[string]bool{
		"--server":  true,
		"--offline": false,
	})
	if orderErr != nil {
		return 2, factile.NewError(factile.ErrInvalidPath, orderErr.Error())
	}
	if err := fs.Parse(ordered); err != nil {
		return 2, factile.NewError(factile.ErrInvalidPath, err.Error())
	}
	if fs.NArg() != 0 {
		return usage(global, stdout, authStatusUsage)
	}
	client, err := newCloudAuthClient()
	if err != nil {
		return 0, err
	}
	result, err := client.Status(ctx, cloudauth.StatusOptions{
		Server:  *server,
		Offline: *offline,
	})
	if err != nil {
		return 0, err
	}
	if global.structuredOutput() {
		return writeResult(stdout, global, result)
	}
	if global.Quiet {
		return 0, nil
	}
	if !result.Authenticated {
		if _, err := fmt.Fprintf(stdout, "Not authenticated to %s (%s)\n", result.Server, result.State); err != nil {
			return 1, err
		}
		if result.Message != "" {
			if _, err := fmt.Fprintln(stdout, result.Message); err != nil {
				return 1, err
			}
		}
		return 0, nil
	}
	if _, err := fmt.Fprintf(stdout, "Authenticated to %s (%s)\n", result.Server, result.Source); err != nil {
		return 1, err
	}
	if result.Email != "" {
		if _, err := fmt.Fprintf(stdout, "Account: %s", result.Email); err != nil {
			return 1, err
		}
		if result.DisplayName != "" {
			if _, err := fmt.Fprintf(stdout, " (%s)", result.DisplayName); err != nil {
				return 1, err
			}
		}
		if _, err := fmt.Fprintln(stdout); err != nil {
			return 1, err
		}
	} else if result.PrincipalID != "" {
		if _, err := fmt.Fprintf(stdout, "Principal: %s (%s)\n", result.PrincipalID, result.PrincipalKind); err != nil {
			return 1, err
		}
	}
	if result.OrganizationSlug != "" {
		if _, err := fmt.Fprintf(stdout, "Organization: %s (%s)\n", result.OrganizationSlug, result.OrganizationName); err != nil {
			return 1, err
		}
	} else if result.OrganizationID != "" {
		if _, err := fmt.Fprintf(stdout, "Organization: %s\n", result.OrganizationID); err != nil {
			return 1, err
		}
	}
	if result.ExpiresAt != "" {
		if _, err := fmt.Fprintf(stdout, "Expires: %s\n", result.ExpiresAt); err != nil {
			return 1, err
		}
	}
	if result.Message != "" {
		if _, err := fmt.Fprintln(stdout, "Note: "+result.Message); err != nil {
			return 1, err
		}
	}
	return 0, nil
}

func runAuthLogout(ctx context.Context, args []string, global globals, stdout io.Writer) (int, error) {
	if hasHelp(args) {
		return showUsage(stdout, authLogoutUsage)
	}
	fs := flag.NewFlagSet("auth logout", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	server := fs.String("server", "", "")
	ordered, orderErr := reorderFlags(args[1:], map[string]bool{"--server": true})
	if orderErr != nil {
		return 2, factile.NewError(factile.ErrInvalidPath, orderErr.Error())
	}
	if err := fs.Parse(ordered); err != nil {
		return 2, factile.NewError(factile.ErrInvalidPath, err.Error())
	}
	if fs.NArg() != 0 {
		return usage(global, stdout, authLogoutUsage)
	}
	client, err := newCloudAuthClient()
	if err != nil {
		return 0, err
	}
	result, err := client.Logout(ctx, cloudauth.LogoutOptions{Server: *server})
	if err != nil {
		return 0, err
	}
	if global.structuredOutput() {
		return writeResult(stdout, global, result)
	}
	if global.Quiet {
		return 0, nil
	}
	_, err = fmt.Fprintln(stdout, result.Message)
	return 0, err
}

func loginPrompt(global globals, stdout, stderr io.Writer, noBrowser bool) func(cloudauth.DeviceAuthorization) {
	return func(auth cloudauth.DeviceAuthorization) {
		targetURL := auth.VerificationURIComplete
		if targetURL == "" {
			targetURL = auth.VerificationURI
		}
		if !global.Quiet {
			_, _ = fmt.Fprintf(stderr, "Open this URL in your browser to sign in to Factile:\n  %s\n", targetURL)
			_, _ = fmt.Fprintf(stderr, "Device code: %s\n", auth.UserCode)
			_, _ = fmt.Fprintln(stderr, "Waiting for approval...")
		}
		disableBrowser := noBrowser || strings.TrimSpace(os.Getenv("FACTILE_NO_BROWSER")) != "" || !clirender.IsTerminal(stdout)
		if !disableBrowser {
			_ = openAuthBrowser(targetURL)
		}
	}
}
