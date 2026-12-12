package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/factile/factile/pkg/factile"
	"github.com/factile/factile/pkg/publisher"
	"github.com/factile/factile/pkg/vfs"
)

const publishUsage = `factile publish [bundle-dir] --to factile://<publisher>/<bundle> [--channel <channel>] [--visibility private|public] [--server <url>] [--org <slug>] [--title <title>] [--description <text>] [--no-promote] [--dry-run] [--json]

Validate, deterministically package, and publish a local OKF bundle to Factile Cloud.

If [bundle-dir] is omitted, Factile publishes the active workspace's root bundle directory.
Runs local OKF validation and rejects symlinks, secret files/tokens, and oversize artifacts before upload.
Uses stored Device Flow credentials ('factile auth login') or FACTILE_TOKEN for headless CI pipelines.`

var newPublisherClient = publisher.NewDefaultClient

func runPublish(ctx context.Context, args []string, global globals, stdout io.Writer) (int, error) {
	if hasHelp(args) {
		return showUsage(stdout, publishUsage)
	}
	fs := flag.NewFlagSet("publish", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	to := fs.String("to", "", "")
	channel := fs.String("channel", "stable", "")
	noPromote := fs.Bool("no-promote", false, "")
	visibility := fs.String("visibility", "", "")
	server := fs.String("server", "", "")
	org := fs.String("org", "", "")
	title := fs.String("title", "", "")
	description := fs.String("description", "", "")
	dryRun := fs.Bool("dry-run", false, "")

	ordered, orderErr := reorderFlags(args[1:], map[string]bool{
		"--to":          true,
		"--channel":     true,
		"--no-promote":  false,
		"--visibility":  true,
		"--server":      true,
		"--org":         true,
		"--title":       true,
		"--description": true,
		"--dry-run":     false,
	})
	if orderErr != nil {
		return 2, orderErr
	}
	if err := fs.Parse(ordered); err != nil {
		return 2, err
	}
	if fs.NArg() > 1 || strings.TrimSpace(*to) == "" {
		return usage(global, stdout, publishUsage)
	}

	bundleDir := ""
	if fs.NArg() == 1 {
		bundleDir = fs.Arg(0)
	} else {
		workspace, err := vfs.ResolveWorkspace(vfs.ResolveWorkspaceOptions{Workspace: global.Workspace})
		if err != nil {
			return 0, factile.NormalizeError(err)
		}
		bundleDir = workspace.RootBundleDir
	}

	client, err := newPublisherClient()
	if err != nil {
		return 0, factile.NormalizeError(err)
	}
	result, err := client.Publish(ctx, publisher.PublishOptions{
		BundleDir:   bundleDir,
		Target:      *to,
		Channel:     *channel,
		NoPromote:   *noPromote,
		Visibility:  *visibility,
		Server:      *server,
		Org:         *org,
		Title:       *title,
		Description: *description,
		DryRun:      *dryRun,
	})
	if err != nil {
		return 0, err
	}
	return writePublishResult(stdout, global, result)
}

func writePublishResult(stdout io.Writer, global globals, result publisher.PublishResult) (int, error) {
	if global.structuredOutput() {
		return writeResult(stdout, global, result)
	}
	if global.Quiet {
		return 0, nil
	}
	if result.DryRun {
		if _, err := fmt.Fprintf(stdout, "Dry run passed for %s\n", result.SourceURI); err != nil {
			return 1, err
		}
	} else {
		if _, err := fmt.Fprintf(stdout, "Published %s\n", result.SourceURI); err != nil {
			return 1, err
		}
	}
	if result.Server != "" {
		_, _ = fmt.Fprintf(stdout, "  Server:      %s\n", result.Server)
	}
	if result.Revision != "" {
		_, _ = fmt.Fprintf(stdout, "  Revision:    %s\n", result.Revision)
	}
	_, _ = fmt.Fprintf(stdout, "  Content:     %s (%d files, %d concepts, %d bytes archive)\n",
		result.ContentHash, result.FileCount, result.ConceptCount, result.ArtifactBytes)
	if result.Channel != "" {
		state := "planned"
		if result.Promoted {
			state = "promoted"
		}
		_, _ = fmt.Fprintf(stdout, "  Channel:     %s (%s)\n", result.Channel, state)
	}
	if result.Visibility != "" {
		_, _ = fmt.Fprintf(stdout, "  Visibility:  %s\n", result.Visibility)
	}
	if result.Validation.WarningCount > 0 {
		_, _ = fmt.Fprintf(stdout, "  Warnings:    %d\n", result.Validation.WarningCount)
	}
	return 0, nil
}
