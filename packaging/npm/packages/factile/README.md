# Factile CLI

Install Factile and set up Codex in your own terminal.

```bash
npm install -g factile && factile setup codex
```

Already installed? Run `factile setup codex`. If you're on a version before
0.15.0, run `factile update` first to get `setup` and `catalog`. Rerun setup
after upgrades to refresh the skill.

npm installs the native CLI and its `ft` alias. Only the explicit setup
command installs the user skill.

Cloud sign-in is optional. Approve in any browser, including on another
device. Keep the link and code private. Use `factile setup codex --offline`
to skip Cloud.

Open Codex in any project and say **“Onboard this project to Factile.”**
In a checkout with `factile.project.toml`, say **“Get me started with this project.”**

## For a running coding agent

When asked “Install Factile and onboard this project”, use `npm install -g factile`
if needed, then `factile setup codex --json`. Read the returned `skill_path`
(`$HOME/.agents/skills/factile-onboard/SKILL.md`) and follow it in this session.
Leave login to the person in a private terminal. Inspect the checkout and
authorized sources, preview changes and wait for explicit approval before
connecting, uploading or changing the project.

## Local workspaces

Use `factile init` to explicitly create or repair a local workspace, starter
knowledge and detected repository guidance. Inspect with `factile status`
and `factile list /`.
