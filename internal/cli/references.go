package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/factile/factile/pkg/factile"
	"github.com/factile/factile/pkg/uibridge"
)

func readerTarget(ctx context.Context, ws *factile.LocalWorkspace, path string, g globals) (factile.ReferenceTarget, error) {
	if !factile.IsReference(path) {
		return factile.ReferenceTarget{Workspace: ws, Path: path}, nil
	}
	return ws.ResolveReference(ctx, path, g.Workspace == "" && g.OKFBundle == "")
}

func runLink(ctx context.Context, ws *factile.LocalWorkspace, args []string, g globals, out io.Writer) (int, error) {
	const syntax = "factile link <path> [--section <anchor>] [--source] [--permalink]"
	if hasHelp(args) {
		return showUsage(out, syntax)
	}
	fs := flag.NewFlagSet("link", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	section := fs.String("section", "", "")
	source := fs.Bool("source", false, "")
	pin := fs.Bool("permalink", false, "")
	ordered, err := reorderFlags(args[1:], map[string]bool{"--section": true, "--source": false, "--permalink": false})
	if err != nil || fs.Parse(ordered) != nil || fs.NArg() != 1 {
		return usage(g, out, syntax)
	}
	links, err := ws.Links(ctx, fs.Arg(0), *section)
	if err != nil {
		return 0, err
	}
	value, err := links.Select(*source, *pin)
	if err != nil {
		return 1, err
	}
	if g.structuredOutput() {
		return printResult(out, g, map[string]string{"url": value})
	}
	_, err = fmt.Fprintln(out, value)
	return 0, err
}

func runOpen(ctx context.Context, ws *factile.LocalWorkspace, args []string, g globals, out io.Writer) (int, error) {
	const syntax = "factile open <https://factile.com/r/#bundle/path | #bundle/path> [--no-open]\nfactile open --register"
	if hasHelp(args) {
		return showUsage(out, syntax)
	}
	if len(args) == 2 && args[1] == "--register" {
		if err := registerHandler(); err != nil {
			return 1, err
		}
		if g.structuredOutput() {
			return printResult(out, g, map[string]string{"scheme": "factile-open"})
		}
		_, err := fmt.Fprintln(out, "Registered the factile-open desktop handler.")
		return 0, err
	}
	noOpen := false
	var input string
	for _, v := range args[1:] {
		if v == "--no-open" {
			noOpen = true
		} else if input == "" {
			input = v
		} else {
			return usage(g, out, syntax)
		}
	}
	if input == "" {
		return usage(g, out, syntax)
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	target, err := ws.ResolveReference(ctx, input, g.Workspace == "" && g.OKFBundle == "")
	if err != nil {
		return 0, err
	}
	defer target.Close()
	_ = target.Workspace.Remember()
	if strings.HasPrefix(target.Path, uibridge.APIPrefix+"/") || strings.HasPrefix(target.Path, "/assets/") {
		return 1, factile.NewError(factile.ErrInvalidPath, "Reserved local reader URL.")
	}
	return serveReader(ctx, target.Workspace, uibridge.Options{IdleTimeout: 30 * time.Minute}, noOpen, target.Path, target.Section, g, out)
}
