---
type: Guide
title: Agents and Local MCP
description: Install Factile agent guidance and use the local stdio MCP server in reader or curator mode.
tags: [factile, agents, codex, mcp, skills]
legacy_metadata:
  timestamp: "2026-07-21T00:00:00+02:00"
generated:
  at: "2027-01-02T00:42:58.338135027Z"
  by: factile/v0.14.0
---

# Agents and Local MCP

## Onboard with Codex

Follow [Getting Started](getting-started.md) to install the CLI. Versions
before 0.15.0 lack `setup` and `catalog`, so run `factile update` first if
you have an older release.

Run `factile setup codex` to install and verify the user skill at
`$HOME/.agents/skills/factile-onboard`. Rerun it after CLI upgrades.
Preserve edited files and resolve symlink conflicts manually. Setup leaves
reader and curator guidance, MCP configuration and the checkout alone.

An agent asked to install and onboard can run `factile setup codex --json`
after installing the CLI. JSON mode skips Cloud. Read the returned
`skill_path` and follow it in the current session. Leave sign-in to the
person in their own private terminal. Inspect the binding and authorized
sources first. Preview and obtain approval before connecting, editing or
uploading. Keep MCP read-only.

## Workspace guidance and local MCP

Use the following command for intentional local workspace setup and repair.

```bash
factile init
```

Its default `--agent auto` behavior upgrades an existing managed repo install
or detects Codex from `.codex/`, `.agents/skills/`, or `AGENTS.md`. A repeat
run preserves the installed reader/curator mode and optional profile. Use
`--agent codex` to request repo guidance or `--agent none` to skip it without
uninstalling anything. Init never modifies user-scoped guidance.

## Advanced inspection and reconfiguration

```bash
factile skill list
factile skill inspect codex
factile skill install codex --scope repo
factile skill doctor codex
```

Use `skill install` when intentionally changing scope, mode, or profile rather
than for ordinary repo repair. Repository scope manages three outputs for one
workspace:

- `.agents/skills/factile/SKILL.md`, the canonical workflow;
- a concise Factile router inside the managed `AGENTS.md` block; and
- the managed Factile MCP block in `.codex/config.toml`.

Reinstalling also removes the retired `factile-discover.sh` helper. User scope
installs only the generated skill for the current user:

```bash
factile skill install codex --scope user
```

Generated ownership is conservative. Init and install refuse to replace an
unrecognized skill at the canonical repo path; there is no force override, and
`--agent none` leaves that path alone. Repeated complete managed blocks are
collapsed to one while preserving all bytes outside the owned regions. Orphan,
reversed, nested, or incomplete markers are malformed and fail before mutation.
Doctor checks repo state even when a user-scoped skill is installed, and uses
the same ownership rules as install and uninstall. All managed paths reject
symlinked ancestors instead of following them.

Reader mode is the default. It emphasizes discovery and configures read-only
MCP. Curator mode adds explicit mutation guidance and a write-capable MCP
command:

```bash
factile skill install codex --scope repo --mode reader
factile skill install codex --scope repo --mode curator --profile software
```

Use doctor for focused diagnostics after installation or a Factile upgrade:

```bash
factile skill doctor codex --json
```

Doctor checks that installed skill content matches the current generator and
that the managed `AGENTS.md` and MCP blocks match its reader or curator mode
and optional profile. It also exercises local list and context commands. Rerun
`factile init` for normal repo repair, or rerun the install with explicit
options when the installation intent itself should change.

## Skill versions and upgrades

The skill and integration templates are embedded in the native binary. Each
generated `SKILL.md` records the running binary's release in `metadata.version`
and a SHA-256 checksum in `metadata.factile-content-sha256`. The checksum covers
the entire generated file with its own value replaced by an empty string. It
detects local edits, including edits to the mode, profile, and version.

`skill inspect` and `skill install` report the embedded release as `version`.
`skill doctor --json` reports the running release and an `installations` array
for existing repo and user skills. Each entry includes its scope, path,
installed version when available, mode, profile, status, and repair guidance.
Statuses are `current`, `outdated`, `modified`, `unversioned`, `invalid`, or
`unrecognized`. `outdated` means the installed copy differs from this binary;
it can also describe a newer release or a different build with the same label.

Successful ordinary text commands print a short mismatch warning on stderr.
JSON output, `--quiet`, help, version commands, skill commands, and MCP serving
do not print that automatic warning. Checking guidance never rewrites it,
downloads instructions, changes MCP configuration, or prevents a knowledge
read. Doctor remains the explicit diagnostic command for agents using JSON.

After upgrading the binary, run `factile init` in the selected workspace to
refresh an untouched repo skill and its managed integration. Reader/curator
mode and profile are preserved. User guidance is refreshed explicitly with
`factile skill install codex --scope user` and its existing mode/profile options;
doctor prints the complete command. Both paths install the copy bundled with
the running binary, without independently fetching a newer skill.

Versioned skills with local edits or invalid metadata are preserved: init,
install, and uninstall reject them before mutation. Keep custom instructions
outside the generated skill; preserve your edits elsewhere and restore the
generated file, or move it aside before reinstalling. Legacy skills without
version/checksum metadata can still be upgraded by the explicit repair command,
but their local edits cannot be distinguished from old generated content;
review them first. Updating a file does not guarantee that an active agent
session reloads instructions it already read.

Remove only the managed install for the selected scope:

```bash
factile skill uninstall codex --scope repo
```

## Run MCP directly

```bash
factile mcp serve --stdio --read-only
factile mcp serve --stdio
```

Read-only mode exposes workspace discovery, reading, search, context, graph,
validation, mount-status, and Git-refresh operations. Refresh changes generated
cache state only. Write-capable mode additionally exposes document, mount, and
view mutations; source capabilities and revisions are still enforced by the
workspace.

MCP uses the same nearest-ancestor `factile.toml` resolver as the CLI. Starting
it from a secondary bundle does not change the logical `/`; outside a workspace
it returns `no_active_workspace`. An explicit launch may use
`--workspace <directory>` once in the process command.

Use read-only mode unless the session has explicit authority to curate. MCP
uses standard input/output as its protocol channel, so diagnostic prose must
not be written there by wrappers.

## Read-only Material tools

Start `factile mcp serve --stdio --read-only` in the selected workspace.
The twelve local Reader tools remain available. Listing, inspecting,
searching and reading context use OKF records. They never download original
files. Use the record type to distinguish a Material from a Guide.

To request two additional tools, send this field in `initialize` params.

```json
{"capabilities":{"experimental":{"dev.factile/materials":{"version":"1","max_file_bytes":1048576}}}}
```

Check the same field in the response. The agreed limit for this session is
the smaller of the client's positive integer and 1 MiB (1,048,576 decoded
bytes). A missing, malformed or unsupported offer leaves discovery unchanged.

- Call `factile_material_lookup` with `material_id` to get the source,
  immutable revision, record path, record revision and exact Material version.
- To retrieve one original, call `factile_material_fetch` with `material_id`,
  `material_version` and the exact `file` name. The result includes those
  three fields and the complete file as padded standard `bytes_base64`.
  Above the limit, `material_too_large` returns no file or download link.
  Use [CLI file retrieval](reading-knowledge.md) for larger files.

Both calls may narrow the request with `source_uri` and at most one of
`ref` or `revision`. Use a signed-in hosted connection and a source mounted
in this workspace. Choose `source_uri` when multiple sources are available.
A floating mount can supply authorized history. An explicit `ref` requests
its current head. Project and reference snapshots remain pinned. Access is
checked again for each transfer. The extension adds no write tools.

## Agent workflow

The installed skill keeps discovery conditional. For a known path, read it
directly. Run `factile status --json` when workspace selection is unclear;
use list, search, or focused context when the document or context is unknown.
A view narrows context, not access permissions.

For authorized document changes, prefer Factile CLI or MCP mutations. Read
once, patch with the observed revision, and reuse the returned revision for
the next edit. Batch related changes to one document with `patch --input -`
and an ordered `operations` array; use `--brief --json` for a compact receipt.
Each document has its own revision. The same concise editing recipe is included
in both skill modes; reader MCP remains read-only, while explicitly authorized
CLI edits still respect project instructions and source permissions.

See [Editing documents](editing-documents.md) for the examples, failure
handling, and validation scope. `factile help patch` describes every patch flag.

The optional software profile supplies templates and recipe data to generated
guidance; it does not create another engine or executable recipe command. See
[Profiles and recipes](../reference/profiles.md).

## Precise MCP editing

When authorized to edit a known document, call `factile_read` directly, then
`factile_patch` with its `concept.revision`:

```json
{
  "path": "/runbooks/cache-recovery",
  "expected_revision": "sha256:<revision-from-read>",
  "operations": [
    {"op": "replace_text", "old": "Restart the cache.", "new": "Restart the cache, then check its health."},
    {"op": "set", "key": "status", "value": "active"}
  ],
  "brief": true,
  "diff": true
}
```

The same shared core handles CLI, MCP, and the local UI bridge's
`/api/local/v1/writer/patch` endpoint. Ordered operations, preservation, reserved
index/log documents, revision errors, and receipts have identical semantics.
The bridge accepts the same request fields. MCP retains its text content and
`structuredContent` envelope; `brief` makes their value the compact receipt.
Reuse its revision for the next edit. Read-only MCP and UI modes still reject
writes. See [Editing documents](editing-documents.md) for operation fields
and the precise validation scope.

## Local diagnostics

Set `FACTILE_TRACE_FILE` to append opt-in local JSONL usage events:

```bash
FACTILE_TRACE_FILE=.factile/usage.jsonl \
  factile context / "release process" --json
```

When that relative path is used from the workspace directory, tracing stays in
ignored local state. Tracing is local diagnostics, not hosted audit, analytics,
or billing, and it must not contain credentials.
