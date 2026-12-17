---
type: Guide
title: Sharing and opening Factile links
generated:
  at: "2026-12-17T19:43:27.966322962Z"
  by: factile/v0.9.1
---

# Sharing and opening Factile links

Copy a link from the reader into a ticket. The recipient can open their own copy of the document even when your computer is offline. The link grants no access and publishes nothing. Anyone who sees it can read the bundle name, path, and any extra fields you include.

## Share a document

Use **Copy link** beside a document or heading. The adjacent menu also offers Markdown, a link with its source, and a permalink when a saved revision is available. From a terminal, run any of these commands in your workspace.

```sh
factile link /design/authentication
factile link /design/authentication --section session-expiry
factile link /design/authentication --source
factile link /design/authentication --permalink --source
```

A typical link looks like `https://factile.com/r/#hup-admin/design/authentication?id=7KT4M2P9X6QS&section=session-expiry`. The path is relative to the owning bundle. A different workspace can mount it under another name. Moving a document or editing a heading can still break existing links.

New bundles get an offline ID. Commit the bundle manifest with the docs to preserve that ID across clones. Older bundles work by name. Once everyone has a CLI that understands the ID field, run `factile init --assign-id` to add it to an existing bundle. Earlier versions may reject the new field.

## Open a link

Run `factile status` once in the recipient workspace. To enable **Open locally** on the reference page, run `factile open --register` once with the installed binary on Linux, macOS or Windows. The browser may request permission. Registration is optional for terminal use.

```sh
factile open 'https://factile.com/r/#hup-admin/design/authentication'
factile open '#hup-admin/design/authentication?section=session-expiry' --no-open
factile read '#hup-admin/design/authentication' --json
factile --workspace /work/hup-admin read '#hup-admin/design/authentication'
```

Quote the reference so the shell preserves the hash and any ampersands. The open command serves a read-only reader on loopback. It exits after 30 minutes without a request. Open the link again to start a new session. Use `--no-open` to print its address without launching the browser. A section controls browser navigation. Reading returns the whole document.

The CLI checks the current workspace and its mounts, then previously visited workspaces. An ID must match even after a rename. Use `--workspace` to restrict lookup if several checkouts match. The CLI saves workspace locations under `workspaces` in the user configuration directory, normally `~/.config/factile` on Linux. Removing a location record forgets it until the next visit. Missing checkouts are skipped.

## Choose a version or source

A normal link opens the recipient's current version. A permalink includes `rev` for an exact revision. A local Git document and its manifest must match the committed files before a permalink is offered. A named local branch or tag can be requested with `ref` instead of `rev`. Historical Markdown opens from a temporary snapshot without changing branches. Managed Git and Cloud mounts require the selected version in the local cache. Missing versions produce an error.

The optional `git` and `cloud` hints disclose the repository or hosted source. When a bundle is missing, use an authorized checkout or mount it explicitly, then retry. Factile never clones a repository from a link.

## Use a link with an agent

Pass a full link or quoted shorthand to the CLI's `read`, `stat` or `list` command. Local MCP accepts these references in the path argument of `factile_read`, `factile_stat` and `factile_list` within its configured workspace only. Call `factile_reference` with a workspace path and optional `section`, `source` and `permalink` arguments to get a URL.
