---
type: Reference
title: Root Layout v2 Command Reference
description: Accepted command syntax for the explicit Factile workspace and bundle model.
tags: [factile, cli, commands, reference]
generated:
  at: "2027-01-02T09:03:22.648441556Z"
  by: factile/v0.15.0
legacy_metadata:
  timestamp: "2026-07-27T00:00:00+02:00"
---

# Root Layout v2 Command Reference

The Root Layout v2 command shape is:

```text
factile [global options] (<command> [args] | <path>)
```

Run `factile help` (or `--help`) for the overview. Use `factile help patch`,
`factile patch help`, or `factile patch --help` for command options and examples.
Global options may appear before or after a command.

## Global options

| Option | Purpose |
|---|---|
| `--workspace <directory>` | Select one exact existing directory without searching upward. `init`, `connect` and approved `project setup` can establish a workspace there. |
| `--okf-bundle <directory>` | Read one physical OKF bundle without workspace mounts. |
| `--json` | Emit stable structured results. |
| `--format text\|json` | Select output explicitly; JSON is the compatibility-equivalent of `--json`. |
| `--color auto\|always\|never` | Control human terminal styling. |
| `--quiet` | Suppress successful text output. |
| `--version` | Print build version information. |
| `--help` | Print the full command overview. |

## Codex setup and team discovery

```text
factile setup codex [--check | --offline] [--json]
factile setup codex --sign-in-only
factile catalog --org <slug> [--json]
```

Both commands work without a workspace and require CLI 0.15.0 or later.
On an older release, run `factile update` first.

[Setup](../guides/agents-and-mcp.md) installs and verifies the user
onboarding skill. An interactive terminal offers private Cloud sign-in
when needed. `--offline`, `--quiet`, JSON and redirected streams skip
Cloud. A successful JSON result includes `ready`, `skill_path`, `files`,
`cloud` and `next`. Readiness covers the files only. Where supported,
`--check` skips installation and Cloud, reporting `missing`, `outdated`
or `unchanged` per file. Local edits or unmanaged conflicts stop setup
and require review. `--sign-in-only` skips installation and skill checks.
It requires a private terminal with all streams attached, without JSON or
quiet output. Check help first. Released 0.15.0 lacks setup `--check` and
`--sign-in-only` and login `--agent`.

With an authorized human session, `catalog` lists visible projects,
knowledge bases and defaults. Confirm the account and membership with
`factile auth status --json`. Use the requested or bound organization
and ask if multiple memberships are possible and the choice is unclear.
Discovery does not connect the checkout.

## Project setup

This candidate command requires a Server with project setup preview,
revision checks and write receipts. Released CLI 0.15.0 lacks it. Check
`factile project setup --help` first. A response of `setup_unsupported`
requires an authorized owner or administrator to review the exact request
in Cloud and confirm the resulting project ID and selections.

```text
factile [--workspace <root>] project setup <organization/project> --input <file|-> [--apply <approval>] --json
```

Use a signed-in human session and confirm the organization with `catalog`.
To choose an existing project, supply its exact stable ID as well as the
organization and project slugs. A member can select a visible project.
Required source access is checked even without a checkout.

```json
{"project_id":"project_123"}
```

For a new project, specify the audience. Empty `group_ids` shares project
metadata across the organization. Either request can include `add`.
For example, the following private `request.json` creates a project with
one required knowledge base.

```json
{"create":{"title":"Forecast","description":"Delivery planning","group_ids":[]},"add":[{"knowledge_base_id":"kb_1","relation":"uses","policy":"follow","required":true}]}
```

Only a direct human owner or administrator with `factile.read` and
`factile.publish` can create a project or add selections. Use `maintains`
only for confirmed responsibility. Use `follow` for current links or
`pin` for the exact revisions shown. Setup preserves existing selections,
access rules, audience, defaults and proposal policy. It publishes nothing.

Preview with the file or pass one JSON object on stdin using `--input -`.
Omit `--workspace` for hosted-only use. Include `--workspace .` on **both**
commands to connect this directory after Server verification. The preview
lists affected files, including any workspace initialization and reader
setup. The Server resolves the proposed selections and team IDs without
saving a project. Proposed text and local paths stay local during preview.

```sh
factile project setup acme/forecast --input request.json --json
```

Example preview fields, abbreviated for readability

```json
{"status":"preview","action":"create","name":"acme/forecast","metadata_audience":"organization","checkout":null,"approval":"sha256:…"}
```

Review `access`, `defaults`, `change`, `resolution` and `checkout`. A
`blocked` result has no approval. Follow its `handoff` without relaxing
restrictions. After the person approves, set `APPROVAL` to the complete
returned value and repeat the identical request.

```sh
factile project setup acme/forecast --input request.json --apply "$APPROVAL" --json
```

Example approved result fields

```json
{"status":"saved","verified":{"project":{"project_id":"project_123","version":1},"complete":true},"checkout":null}
```

`selected` confirms an existing project. After a lost response retry the
same approved request to check its receipt. `reconciled` confirms a prior
write. For a changed preview or a saved project with an incomplete local
connection, inspect the project ID and local diff. Preview by ID and
approve only the remaining work. Never create a replacement or delete the
saved project to undo a local failure. After connection check
`factile status --json` and read the intended sources.

## Bootstrap and summary

```text
factile init
  [--root <directory>]
  [--name <name>]
  [--title <title>]
  [--description <text>]
  [--agent auto|codex|none]
  [--assign-id]
  [--yes]
factile
factile status
factile version
factile <path>
```

`init` is both repository onboarding and the repeat repair command. It uses the
nearest ancestor workspace or, when none exists, the current directory. For
`init` only, global `--workspace <directory>` selects the exact existing or new
boundary. `--root` selects a directory inside that workspace; it defaults to
the existing workspace root, an existing bundle at `.`, or `docs`, in that
order. Use `--workspace . --root .` for one combined workspace and bundle
manifest in the current directory. The selected workspace directory must
already exist.

`--name` sets stable bundle identity. `--title` and `--description` set
human-facing metadata. New bundles derive omitted values from the workspace
directory; existing bundles preserve omitted values. Existing `index.md` and
`overview.md` are authored content and are never overwritten.

`--agent auto` upgrades a managed repo integration or detects Codex from
`.codex/`, `.agents/skills/`, or `AGENTS.md`; otherwise it skips installation.
`codex` requests repo guidance, while `none` skips reconciliation without
uninstalling anything. Repeat runs preserve an installed reader/curator mode
and optional profile, and never modify user scope.

In an interactive terminal, a new workspace asks for unresolved root, title,
and description values, shows the complete plan, and asks for confirmation.
Existing workspaces skip those setup questions; an explicit root change has a
separate default-no confirmation and leaves the previous root untouched. Use
`--yes`, JSON output, or explicit values for non-interactive operation:

```text
factile init --workspace . --root docs --name project-docs \
  --title "Project Docs" \
  --description "Documentation and knowledge for this project." \
  --agent none --yes --json
```

Prompting requires both standard input and output to be actual terminals.
Pipes, regular files, and character devices such as `/dev/null` use defaults.
A value-taking option followed by another recognized option is a missing-value
error, not option data. Global JSON selection applies to syntax errors whether
it appears before or after `init`; these errors occur before planning or writes.

The result includes `workspace_path`, `root_bundle_path`, `agent_selection`,
resolved `bundle` metadata, file actions, agent actions, and ordered `health`
checks for workspace layout, bundle metadata, required documents, local root
validation, and agent integration. Warnings return `0`; failed health returns
`3` after emitting the complete result. Init never refreshes mounted remotes or
accesses hosted services or credentials.

Before writing, init validates the complete layout, output types, and generated
ownership. It refuses unrecognized canonical skills and malformed managed
markers, with no force override. Each file is published atomically, but there
is no transaction across files; rerunning after interruption converges without
overwriting authored Markdown. Next commands are executable from the original
caller directory and include a shell-safe explicit `--workspace` selection when
ordinary discovery would choose another boundary.

A lone `/path` reads a document first and lists only when no document exists at
that path.

Read-only knowledge commands and MCP can use `--okf-bundle` without a workspace.
Hosted `material` commands can run without a workspace. Other exceptions
include `auth`, explicit-directory `publish`, `bundle find`, and
`bundle inspect`. Missing workspace context returns `no_active_workspace`.

## Reader commands

```text
factile list     [path] [--brief] [--view <id>]
factile link     <path> [--section <anchor>] [--source] [--permalink]
factile open     <reference> [--no-open]
factile open     --register
factile stat     <path>
factile read     <document-path>
factile search   <path> <query> [--view <id>]
factile context  <path> <query> [--max-tokens <n>] [--depth 0|1] [--view <id>]
factile graph    <path> [--depth 0|1] [--view <id>]
factile validate <path> [--view <id>]
factile ui       [--port <port>] [--no-open] [--dev-assets <url>] [--curator]
```

In a workspace, `validate` checks base OKF and optional schemas owned by each
physical bundle. JSON separates `okf` and `concept_schemas` and adds
`schema_diagnostics` for fields that need attention. A base or profile failure
returns exit status `3`; an operational resource limit aborts without a report.
Unknown types remain unprofiled, and writes do not enforce profiles. See
[Validate concept schemas](../guides/concept-schemas.md) for a complete example.

`factile validate /` checks the root bundle and each mount against the same
reserved-file rules as Git import, including OKF 0.1, 0.2 and unversioned
bundles. The root `index.md` of each bundle may have frontmatter. Subdirectory
indexes and logs must be plain Markdown. In any `log.md`, use a real date alone
in each level-two heading, for example `## 2026-09-11`. Put descriptions below
it. List dates newest first to avoid an ordering warning. Validation leaves
files and version declarations unchanged. See [fixing validation errors](../guides/troubleshooting.md#validation-failures-and-warnings).

To check just the directory Git will import, run
`factile --okf-bundle docs validate / --json` with the intended directory in
place of `docs`. This excludes mounts and optional workspace schema checks.
Use file extensions in Markdown links. Links to mounted documents may warn
when checked outside the workspace.

`ui` serves the embedded browser on loopback. Reader mode is the default;
`--curator` enables local write routes. `--dev-assets` loads browser assets from
the given development server while keeping the local workspace API.

The `link` command prints a URL, or a `url` field in JSON. The `open`, `list`,
`read` and `stat` commands accept that URL or a quoted `#bundle/path` reference.
New bundles get an ID during initialization. Use `init --assign-id` to give an
existing bundle a permanent ID. See [Sharing and opening Factile links](/guides/references.md)
for version selection, local discovery and desktop registration.

## Mount and view commands

```text
factile mount <source> <mount-path>
  [--ref <ref|channel> | --revision <revision>]
  [--writable] [--read-only]
  [--title <title>] [--description <text>]

factile refresh <mount-path>
factile unmount <mount-path>
factile mounts

factile view list
factile view inspect <id>
factile view set <id> --title <title> --path <path>
  [--description <text>]
factile view delete <id>
```

Repeat `--path` on `view set` to select more than one scope. Explicit mounts
default read-only; only a local source can use `--writable`. Git and hosted
`factile://` mounts are always read-only. `--read-only` is a deprecated
compatibility flag.

Hosted `factile://<publisher>/<source>` mounts resolve over Remote Source REST
v1 (`/api/v1/sources/resolve` and `/api/v1/reader/*`), supporting anonymous
public sources and authenticated private sources. Resolved immutable revisions
are cached under `.factile/cache/remote/<mount-key>/<revision>/`. Mutable
`--ref <channel>` mounts advance on `factile refresh <mount-path>`, while
pinned `--revision <rev>` mounts remain immutable. Authentication and access
failures fail closed (`auth_required`, `entitlement_denied`). Mount descriptors
never store credentials.

Git sources require a version 2 repository-root `factile.toml`: either a
`[bundle]`, a combined root with `workspace.root = "."`, or a `[workspace]`
selecting a contained bundle. Mounted paths and metadata begin at that bundle.
Manifestless sources now fail; invalid selections return `validation_failed`
with `details.reason`. No failed selection writes a descriptor. Cached sources
use the same checks. A failed floating refresh can retain the prior snapshot,
reporting `stale`, `last_error_code`, and `last_error_reason`. Status and mount
listing inspect local cached state without fetching. Use a full 40-hex SHA-1
with `--revision`; refresh never advances an exact pin. See
[Git bundle selection](/concepts/roots-paths-and-sources.md#git-bundle-selection)
and [selection diagnostics](/guides/troubleshooting.md#git-source-failures).

## Directory and document writes

```text
factile mkdir <path> [--title <title>] [--log] [--overview] [--bundle]

factile create <document-path>
  --type <type> --title <title> --body <file|->

factile write <document-path> --rev <rev> --body <file|->

factile patch <document-path> --rev <rev> [patch options]

factile rename <old-path> <new-path> --rev <rev>
factile delete <document-path> --rev <rev>
factile deprecate <document-path> --rev <rev> --reason <text>
```

For `create` and `write`, a body operand of exactly `-` reads the complete
Markdown body from standard input. Use `./-` to read a literal file named `-`.
Ordinary file operands retain their existing behavior.

Patch options are:

```text
--replace-text <old> <new>
--set <key=value>
--delete-key <key>
--replace-section <heading> <file|->
--append-section <heading> <file|->
--replace-body <file|->
--input <file|->
--brief
--diff
```

Edit flags run in order and may be repeated. Exact text replacements require
one match in the Markdown body. Across all patch content options, at most one
operand may be exactly `-`; it reads standard input. Factile rejects a second
`-` before reading standard input or changing the document. Ordinary files may
be repeated, and `./-` addresses a literal file named `-`. All
existing-document writes require the current document revision.

`--input` accepts one JSON patch object and cannot be combined with edit flags.
Use `operations` for ordered `replace_text`, `replace_section`, `append_section`,
`replace_body`, `set`, and `delete_key` edits. It accepts `expected_revision`,
`brief`, `diff`, and the legacy patch fields too. All edits to a document save
atomically. Section operations ignore fenced code and reject duplicate headings.

`--brief --json` returns a compact receipt with `path`, `revision`, `changed`,
`summary`, and `validation`. `--diff` adds a unified diff. Default JSON remains
`{"concept": ...}`; requesting only a diff adds a `receipt` beside it. Validation
scope is document frontmatter, excluding Markdown syntax and bundle/link checks.
No-op edits retain their revision. Conflicts include expected/current revisions;
read and reconcile before retrying. Plain or typed `/index` and `/log` support
read/write/patch with the same source and revision checks.

See [Editing documents](../guides/editing-documents.md) for inline JSON examples.


## Bundle inspection

```text
factile bundle find [path]
factile bundle inspect <directory|factile://publisher/source>
```

`bundle find` searches the named physical directory for valid bundle manifests;
`bundle inspect` validates one physical bundle directory or inspects a hosted
`factile://<publisher>/<source>` bundle via the remote source API. These
commands need no workspace or logical `/` and create no `.factile/` state.

## Cloud authentication and publishing

```text
factile auth login  [--server <url>] [--org <slug>] [--no-browser] [--json]
factile auth login --agent --json [--server <url>] [--org <slug>] [--principal <id>]
factile auth status [--server <url>] [--offline] [--json]
factile auth logout [--server <url>] [--json]

factile publish [bundle-dir]
  --to factile://<publisher>/<bundle>
  [--channel stable]
  [--visibility private|public]
  [--server <url>]
  [--org <slug>]
  [--title <title>]
  [--description <text>]
  [--no-promote]
  [--dry-run]
  [--json]
```

`factile auth` uses RFC 8628 Device Flow with OIDC/OAuth discovery, automatic
refresh-token rotation, HTTPS enforcement on non-loopback servers, and
user-scoped credential storage (OS keychain with `0600`
`~/.config/factile/credentials.json` fallback). Custom CA bundles can be
configured with `FACTILE_CA_BUNDLE` or `SSL_CERT_FILE`. Headless CI workflows
can supply `FACTILE_TOKEN` and `FACTILE_ORGANIZATION_ID`.

**Agent sign-in** requires `--agent --json`. Ordinary login can print
private details to stderr even with `--json`. Agent mode checks current
access, reuses a valid session, and never replaces an environment token.
When sign-in is needed, the CLI passes a one-use loopback address to the
system browser. The page shows the private approval link. The CLI waits
for the authorization service and checks the stored account again. Opening
the page alone cannot complete sign-in.

On success, use `state`, `server`, `principal_kind`, `principal_id` and
`organizations` from the online result. `--principal` requires an exact
human ID. `--org` takes a known slug. For a display name, omit `--org`
and find a unique match in `organizations`. Ask if several choices fit.
The result identifies the requested, environment-pinned or sole membership.
A `FACTILE_ORGANIZATION_ID` pin on an environment token must match the
request and a current membership. Agent sign-in and automatic refresh
preserve the saved organization and existing default server.

Linux terminal Codex uses `xdg-open`. An existing session works headlessly.
For a new sign-in, the host needs a display or an existing private
`BROWSER` handler that opens the CLI host's loopback page. SSH alone does
not provide a private approval surface. With neither route, with
`FACTILE_NO_BROWSER`, on a failed handoff or if the provider lacks a
complete link, the CLI returns `private_ui_unavailable`. Offer
`factile setup codex --sign-in-only` in the person's own private terminal
on the same host.
Stop on `auth_denied`, `auth_cancelled`, `auth_expired`, `revoked`,
`account_mismatch`, `organization_unavailable`, `unreachable` or
`auth_failed`. Avoid automatic retries. See the
[Codex procedure](../guides/agents-and-mcp.md).

`factile publish` validates the local OKF bundle, rejects symlinks, secret
files or embedded tokens, and oversize artifacts, builds a deterministic ZIP
archive, and uploads to `/api/v1/publisher/bundles/{pub}/{bundle}/revisions`
with an `Idempotency-Key`. Failed validations report diagnostics and never
promote a channel. `--dry-run` runs local preflight and archive hashing without
uploading.

## Private Materials

Use `factile auth login` or the existing headless session. A Server with
Materials support requires `factile.read` for retrieval. Stage and native
acceptance require `factile.publish` and a capture grant for the private
source. Hosted mounts remain read-only.

```text
factile material stage --source <uri> --channel <ref> --key <key>
  --file <local-path> --filename <name> --file-format <format> [repeat]
  [--id <material-id> --expected-version <version>]

factile material accept <path> --source <uri> --channel <ref> --key <key>
  --record <file|-> --expected-revision <revision|null> --expected-version <version|null>
  [--move-from <old-path> [--keep-old]]

factile material lookup <material-id>
  [--source <uri>] [--ref <ref> | --revision <revision>] [--view <id>]

factile material fetch <material-id> --material-version <version>
  --file <name> --output <new-file>
  [--source <uri>] [--ref <ref> | --revision <revision>] [--view <id>]
```

For example, stage a complete ordered set of two files.

```bash
factile material stage --source factile://example/reports --channel stable \
  --key monthly-upload-1 --file ./data.csv --filename data.csv --file-format csv \
  --file ./notes.txt --filename notes.txt --file-format text --json
```

Each group specifies the local input, exact retained name and authored
format. The complete multipart request, including framing, must fit within
32 MiB and contain 1–32 files. Staging returns `material_id` and
`material_version`. Copy both into the [complete OKF record](../guides/concept-schemas.md)
and describe the files in the same order. The submitting agent writes
all the metadata and interpretation. Staging alone makes no files readable.

**Git-managed source.** Submit the record through the normal Git review
and sync workflow. Keep originals outside the repository. Native acceptance
is disabled for this source.

**Native source.** Supply the bundle-relative logical path with a leading
slash and no `.md`. To create the first record on an empty channel, run

```bash
factile material accept /reports/monthly --source factile://example/reports \
  --channel stable --key monthly-record-1 --record ./monthly.md \
  --expected-revision null --expected-version null --json
```

The record must be complete UTF-8 OKF of at most 5 MiB. Use `--record -`
for standard input. Always give the inspected source revision, using
`null` only for an absent head. Use `--expected-version null` only for a
new ID. For an existing channel, inspect the selected source revision
after `factile refresh <mount-path>` using `factile mounts --json` or look
up an existing ID on that channel. Use the source `revision` for acceptance.
The `record_revision` identifies only the record.

- To correct the record, reuse both accepted IDs and skip staging.
- To replace files, stage the entire new set with `--id` and the inspected
  `--expected-version`. Put the returned version in the record and supply
  the previous version as the acceptance expectation.
- To move, accept the complete record at a free destination with
  `--move-from` and both inspected values. Preserve the file version.
  `--keep-old` leaves a forwarding stub.

Use a different key of 1–128 printable ASCII characters without spaces
for each operation. Retry an identical request with the same key.
If the source revision or file version changed, look up the record and
reconcile the changes before resubmitting. Validation errors can identify
a zero-based field such as `/files/1/format` in `error.details.field`.

**Read and cite.** Lookup and acceptance return `source_uri`, `revision`,
`path`, `record_revision`, `material_id` and `material_version`. Save these
with the filename and any row or page number. See
[reading a Material](../guides/reading-knowledge.md) for a retrieval example.
The fetch receipt reports `material_id`, `material_version`, `file`,
`output` and `bytes`. The original goes only to the selected new file.

## Skills and MCP

```text
factile skill list
factile skill inspect codex
factile skill install codex --scope repo|user
  [--mode reader|curator] [--profile software]
factile skill uninstall codex --scope repo|user
factile skill doctor codex

factile mcp serve --stdio [--read-only]
```

Repo-scope install manages one generated skill, a concise `AGENTS.md` block,
and a mode-matched MCP block. `skill doctor` rejects generated-content drift
and reader/curator mismatches before probing local list and context commands.
Normal repo onboarding and repair belongs to `init`; use `skill install` for
intentional scope, mode, or profile reconfiguration and `skill doctor` for
focused diagnostics.

## Exit codes

| Code | Class |
|---:|---|
| `0` | success |
| `1` | general failure or an unsuccessful doctor check |
| `2` | invalid path syntax, unsupported command, or command usage |
| `3` | validation or OKF parsing failure, including failed post-init health |
| `4` | missing workspace, invalid bundle context, mount, path, concept, wrong path kind or unavailable Material file |
| `5` | existing destination, missing/stale revision, stale file version, retry key conflict or missing/ambiguous patch match |
| `6` | read-only, unsafe, unsupported, or unavailable source/revision |
| `7` | partial failure |
| `8` | lock timeout |

Use JSON error codes rather than parsing human messages.

## V1 migration

| Legacy v0.3 input | Root Layout v2 |
|---|---|
| `.factile/config.toml` | Bundle `[bundle]` metadata in `factile.toml`, plus an enclosing workspace manifest. |
| `.factile/views.toml` | Workspace-level `factile.views.toml`. |
| Global `--root <path>` on contextual commands | `--workspace <directory>`. Init's current `--root <directory>` instead selects its root bundle. |
| `--mount-file <path>` | Spatial `<name>.mount.toml` descriptors in the root bundle. |
| `no_active_root` | `no_active_workspace`. |

Outside `init`, the retired global root option and `--mount-file` may produce
targeted migration diagnostics, but they do not activate compatibility
behavior in v2.

## OKF v0.2 Authoring

`create` and meaningful concept edits record the actual Factile producer and UTC change time in `generated.by` and `generated.at`. Existing verification history and unrelated metadata are preserved. No-op edits retain the revision; review, lifecycle, or freshness-only changes do not restamp generation. `deprecate` sets `status: deprecated`. Valid lifecycle values are `draft`, `stable`, and `deprecated`; omission means stable.

`mkdir` creates plain directory indexes and date-headed logs. `--bundle` is the `--log --overview` shortcut inside the owning bundle. `init` creates a bundle-root index with quoted `okf_version: "0.3"`, title and description, and preserves valid existing root indexes. `overview.md` remains a concept with producer metadata.

## Explicit Bundle Migration

`factile migrate <physical-bundle-directory> [--apply [--expect-plan <revision>]] [--json]` previews a direct upgrade to OKF 0.3. Apply only after reviewing its revisions, diffs, findings, and native validation. Ambiguities and errors block writes; historical producers and review events are never invented. See [Migrating a Local Bundle](../guides/migrating-okf.md) for conversion rules and file atomicity.

## Sources and Claim References

`read` and `context` preserve authored `sources` and expose `source_references`, `claim_references`, and advisory `metadata_diagnostics`. Source entries retain unknown fields, author, modification time, usage count, and the declared source or document usage window. These observations are separate from billing and review.

Internal source paths resolve inside the owning physical bundle. Mounted targets use the corresponding logical mount prefix; views omit derived targets outside their selection. Graphs and rename backlink warnings include `source_reference` relationships. External resources are identified without fetching them, and scope descriptors remain non-dereferenceable evidence. Exact footnote labels join to unique source IDs; code, escapes, and definitions do not invent claims.

## Review and Freshness

Read optional derived state with `factile read /path --include-review --evaluated-at 2026-09-11T08:00:00Z`. The evaluation time defaults to the current UTC instant. `review_state` reports authored review claims, lifecycle, the latest review time, changed-since-review, and whether the freshness deadline is due. It preserves authored timezone and fractional precision. A missing deadline or unavailable change/review time remains unknown.

`factile review /path --rev <observed-revision>` appends an explicit `process:factile/<version>` event at the current time with the observed revision. It keeps earlier history, content and generation metadata unchanged. Local review does not assert an authenticated human identity; arbitrary actor strings can still be imported as portable metadata claims. MCP exposes the same revision-checked `factile_review` operation only in writable mode.

`factile review list [path] [--evaluated-at <datetime>]` lists documents
whose review deadline has arrived or that changed after their last recorded
review. It defaults to the whole workspace. Each document appears once with
each applicable reason and its owning bundle.

Search accepts `--include-review`, `--evaluated-at`, `--status draft|stable|deprecated`, `--review-tier unverified|machine-confirmed|human-reviewed`, `--stale true|false`, and `--changed-since-review true|false`. Filters apply to query matches and are opt-in. Unknown values match neither boolean choice. `selection` records the evaluation time, applied filters, and excluded matching paths with reasons. Direct reads and unfiltered searches retain historical material. Domain fields such as `workflow_status` remain separate from OKF lifecycle.

## Complete Context Evidence

Context includes the complete selected concept metadata, sources and claim references, revision, source origin, and review/lifecycle/freshness state beside its Markdown. One `evaluated_at` applies to the whole pack; callers may supply an explicit timezone-aware datetime. Local mounted concepts identify their owning bundle and selected remote ref/revision where available. Hosted concepts identify the selected source URI, ref and immutable artifact revision, and include matching authenticated review actions.

The `utf8_json_bytes/4` estimator counts the UTF-8 bytes of compact JSON `[concept, summary]`, rounded up to one token per four bytes, for every included concept. It includes body, complete metadata, source evidence and derived qualifications. Request/selection bookkeeping and omission records are outside this content budget. A concept that cannot fit is omitted whole with `reason: token_budget` and `estimated_tokens`; evidence is never silently truncated. The budget reports requested maximum and used estimate. Related inclusion is limited to one hop from original query matches, within the selected path, physical source and available view/access scope; external resources are not fetched.
Text and browser Copy context exports put each concept's metadata in a JSON block followed by its original body in a separate fenced Markdown block. Fences exceed authored backtick runs. This keeps identical footnote labels local to their original document and preserves source IDs without rewriting claims. Selection, source identity, evaluation time, budget and omissions accompany the selected documents. Browser JSON export retains the original context result, request, source binding and explicit selected paths.

`factile context / query --evaluated-at 2026-09-11T08:00:00Z --max-tokens 4000` exposes the same selection and evidence through text, JSON, local MCP and the local browser bridge.

## Browser Evidence Curation

`factile ui --curator` enables the reusable Sources and review editor and `/writer/review` route. It patches only changed evidence fields under the observed document revision. Source extensions, body and unrelated metadata survive evidence edits. Review appends the actual local process and time; read-only mode rejects the route and arbitrary actor/time input is not accepted. Read/search bridge calls forward optional native review state and filters. The browser retains rejected drafts and requires an explicit reload to discard them.
