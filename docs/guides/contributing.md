---
type: Guide
title: Contributing
description: "Build the CLI, configure local MCP, run focused Go package tests and the complete contributor verification gate."
tags: [factile, cli, contributing, verification]
legacy_metadata:
  timestamp: "2026-07-15T00:00:00+02:00"
generated:
  at: "2026-12-31T16:37:43.202555918Z"
  by: factile/v0.12.0
---

# Contributing

The repository builds one Go binary and keeps CLI, MCP, and the embedded reader
as adapters over the same workspace behavior. Keep changes local, explicit, and
covered at the layer that owns them.

## Local build

Use the Go version declared by the repository. From the checkout:

```bash
go build -o factile ./cmd/factile
./factile version
```

Local-directory behavior needs no external service. Git-source development
uses the system `git` executable and local fixtures; tests do not require live
remotes or credentials.

## Where changes belong

- command parsing and output selection: `internal/cli`;
- human rendering: `internal/cli/render`;
- shared operations and result models: `pkg/factile`;
- root and mount resolution: `pkg/vfs`;
- local content and OKF behavior: `pkg/storage` and `pkg/okf`;
- Git acquisition and cache state: `pkg/gitsource`;
- local MCP and browser adapters: `pkg/mcpserver` and `pkg/uibridge`;
- public user and implementation guidance: `docs/`.

Keep source-capability, locking, and revision checks in the workspace rather
than duplicating them in adapters. Keep JSON results stable; text can improve as
presentation.

## Local agent setup

Start the agent at the repository root with the trusted v0.12.0 release
first on PATH. Use `factile version` and `factile skill doctor codex --json`
in that same environment. The standard managed MCP command is
`factile mcp serve --stdio --read-only`. Doctor probes also run through
PATH. An absolute CLI invocation alone does not control those child processes.

For authorized repair use
`factile skill install codex --scope repo --mode reader --profile software`.
Restart the host after changing PATH or the reader. Exercise a development
build separately using `go build -o bin/factile ./cmd/factile` and a
command-scoped PATH if needed. An unchanged version string alone does
not establish release provenance.

## Verification

For a focused unit test, run the owning Go package first. For example,
`go test ./pkg/search` exercises ranking and `go test ./pkg/skill`
checks reader setup. Use `go test ./pkg/factile ./pkg/mcpserver` to check
workspace behavior across adapters.

Run the complete repository gate:

```bash
./scripts/verify.sh
```

It checks formatting, Go tests and vet, target builds, CLI behavior, skills,
workspaces, bundles, mounts, views, writes, npm packaging, and the public
Factile documentation bundle.

For a documentation-only change, also inspect the diff and run:

```bash
factile --workspace . validate /
```

Under Root Layout v2, the repository's `factile.toml` selects `docs/` as its
root bundle. Do not add a sibling checkout, private mount, credential, or host
path to make public verification pass.

Update command help, tests, and current docs together when public behavior
changes. Use `docs/log.md` for durable documentation changes; use the issue
tracker for delivery state instead of creating planning documents in the
knowledge root.
