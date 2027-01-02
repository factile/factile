package factile

import (
	"context"

	"github.com/factile/factile/pkg/conceptschema"
	graphpkg "github.com/factile/factile/pkg/graph"
	"github.com/factile/factile/pkg/okf"
	"github.com/factile/factile/pkg/patch"
	"github.com/factile/factile/pkg/remotesource"
	"github.com/factile/factile/pkg/vfs"
)

type TargetKind = vfs.TargetKind

const (
	TargetVirtualRoot = vfs.TargetVirtualRoot
	TargetBundle      = vfs.TargetBundle
	TargetPath        = vfs.TargetPath
	TargetConcept     = vfs.TargetConcept
)

type ValidationIssue struct {
	Severity  string         `json:"severity"`
	Code      string         `json:"code"`
	Message   string         `json:"message"`
	Path      string         `json:"path,omitempty"`
	ConceptID string         `json:"concept_id,omitempty"`
	Details   map[string]any `json:"details,omitempty"`
}

type ConceptSummary struct {
	Origin      map[string]string `json:"origin,omitempty"`
	ReviewState *okf.ReviewState  `json:"review_state,omitempty"`
	Path        string            `json:"path"`
	ConceptID   string            `json:"concept_id"`
	Type        string            `json:"type"`
	Title       string            `json:"title,omitempty"`
	Description string            `json:"description,omitempty"`
	Tags        []string          `json:"tags,omitempty"`
	Resource    string            `json:"resource,omitempty"`
	Revision    string            `json:"revision,omitempty"`
}

type Concept struct {
	origin              map[string]string
	portable            bool
	portableLinks       []graphpkg.Link
	Computation         *okf.ComputationDeclaration `json:"computation_declaration,omitempty"`
	Successor           string                      `json:"successor,omitempty"`
	Origin              map[string]string           `json:"origin,omitempty"`
	ReviewState         *okf.ReviewState            `json:"review_state,omitempty"`
	Path                string                      `json:"path"`
	ConceptID           string                      `json:"concept_id"`
	Revision            string                      `json:"revision"`
	Frontmatter         map[string]any              `json:"frontmatter"`
	Markdown            string                      `json:"markdown"`
	WorkspaceLinks      map[string]string           `json:"workspace_links,omitempty"`
	SourceReferences    []okf.SourceReference       `json:"source_references,omitempty"`
	ClaimReferences     []okf.ClaimReference        `json:"claim_references,omitempty"`
	MetadataDiagnostics []okf.Diagnostic            `json:"metadata_diagnostics,omitempty"`
}

type Mount = vfs.Mount

type View struct {
	ID          string   `json:"id"`
	Title       string   `json:"title,omitempty"`
	Description string   `json:"description,omitempty"`
	Status      string   `json:"status,omitempty"`
	Paths       []string `json:"paths"`
}

type SearchResult struct {
	Concept ConceptSummary `json:"concept"`
	Score   float64        `json:"score"`
	Snippet string         `json:"snippet,omitempty"`
}

type OmittedItem struct {
	EstimatedTokens int    `json:"estimated_tokens,omitempty"`
	Path            string `json:"path,omitempty"`
	Reason          string `json:"reason"`
}

type FolderSummary struct {
	Path        string `json:"path"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
}

type DocumentSummary struct {
	Path        string   `json:"path"`
	Type        string   `json:"type,omitempty"`
	Title       string   `json:"title,omitempty"`
	Description string   `json:"description,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	Resource    string   `json:"resource,omitempty"`
	Revision    string   `json:"revision,omitempty"`
}

type CardSummary struct {
	Path        string   `json:"path"`
	Type        string   `json:"type,omitempty"`
	Title       string   `json:"title,omitempty"`
	Description string   `json:"description,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	WhenToUse   string   `json:"when_to_use,omitempty"`
	Writable    *bool    `json:"writable,omitempty"`
	Revision    string   `json:"revision,omitempty"`
	SourcePath  string   `json:"source_path,omitempty"`
}

type ListResult struct {
	ProjectCheck *ProjectCheck     `json:"project_check,omitempty"`
	Path         string            `json:"path"`
	Folders      []FolderSummary   `json:"folders,omitempty"`
	Documents    []DocumentSummary `json:"documents,omitempty"`
	Cards        []CardSummary     `json:"cards,omitempty"`

	// Legacy fields remain during the reader-navigation migration.
	Mounts   []Mount          `json:"mounts,omitempty"`
	Concepts []ConceptSummary `json:"concepts,omitempty"`
	Paths    []string         `json:"paths,omitempty"`
}

type ConceptResult struct {
	ProjectCheck *ProjectCheck `json:"project_check,omitempty"`
	Concept      Concept       `json:"concept"`
	Receipt      *EditReceipt  `json:"receipt,omitempty"`
}

type Directory struct {
	Path    string   `json:"path"`
	Created bool     `json:"created"`
	Files   []string `json:"files"`
}

type DirectoryResult struct {
	Directory Directory `json:"directory"`
}

type SearchResults struct {
	ProjectCheck  *ProjectCheck               `json:"project_check,omitempty"`
	ProjectIssues []remotesource.ProjectIssue `json:"project_issues,omitempty"`
	Selection     *ReviewSelection            `json:"selection,omitempty"`
	Path          string                      `json:"path"`
	Query         string                      `json:"query"`
	Results       []SearchResult              `json:"results"`
}

type ContextPack struct {
	ProjectCheck  *ProjectCheck               `json:"project_check,omitempty"`
	ProjectIssues []remotesource.ProjectIssue `json:"project_issues,omitempty"`
	EvaluatedAt   string                      `json:"evaluated_at"`
	View          string                      `json:"view,omitempty"`
	Budget        ContextBudget               `json:"budget"`
	Path          string                      `json:"path"`
	Query         string                      `json:"query"`
	Concepts      []Concept                   `json:"concepts"`
	Summaries     []ConceptSummary            `json:"summaries,omitempty"`
	Mode          string                      `json:"mode,omitempty"`
	Passages      []ContextPassage            `json:"passages,omitempty"`
	Omitted       []OmittedItem               `json:"omitted,omitempty"`
}

type ContextPassage struct {
	Path        string            `json:"path"`
	Revision    string            `json:"revision"`
	Heading     string            `json:"heading,omitempty"`
	Markdown    string            `json:"markdown"`
	Origin      map[string]string `json:"origin,omitempty"`
	ReviewState okf.ReviewState   `json:"review_state"`
}

type ContextBudget struct {
	MaxTokens  int    `json:"max_tokens"`
	UsedTokens int    `json:"used_tokens"`
	Estimator  string `json:"estimator"`
}

type GraphNode struct {
	Concept ConceptSummary `json:"concept"`
}

type GraphEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
	Kind string `json:"kind"`
}

type GraphResult struct {
	ProjectCheck *ProjectCheck     `json:"project_check,omitempty"`
	Path         string            `json:"path"`
	Nodes        []GraphNode       `json:"nodes"`
	Edges        []GraphEdge       `json:"edges"`
	Omitted      []OmittedItem     `json:"omitted,omitempty"`
	Issues       []ValidationIssue `json:"issues,omitempty"`
}

type ValidationResult struct {
	ProjectCheck      *ProjectCheck                 `json:"project_check,omitempty"`
	Materials         map[string]MaterialAssessment `json:"materials,omitempty"`
	Path              string                        `json:"path"`
	Valid             bool                          `json:"valid"`
	Issues            []ValidationIssue             `json:"issues"`
	OKF               *OKFValidationResult          `json:"okf,omitempty"`
	ConceptSchemas    []BundleSchemaValidation      `json:"concept_schemas"`
	SchemaDiagnostics []conceptschema.Diagnostic    `json:"schema_diagnostics,omitempty"`
}

type OKFValidationResult struct {
	Valid  bool              `json:"valid"`
	Issues []ValidationIssue `json:"issues"`
}

type BundleSchemaValidation struct {
	BundlePath      string                `json:"bundle_path"`
	ScopePaths      []string              `json:"scope_paths"`
	CompleteBundle  bool                  `json:"complete_bundle"`
	Result          *conceptschema.Report `json:"result,omitempty"`
	SkippedConcepts int                   `json:"skipped_concepts,omitempty"`
	SkippedReason   string                `json:"skipped_reason,omitempty"`
}

type RenameResult struct {
	Concept  Concept           `json:"concept"`
	Warnings []ValidationIssue `json:"warnings,omitempty"`
}

type DeleteResult struct {
	Path    string `json:"path"`
	Deleted bool   `json:"deleted"`
}

type MountResult struct {
	Mount Mount `json:"mount"`
}

type UnmountResult struct {
	MountPath string `json:"mount_path"`
	Removed   bool   `json:"removed"`
}

type MountListResult struct {
	ProjectCheck *ProjectCheck               `json:"project_check,omitempty"`
	Project      *remotesource.ProjectDetail `json:"project,omitempty"`
	Mounts       []Mount                     `json:"mounts"`
}

type SourceStatus = vfs.SourceStatus
type SourceWarning = vfs.SourceWarning

type RefreshResult struct {
	MountPath string         `json:"mount_path"`
	Outcome   string         `json:"outcome"`
	Status    SourceStatus   `json:"status"`
	Warning   *SourceWarning `json:"warning,omitempty"`
}

type SummaryResult struct {
	ProjectCheck *ProjectCheck               `json:"project_check,omitempty"`
	Project      *remotesource.ProjectDetail `json:"project,omitempty"`
	Workspace    WorkspaceSummary            `json:"workspace"`
	Knowledge    []CardSummary               `json:"knowledge"`
	Views        []View                      `json:"views"`
	Sources      []Mount                     `json:"sources"`
	Health       []HealthSummary             `json:"health"`
	NextCommands []string                    `json:"next_commands"`
}

// ProjectCheck describes the limits of a result independently of document validity.
type ProjectCheck struct {
	Scope          string `json:"scope"`
	RequiredAccess string `json:"required_access"`
	Code           string `json:"code,omitempty"`
	Message        string `json:"message"`
}

type WorkspaceSummary struct {
	LocalCheckout *vfs.LocalCheckoutStatus `json:"local_checkout,omitempty"`
	WorkspaceDir  string                   `json:"workspace_dir"`
	RootBundleDir string                   `json:"root_bundle_dir"`
	StateDir      string                   `json:"state_dir"`
	Version       string                   `json:"version"`
}

type HealthSummary struct {
	Status  string `json:"status"`
	Message string `json:"message"`
}

type StatResult struct {
	ProjectCheck *ProjectCheck `json:"project_check,omitempty"`
	Card         CardSummary   `json:"card"`
}

type ViewListResult struct {
	Views []View `json:"views"`
}

type ViewResult struct {
	View   View   `json:"view"`
	Action string `json:"action,omitempty"`
}

type ViewDeleteResult struct {
	ID      string `json:"id"`
	Deleted bool   `json:"deleted"`
}

type BundleInspectResult struct {
	Source       string              `json:"source"`
	Kind         string              `json:"kind"`
	PlausibleOKF bool                `json:"plausible_okf"`
	Title        string              `json:"title,omitempty"`
	Description  string              `json:"description,omitempty"`
	Metadata     *vfs.BundleMetadata `json:"bundle_metadata,omitempty"`
	Concepts     []ConceptSummary    `json:"concepts,omitempty"`
	Issues       []ValidationIssue   `json:"issues,omitempty"`
}

type BundleFindResult struct {
	StartPath string   `json:"start_path"`
	Sources   []string `json:"sources"`
}

type ListOptions struct {
	Brief bool
	View  string
}
type ReadOptions struct {
	IncludeReview bool
	EvaluatedAt   string
}
type SearchOptions struct {
	View               string
	IncludeReview      bool
	EvaluatedAt        string
	Status             string
	ReviewTier         string
	Stale              *bool
	ChangedSinceReview *bool
}
type GraphOptions struct {
	Depth int
	View  string
}
type ValidateOptions struct {
	// MaterialSubmission requires a complete Material at the selected concept path.
	MaterialSubmission bool
	View               string
}
type StatOptions struct{}
type MkdirOptions struct {
	Title    string
	Log      bool
	Overview bool
	Bundle   bool
}
type MountOptions struct {
	Writable     bool
	Kind         string
	Title        string
	Description  string
	WhenToUse    string
	WhenNotToUse string
	Version      string
	Ref          string
	Revision     string
	VersionSet   bool
	RefSet       bool
	RevisionSet  bool
	Trust        string
}
type ViewInput struct {
	Title       string
	Description string
	Status      string
	Paths       []string
}
type UnmountOptions struct{}
type RenameOptions struct {
	ExpectedRevision string
}
type DeleteOptions struct {
	ExpectedRevision string
}
type DeprecateOptions struct {
	Replacement      string
	ExpectedRevision string
	Reason           string
}

type ReviewOptions struct{ ExpectedRevision string }

type ContextOptions struct {
	CurrentOnly bool
	EvaluatedAt string
	MaxTokens   int
	Depth       int
	View        string
	Passages    bool
}

type CreateConceptInput struct {
	Type        string
	Title       string
	Description string
	Tags        []string
	Resource    string
	Markdown    string
}

type WriteConceptInput struct {
	ExpectedRevision string
	Markdown         string
}

// EditReceipt reports validation of this document only, not links or the bundle.
type EditReceipt struct {
	Path       string         `json:"path"`
	Revision   string         `json:"revision"`
	Changed    bool           `json:"changed"`
	Summary    []string       `json:"summary"`
	Validation EditValidation `json:"validation"`
	Diff       *string        `json:"diff,omitempty"`
}

type EditValidation struct {
	Scope  string            `json:"scope"`
	Valid  bool              `json:"valid"`
	Issues []ValidationIssue `json:"issues"`
}

type PatchOperation = patch.Operation

type PatchConceptInput struct {
	ExpectedRevision string            `json:"expected_revision"`
	Set              map[string]any    `json:"set,omitempty"`
	DeleteKeys       []string          `json:"delete_keys,omitempty"`
	ReplaceSections  map[string]string `json:"replace_sections,omitempty"`
	AppendSections   map[string]string `json:"append_sections,omitempty"`
	ReplaceBody      *string           `json:"replace_body,omitempty"`
	Operations       []PatchOperation  `json:"operations,omitempty"`
	Brief            bool              `json:"brief,omitempty"`
	Diff             bool              `json:"diff,omitempty"`
}

type Workspace interface {
	Links(ctx context.Context, path, section string) (ReferenceLinks, error)
	ResolveReference(ctx context.Context, raw string, registry bool) (ReferenceTarget, error)
	List(ctx context.Context, path string, opts ListOptions) (ListResult, error)
	Stat(ctx context.Context, path string, opts StatOptions) (StatResult, error)
	History(ctx context.Context, path, comparison string) (HistoryResult, error)
	Read(ctx context.Context, path string, opts ReadOptions) (ConceptResult, error)
	Search(ctx context.Context, path string, query string, opts SearchOptions) (SearchResults, error)
	Context(ctx context.Context, path string, query string, opts ContextOptions) (ContextPack, error)
	Graph(ctx context.Context, path string, opts GraphOptions) (GraphResult, error)
	Validate(ctx context.Context, path string, opts ValidateOptions) (ValidationResult, error)
	ValidateDraft(ctx context.Context, path string, input DraftValidationInput) (ValidationResult, error)
	Summary(ctx context.Context) (SummaryResult, error)
	Mkdir(ctx context.Context, path string, opts MkdirOptions) (DirectoryResult, error)
	Create(ctx context.Context, path string, input CreateConceptInput) (ConceptResult, error)
	Adopt(paths []string, typ string, apply bool) (AdoptResult, error)
	Write(ctx context.Context, path string, input WriteConceptInput) (ConceptResult, error)
	Patch(ctx context.Context, path string, input PatchConceptInput) (ConceptResult, error)
	Rename(ctx context.Context, oldPath string, newPath string, opts RenameOptions) (RenameResult, error)
	MoveWithLinks(oldPath, newPath, expectedPlan string, keepOld ...bool) (MovePlan, error)
	Delete(ctx context.Context, path string, opts DeleteOptions) (DeleteResult, error)
	Deprecate(ctx context.Context, path string, opts DeprecateOptions) (ConceptResult, error)
	Review(ctx context.Context, path string, opts ReviewOptions) (ConceptResult, error)
	ListReview(ctx context.Context, path, evaluatedAt string) (ReviewListResult, error)
	Mount(ctx context.Context, source string, mountPath string, opts MountOptions) (MountResult, error)
	Unmount(ctx context.Context, mountPath string, opts UnmountOptions) (UnmountResult, error)
	ListMounts(ctx context.Context) (MountListResult, error)
	Refresh(ctx context.Context, mountPath string) (RefreshResult, error)
	ListViews(ctx context.Context) (ViewListResult, error)
	InspectView(ctx context.Context, id string) (ViewResult, error)
	SetView(ctx context.Context, id string, input ViewInput) (ViewResult, error)
	DeleteView(ctx context.Context, id string) (ViewDeleteResult, error)
	InspectBundle(ctx context.Context, source string) (BundleInspectResult, error)
	FindBundles(ctx context.Context, startPath string) (BundleFindResult, error)
}
