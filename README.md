# Factile

[![Verify](https://github.com/factile/factile/actions/workflows/verify.yml/badge.svg)](https://github.com/factile/factile/actions/workflows/verify.yml)
[![Release](https://github.com/factile/factile/actions/workflows/release.yml/badge.svg)](https://github.com/factile/factile/actions/workflows/release.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/factile/factile.svg)](https://pkg.go.dev/github.com/factile/factile)
[![License](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)

Factile turns docs you own into structured context agents can trust.

Factile is a local-first command line tool for Open Knowledge Format
directories. It exposes Markdown documents through stable Factile paths and
serves the same reader operations through a native Go CLI and a local stdio MCP
server.

Status: early local-first. JSON output is intended as the stable agent/script
contract; CLI text and command ergonomics may still evolve before v1.0.

Root Layout v2 is the current contract in this checkout. Legacy layouts receive
an explicit migration diagnostic; Factile does not silently reinterpret them.
The current release includes the repeatable `factile init` setup described below.

Factile reads one workspace's root bundle and explicitly mounted bundles,
materializes read-only Git repositories and hosted `factile://` sources into a
generated per-workspace cache, authenticates with Factile Cloud via RFC 8628
Device Flow (`factile auth`), and validates/publishes local OKF bundles with
`factile publish`. Local and Git workspaces remain 100% functional offline
without any account or network connection. Writable Git, billing/subscriptions,
marketplace search, and hosted MCP/ChatGPT connectors are not implemented in
this repository.

Public user and contributor guidance lives in this README, `docs/`, command
help, and self-contained implementation tests. Building, testing, installing,
and using the CLI never requires a separate specification checkout.

## Get started with Codex

Open Codex in the project and say **“Onboard this project to Factile in
Acme.”** Use your organization's name. In a checkout with a reviewed
`factile.project.toml`, say **“Get me started with this project.”**

**Linux terminal with a browser.** Codex reuses your CLI session. If you
need to sign in, Factile opens a private page through `xdg-open`. Follow
the link and approve CLI access. Codex waits and checks your account and
organization automatically. No browser automation or pasted output is
needed. Review project changes separately.

**SSH or headless Linux.** Existing access works without a browser. For
new access, a trusted display or existing `BROWSER` handler must open the
private page on the CLI host's loopback address. An SSH terminal alone
cannot do this. If the private page is unavailable, run
`factile setup codex --sign-in-only` in your own private terminal on
that host with the same CLI configuration. This skips skill installation.
On released 0.15.0 use `factile setup codex` for a managed skill.
Follow the link on any device. Keep the link and code out of chat.
Codex can continue local discovery and recheck CLI access.

**First installation.** Ask **“Install Factile and onboard this project.”**
If your host cannot install or find Factile, run this once in your terminal.

```bash
npm install -g factile && factile setup codex --offline
```

With the CLI already installed, use `factile setup codex --offline` to add
or refresh the skill without signing in. Versions before 0.15.0 need an
upgrade for `setup` and `catalog`. Use the same trusted CLI on PATH for
setup and Codex. Set `FACTILE_SERVER` first for a custom server. Setup
verifies `$HOME/.agents/skills/factile-onboard` and preserves local edits,
repository files, other skills and MCP settings.

**For a running agent**, verify the trusted executable and `factile version`.
Check help for `factile setup codex --check --json` and
`factile auth login --agent --json`. The 0.15.0 release lacks these flags.
When installation is requested, install the CLI if missing, run
`factile setup codex --json` and read the returned `skill_path` now.
Restart Codex only if the host cannot see the new executable or skill.
Follow the [agent procedure](docs/guides/agents-and-mcp.md) for authorized
discovery and private approval. Ordinary login can print the code even
with JSON output. Preview and get approval before project changes.

## Install the CLI

Factile is one Go binary named `factile`.

Local workspaces and directory mounts need no external runtime. Git mounts
require a system `git` executable on `PATH`; SSH remotes also require the normal
SSH client and agent or key configuration used by Git.

The recommended install method is npm:

```bash
npm install -g factile
factile version
```

The npm package installs the native binary for your platform and also installs
`ft` as a shorter alias. It only installs the binary; repository setup remains
explicit with `factile init`.

If you prefer the scoped package name, it is available as an alias:

```bash
npm install -g @factile/cli
```

Run `factile update` (or `ft update`) from any directory to upgrade to the
latest stable release. For npm installations the launcher upgrades its owning
npm package. For a standalone executable, Factile verifies the official release
archive against its published SHA-256 checksum before replacing the installed
binary. Use `factile update --json` for a machine-readable result.

Other install methods are available when npm is not the right fit.

Build or install from source:

```bash
go install github.com/factile/factile/cmd/factile@latest
```

GitHub Release archives are published with `checksums.txt` for Linux, macOS,
and Windows. Download the archive for your platform, unpack it, and put
`factile` on your `PATH`.

The Linux and macOS installer selects the latest release by default.
Set `FACTILE_VERSION` to select a specific release tag.

```bash
curl -fsSL https://raw.githubusercontent.com/factile/factile/v0.16.0/install.sh | bash
```

From a checkout, build directly:

```bash
go build -o factile ./cmd/factile
./factile version
```

The local browser reader is embedded in the binary. To refresh the embedded
snapshot from a sibling `factile-ui` checkout:

```bash
cd ../factile-ui
npm run build
cd ../factile-cli
make ui-assets
go build -o factile ./cmd/factile
./factile ui --no-open
```

`factile ui --dev-assets http://127.0.0.1:5173` keeps using Vite assets during
UI development. Release binaries do not require Node or npm at runtime.

When `bd` is on PATH and the directory containing the workspace's
`factile.toml` owns a `.beads` tracker, the sidebar offers a read-only Tasks
section below Knowledge. Its menu offers Epics, Ready, Blocked, and Closed.
Use **Needed by other tasks** in Ready to find
work that can start and has other tasks waiting on it. Blocked shows immediate
blockers and ready prerequisites, including prerequisites further up the chain.
Epics shows open epics by default, with a completion bar and task count for
each. Use the status filter to see closed epics, or open an epic to see its
direct children in dependency order, with prerequisites first. Ready children
are marked. Closed shows all closures, newest first,
with undated closures at the end. Use the date dropdown to limit the list to
the last 24 hours, 7 days or 30 days. Task rows show the creation date next to
the Bead ID.

Search matches titles and Bead IDs across all statuses. Bead IDs in document
prose open issue details. Browser Back and the current document breadcrumb
return you to the document and reading position. Visible task data refreshes
when you return to the window or reopen a view. Mounted documents use the same
workspace tracker. Knowledge browsing works independently of Beads.

To smoke-test the embedded UI bridge from a checkout:

```bash
make ui-assets
make smoke-ui
```

The smoke builds the binary, serves the embedded app on loopback in reader and
curator modes, and exercises source metadata, views, lazy lists, read, search,
context, graph, validation, deep SPA fallback, and static assets. It verifies
that reader mode rejects writer operations and that curator mode does not alter
reader results. The server process runs with an empty executable search path,
which proves the embedded app has no Node or npm runtime dependency.

## Create or repair a local workspace

When you want to write local workspace files, run these commands in the repository.

```bash
factile init
factile status
factile list /
factile list / --brief
factile stat /overview
factile context / "project overview"
```

Root Layout v2 makes the repository an explicit workspace and `docs/` its root
bundle:

```text
factile.toml                 # [workspace], root = "docs"
.gitignore                   # contains the anchored rule /.factile/
.factile/                    # ignored local state, created only when needed
docs/
  factile.toml               # [bundle]
  index.md
  overview.md
```

In an interactive terminal, the first run asks for the root directory, bundle
title, and description, with metadata defaults derived from the repository
directory. It shows the complete plan before writing. For automation, pass the
desired values and use `--yes` or `--json`:

```bash
factile init --workspace . \
  --root docs \
  --name project-docs \
  --title "Project Docs" \
  --description "Documentation and knowledge for this project." \
  --agent none \
  --yes --json
```

The nearest ancestor `factile.toml` containing `[workspace]` is the workspace
boundary. Its selected root bundle supplies the logical `/`; the workspace
directory itself is not automatically knowledge. Discovery crosses Git
boundaries and never falls back to a nearby `docs/` directory or bundle. Bare
`init` reconciles that nearest workspace even when run from a secondary bundle.
Outside a workspace it establishes one in the current directory. An existing
bundle there becomes the root directly; an ordinary directory gets `docs/` by
default. To deliberately start a new boundary inside an existing workspace,
select the current directory exactly:

```bash
factile init --workspace .
```

Add `--root .` when the workspace directory itself should be the root bundle
and one `factile.toml` should contain both `[workspace]` and `[bundle]`.

For `init`, `--workspace <directory>` selects an exact existing directory and
establishes the workspace boundary there if needed. For other commands the
selected directory must already contain `[workspace]`; the option never
searches upward from that location.
Contextual commands outside a workspace return `no_active_workspace`. Only
`bundle find` and `bundle inspect`, when given physical directories with valid
bundle manifests, remain workspace-free.

Running `factile init` again is the normal repair and upgrade path. It restores
missing starter files, reconciles supported manifest fields, and refreshes a
detected repo-scoped agent integration. It never overwrites existing Markdown,
changes an installed reader/curator mode or profile, refreshes remote sources,
or touches user-scoped configuration. The result reports file actions and five
local health checks; warnings exit successfully, while failed health returns
exit code `3` with the complete text or JSON result.

Before writing, init validates the workspace and root layout, output types, and
generated ownership. It refuses an unrecognized canonical skill or malformed
managed markers; there is no force override. Each file is published atomically,
but init is not a transaction across files. If unexpected I/O stops a run,
rerun the same command to converge without overwriting authored Markdown.
When an explicitly selected workspace would not be found from the caller's
directory, the reported next commands include a shell-safe `--workspace`
selection.

Bare `factile` prints a concise workspace summary: `workspace_dir`,
`root_bundle_dir`, `state_dir`, visible paths, shallow health, and useful next
commands. Use `factile --help` for the
full command reference or `factile status --json` for the stable structured
summary.

`--agent auto` is the default: it upgrades a managed repo install or detects
Codex from `.codex/`, `.agents/skills/`, or `AGENTS.md`. Use an explicit choice
when detection is not desired:

```bash
factile init --agent codex
factile init --agent none
```

Use `factile skill install` for advanced scope, mode, or profile
reconfiguration, and `factile skill doctor` for focused diagnostics.

## Paths

Factile paths are logical paths, not filesystem paths. Public document paths
omit `.md`:

```text
/                         selected root bundle
/overview                 docs/overview.md
/runbooks                 docs/runbooks/ or docs/runbooks/index.md
/runbooks/release         docs/runbooks/release.md
```

Reader commands use paths without requiring the caller to classify a path:

```bash
factile list /
factile list / --brief
factile stat /overview
factile read /overview
factile search / "deployment checklist"
factile context / "what should I know before editing?"
factile graph /
factile validate /
```

## Mounts

A mount attaches another source as a child path. `factile mount` writes a
descriptor beside the logical child path:

```bash
factile mount ./reference /reference
factile mount ./working-notes /working-notes --writable
factile mount https://github.com/senseware/coding-practice.git /coding
factile mount git@github.com:senseware/coding-practice.git /coding-ssh --ref main
factile mount factile://acme/handbook /company --ref stable
factile mounts
factile list /reference
factile list /coding
factile list /company
```

Every explicit mount is read-only by default. Only a local bundle can opt into
writes with `--writable`; Git and hosted `factile://` mounts are always
read-only. The implicit root bundle at `/` remains writable in curator mode.
`--read-only` remains accepted as a deprecated compatibility flag.

Native `https://`, `http://`, `ssh://`, `git://`, `file://`, and SCP-style
`user@host:path` Git remotes are accepted as written. A single `git+` prefix is
also supported for compatibility, but is not required. Omit a selector to
follow remote `HEAD`, use `--ref <branch-or-tag>` for a floating named ref, or
use `--revision <40-hex-sha1>` for an immutable pin. Git mounts support SHA-1
object-format repositories; SHA-256 repositories and 64-hex pins are not
supported. `--ref` and `--revision` cannot be combined.

Factile resolves Git content into immutable snapshots under the workspace's
`.factile/cache/git/` directory. Floating mounts check for updates when needed
after the previous check is at least 24 hours old. Check immediately with:

```bash
factile refresh /coding
factile mounts
factile status
```

`factile mounts` and `factile status` inspect cached source state without
fetching. If a refresh fails after a successful acquisition, readers keep using
the last snapshot and report it as stale (authentication or permission failures
fail closed). Without a usable snapshot, the read fails with
`remote_source_unavailable` (or `auth_required` for private hosted sources).

## Discover team knowledge from a terminal

You can check for existing projects before setting up a workspace.
In Codex, use the [private approval flow](#get-started-with-codex).
The agent runs `factile auth login --agent --json` to reuse or verify
access. In your own terminal, `factile auth status --json` checks the
server, signed-in human account and active memberships.

Choose the organization from the request or the project's binding and
check membership. When more than one is possible, confirm the choice
before discovery. Replace `acme` with that slug.

If your CLI lacks `catalog`, run `factile update` or check **Library** and
**Projects** in Cloud. Workspace status alone cannot list the catalog.

```bash
factile catalog --org acme
factile catalog --org acme --json
```

`catalog` uses your existing session. It lists visible projects, knowledge
bases and defaults without connecting or reading documents. An organization
slug selects the scope and grants no permissions. A default with a `group_id`
is team-specific. Check the effective selection with `factile status` after
connecting. Empty lists mean nothing is visible to this account. Access
failures return a nonzero exit code.

## Connect a team project

Share a reviewed `factile.project.toml` in Git only if every repository
reader may see the project name and stable ID. Otherwise keep it local
and send the project link privately to authorized teammates. Never share
`.factile/`, caches, credentials, private paths or personal settings.

Open Codex at the reviewed checkout root with your own account. With a
binding, say **“Get me started with this project.”** Without one, use
**“Get me started with this project in Factile.”** followed by the trusted
project link. Verify the server, organization and project ID before changes.

- **Reviewed binding.** After approval, run
  `factile --workspace . connect --quiet --json` from that root.
- **No binding.** If the CLI and server support `project setup`, preview
  `factile --workspace . project setup ORG/SLUG --input - --json` with
  the confirmed catalog ID on stdin, for example `{"project_id":"project_123"}`.
  Review the selection and checkout changes. After approval, repeat with
  identical input and `--apply <approval>` using the preview's value.
  Stop on any identity mismatch.

CLI 0.13 and later support `factile connect ORG/SLUG`. A name alone cannot
verify the intended ID before binding. If preview is unavailable (including
on CLI 0.15.0), obtain a reviewed binding or defer connection. Use
`--no-browser` only in a private terminal because it can print a code.

Check `factile --workspace . status --json` for access, revisions and pins.
Project membership alone does not grant source access. Protected reads
check permissions online. Pins stay fixed until a manager updates them.
When a running MCP reader reports a revision change, refresh and read again.

Even a local path in a bound workspace can trigger an online check. For
offline work, read files you may access independently or use
`factile --okf-bundle docs read /path --json` with the local bundle and path.

For a correction, use `factile read <path> --json` to inspect the source
and `factile propose --help` for the required revision, link, channel and
evidence. Cloud proposals await review. Git and external sources return
instructions for contacting the maintainer.

### Engineering contributions

Structured contributions require CLI 0.14 or later and Server 0.8 or later.
Anyone who submits or revises the draft needs a different human reviewer
to approve it.

In Cloud, a manager enables automatic proposals under Projects → Project
defaults. A project can opt out under Edit project. These settings grant no
access to knowledge. A coding agent with an authorized connection uses
`factile status --json` to check `project.project.agent_proposals_enabled` and
find its project ID and following sources. Agent accounts must use the
structured submission below. Older clients can still submit manual human
corrections. Keep MCP read-only.

Use `factile read <path> --json` first. The document revision is for local
comparisons. For proposals use the source revision from `concept.origin`.
For a new document, use the source selectors observed on the intended parent
mount. Supply a full workspace path for every change. Example with synthetic
values to replace with the observed project and source fields:

```sh
factile propose --input - --json <<'JSON'
{
  "project_id": "project_example",
  "bundle_link_id": "link_example",
  "source_uri": "factile://acme/engineering",
  "expected_origin": "cloud",
  "expected_channel": "stable",
  "expected_revision": "observed-source-revision",
  "path": "/library/engineering/setup",
  "kind": "correction",
  "trigger": "discovery",
  "reason": "The pinned reader lacks the contribution commands.",
  "evidence": "Reader version and propose --help in the test checkout.",
  "impact": "All developers using this setup.",
  "uncertainty": "Standalone installations may differ.",
  "proposed_markdown": "Keep the pinned reader for checks. Run proposals with a separate CLI that supports --input.\n",
  "related": [
    {"path": "/library/engineering/compatibility", "type": "Guide", "title": "Compatibility", "proposed_markdown": "Check both binaries with version before choosing a command.\n"}
  ]
}
JSON
```

Use `title` and `type` together only for new documents. One proposal covers
up to ten documents within one link, reviewed and published together. Omit
`related` for a single document. For `gap`, `contradiction` or `review` omit all
Markdown, creation fields and related edits. Include a stable question or
finding in `reason` so repeated reports can be recognized. Keep private
material out of evidence and handoffs. Check `factile propose --help` for
the full set of triggers. A pending submission needs independent human review.
Git and external handoffs do not send messages or open pull requests.

The CLI submits proposals. Use Cloud for discussion, revisions and decisions.
A maintainer who edits a draft can reject it, but someone else must approve it.
For direct API integrations, request `GET /api/v1/catalog/proposals?inbox=2`
to include grouped proposals, revisions and investigations. The default
inbox serves older clients that can only display single-document corrections.
An unchanged or duplicate result adds no new item.

During follow-up, pass the previously observed **document** revision to
`factile review list <path> --since-rev <concept.revision> --json`. It checks
freshness and reports direct source or link dependencies within the same
mount when that document changed. Inspect those documents before reporting a problem. For a narrower
freshness check use `factile review list <path>`. Both commands are read-only.

## Factile Cloud Authentication, Remote Mounts, and Publishing

Local and Git workspaces work completely offline with no account. In Codex
use [agent sign-in](#get-started-with-codex). The following commands are
for your own private terminal. Ordinary login prints approval details even
with `--json`.

```bash
factile auth login [--server https://factile.com] [--org <org-slug>]
factile auth status
factile auth logout
```

`factile auth login` uses OAuth 2.0 Device Authorization Grant (RFC 8628) with
automatic refresh-token rotation and enforces HTTPS on non-loopback servers
(custom CA bundles can be configured via `FACTILE_CA_BUNDLE` or
`SSL_CERT_FILE` without disabling TLS verification). Credentials are stored in
user-scoped storage (OS keychain when available, falling back to `0600`
`~/.config/factile/credentials.json`), never inside workspace files,
`.factile/`, or `<name>.mount.toml`, and never printed to stdout, stderr, logs,
or JSON. Headless CI pipelines can pass `FACTILE_TOKEN` (and optional
`FACTILE_ORGANIZATION_ID`).

Mount public or private hosted sources read-only into any workspace:

```bash
factile mount factile://<publisher>/<source> /company --ref stable
factile mount factile://<publisher>/<source> /pinned --revision <revision>
factile context / "deployment policy"
factile refresh /company
```

Resolved immutable revisions are cached under `.factile/cache/remote/<mount-key>/<revision>/`.
`factile refresh` advances mutable `--ref` channels while pinned `--revision`
mounts stay immutable. Portable `<name>.mount.toml` descriptors never store
credentials.

Validate, deterministically package, and publish a local OKF bundle:

```bash
factile publish [bundle-dir] \
  --to factile://<publisher>/<bundle> \
  --channel stable \
  --visibility private \
  [--dry-run] [--json]
```

`factile publish` runs local OKF validation and rejects symlinks, secret files
or embedded tokens, and oversize artifacts before uploading with an
`Idempotency-Key`. Failed validations never move target channels.

When `--title` or `--description` is omitted, Factile fills each missing field
from the source bundle's `factile.toml` `[bundle]` metadata, then from its root
`overview.md` concept. If no title is available, it humanizes the mount path,
for example `/shared-reference` becomes `Shared Reference`. An unavailable
description remains empty. Explicit flags always win.

Descriptor filenames use `<name>.mount.toml` and are named after the mounted
child:

```text
docs/
  reference.mount.toml
```

Example descriptor:

```toml
source = "https://github.com/senseware/coding-practice.git"
writable = false
title = "Coding Practice"
ref = "main"
```

The mount path comes from the descriptor location. `docs/reference.mount.toml`
creates `/reference`; `docs/engineering/django.mount.toml` creates
`/engineering/django`. Local relative sources resolve from the descriptor file's
directory. Metadata defaults are resolved once when the descriptor is written;
they are not live inherited values.

Remove a descriptor-backed mount with:

```bash
factile unmount /reference
```

## Views

Views are named workspace lenses over existing paths. They live in the optional
tracked `factile.views.toml` beside the workspace manifest and only narrow
reader commands when selected:

```bash
factile view set onboarding --title "Onboarding" \
  --path /overview \
  --path /runbooks
factile list / --view onboarding
factile context / "how do I get started?" --view onboarding
factile validate / --view onboarding
```

Views do not create folders, grant access, change document identity, or change
source writability. `read` remains path-only.

## JSON

Every data-returning command supports stable JSON:

```bash
factile read /overview --json
factile list / --brief --json
factile mounts --json
```

`--format json` remains accepted as a compatibility alias for existing scripts.
Text output is for humans.

## MCP

Run the local stdio MCP server:

```bash
factile mcp serve --stdio --read-only
factile mcp serve --stdio
```

The MCP adapter uses the same mandatory workspace resolver, logical tree, and
JSON models as the CLI. Starting it from a secondary bundle does not change the
root bundle.
Read-only mode exposes reader tools such as `factile_list`, `factile_stat`,
`factile_read`, `factile_search`, `factile_context`, `factile_graph`,
`factile_validate`, `factile_mounts`, and `factile_refresh`. Refresh only
updates generated Git cache state; it never makes the source writable.
Write-capable mode adds document, mount, unmount, and view mutation tools. Use
`--read-only` for default agent reading.

## Curating Knowledge

Curator workflows manage local paths, descriptors, views, and documents:

```bash
factile mount ./reference /reference --title "Reference"
factile mount ./working-notes /working-notes --writable
factile mounts
factile unmount /reference

factile view list
factile view inspect onboarding
factile view set onboarding --title "Onboarding" --path /overview --path /runbooks
factile view delete onboarding
```

Document write commands require explicit revisions for existing documents:

```bash
factile create /runbooks/example --type Runbook --title "Example" --body ./body.md
factile write /runbooks/example --rev <rev> --body ./body.md
factile patch /runbooks/example --rev <rev> --set title="Updated title"
factile rename /runbooks/example /runbooks/new-example --rev <rev>
factile delete /runbooks/new-example --rev <rev>
```

## Advanced Agent Guidance

Explicitly reconfigure local Codex discovery guidance when the normal init
defaults are not the desired installation intent:

```bash
factile skill install codex --scope repo
factile skill install codex --scope repo --mode curator --profile software
factile skill doctor codex --json
```

Repo scope installs one generated skill, a concise managed `AGENTS.md` router,
and local MCP configuration in that workspace. Reader mode is the default and
configures MCP with `--read-only`; curator mode installs write guidance and a
write-capable MCP command. Doctor rejects generated-content drift and any
reader/curator mismatch between the skill, `AGENTS.md`, and MCP configuration.

The first profile seed lives under `profiles/software/` as data: a profile
manifest, Markdown templates, and JSON recipes. Recipes are guidance data in
v0.16.0; there is no recipe runner or `factile recipe` command.

## Local Trace

Set `FACTILE_TRACE_FILE` to append local JSONL usage records for CLI and MCP
calls:

```bash
FACTILE_TRACE_FILE=.factile/usage.jsonl factile context / "invoice import" --json
```

Trace logging is local-only and disabled unless the environment variable is
set. These records are opt-in diagnostics, not a hosted audit or billing
ledger.

## Known Limitations

Factile v0.16.0 is intentionally local-first:

- Local and Git workspaces remain 100% usable offline without an account.
  Hosted `factile://` authentication, read-only remote mounts, and bundle
  publishing are optional Cloud integrations; billing/subscriptions,
  marketplace search, and hosted MCP/ChatGPT connectors are not part of the CLI.
- Git support is pull/read only. There are no Git writes, repository
  subdirectory mounts, submodule initialization, Git LFS downloads, background
  refresh daemon, or global shared cache.
- Git snapshots and `factile publish` reject symlinks (and `factile publish`
  rejects secret files/tokens and oversize artifacts). Credentials come from
  user-scoped storage (`factile auth login`), Git credential helpers, OS
  keychain, SSH agent/key, or process environment (`FACTILE_TOKEN`), never from
  a workspace file, `.factile/` state, or recorded source URI.
  Literal query or fragment delimiters are rejected even when empty;
  percent-encoded path characters remain valid.
- Recipes are seed guidance data, not executable workflows.
- Text output is a human interface; use JSON for scripts and agents.
- Rename reports backlink warnings; it does not rewrite links automatically.
- Root Layout v2 is a clean cutover: contextual commands require a workspace;
  `bundle find`, `bundle inspect`, `auth`, and explicit-directory `publish`
  can run workspace-free.

## Supported Platforms

npm packages and release archives target:

- Linux amd64 and arm64
- macOS amd64 and arm64
- Windows amd64

Source builds require Go 1.26 or newer.
Git mounts additionally require the system Git executable; local-only use does
not.

## Verify

Run the repository checks:

```bash
./scripts/verify.sh
```

The verification script runs formatting checks, tests, vet, cross-platform
builds, and CLI smoke tests against fixture bundles.

When GoReleaser is installed locally, validate the release config with:

```bash
goreleaser check
```

If `goreleaser` is not installed, normal repository verification is still
covered by `./scripts/verify.sh`.

## Prepare a release

CLI releases use the checked-in embedded UI snapshot. Release
artifacts contain the compiled browser assets, not the sibling `factile-ui`
source workspace or its packages.

Before releasing:

```bash
make ui-assets
git diff --exit-code -- pkg/uibridge/static
make pre-release
git status --short
```

Review the candidate and confirm that `main` is clean and synchronized with
`origin`, then run one explicit release target:

```bash
make release-fix      # patch
make release-feature  # minor
make release-major    # major, with confirmation
```

Each release target bumps `VERSION`, synchronizes checked-in version metadata,
runs the release gate, creates a release commit and annotated `vX.Y.Z` tag, and
atomically pushes both to `origin`. The tag starts the GitHub release workflow.

## Project Governance

Source code and ordinary project documentation are licensed under the
[Apache License, Version 2.0](LICENSE). The Factile name, logo, brand assets,
product identity, and related trademarks are reserved; see [NOTICE](NOTICE) and
[TRADEMARKS.md](TRADEMARKS.md).

For contributions and project conduct, see [CONTRIBUTING.md](CONTRIBUTING.md),
[CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md), and [SECURITY.md](SECURITY.md).
