---
type: Guide
title: Reading Knowledge
description: Navigate, read, search, assemble context, inspect links, and validate a Factile workspace.
tags: [factile, cli, reader, context]
legacy_metadata:
  timestamp: "2026-07-27T00:00:00+02:00"
generated:
  at: "2027-01-02T00:18:04.423060575Z"
  by: factile/v0.14.0
---

# Reading Knowledge

Reader commands use logical Factile paths and work the same across root-bundle
content, mounted local bundles, and cached Git bundles.

## Read a portable OKF bundle

Use the physical bundle directory when a third-party bundle has no Factile
workspace manifest.

```bash
factile --okf-bundle ./downloaded-bundle validate /
factile --okf-bundle ./downloaded-bundle list /
factile --okf-bundle ./downloaded-bundle mcp serve --stdio
```

The selector opens only that directory and makes it read-only. Use
`--workspace` to read a configured workspace with mounts and views.
An OKF 0.3 reader skips plain Markdown and hidden files, and derives trust
from verification events that apply to the current content. Use
`factile read <path> --include-review --json` to inspect review history and
the current events separately.

## Discover a bundle before mounting it

`factile bundle inspect ./downloaded-bundle` shows authored title, description
and license when present. A license can be SPDX text or a link to an existing
file in the bundle. A repository's code license does not set its bundle license.

A mount's explicit title and description take precedence over the bundle
manifest, then the root index. The root index's authored metadata remains
available in JSON output under `bundle_metadata`.

## Start shallow

```bash
factile status
factile list /
factile list / --brief
factile list /guides
factile stat /guides/setup
```

`list` shows immediate folders and documents. `--brief` returns compact cards
with useful metadata. `stat` inspects one path without loading the complete
document. For a local Markdown document, `stat` also shows `source_path`.
Use it to find the owning file when reading through a mount. The card's
`writable` value still describes access from the active workspace.

Read a known document explicitly:

```bash
factile read /guides/setup
```

For interactive scanning, a lone path is convenient:

```bash
factile /guides/setup
factile /guides
```

It tries `read` first, then `list` only when no document exists at the path.

## Read a Material

`list`, `list --brief`, `stat` and `search` include the OKF type for each
concept. A `Material` describes retained files. A `Forwarding Stub` points
to the current path. Folders and mounts have no concept type. Search
matches record metadata and body text. It never looks inside the files.

A permitted local copy supports reading, search, links and validation
offline. `factile validate / --json` reports file association and
availability as `unconfirmed`. Private hosted snapshots still require
online access checks. No original downloads during browsing or lookup.

After signing in, look up the ID and request one exact filename from the
record. Replace the sample ID and version with the ones you inspected.

```bash
factile material lookup mat_example --json
factile material fetch mat_example --material-version ver_first \
  --file data.csv --output ./review-copy.csv --json
```

An exact file request can retrieve a previously authorized version after
a same-name replacement, subject to current access and retention. Supply
`--revision` to check a particular source snapshot or `--ref` to limit
the request to a channel head. A missing original never falls back to
newer bytes. A connection failure returns `remote_source_unavailable`.

Without a hosted selection the Server can resolve the owner from the ID.
In a workspace with hosted sources, use `--source factile://example/reports`
when several are eligible. A project snapshot, pinned mount or resolved
reference limits both operations to that revision. An ID first added later
stays hidden even when you request the later revision.

A mount saved with `--ref stable` follows that channel. Lookup uses its head.
Fetch can read an older version released on the same channel. Pass
`--revision` to select a release or `--ref stable` on the fetch itself to
require the current head. A floating mount without a saved ref follows the
source's default channel. Access to other channels never widens the mount.
The CLI checks that the Server honors this restriction before requesting
a file. Without confirmation it returns `remote_source_unavailable`.

With `--view` the record must be visible in a selected hosted mount and
a fetch uses that same record revision. To retrieve an older version
through a view, supply its visible source revision.

Choose an unused filename outside Factile state and read-only mounts.
Factile checks transfer completion and saves a private file using a
hard link in the destination directory. A failed transfer leaves no
partial result and preserves existing files. There is no original cache
or background synchronization. See the [command reference](../reference/commands.md)
for capture, correction and Git handoff.

## Read a document's Git history

```bash
factile history /guides/setup
factile history /guides/setup --diff <commit>
```

History follows the owning local Git checkout, including for a mounted
document. A diff compares the selected commit with the current local file.

## Search and context

Search returns ranked document matches:

```bash
factile search / "database migration"
factile search /operations "rollback"
```

Context starts with search and assembles matching documents within a token
budget:

```bash
factile context / "how do releases roll back?"
factile context / "release rollback" --max-tokens 8000 --depth 1
```

Search ignores common question framing such as `how do` and conservative prose
terms such as `a`, `an`, `the`, and `with` when substantive terms remain. A
query made only of those terms keeps them as a deliberate fallback. Plain words
match complete Unicode letter-or-digit tokens, so `cat` does not match
`application`. Paths, resources, and terms containing identifier punctuation
remain case-insensitive literals. When literal search finds nothing, Factile
tries common word endings and unambiguous one-letter corrections for longer
words found in the selected documents. JSON still echoes the original query.

Ranking keeps the established metadata field weights, caps repeated evidence
for one term after its third occurrence in a field, and scales multi-term
scores by the share of distinct query terms the document matches. Body evidence
comes from the best single Markdown passage: a heading-bounded section, or a
blank-line paragraph when the document has no headings. Fenced code remains
inside its surrounding passage. Subheadings add modest evidence without
duplicating an H1 title, and exact multi-term phrases in descriptions and the
winning body passage receive a small fixed bonus.

Each result snippet comes from that same winning passage and favors an exact
phrase or the smallest span covering the matched terms. Context preserves the
Search order but still returns complete Markdown documents. These deterministic
rules favor broad, coherent evidence without turning search into semantic
retrieval.

`--depth 0` disables related-link expansion. `--depth 1` includes one-hop links
and backlinks; deeper values are not supported. Omitted documents are reported
when they do not fit the budget.

Use `--passages` to return the best matching section of each document:

```bash
factile context /guides "rename" --passages --max-tokens 1200 --json
```

Passage mode includes the source path and revision, heading when available,
and original Markdown. It skips link expansion and reports matches without
matching body text or passages that exceed the remaining budget.

## Inspect relationships

```bash
factile graph /
factile graph /architecture --depth 1
```

The graph is derived from Markdown links. It is not a separate database and
does not infer relationships absent from the authored documents.

Absolute links start at the document's owning bundle. In a composed workspace,
an unresolved absolute link can also reach an existing target under an explicit
workspace mount, such as a shared contracts bundle.

## Narrow with a view

When a workspace defines a relevant view, inspect it before using it:

```bash
factile view list
factile view inspect onboarding
factile list / --view onboarding
factile search / "setup" --view onboarding
factile context / "first contribution" --view onboarding
factile graph / --view onboarding
factile validate / --view onboarding
```

A view narrows scope; it does not change paths or access. `read` remains
path-only.

## Validate what you read

```bash
factile validate /
factile validate /guides
```

Malformed concepts are errors. Broken visible Markdown links are warnings. A
warning does not by itself make the report invalid, but it should be reviewed.

Use `--json` for every scripted or agent call. It preserves result fields that
human text intentionally summarizes.
