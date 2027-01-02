# @factile/cli

This scoped alias installs the same CLI as `factile`. In Codex, ask
**“Install Factile and onboard this project.”** If the host cannot install
or find Factile, run this once in your terminal.

```bash
npm install -g @factile/cli && factile setup codex --offline
```

To add or refresh the skill alone, run `factile setup codex --offline`.
Versions before 0.15.0 lack `setup` and `catalog`. Upgrade first.
Check command help for the new agent sign-in option.

For Cloud discovery, Codex reuses verified access or starts private browser
approval and waits. Linux terminal sessions use `xdg-open`. SSH needs a
display or an existing private `BROWSER` handler that can reach the CLI
host's loopback page for new sign-in. Only if that is unavailable, run
`factile setup codex --sign-in-only` in your private terminal on that host.
Released 0.15.0 offers `factile setup codex` for a managed skill.
Approve on any device. Never paste the link, code or login output into chat.

Open Codex in a project and say **“Onboard this project to Factile.”**
In a checkout with `factile.project.toml`, say **“Get me started with this project.”**

For “Install Factile and onboard this project”, a running agent can use
`npm install -g @factile/cli` if needed. Verify the executable and
`factile version`, run `factile setup codex --json` and read the verified
`skill_path` in the same session. Restart only if Codex cannot see the
executable or skill. If `factile auth login --help` offers it, use
`factile auth login --agent --json` for authorized discovery. Wait for
private browser approval and verify the account and membership. Otherwise
offer private terminal setup. Never capture ordinary login or ask for codes
or pasted output. Obtain approval before connecting, uploading or editing.
Use `factile init` only for intentional workspace creation or repair.
