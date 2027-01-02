# Factile CLI

Open Codex in your project and say **“Onboard this project to Factile.”**
For a new installation, ask **“Install Factile and onboard this project.”**
If the host cannot install or find Factile, run this once in your terminal.

```bash
npm install -g factile && factile setup codex --offline
```

To add or refresh the skill alone, run `factile setup codex --offline`.
Versions before 0.15.0 lack `setup` and `catalog`. Upgrade first.
Check command help for the new agent sign-in option.

npm installs the native CLI and its `ft` alias. Only the explicit setup
command installs the user skill.

For Cloud discovery, Codex reuses verified access or starts private browser
approval and waits. Linux terminal sessions use `xdg-open`. SSH needs a
display or an existing private `BROWSER` handler that can reach the CLI
host's loopback page for new sign-in. Only if that is unavailable, run
`factile setup codex --sign-in-only` in your private terminal on that host.
Released 0.15.0 offers `factile setup codex` for a managed skill.
Approve on any device. Never paste the link, code or login output into chat.

In a checkout with `factile.project.toml`, say **“Get me started with this project.”**

## For a running coding agent

When asked “Install Factile and onboard this project”, use `npm install -g factile`
if needed. Verify the executable and `factile version`, run
`factile setup codex --json` and read the verified `skill_path` in this
session. Restart only if Codex cannot see the executable or skill.
For authorized Cloud discovery check `factile auth login --help` first.
If supported, run `factile auth login --agent --json` and wait for the
person to approve in their private browser. Verify the returned account
and membership. Otherwise offer private terminal setup. Never capture
ordinary login, request a code or ask for pasted output. Preview changes
and wait for approval before connecting, uploading or editing the project.

## Local workspaces

Use `factile init` to explicitly create or repair a local workspace, starter
knowledge and detected repository guidance. Inspect with `factile status`
and `factile list /`.
