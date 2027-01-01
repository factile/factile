# Connection and review with the Factile CLI

## Choose the smallest change

Use the correct organization and compare **Library** → **Add to project**
with **Projects** → **Edit project** or **New project**. Check organization
and team defaults before adding anything. For each knowledge base record
**Uses** or **Maintains**, **Required** and **Follow approved** or **Pin
version**. Use Maintains only for a confirmed responsibility. Prefer following
approved updates unless compatibility requires a specific revision. Record why
a pin exists and who rechecks it. Flag conflicting defaults or local paths.

Preview the audience too. Leaving teams empty can expose a project to the
organization. Repository entries are optional. Preserve existing restrictions.
If a source is unavailable, report the blocking decision to the authorized
owner. Do not relax access or make required knowledge optional to pass a check.

## Join from a trusted checkout

Substitute the checkout's trusted executable where appropriate. Check the
CLI version, the intended server and the project name and stable ID. Let
each person sign in privately. Recheck `factile auth status --json` and
membership before connecting. Stop on mismatched identity, missing permission,
ambiguous root or a conflicting binding. Preview the target and affected files
and obtain explicit approval. Use `--quiet --json` together for agent-driven
connections to prevent an expired session from starting device login. If
authentication fails, leave sign-in to the person in a private terminal.

| Starting state | Authorized action from the exact root |
| --- | --- |
| No project binding | Use the project page's name with `factile --workspace . connect org/project --quiet --json`. |
| Binding already present, including a fresh clone | Use `factile --workspace . connect --quiet --json` without a name. Never replace a binding to resolve a mismatch. |
| Local only or online access unavailable | Keep using approved local sources where possible. Report the untested connection. Do not bypass a failed access check with cached files. |

A first connection can create a local docs bundle, manifests, ignore rule
and Codex reader files. Inspect occupied paths before applying. If existing
docs conflict, offer a separate empty workspace or a separately reviewed
local setup. An existing workspace retains its layout. Check the diff and
untracked files. For Git handoff include the reviewed workspace, root bundle,
necessary mount inputs or provisioning instructions, agent setup and
`factile.project.toml` (project name and ID). Check whether that identity
can travel to this audience. Exclude `.factile/`, credentials and private
snapshots. Use the normal repository review process.

Inspect `factile --workspace . status --json` including `health`,
`project.project`, `project.sources` and `project.issues`. Compare effective
mounts, source URIs, links, policies and revisions against the agreed selection.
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
that root and verify an actual read. On `project_revision_changed` compare the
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
