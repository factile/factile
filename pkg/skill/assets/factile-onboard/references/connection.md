# Connection and review with the Factile CLI

## Choose the smallest change

Use `factile project setup ORG/SLUG --input - --json` with one private JSON
request. Add `--workspace /exact/root` only to include connection. Omit it
for a project without a checkout. These are separate fictional examples.

```json
{"project_id":"project_123"}
```

```json
{"create":{"title":"Forecast","description":"Delivery planning","group_ids":[]},"add":[{"knowledge_base_id":"kb_1","relation":"uses","policy":"follow","required":true}]}
```

Use IDs from the confirmed organization. Either request can include `add`.
Review current selections, team and organization defaults, links, revisions
and local paths first. Empty `group_ids` shares project metadata across the
organization. Preview this explicitly. Preserve all existing restrictions.
Use `maintains` only for confirmed responsibility. Prefer `follow` unless
compatibility requires `pin`. A pin requests today's link revisions. If
an older pin or inherited choice conflicts, ask the owner to review it.
Leave the existing selection intact. Record why and who rechecks it.

After explicit approval repeat the same command and input with
`--apply <approval>` from that preview. Verify the returned ID, selections,
diff, status and actual reads. On interruption retry the same approved input
to check the receipt. If facts changed, review a fresh preview by stable ID.
Never delete a saved project to undo a local failure.

Members can select an allowed project. Writes require a direct human owner
or administrator with `factile.read` and `factile.publish`. For a blocked
change give that person the returned link, missing authority and exact
approved change. On older clients open the trusted Cloud application.
Production uses `https://factile.com/app/orgs/ORG/projects` for **New project**
and `https://factile.com/app/orgs/ORG/projects/SLUG` for **Edit project**.
For other deployments use their configured Cloud location. Recheck the
resulting ID and selections before connecting.
For missing source access ask its owner to check eligibility and publication.
Never relax access, change grants or weaken a requirement to pass a check.

## Join from a trusted checkout

**For the person sharing.** A clone omits an untracked binding. Compare
everyone who can read the repository with the project's allowed audience.
Privately preview the exact contents of `factile.project.toml` and the diff
for any instructions. This fictional example shows the only two fields.

```toml
[project]
name = "acme/forecast"
id = "project_123"
```

Offer a Git change only if every recipient may see that identity and all
included content. Review the workspace, root bundle, mount requirements and
agent instructions too. Explain any effect on signed-out local reads.
If the audience is broader or unknown, keep the binding local and offer
an authorized private project link instead. Exclude private paths, personal
defaults, credentials, snapshots and `.factile/` from the handoff. Committing,
pushing and publishing need separate decisions.

**For the teammate.** Identify the exact checkout and its own instructions.
Do not fall back to a parent or sibling. Name missing inputs, their impact,
how to obtain them and what can wait. Never repin or copy the owner's layout.

Even a local path in a bound workspace can trigger online access checks.
For local-only work, read independently permitted files directly or use
`factile --okf-bundle docs read /path --json` with the actual local bundle
and document path. This skips mounts and project checks. Defer connected
commands, doctor and host probes until online access is authorized.

- To read a shared guide, confirm the organization, project and readable
  selection. Explain what it covers. No component checkouts are needed.
- For a component check, verify its checkout, released reader and any
  required read-only export against the component's pinned revision.
- For a full workspace, follow its guide for required checkouts, shared
  practices, exports and launcher. Defer unrelated setup for a smaller task.

**Join only where needed.** Reuse a working connection. For authorized
online work, use the skill's account check (`factile auth login --agent --json`
with `--org ORG` when known) and the teammate's own active membership.
Verify the trusted server independently of the link. Match the catalog
name and stable ID to the intended project. If a link provides only a slug,
confirm the catalog identity in the preview. Stop on ambiguity, mismatch
or missing access. Preview the exact root, files, online checks and cache
effects. Obtain explicit approval before connecting.

- **Reviewed binding in a fresh clone.** From the exact root run
  `factile --workspace . connect --quiet --json` without a name. This checks
  the binding's ID and avoids interactive login. Never replace a conflict.
- **Private link without a binding.** Preview
  `factile --workspace . project setup ORG/SLUG --input - --json`.
  Supply only the expected ID on stdin, for example
  `{"project_id":"project_123"}`. Require `action: select` with no catalog
  changes. Review the audience, selection, ID and checkout effects. After
  approval repeat the same input with
  `factile --workspace . project setup ORG/SLUG --input - --apply <approval> --json`
  using that preview's `approval` value. This connects the checkout. Check
  the verified and connected IDs. If the slug now points elsewhere, stop.
- **Older CLI or server without this preview.** Use a separately reviewed
  binding with both name and ID as above or defer connection until supported.
  Never connect by slug alone.
- **Local only or access unavailable.** Continue with permitted local files.
  Mark the connection unverified. Never substitute cached or lookalike local
  content for an inaccessible source.

A first connection can create a local docs bundle, manifests, ignore rule
and Codex reader files. Inspect occupied paths before applying. If existing
docs conflict, offer a separate empty workspace or a separately reviewed
local setup. An existing workspace retains its layout. Check the diff and
untracked files against the preview.

**Verify the result.** Inspect `factile --workspace . status --json`. Check
`health` and any `project_check` limits. A local result alone cannot verify
project access. Compare `project.project`, `project.sources`, `project.issues`,
effective mounts, source URIs, links, policies and revisions with the preview.
A complete project can have missing optional sources. On `project_incomplete`
check required access, publication and pins with the maintainer. Keep hidden
sources private. Recheck before relying on affected answers. Use
`factile review list /scope --json` to find recorded freshness issues.
An empty result cannot establish that every claim is current. Compare the
actual evidence with the task and check pending proposals separately.

A connection can return `agent: unconfigured` when preserving local instructions.
If a write-capable integration already exists, do not start it for this task.
Check the actual host executable, workspace and effective MCP settings before
starting a trusted host. Use `factile skill doctor codex --json` for standard
Codex setup. Preserve custom settings and suggest a reviewed integration using
`factile mcp serve --stdio --read-only` where missing. Restart the host from
that root. Check the MCP version against the selected CLI and verify an
actual read of the task evidence. On `project_revision_changed` compare the
change, use `factile_refresh` on the indicated mount and reread affected paths.

## Route the smallest useful contribution

Check existing drafts and proposals first. Structured contributions require
CLI 0.14 or later and Server 0.8 or later. For Cloud work use the installed
Factile guidance and `factile propose --help`. For a permitted following source
with `project.project.agent_proposals_enabled` true, preview one request for
`factile propose --input - --json`. Keep the input private. Never change the
policy to enable a submission.

- Bind `project_id` to the observed project. From the matching project source
  take `source_uri`, `bundle_link_id`, `expected_origin` from origin,
  `expected_channel` from ref or `@revision`, and `expected_revision` from
  the **source** revision. Use the full mounted path. For existing content
  compare with `concept.origin` from the read, including `managed_in` and
  `channel`. Stop and reconcile any drift.
- Include reason, audience-safe evidence, impact, uncertainty and trigger.
  For a correction supply the proposed Markdown body, with type and title
  only for creation. Include necessary evidence in the text. Group related
  changes only under the same link. For an unresolved gap, contradiction
  or review request omit changes and use the corresponding investigation kind.
- Report the receipt. Pending changes are invisible to readers. An independent
  human who neither submitted nor edited the draft reviews the whole change
  in Cloud. Preserve a stale draft for comparison. Never retry with a new
  revision automatically. Duplicate or unchanged receipts need no resubmission.
- For a Git handoff verify the repository, branch, bundle directory and
  imported commit first. A handoff opens no pull request. Local Git work
  follows the owner's normal review. External publishers control their own
  changes. Neither route authorizes sending anything externally.
- After acceptance, read the approved revision from a following checkout.
  If evidence changed, use `factile review list /path --since-rev PRIOR --json`
  with the previous **concept** revision to inspect direct dependents in
  that mount. Recheck relevant answers and keep deliberate pins intact.
