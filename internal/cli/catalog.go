package cli

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/factile/factile/pkg/remotesource"
)

const catalogUsage = `factile catalog --org <slug> [--json]

List the projects, knowledge bases and organization or team defaults visible
to your signed-in human account. This online check needs no workspace. It
does not sign in, connect, change your saved organization or read documents.

Check the account and memberships first. For agent-led sign-in, use
factile auth login --agent --org acme --json. On private_ui_unavailable,
run factile setup codex --sign-in-only in your own private terminal on
the same host. Check help on older clients. Keep links and codes private.

  factile auth status --json
  factile catalog --org acme --json

Replace acme with the requested or bound organization. If several are
possible, confirm the choice first. Choosing a slug grants no access.
Empty lists mean nothing is visible to this account. Access failures exit
with an error. Use factile status in a connected project for actual sources.
See factile project setup --help to preview a selection or create a project.`

func runCatalog(ctx context.Context, args []string, global globals, stdout io.Writer) (int, error) {
	if hasHelp(args) {
		return showUsage(stdout, catalogUsage)
	}
	if len(args) != 3 || args[1] != "--org" {
		return usage(global, stdout, catalogUsage)
	}
	auth, err := newCloudAuthClient()
	if err != nil {
		return 0, err
	}
	client := remotesource.Client{Auth: auth}
	index, err := client.Catalog(ctx, args[2])
	if err != nil {
		return 0, err
	}
	if global.structuredOutput() {
		return writeResult(stdout, global, index)
	}
	if global.Quiet {
		return 0, nil
	}
	out := bufio.NewWriter(stdout)
	fmt.Fprintf(out, "Visible in %s\nProjects (%d)\n", index.OrganizationSlug, len(index.Projects))
	for _, p := range index.Projects {
		fmt.Fprintf(out, "  %s/%s  %q  (%s)\n", index.OrganizationSlug, p.Slug, p.Title, p.ID)
	}
	fmt.Fprintf(out, "Knowledge bases (%d)\n", len(index.KnowledgeBases))
	names := make(map[string]string)
	for _, base := range index.KnowledgeBases {
		names[base.ID] = base.LibrarySlug + "/" + base.Slug
		fmt.Fprintf(out, "  %s  %q  (%s)", names[base.ID], base.Title, base.ID)
		if base.MaintainedBy != "" {
			fmt.Fprintf(out, "  maintained by %q", base.MaintainedBy)
		}
		if len(base.UsedBy) > 0 {
			fmt.Fprintf(out, "  used by %q", strings.Join(base.UsedBy, ", "))
		}
		fmt.Fprintln(out)
	}
	fmt.Fprintf(out, "Defaults (%d)\n", len(index.Defaults))
	for _, d := range index.Defaults {
		scope := "Organization"
		if d.GroupName != "" {
			scope = fmt.Sprintf("Team %q", d.GroupName)
		} else if d.GroupID != "" {
			scope = fmt.Sprintf("Team %q", d.GroupID)
		}
		requirement := "optional"
		if *d.Required {
			requirement = "required"
		}
		fmt.Fprintf(out, "  %s  %s  %s  %s\n", scope, names[d.KnowledgeBaseID], d.Policy, requirement)
	}
	return 0, out.Flush()
}
