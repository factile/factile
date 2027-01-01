package factile

import (
	"context"
	"strings"
	"time"

	"github.com/factile/factile/pkg/okf"
	"github.com/factile/factile/pkg/version"
	"github.com/factile/factile/pkg/vfs"
)

func evaluationTime(value string) (string, error) {
	if value == "" {
		return time.Now().UTC().Format(time.RFC3339Nano), nil
	}
	if _, valid := okf.Datetime(value); !valid {
		return "", NewError(ErrInvalidPath, "evaluated_at must be a timezone-qualified datetime")
	}
	return value, nil
}

type ReviewListResult struct {
	Path        string           `json:"path"`
	EvaluatedAt string           `json:"evaluated_at"`
	Documents   []ReviewListItem `json:"documents"`
}

type ReviewListItem struct {
	Concept ConceptSummary    `json:"concept"`
	Origin  map[string]string `json:"origin"`
	Reasons []string          `json:"reasons"`
}

func (w *LocalWorkspace) ListReview(ctx context.Context, inputPath, evaluatedAt string) (ReviewListResult, error) {
	at, err := evaluationTime(evaluatedAt)
	if err != nil {
		return ReviewListResult{}, err
	}
	scope, err := w.scopeWithView(ctx, inputPath, "")
	if err != nil {
		return ReviewListResult{}, err
	}
	result := ReviewListResult{Path: scope.Path, EvaluatedAt: at, Documents: []ReviewListItem{}}
	for _, item := range scope.Concepts {
		state := conceptReview(item.Concept, at)
		var reasons []string
		if state.Stale != nil && *state.Stale {
			reasons = append(reasons, "stale")
		}
		if state.Freshness == "malformed" {
			reasons = append(reasons, "malformed_deadline")
		}
		if state.ChangedSinceReview != nil && *state.ChangedSinceReview {
			reasons = append(reasons, "changed_since_review")
		}
		if len(reasons) > 0 {
			item.Summary.ReviewState = &state
			result.Documents = append(result.Documents, ReviewListItem{
				Concept: item.Summary, Origin: item.Concept.origin, Reasons: reasons,
			})
		}
	}
	return result, nil
}

// Review is an explicit process review, never an authenticated human assertion.
// Reuse Patch's revision fence and atomic write; retain even malformed history.
func (w *LocalWorkspace) Review(ctx context.Context, inputPath string, opts ReviewOptions) (ConceptResult, error) {
	if opts.ExpectedRevision == "" {
		return ConceptResult{}, NewError(ErrRevisionRequired, "Expected revision is required")
	}
	current, err := w.Read(ctx, inputPath, ReadOptions{})
	if err != nil {
		return ConceptResult{}, err
	}
	if current.Concept.Revision != opts.ExpectedRevision {
		return ConceptResult{}, revisionMismatch(current.Concept.Path, opts.ExpectedRevision, current.Concept.Revision)
	}
	if okf.IsReservedFile(current.Concept.ConceptID + ".md") {
		return ConceptResult{}, NewError(ErrInvalidPath, "Review requires a concept")
	}
	events := []any{}
	if raw, present := current.Concept.Frontmatter["verified"]; present {
		switch value := raw.(type) {
		case map[string]any:
			events = append(events, value)
		case []any:
			events = append(events, value...)
		default:
			return ConceptResult{}, NewError(ErrInvalidPath, "Repair malformed verified metadata before reviewing")
		}
	}
	at := time.Now().UTC().Format(time.RFC3339Nano)
	events = append(events, map[string]any{"by": "process:factile/" + version.Current().Version, "at": at, "observed_revision": opts.ExpectedRevision})
	result, err := w.Patch(ctx, inputPath, PatchConceptInput{ExpectedRevision: opts.ExpectedRevision, Set: map[string]any{"verified": events}})
	if err == nil {
		state := conceptReview(result.Concept, at)
		result.Concept.ReviewState = &state
	}
	return result, err
}

type ReviewSelection struct {
	EvaluatedAt string         `json:"evaluated_at"`
	Filters     map[string]any `json:"filters"`
	Excluded    []OmittedItem  `json:"excluded"`
}

func reviewSelection(opts SearchOptions) (*ReviewSelection, error) {
	if !opts.IncludeReview && opts.EvaluatedAt == "" && opts.Status == "" && opts.ReviewTier == "" && opts.Stale == nil && opts.ChangedSinceReview == nil {
		return nil, nil
	}
	at, err := evaluationTime(opts.EvaluatedAt)
	if err != nil {
		return nil, err
	}
	filters := map[string]any{}
	if opts.Status != "" {
		if opts.Status != "draft" && opts.Status != "stable" && opts.Status != "deprecated" {
			return nil, NewError(ErrInvalidPath, "status must be draft, stable or deprecated")
		}
		filters["status"] = opts.Status
	}
	if opts.ReviewTier != "" {
		if opts.ReviewTier != "unverified" && opts.ReviewTier != "machine-confirmed" && opts.ReviewTier != "human-reviewed" {
			return nil, NewError(ErrInvalidPath, "Invalid review tier")
		}
		filters["tier"] = opts.ReviewTier
	}
	if opts.Stale != nil {
		filters["stale"] = *opts.Stale
	}
	if opts.ChangedSinceReview != nil {
		filters["changed_since_review"] = *opts.ChangedSinceReview
	}
	return &ReviewSelection{EvaluatedAt: at, Filters: filters, Excluded: []OmittedItem{}}, nil
}

func reviewExclusion(state okf.ReviewState, opts SearchOptions) string {
	reasons := []string{}
	if opts.Status != "" && opts.Status != state.Status {
		reasons = append(reasons, "status")
	}
	if opts.ReviewTier != "" && opts.ReviewTier != state.Tier {
		reasons = append(reasons, "tier")
	}
	if opts.Stale != nil && (state.Stale == nil || *opts.Stale != *state.Stale) {
		reasons = append(reasons, "stale")
	}
	if state.Freshness == "malformed" {
		reasons = append(reasons, "malformed_deadline")
	}
	if opts.ChangedSinceReview != nil && (state.ChangedSinceReview == nil || *opts.ChangedSinceReview != *state.ChangedSinceReview) {
		reasons = append(reasons, "changed_since_review")
	}
	return strings.Join(reasons, ",")
}

// ReviewImpact compares a single observed concept and follows only its
// direct inbound evidence and document links within the authorized mount.
func (w *LocalWorkspace) ReviewImpact(ctx context.Context, path, previous string) (ReviewListResult, error) {
	if !strings.HasPrefix(previous, "sha256:") || len(previous) != 71 || strings.Trim(previous[7:], "0123456789abcdef") != "" {
		return ReviewListResult{}, NewError(ErrRevisionRequired, "Use the previous concept.revision from factile read.")
	}
	path, err := vfs.NormalizePath(path)
	if err != nil {
		return ReviewListResult{}, NormalizeError(err)
	}
	op, err := w.forProject(ctx, path)
	if err != nil {
		return ReviewListResult{}, err
	}
	result, err := op.Read(ctx, path, ReadOptions{})
	if err != nil {
		return ReviewListResult{}, err
	}
	concept := result.Concept
	queue, err := op.ListReview(ctx, concept.Path, "")
	if err != nil || concept.Revision == previous {
		return queue, err
	}
	graph, err := op.Graph(ctx, concept.Path, GraphOptions{Depth: 1})
	if err != nil {
		return ReviewListResult{}, err
	}
	if len(queue.Documents) == 0 {
		queue.Documents = append(queue.Documents, ReviewListItem{Concept: summaryFromConcept(concept), Origin: concept.origin})
	}
	queue.Documents[0].Reasons = append(queue.Documents[0].Reasons, "revision_changed")
	reasons := map[string]string{}
	for _, edge := range graph.Edges {
		if edge.To != concept.Path || edge.From == concept.Path {
			continue
		}
		if edge.Kind == "source_reference" {
			reasons[edge.From] = "changed_evidence"
		} else if reasons[edge.From] == "" {
			reasons[edge.From] = "changed_dependency"
		}
	}
	for _, node := range graph.Nodes {
		if reason := reasons[node.Concept.Path]; reason != "" {
			queue.Documents = append(queue.Documents, ReviewListItem{Concept: node.Concept, Origin: concept.origin, Reasons: []string{reason}})
		}
	}
	return queue, nil
}
