package factile

import (
	"context"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/factile/factile/pkg/conceptschema"
	"github.com/factile/factile/pkg/okf"
	"github.com/factile/factile/pkg/vfs"
)

type MaterialAssessment struct {
	Kind         string `json:"kind"`
	Standard     string `json:"standard"`
	Profile      string `json:"profile"`
	Association  string `json:"association"`
	Availability string `json:"availability"`
	Field        string `json:"field,omitempty"`
}

func materialOrStub(item scopedConcept) bool {
	kind := item.Concept.Frontmatter["type"]
	return kind == "Material" || kind == "Forwarding Stub"
}

var generatedTime = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]+)?Z$`)

// Only recognize the exact move templates. A deprecated record is still a Material.
func forwardingField(c Concept) string {
	f := c.Frontmatter
	if (f["type"] != "Material" && f["type"] != "Forwarding Stub") || f["status"] != "deprecated" {
		return ""
	}
	n := len(f)
	if title, ok := f["title"]; ok {
		if _, ok := title.(string); !ok {
			return ""
		}
		n--
	}
	body := strings.TrimSpace(c.Markdown)
	if target, ok := f["superseded_by"].(string); n == 3 && ok && body == "This concept moved to its [replacement]("+target+")." {
		return "superseded_by"
	}
	target, ok := f["replaced_by"].(string)
	gen, _ := f["generated"].(map[string]any)
	if len(f) == 5 && n == 4 && f["type"] == "Material" && ok && len(gen) == 2 && gen["by"] == "process:factile-server" && body == "Moved to ["+target+"]("+target+")." {
		at, _ := gen["at"].(string)
		stamp, err := time.Parse(time.RFC3339Nano, at)
		if err == nil && stamp.Year() != 0 && generatedTime.MatchString(at) {
			return "replaced_by"
		}
	}
	return ""
}

func (w *LocalWorkspace) materialDestination(mount vfs.Mount, c Concept) *scopedConcept {
	seen := map[string]bool{}
	for {
		key := forwardingField(c)
		if key == "" || seen[c.ConceptID] {
			return nil
		}
		seen[c.ConceptID] = true
		target := c.Frontmatter[key].(string)
		if key == "superseded_by" {
			decoded, err := url.PathUnescape(target)
			if err != nil || !strings.HasSuffix(decoded, ".md") || escapedBundlePath(strings.TrimPrefix(decoded, "/")) != target {
				return nil
			}
			target = strings.TrimSuffix(decoded, ".md")
		} else if strings.HasSuffix(target, ".md") {
			return nil
		}
		if !strings.HasPrefix(target, "/") || target == "/" || path.Clean(target) != target || strings.Contains(target, "\\") {
			return nil
		}
		id := strings.TrimPrefix(target, "/")
		if id != okf.NormalizeConceptID(id) || seen[id] || okf.IsReservedFile(id+".md") {
			return nil
		}
		item, issues, err := w.validateConcept(mount, id)
		if err != nil || item == nil || hasErrors(issues) {
			return nil
		}
		if forwardingField(item.Concept) == "" {
			if item.Concept.Frontmatter["type"] != "Material" {
				return nil
			}
			return item
		}
		c = item.Concept
	}
}

func (r *ValidationResult) addAssessment(c Concept, assessment MaterialAssessment) {
	if r.Materials == nil {
		r.Materials = map[string]MaterialAssessment{}
	}
	r.Materials[c.Path] = assessment
	if assessment.Standard == "failed" {
		r.Valid = false
		r.Issues = append(r.Issues, ValidationIssue{Severity: "error", Code: "invalid_material", Path: c.Path, ConceptID: c.ConceptID,
			Message: "Invalid " + assessment.Kind + " field " + assessment.Field, Details: map[string]any{"field": assessment.Field}})
	}
}

// Base-only validation still checks Materials and forwarding stubs.
func (w *LocalWorkspace) applyMaterialStandard(ctx context.Context, result ValidationResult, scopes []schemaScope) (ValidationResult, error) {
	var standard conceptschema.MaterialStandard
	for _, scope := range scopes {
		if _, err := w.assessMaterials(ctx, &result, scope, &standard); err != nil {
			return ValidationResult{}, schemaError(err)
		}
	}
	return result, nil
}

func (w *LocalWorkspace) assessMaterials(ctx context.Context, result *ValidationResult, scope schemaScope, standard *conceptschema.MaterialStandard) ([]scopedConcept, error) {
	if scope.Submission == "" && !slices.ContainsFunc(scope.Concepts, materialOrStub) {
		return scope.Concepts, nil
	}
	var records []scopedConcept
	for _, item := range scope.Concepts {
		c := item.Concept
		if c.Path != scope.Submission && (c.Frontmatter["type"] == "Forwarding Stub" || forwardingField(c) != "") {
			a := MaterialAssessment{Kind: "stub", Standard: "not_applicable", Profile: "not_applicable", Association: "not_applicable", Availability: "not_applicable"}
			destination := w.materialDestination(scope.Mount, c)
			if destination == nil {
				key := forwardingField(c)
				if key == "" {
					key = "superseded_by"
					for _, claim := range []string{"material_id", "material_version", "files"} {
						if _, ok := c.Frontmatter[claim]; ok {
							key = claim
							break
						}
					}
				}
				a.Standard, a.Field = "failed", "/"+key
			}
			result.addAssessment(c, a)
			if destination == nil {
				continue
			}
			item = *destination
		}
		records = append(records, item)
	}
	for _, item := range records {
		c := item.Concept
		if c.Frontmatter["type"] != "Material" && c.Path != scope.Submission {
			continue
		}
		if _, ok := result.Materials[c.Path]; ok {
			continue
		}
		field, err := standard.Check(ctx, c.Frontmatter, item.acquiredQuoted)
		if err != nil {
			return nil, err
		}
		a := MaterialAssessment{Kind: "material", Standard: "passed", Profile: "not_applicable", Association: "unconfirmed", Availability: "unconfirmed"}
		if field != "" {
			a.Standard, a.Field = "failed", field
		}
		result.addAssessment(c, a)
	}
	return records, nil
}
