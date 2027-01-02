package render

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/factile/factile/pkg/factile"
)

func (r *Renderer) RenderSearch(w io.Writer, result factile.SearchResults) error {
	if _, err := fmt.Fprintln(w, r.path("Search "+result.Path)); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(w, "Query: "+result.Query); err != nil {
		return err
	}
	if err := renderProjectCheck(w, result.ProjectCheck); err != nil {
		return err
	}
	for _, issue := range result.ProjectIssues {
		if _, err := fmt.Fprintln(w, "Warning: "+issue.Message); err != nil {
			return err
		}
	}
	if result.Selection != nil {
		if _, err := fmt.Fprintf(w, "Selection evaluated at %s; %d matching documents excluded by review filters. Direct reads remain available.\n", result.Selection.EvaluatedAt, len(result.Selection.Excluded)); err != nil {
			return err
		}
		for _, excluded := range result.Selection.Excluded {
			if _, err := fmt.Fprintf(w, "  %s: %s\n", excluded.Path, excluded.Reason); err != nil {
				return err
			}
		}
	}
	if len(result.Results) == 0 {
		_, err := fmt.Fprintln(w, "\nNo results.")
		return err
	}
	for i, item := range result.Results {
		if _, err := fmt.Fprintln(w); err != nil {
			return err
		}
		line := fmt.Sprintf("%d. %.2f %s", i+1, item.Score, item.Concept.Path)
		if origin := item.Concept.Origin; origin != nil {
			line += "  " + strings.TrimSpace(origin["state"]+" "+origin["revision"])
		}
		if item.Concept.Title != "" {
			line += "  " + item.Concept.Title
		}
		if _, err := fmt.Fprintln(w, line+typeLabel(item.Concept.Type)); err != nil {
			return err
		}
		if err := renderReview(w, item.Concept.ReviewState); err != nil {
			return err
		}
		if item.Snippet != "" {
			if _, err := fmt.Fprintln(w, "   "+oneLine(item.Snippet)); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *Renderer) RenderContext(w io.Writer, result factile.ContextPack) error {
	if _, err := fmt.Fprintf(w, "# Factile context\n\nContext %s\nQuery: %s\n", result.Path, result.Query); err != nil {
		return err
	}
	selection := map[string]any{"path": result.Path, "query": result.Query, "view": result.View, "evaluated_at": result.EvaluatedAt, "budget": result.Budget, "omitted": result.Omitted}
	if result.ProjectCheck != nil {
		selection["project_check"] = result.ProjectCheck
	}
	if len(result.ProjectIssues) > 0 {
		selection["project_issues"] = result.ProjectIssues
	}
	if result.Mode != "" {
		selection["mode"] = result.Mode
	}
	metadata, err := json.MarshalIndent(selection, "", "  ")
	if err != nil {
		return err
	}
	if err := fencedContext(w, string(metadata), "json"); err != nil {
		return err
	}
	for index, concept := range result.Concepts {
		if err := renderContextEvidence(w, concept, index); err != nil {
			return err
		}
	}
	for _, passage := range result.Passages {
		heading := passage.Heading
		if heading == "" {
			heading = "Matching passage"
		}
		if _, err := fmt.Fprintf(w, "\n## %s\n\n", heading); err != nil {
			return err
		}
		if err := renderPassage(w, passage); err != nil {
			return err
		}
	}
	return nil
}

func (r *Renderer) RenderGraph(w io.Writer, result factile.GraphResult) error {
	if _, err := fmt.Fprintln(w, r.path("Graph "+result.Path)); err != nil {
		return err
	}
	if err := renderProjectCheck(w, result.ProjectCheck); err != nil {
		return err
	}
	if len(result.Nodes) > 0 {
		if _, err := fmt.Fprintln(w, "\nNodes:"); err != nil {
			return err
		}
		for _, node := range result.Nodes {
			if _, err := fmt.Fprintln(w, "  "+summaryLine(node.Concept.Path, node.Concept.Title, node.Concept.Description)); err != nil {
				return err
			}
		}
	}
	if len(result.Edges) > 0 {
		if _, err := fmt.Fprintln(w, "\nEdges:"); err != nil {
			return err
		}
		for _, edge := range result.Edges {
			line := fmt.Sprintf("  %s -> %s", edge.From, edge.To)
			if edge.Kind != "" {
				line += " (" + edge.Kind + ")"
			}
			if _, err := fmt.Fprintln(w, line); err != nil {
				return err
			}
		}
	}
	if len(result.Nodes) == 0 && len(result.Edges) == 0 {
		if _, err := fmt.Fprintln(w, "\nNo graph entries."); err != nil {
			return err
		}
	}
	if len(result.Issues) > 0 {
		if err := r.renderIssues(w, result.Issues); err != nil {
			return err
		}
	}
	if len(result.Omitted) > 0 {
		if err := r.renderOmitted(w, result.Omitted); err != nil {
			return err
		}
	}
	return nil
}

func (r *Renderer) RenderValidation(w io.Writer, result factile.ValidationResult) error {
	if err := renderProjectCheck(w, result.ProjectCheck); err != nil {
		return err
	}
	status := "valid"
	if !result.Valid {
		status = "invalid"
	}
	if _, err := fmt.Fprintln(w, status+" "+result.Path); err != nil {
		return err
	}
	if result.OKF != nil {
		base := "valid"
		if !result.OKF.Valid {
			base = "invalid"
		}
		if _, err := fmt.Fprintln(w, "OKF: "+base); err != nil {
			return err
		}
	}
	for _, path := range slices.Sorted(maps.Keys(result.Materials)) {
		a := result.Materials[path]
		if a.Kind == "material" {
			if _, err := fmt.Fprintf(w, "Material %s  standard %s  profile %s  association %s  availability %s\n", path, a.Standard, a.Profile, a.Association, a.Availability); err != nil {
				return err
			}
		}
	}
	if len(result.ConceptSchemas) == 0 {
		if _, err := fmt.Fprintln(w, "Schemas: not evaluated or not reported by this source"); err != nil {
			return err
		}
	}
	for _, entry := range result.ConceptSchemas {
		scope := "complete bundle"
		if !entry.CompleteBundle {
			scope = "scoped"
		}
		message := "not evaluated"
		if entry.Result != nil {
			report := entry.Result
			switch {
			case !report.Conformant:
				message = fmt.Sprintf("invalid; schemas: %d, evaluated concepts: %d", len(report.Schemas), report.EvaluatedConcepts)
			case len(report.Schemas) == 0:
				message = "no schemas"
			case report.EvaluatedConcepts == 0:
				message = fmt.Sprintf("schemas: %d; no matching concepts", len(report.Schemas))
			default:
				message = fmt.Sprintf("valid; schemas: %d, evaluated concepts: %d", len(report.Schemas), report.EvaluatedConcepts)
			}
		}
		if entry.SkippedReason != "" {
			message += "; " + entry.SkippedReason
		}
		if entry.SkippedConcepts > 0 {
			message += fmt.Sprintf("; %d base-invalid concepts skipped", entry.SkippedConcepts)
		}
		if _, err := fmt.Fprintf(w, "Schemas %s (%s): %s\n", entry.BundlePath, scope, message); err != nil {
			return err
		}
	}
	if err := r.renderIssues(w, result.Issues); err != nil {
		return err
	}
	if len(result.SchemaDiagnostics) > 0 {
		if _, err := fmt.Fprintln(w, "\nSchema fields:"); err != nil {
			return err
		}
		for _, diagnostic := range result.SchemaDiagnostics {
			if _, err := fmt.Fprintf(w, "  %s %s: %s (schema %s, %s)\n", diagnostic.Path, diagnostic.Field, diagnostic.Message, diagnostic.SchemaID, diagnostic.Keyword); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *Renderer) renderIssues(w io.Writer, issues []factile.ValidationIssue) error {
	groups := map[string][]factile.ValidationIssue{}
	var order []string
	for _, issue := range issues {
		severity := strings.ToLower(strings.TrimSpace(issue.Severity))
		if severity == "" {
			severity = "issue"
		}
		if _, ok := groups[severity]; !ok {
			order = append(order, severity)
		}
		groups[severity] = append(groups[severity], issue)
	}
	for _, severity := range issueSeverityOrder(order) {
		if _, err := fmt.Fprintln(w); err != nil {
			return err
		}
		if _, err := fmt.Fprintln(w, r.issueHeading(severity)); err != nil {
			return err
		}
		for _, issue := range groups[severity] {
			if _, err := fmt.Fprintln(w, "  "+issueLine(issue)); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *Renderer) renderOmitted(w io.Writer, omitted []factile.OmittedItem) error {
	if _, err := fmt.Fprintln(w, "\nOmitted:"); err != nil {
		return err
	}
	for _, item := range omitted {
		line := "  "
		if item.Path != "" {
			line += item.Path + " - "
		}
		line += item.Reason
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
	}
	return nil
}

func (r *Renderer) issueHeading(severity string) string {
	heading := strings.ToUpper(severity[:1]) + severity[1:] + "s:"
	if !r.colorEnabled {
		return heading
	}
	switch severity {
	case "error":
		return r.styles.Error.Render(heading)
	case "warning", "warn":
		return r.styles.Warning.Render(heading)
	default:
		return r.styles.Label.Render(heading)
	}
}

func issueSeverityOrder(seen []string) []string {
	preferred := []string{"error", "warning", "warn", "issue"}
	known := map[string]bool{}
	var ordered []string
	for _, severity := range preferred {
		for _, item := range seen {
			if item == severity && !known[item] {
				ordered = append(ordered, item)
				known[item] = true
			}
		}
	}
	for _, item := range seen {
		if !known[item] {
			ordered = append(ordered, item)
			known[item] = true
		}
	}
	return ordered
}

func issueLine(issue factile.ValidationIssue) string {
	var parts []string
	if issue.Path != "" {
		parts = append(parts, issue.Path)
	}
	if issue.ConceptID != "" {
		parts = append(parts, issue.ConceptID)
	}
	if issue.Code != "" {
		parts = append(parts, "["+issue.Code+"]")
	}
	if issue.Message != "" {
		parts = append(parts, issue.Message)
	}
	return strings.Join(parts, " ")
}

func oneLine(value string) string {
	return strings.Join(strings.Fields(value), " ")
}
