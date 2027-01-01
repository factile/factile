# @factile/cli

This scoped alias installs the same CLI as `factile`. To install it and
set up Codex, run this in your own terminal.

```bash
npm install -g @factile/cli && factile setup codex
```

Already installed? Run `factile setup codex`. If you're on a version before
0.15.0, run `factile update` first to get `setup` and `catalog`. Rerun setup
after upgrades to refresh the skill.

Cloud sign-in is optional. Approve in a browser on any device and keep the
link and code private. Use `factile setup codex --offline` to skip Cloud.

Open Codex in a project and say **“Onboard this project to Factile.”**
In a checkout with `factile.project.toml`, say **“Get me started with this project.”**

For “Install Factile and onboard this project”, a running agent can use
`npm install -g @factile/cli` if needed, run `factile setup codex --json` and
read the returned `skill_path` in the same session. Follow that skill,
leave sign-in to the user in a private terminal and wait for explicit
approval of a preview before connecting, uploading or editing the checkout.
Use `factile init` only for intentional workspace creation or repair.
