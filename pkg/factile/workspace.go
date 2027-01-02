package factile

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/factile/factile/pkg/contextpack"
	"github.com/factile/factile/pkg/gitsource"
	"github.com/factile/factile/pkg/okf"
	patchpkg "github.com/factile/factile/pkg/patch"
	"github.com/factile/factile/pkg/remotesource"
	"github.com/factile/factile/pkg/revision"
	searchpkg "github.com/factile/factile/pkg/search"
	"github.com/factile/factile/pkg/storage"
	"github.com/factile/factile/pkg/vfs"
)

type WorkspaceOptions struct {
	Workspace             string
	OKFBundle             string
	IncludeConceptSchemas bool
	// Deprecated: Root Layout v2 does not support --mount-file composition.
	MountFile string
	// Deprecated: Root Layout v2 uses Workspace for exact selection.
	Root         string
	WorkDir      string
	ReadOnly     bool
	RemoteClient *remotesource.Client
}

type LocalWorkspace struct {
	projectPin      *vfs.ProjectSource
	session         *projectSession
	checked         *checkedProject
	referenceMounts []vfs.Mount
	opts            WorkspaceOptions
	resolveOnce     sync.Once
	workspace       vfs.WorkspaceContext
	workspaceErr    error
}

func NewWorkspace(opts WorkspaceOptions) *LocalWorkspace {
	return &LocalWorkspace{opts: opts}
}

func (w *LocalWorkspace) resolvedWorkspace() (vfs.WorkspaceContext, error) {
	w.resolveOnce.Do(func() {
		if w.opts.OKFBundle != "" {
			store, err := storage.NewLocal(w.opts.OKFBundle)
			w.workspaceErr = err
			w.workspace.RootBundleDir = store.Root
			return
		}
		if w.opts.Root != "" {
			w.workspaceErr = &vfs.Error{
				Code:    vfs.ErrInvalidWorkspace,
				Message: "Legacy root selection does not select a Factile workspace.",
			}
			return
		}
		if w.opts.MountFile != "" {
			w.workspaceErr = &vfs.Error{
				Code:    vfs.ErrInvalidWorkspace,
				Message: "Legacy mount-file composition does not select a Factile workspace.",
			}
			return
		}
		w.workspace, w.workspaceErr = vfs.ResolveWorkspace(vfs.ResolveWorkspaceOptions{
			Workspace: w.opts.Workspace,
			WorkDir:   w.opts.WorkDir,
		})
	})
	return w.workspace, w.workspaceErr
}

func (w *LocalWorkspace) List(ctx context.Context, inputPath string, opts ListOptions) (ListResult, error) {
	if inputPath == "" {
		inputPath = "/"
	}
	normalized, err := vfs.NormalizePath(inputPath)
	if err != nil {
		return ListResult{}, err
	}
	if strings.TrimSpace(opts.View) != "" {
		return w.listForView(ctx, normalized, opts)
	}
	w, err = w.forProject(ctx, normalized)
	if err != nil {
		return ListResult{}, err
	}
	mounts, err := w.mounts()
	if err != nil {
		return ListResult{}, NormalizeError(err)
	}
	folders := immediateMountFolders(mounts, normalized)
	if normalized == "/" {
		if mount, ok := mountByPath(mounts, "/"); ok {
			if err := ensureReadable(mount); err != nil {
				return ListResult{}, err
			}
			var documents []DocumentSummary
			folders, documents, err = w.listLocalEntries(mount, "", folders)
			if err != nil {
				return ListResult{}, err
			}
			sortFolderSummaries(folders)
			sortDocumentSummaries(documents)
			return w.listResult(ctx, normalized, folders, documents, opts)
		}
		return w.listResult(ctx, normalized, folders, nil, opts)
	}
	mounts, err = w.mountsForTarget(ctx, normalized)
	if err != nil {
		return ListResult{}, err
	}

	target, err := vfs.Resolve(mounts, normalized)
	if err != nil {
		if len(folders) > 0 {
			return w.listResult(ctx, normalized, folders, nil, opts)
		}
		return ListResult{}, NormalizeError(err)
	}
	if err := ensureReadable(target.Mount); err != nil {
		return ListResult{}, err
	}
	if target.Kind == TargetConcept {
		return ListResult{}, errorf(ErrPathIsNotBundle, "Path is a concept, not a listable path: %s", target.Path)
	}
	if target.Kind == TargetPath && !target.Exists {
		return ListResult{}, errorf(ErrMountNotFound, "Path not found: %s", target.Path)
	}
	folders, documents, err := w.listLocalEntries(target.Mount, target.ConceptID, folders)
	if err != nil {
		return ListResult{}, err
	}
	sortFolderSummaries(folders)
	sortDocumentSummaries(documents)
	return w.listResult(ctx, target.Path, folders, documents, opts)
}

func (w *LocalWorkspace) listLocalEntries(mount vfs.Mount, prefix string, folders []FolderSummary) ([]FolderSummary, []DocumentSummary, error) {
	store, err := storeForMount(mount)
	if err != nil {
		return nil, nil, NormalizeError(err)
	}
	ids, err := store.ListConceptIDs(prefix)
	if err != nil {
		return nil, nil, NormalizeError(err)
	}
	prefix = strings.Trim(prefix, "/")
	seenFolders := map[string]bool{}
	for _, folder := range folders {
		seenFolders[folder.Path] = true
	}
	var documents []DocumentSummary
	for _, id := range ids {
		rest := id
		if prefix != "" {
			rest = strings.TrimPrefix(id, prefix+"/")
		}
		if strings.Contains(rest, "/") {
			first := strings.Split(rest, "/")[0]
			child := mount.MountPath
			if prefix != "" {
				child = cleanVirtualJoin(child, prefix)
			}
			child = cleanVirtualJoin(child, first)
			if !seenFolders[child] {
				seenFolders[child] = true
				folders = append(folders, FolderSummary{Path: child, Title: titleFromPath(child)})
			}
			continue
		}
		summary, err := w.summaryForID(store, mount, id)
		if err == nil {
			documents = append(documents, documentSummaryFromConcept(summary))
		}
	}
	return folders, documents, nil
}

func (w *LocalWorkspace) listForView(ctx context.Context, normalized string, opts ListOptions) (ListResult, error) {
	scoped, err := w.scopeForView(ctx, normalized, opts.View)
	if err != nil {
		return ListResult{}, err
	}
	if target, err := vfs.Resolve(scoped.Mounts, normalized); err == nil && target.Kind == TargetConcept {
		return ListResult{}, errorf(ErrPathIsNotBundle, "Path is a concept, not a listable path: %s", target.Path)
	}
	folders, documents := listEntriesFromScope(normalized, scoped)
	return scoped.workspace.listResult(ctx, normalized, folders, documents, opts)
}

func listEntriesFromScope(current string, scoped scopedSet) ([]FolderSummary, []DocumentSummary) {
	seenFolders := map[string]bool{}
	var folders []FolderSummary
	addFolder := func(path string) {
		if seenFolders[path] {
			return
		}
		seenFolders[path] = true
		folders = append(folders, FolderSummary{Path: path, Title: titleFromPath(path)})
	}
	for _, visiblePath := range scoped.Paths {
		if child, ok := immediateChildPath(current, visiblePath); ok {
			addFolder(child)
		}
	}
	seenDocuments := map[string]bool{}
	var documents []DocumentSummary
	for _, item := range scoped.Concepts {
		entry, document, ok := immediateConceptEntry(current, item.Concept.Path)
		if !ok {
			continue
		}
		if !document {
			addFolder(entry)
			continue
		}
		if seenDocuments[entry] {
			continue
		}
		seenDocuments[entry] = true
		documents = append(documents, documentSummaryFromConcept(item.Summary))
	}
	sortFolderSummaries(folders)
	sortDocumentSummaries(documents)
	return folders, documents
}

func (w *LocalWorkspace) Read(ctx context.Context, inputPath string, opts ReadOptions) (ConceptResult, error) {
	normalized, err := vfs.NormalizePath(inputPath)
	if err != nil {
		return ConceptResult{}, NormalizeError(err)
	}
	w, err = w.forInspection(ctx, normalized)
	if err != nil {
		return ConceptResult{}, err
	}
	mounts, target, err := w.resolveReadable(ctx, inputPath)
	if err != nil {
		return ConceptResult{}, err
	}
	if target.Kind != TargetConcept {
		return ConceptResult{}, errorf(ErrConceptNotFound, "Concept not found: %s", target.Path)
	}
	if err := ensureReadable(target.Mount); err != nil {
		return ConceptResult{}, err
	}
	concept, err := w.readConcept(target.Mount, target.ConceptID)
	if err != nil {
		return ConceptResult{}, err
	}
	concept.WorkspaceLinks = workspaceLinkOverrides(concept, w.cachedLinkMounts(mounts))
	if opts.IncludeReview || opts.EvaluatedAt != "" {
		at, err := evaluationTime(opts.EvaluatedAt)
		if err != nil {
			return ConceptResult{}, err
		}
		state := conceptReview(concept, at)
		concept.ReviewState = &state
	}
	if check := w.projectCheck(); check != nil && check.Scope == "local" {
		concept.Origin = concept.origin
	}
	return ConceptResult{Concept: concept, ProjectCheck: w.projectCheck()}, nil
}

func (w *LocalWorkspace) Search(ctx context.Context, inputPath string, query string, opts SearchOptions) (SearchResults, error) {
	if strings.TrimSpace(query) == "" {
		return SearchResults{}, errorf(ErrInvalidPath, "Search query must not be empty")
	}
	scope, err := w.scopeWithView(ctx, inputPath, opts.View)
	if err != nil {
		return SearchResults{}, err
	}
	selection, err := reviewSelection(opts)
	if err != nil {
		return SearchResults{}, err
	}
	scored := scoreScope(query, scope.Concepts)
	var byPath map[string]int
	if opts.Status == "stable" {
		byPath = currentScopeIndex(scope.Concepts)
	}
	seen := map[string]bool{}
	results := make([]SearchResult, 0, len(scored))
	for _, item := range scored {
		summary := scope.Summaries[item.Index]
		if selection != nil {
			original := scope.Concepts[item.Index].Concept
			if byPath != nil && original.portable && conceptReview(original, selection.EvaluatedAt).Status == "deprecated" {
				index, ok := visibleCurrent(item.Index, selection.EvaluatedAt, scope.Concepts, byPath)
				if !ok {
					selection.Excluded = append(selection.Excluded, OmittedItem{Path: summary.Path, Reason: "replacement_unavailable"})
					continue
				}
				item.Index, item.Snippet = index, ""
				summary = scope.Concepts[index].Summary
			}
			state := conceptReview(scope.Concepts[item.Index].Concept, selection.EvaluatedAt)
			if reason := reviewExclusion(state, opts); reason != "" {
				selection.Excluded = append(selection.Excluded, OmittedItem{Path: summary.Path, Reason: reason})
				continue
			}
			summary.ReviewState = &state
		}
		if seen[summary.Path] {
			continue
		}
		seen[summary.Path] = true
		results = append(results, SearchResult{
			Concept: summary,
			Score:   item.Score,
			Snippet: item.Snippet,
		})
	}
	return SearchResults{ProjectCheck: scope.workspace.projectCheck(), ProjectIssues: scope.ProjectIssues, Path: scope.Path, Query: query, Results: results, Selection: selection}, nil
}

func scoreScope(query string, concepts []scopedConcept) []searchpkg.Scored {
	fields := make([]searchpkg.Fields, 0, len(concepts))
	for _, item := range concepts {
		fields = append(fields, searchpkg.Fields{
			Path:        item.Concept.Path,
			ConceptID:   item.Concept.ConceptID,
			Title:       okf.StringField(item.Concept.Frontmatter, "title"),
			Description: okf.StringField(item.Concept.Frontmatter, "description"),
			Tags:        okf.StringSliceField(item.Concept.Frontmatter, "tags"),
			Resource:    okf.StringField(item.Concept.Frontmatter, "resource"),
			Body:        item.Concept.Markdown,
		})
	}
	return searchpkg.Score(query, fields)
}

func (w *LocalWorkspace) Context(ctx context.Context, inputPath string, query string, opts ContextOptions) (ContextPack, error) {
	if opts.MaxTokens <= 0 {
		opts.MaxTokens = 4000
	}
	depth, err := normalizeLinkDepth(opts.Depth)
	if err != nil {
		return ContextPack{}, err
	}
	at, err := evaluationTime(opts.EvaluatedAt)
	if err != nil {
		return ContextPack{}, err
	}
	if strings.TrimSpace(query) == "" {
		return ContextPack{}, errorf(ErrInvalidPath, "Search query must not be empty")
	}
	scope, err := w.scopeWithView(ctx, inputPath, opts.View)
	if err != nil {
		return ContextPack{}, err
	}
	scored := scoreScope(query, scope.Concepts)
	var omitted []OmittedItem
	if opts.CurrentOnly {
		scored, omitted = currentScores(scored, scope.Concepts, at)
	}
	if opts.Passages {
		pack, err := passageContext(scope.Path, query, at, opts, scope.Concepts, scored)
		pack.ProjectIssues = scope.ProjectIssues
		pack.ProjectCheck = scope.workspace.projectCheck()
		pack.Omitted = append(omitted, pack.Omitted...)
		return pack, err
	}
	linkMounts := w.cachedLinkMounts(scope.Mounts)
	byPath := map[string]scopedConcept{}
	for _, item := range scope.Concepts {
		byPath[item.Concept.Path] = item
	}
	var ordered []scopedConcept
	seen := map[string]bool{}
	var currentByPath map[string]int
	if opts.CurrentOnly {
		currentByPath = currentScopeIndex(scope.Concepts)
	}
	add := func(p string) {
		if currentByPath != nil {
			index, exists := currentByPath[p]
			if !exists || index < 0 {
				return
			}
			current, ok := visibleCurrent(index, at, scope.Concepts, currentByPath)
			if !ok {
				return
			}
			p = scope.Concepts[current].Concept.Path
		}
		if seen[p] {
			return
		}
		if item, ok := byPath[p]; ok {
			seen[p] = true
			ordered = append(ordered, item)
		}
	}
	for _, result := range scored {
		add(result.Path)
	}
	seeds := map[string]bool{}
	for path := range seen {
		seeds[path] = true
	}
	if depth > 0 {
		related := map[string]bool{}
		for _, item := range scope.Concepts {
			for _, link := range conceptLinks(item) {
				target, ok := resolveConceptLink(item, link, linkMounts)
				destination, exists := byPath[target]
				if !ok || !exists || !sourceTargetVisible(item, destination, link) {
					continue
				}
				if seeds[item.Concept.Path] {
					related[target] = true
				}
				if seeds[target] {
					related[item.Concept.Path] = true
				}
			}
		}
		paths := make([]string, 0, len(related))
		for path := range related {
			paths = append(paths, path)
		}
		sort.Strings(paths)
		for _, path := range paths {
			add(path)
		}
	}
	concepts := []Concept{}
	summaries := []ConceptSummary{}
	remaining := opts.MaxTokens
	for _, item := range ordered {
		concept := item.Concept
		concept.WorkspaceLinks = workspaceLinkOverrides(concept, linkMounts)
		if strings.TrimSpace(opts.View) != "" {
			concept = restrictSourceTargets(concept, scope.Paths)
		}
		state := conceptReview(concept, at)
		concept.ReviewState = &state
		concept.Origin = concept.origin
		tokens, err := contextpack.EvidenceTokens(concept, item.Summary)
		if err != nil {
			return ContextPack{}, NormalizeError(err)
		}
		if tokens > remaining {
			omitted = append(omitted, OmittedItem{Path: concept.Path, Reason: "token_budget", EstimatedTokens: tokens})
			continue
		}
		remaining -= tokens
		concepts = append(concepts, concept)
		summaries = append(summaries, item.Summary)
	}
	return ContextPack{ProjectCheck: scope.workspace.projectCheck(), ProjectIssues: scope.ProjectIssues, Path: scope.Path, Query: query, Concepts: concepts, Summaries: summaries, Omitted: omitted, View: opts.View, EvaluatedAt: at, Budget: ContextBudget{MaxTokens: opts.MaxTokens, UsedTokens: opts.MaxTokens - remaining, Estimator: "utf8_json_bytes/4"}}, nil
}

func passageContext(path, query, at string, opts ContextOptions, concepts []scopedConcept, scored []searchpkg.Scored) (ContextPack, error) {
	pack := ContextPack{
		Path: path, Query: query, View: opts.View, EvaluatedAt: at,
		Mode: "passages", Concepts: []Concept{},
		Budget: ContextBudget{MaxTokens: opts.MaxTokens, Estimator: "utf8_json_bytes/4"},
	}
	for _, result := range scored {
		concept := concepts[result.Index].Concept
		if result.Passage == "" {
			pack.Omitted = append(pack.Omitted, OmittedItem{Path: concept.Path, Reason: "no_matching_passage"})
			continue
		}
		state := conceptReview(concept, at)
		passage := ContextPassage{
			Path: concept.Path, Revision: concept.Revision, Heading: result.Heading,
			Markdown: result.Passage, Origin: concept.origin, ReviewState: state,
		}
		data, err := json.Marshal(passage)
		if err != nil {
			return ContextPack{}, NormalizeError(err)
		}
		tokens := (len(data) + 3) / 4
		if tokens > opts.MaxTokens-pack.Budget.UsedTokens {
			pack.Omitted = append(pack.Omitted, OmittedItem{Path: concept.Path, Reason: "token_budget", EstimatedTokens: tokens})
			continue
		}
		pack.Passages = append(pack.Passages, passage)
		pack.Budget.UsedTokens += tokens
	}
	return pack, nil
}

func (w *LocalWorkspace) Graph(ctx context.Context, inputPath string, opts GraphOptions) (GraphResult, error) {
	depth, err := normalizeLinkDepth(opts.Depth)
	if err != nil {
		return GraphResult{}, err
	}
	scope, err := w.scopeWithView(ctx, inputPath, opts.View)
	if err != nil {
		return GraphResult{}, err
	}
	target, err := vfs.Resolve(scope.Mounts, scope.Path)
	targetResolved := err == nil
	allConcepts := scope.Concepts
	viewID := strings.TrimSpace(opts.View)
	linkMounts := scope.Mounts
	if depth > 0 {
		linkMounts = w.cachedLinkMounts(linkMounts)
	}
	if viewID == "" && targetResolved && target.Kind == TargetConcept {
		allConcepts, err = w.scopeForMount(target.Mount, "")
		if err != nil {
			return GraphResult{}, err
		}
	}
	byPath := map[string]scopedConcept{}
	for _, item := range allConcepts {
		byPath[item.Concept.Path] = item
	}
	nodeMap := map[string]ConceptSummary{}
	edges := []GraphEdge{}
	issues := []ValidationIssue{}
	addNode := func(summary ConceptSummary) {
		nodeMap[summary.Path] = summary
	}
	for _, item := range allConcepts {
		includeSource := !targetResolved || target.Kind != TargetConcept || item.Concept.Path == target.Path
		if includeSource {
			addNode(item.Summary)
			for _, diagnostic := range item.Concept.MetadataDiagnostics {
				if depth == 0 {
					break
				}
				if viewID != "" && pathDiagnostic(diagnostic.Code) {
					continue
				}
				issues = append(issues, ValidationIssue{Severity: "warning", Code: diagnostic.Code, Message: diagnostic.Message, Path: item.Concept.Path, ConceptID: item.Concept.ConceptID, Details: map[string]any{"field": diagnostic.Field}})
			}
		}
		if depth == 0 {
			continue
		}
		for _, link := range conceptLinks(item) {
			targetPath, ok := resolveConceptLink(item, link, linkMounts)
			if !ok {
				continue
			}
			includeEdge := !targetResolved || target.Kind != TargetConcept || item.Concept.Path == target.Path || targetPath == target.Path
			if !includeEdge {
				continue
			}
			destination, exists := byPath[targetPath]
			if !exists && viewID == "" && link.Kind != "source_reference" {
				if resolved, found := existingLinkTarget(linkMounts, targetPath); found && resolved.Kind == TargetConcept {
					if !targetResolved || target.Kind != TargetConcept || item.Concept.Path != target.Path {
						continue
					}
					if concept, err := w.readConcept(resolved.Mount, resolved.ConceptID); err == nil {
						destination = scopedConcept{Concept: concept, Summary: summaryFromConcept(concept)}
						exists = true
					}
				}
			}
			if exists && sourceTargetVisible(item, destination, link) {
				addNode(item.Summary)
				addNode(destination.Summary)
				edges = append(edges, GraphEdge{From: item.Concept.Path, To: targetPath, Kind: linkKind(link)})
			} else if viewID == "" && !item.Concept.portable && link.Kind != "source_reference" {
				issues = append(issues, linkIssue(item, link))
			}
		}
	}
	nodes := make([]GraphNode, 0, len(nodeMap))
	for _, summary := range nodeMap {
		nodes = append(nodes, GraphNode{Concept: summary})
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].Concept.Path < nodes[j].Concept.Path })
	sort.Slice(edges, func(i, j int) bool {
		if edges[i].From == edges[j].From {
			return edges[i].To < edges[j].To
		}
		return edges[i].From < edges[j].From
	})
	return GraphResult{ProjectCheck: scope.workspace.projectCheck(), Path: scope.Path, Nodes: nodes, Edges: edges, Issues: issues}, nil
}

func normalizeLinkDepth(depth int) (int, error) {
	if depth < 0 || depth > 1 {
		return 0, NewError(ErrInvalidPath, "Depth must be 0 or 1 in Phase 1")
	}
	return depth, nil
}

func (w *LocalWorkspace) Validate(ctx context.Context, inputPath string, opts ValidateOptions) (ValidationResult, error) {
	if inputPath == "" {
		inputPath = "/"
	}
	normalized, err := vfs.NormalizePath(inputPath)
	if err != nil {
		return ValidationResult{}, NormalizeError(err)
	}
	var selected []string
	if viewID := strings.TrimSpace(opts.View); viewID != "" {
		if opts.MaterialSubmission {
			return ValidationResult{}, NewError(ErrInvalidPath, "Select one Material path")
		}
		_, selected, err = w.selectedViewPaths(normalized, viewID)
		if err != nil {
			return ValidationResult{}, err
		}
	}
	if !opts.MaterialSubmission {
		w, err = w.forInspection(ctx, normalized, selected...)
		if err != nil {
			return ValidationResult{}, err
		}
	}
	var result ValidationResult
	if selected != nil {
		result, err = w.validateViewScope(ctx, normalized, selected)
	} else {
		result, err = w.validate(ctx, normalized, opts)
	}
	result.ProjectCheck = w.projectCheck()
	return result, err
}

func (w *LocalWorkspace) validate(ctx context.Context, normalized string, opts ValidateOptions) (ValidationResult, error) {
	metadataIssues, metadataBlocking, err := w.validateRootMetadata()
	if err != nil {
		return ValidationResult{}, err
	}
	if metadataBlocking {
		return baseValidation(normalized, metadataIssues), nil
	}
	scan, err := w.validatePathScope(ctx, normalized)
	if err != nil {
		return ValidationResult{}, err
	}
	issues := append(metadataIssues, scan.Issues...)
	issues = append(issues, linkIssues(scan.Concepts, w.cachedLinkMounts(scan.Mounts))...)
	result := baseValidation(scan.Path, issues)
	if opts.MaterialSubmission {
		if len(scan.Scopes) != 1 || len(scan.Concepts) != 1 || scan.Concepts[0].Concept.Path != scan.Path {
			result.addAssessment(Concept{Path: scan.Path}, MaterialAssessment{Kind: "material", Standard: "failed", Profile: "not_applicable", Association: "unconfirmed", Availability: "unconfirmed", Field: "/type"})
			return result, nil
		}
		scan.Scopes[0].Submission = scan.Path
	} else if w.opts.OKFBundle != "" && !w.opts.IncludeConceptSchemas {
		sort.SliceStable(result.Issues, func(i, j int) bool {
			a, b := result.Issues[i], result.Issues[j]
			return a.Path < b.Path || a.Path == b.Path && a.Code < b.Code
		})
		result.OKF.Issues = append([]ValidationIssue{}, result.Issues...)
		return w.applyMaterialStandard(ctx, result, scan.Scopes)
	}
	return w.applyConceptSchemas(ctx, result, scan.Scopes)
}

// ValidateRootBundle validates only the selected local root bundle. It does
// not hydrate or refresh mounted Git sources.
func (w *LocalWorkspace) ValidateRootBundle(ctx context.Context) (ValidationResult, error) {
	metadataIssues, metadataBlocking, err := w.validateRootMetadata()
	if err != nil {
		return ValidationResult{}, err
	}
	if metadataBlocking {
		return ValidationResult{Path: "/", Valid: false, Issues: metadataIssues}, nil
	}
	mounts, err := w.localMounts()
	if err != nil {
		return ValidationResult{}, NormalizeError(err)
	}
	var root *vfs.Mount
	for i := range mounts {
		if mounts[i].MountPath == "/" {
			root = &mounts[i]
			break
		}
	}
	if root == nil {
		return ValidationResult{}, NewError(ErrMountNotFound, "Root bundle is not mounted")
	}
	if err := ensureReadable(*root); err != nil {
		return ValidationResult{}, err
	}
	concepts, issues, err := w.validateMountScope(*root, "")
	if err != nil {
		return ValidationResult{}, err
	}
	index, indexIssues := validateRootIndex(*root)
	if index != nil {
		concepts = append(concepts, *index)
		if root.Portable {
			for _, diagnostic := range index.Concept.MetadataDiagnostics {
				issues = append(issues, ValidationIssue{Severity: "warning", Code: diagnostic.Code, Message: diagnostic.Message, Path: index.Concept.Path})
			}
		}
	}
	for i := range issues {
		if issues[i].Code == "not_a_concept" && issues[i].Path == "/overview" {
			issues[i].Severity = "error"
		}
	}
	issues = append(issues, indexIssues...)
	issues = append(metadataIssues, issues...)
	issues = append(issues, localRootLinkIssues(concepts, mounts)...)
	if slices.ContainsFunc(concepts, materialOrStub) {
		scope := schemaScope{Mount: *root, Path: "/", Concepts: concepts, Issues: issues}
		return w.applyMaterialStandard(ctx, baseValidation("/", issues), []schemaScope{scope})
	}
	return ValidationResult{Path: "/", Valid: !hasErrors(issues), Issues: issues}, nil
}

func validateRootIndex(mount vfs.Mount) (*scopedConcept, []ValidationIssue) {
	filename := filepath.Join(mount.SourcePath, "index.md")
	info, err := os.Lstat(filename)
	if err != nil || !info.Mode().IsRegular() {
		return nil, []ValidationIssue{{
			Severity: "error",
			Code:     ErrValidationFailed,
			Message:  "Root bundle index.md is missing or is not a regular file",
			Path:     "/",
		}}
	}
	data, err := os.ReadFile(filename)
	if err != nil {
		return nil, []ValidationIssue{{Severity: "error", Code: ErrValidationFailed, Message: err.Error(), Path: "/"}}
	}
	doc, err := okf.ParseConcept("index", data)
	if err != nil {
		return nil, []ValidationIssue{{Severity: "error", Code: ErrOKFParse, Message: "Invalid root index.md: " + err.Error(), Path: "/"}}
	}
	concept := conceptFromDoc(mount, doc, data)
	if mount.Portable {
		concept = portableConceptSources(concept, mount)
	}
	item := &scopedConcept{Concept: concept, Summary: summaryFromConcept(concept)}
	return item, nil
}

func (w *LocalWorkspace) validateRootMetadata() ([]ValidationIssue, bool, error) {
	if w.opts.OKFBundle != "" {
		return nil, false, nil
	}
	context, err := w.resolvedWorkspace()
	if err != nil {
		return nil, false, NormalizeError(err)
	}
	root := context.RootBundleDir

	issues := []ValidationIssue{}
	blocking := false
	if _, err := vfs.LoadDescriptorMounts(root); err != nil {
		issues = append(issues, ValidationIssue{
			Severity: "error",
			Code:     ErrValidationFailed,
			Message:  "Invalid mount descriptor: " + err.Error(),
			Path:     "/",
		})
		blocking = true
	}

	viewsFile := filepath.Join(context.WorkspaceDir, "factile.views.toml")
	if fileExists(viewsFile) {
		if _, err := loadViewsFile(viewsFile); err != nil {
			issues = append(issues, ValidationIssue{
				Severity: "error",
				Code:     ErrValidationFailed,
				Message:  "Invalid views file: " + err.Error(),
				Path:     "/",
				Details:  map[string]any{"file": "factile.views.toml"},
			})
		}
	}
	return issues, blocking, nil
}

func (w *LocalWorkspace) validateViewScope(ctx context.Context, normalized string, selectedPaths []string) (ValidationResult, error) {
	metadataIssues, blocking, err := w.validateRootMetadata()
	if err != nil {
		return ValidationResult{}, err
	}
	if blocking {
		return baseValidation(normalized, metadataIssues), nil
	}
	var scopes []schemaScope
	var mounts []vfs.Mount
	seenConcepts := map[string]bool{}
	seenIssues := map[string]bool{}
	var concepts []scopedConcept
	issues := append([]ValidationIssue{}, metadataIssues...)
	addIssue := func(issue ValidationIssue) {
		key := issue.Severity + "\x00" + issue.Code + "\x00" + issue.Path + "\x00" + issue.ConceptID + "\x00" + issue.Message
		if seenIssues[key] {
			return
		}
		seenIssues[key] = true
		issues = append(issues, issue)
	}
	for _, selectedPath := range selectedPaths {
		scan, err := w.validatePathScope(ctx, selectedPath)
		if err != nil {
			return ValidationResult{}, err
		}
		scopes = append(scopes, scan.Scopes...)
		mounts = scan.Mounts
		for _, item := range scan.Concepts {
			if seenConcepts[item.Concept.Path] {
				continue
			}
			seenConcepts[item.Concept.Path] = true
			concepts = append(concepts, item)
		}
		for _, issue := range scan.Issues {
			if pathDiagnostic(issue.Code) {
				continue
			}
			addIssue(issue)
		}
	}
	for _, issue := range linkIssuesWithinScopes(concepts, selectedPaths, mounts) {
		addIssue(issue)
	}
	return w.applyConceptSchemas(ctx, baseValidation(normalized, issues), scopes)
}

func (w *LocalWorkspace) Create(ctx context.Context, inputPath string, input CreateConceptInput) (ConceptResult, error) {
	_, target, err := w.resolveForConceptWrite(inputPath)
	if err != nil {
		return ConceptResult{}, err
	}
	_ = ctx
	if err := w.ensureWritable(target.Mount); err != nil {
		return ConceptResult{}, err
	}
	if input.Type == "" {
		return ConceptResult{}, errorf(ErrValidationFailed, "Concept type is required")
	}
	store, err := storage.NewLocal(target.Mount.SourcePath)
	if err != nil {
		return ConceptResult{}, NormalizeError(err)
	}
	file, err := store.ConceptFile(target.ConceptID)
	if err != nil {
		return ConceptResult{}, NormalizeError(err)
	}
	doc := createDocument(target.ConceptID, input)
	data := okf.Serialize(doc)
	if issues := validateDocument(target.Path, doc); hasErrors(issues) {
		return ConceptResult{}, validationError(issues)
	}
	err = w.withWorkspaceLocks([]string{file}, func() error {
		return store.CreateExclusive(target.ConceptID, data)
	})
	if err != nil {
		return ConceptResult{}, NormalizeError(err)
	}
	concept, err := w.readConcept(target.Mount, target.ConceptID)
	if err != nil {
		return ConceptResult{}, err
	}
	return ConceptResult{Concept: concept}, nil
}

func (w *LocalWorkspace) Mkdir(ctx context.Context, inputPath string, opts MkdirOptions) (DirectoryResult, error) {
	_ = ctx
	mounts, target, err := w.resolveForDirectoryWrite(inputPath)
	if err != nil {
		return DirectoryResult{}, err
	}
	if err := w.ensureWritable(target.Mount); err != nil {
		return DirectoryResult{}, err
	}
	if err := w.ensureDirectoryParent(mounts, target); err != nil {
		return DirectoryResult{}, err
	}
	store, err := storage.NewLocal(target.Mount.SourcePath)
	if err != nil {
		return DirectoryResult{}, NormalizeError(err)
	}
	files := mkdirScaffoldFiles(target.Path, target.RelPath, opts)
	directoryTarget := filepath.Join(store.Root, filepath.FromSlash(target.RelPath))
	err = w.withWorkspaceLocks([]string{directoryTarget}, func() error {
		return store.CreateDirectoryScaffold(target.RelPath, files.storage)
	})
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return DirectoryResult{}, NewError(ErrPathAlreadyExists, "Path already exists: "+target.Path)
		}
		if errors.Is(err, os.ErrNotExist) {
			return DirectoryResult{}, errorf(ErrMountNotFound, "Parent path not found: %s", path.Dir(target.Path))
		}
		return DirectoryResult{}, NormalizeError(err)
	}
	return DirectoryResult{Directory: Directory{Path: target.Path, Created: true, Files: files.logical}}, nil
}

func (w *LocalWorkspace) Write(ctx context.Context, inputPath string, input WriteConceptInput) (ConceptResult, error) {
	return w.Patch(ctx, inputPath, PatchConceptInput{ExpectedRevision: input.ExpectedRevision, ReplaceBody: &input.Markdown})
}

func (w *LocalWorkspace) Patch(ctx context.Context, inputPath string, input PatchConceptInput) (ConceptResult, error) {
	_, target, err := w.resolveExistingConceptWrite(inputPath)
	if err != nil {
		return ConceptResult{}, err
	}
	_ = ctx
	if input.ExpectedRevision == "" {
		return ConceptResult{}, NewError(ErrRevisionRequired, "Expected revision is required")
	}
	if err := w.ensureWritable(target.Mount); err != nil {
		return ConceptResult{}, err
	}
	store, err := storage.NewLocal(target.Mount.SourcePath)
	if err != nil {
		return ConceptResult{}, NormalizeError(err)
	}
	file, err := store.ConceptFile(target.ConceptID)
	if err != nil {
		return ConceptResult{}, NormalizeError(err)
	}
	var result ConceptResult
	err = w.withWorkspaceLocks([]string{file}, func() error {
		data, _, err := store.ReadConcept(target.ConceptID)
		if err != nil {
			return err
		}
		current := revision.DigestBytes(data)
		if current != input.ExpectedRevision {
			return revisionMismatch(target.Path, input.ExpectedRevision, current)
		}
		next, summary, doc, err := preparePatch(target.ConceptID, data, input, target.Mount.Portable)
		if err != nil {
			return err
		}
		issues := validateDocument(target.Path, doc)
		if hasErrors(issues) {
			return validationError(issues)
		}
		changed := string(data) != string(next)
		if changed {
			if err := store.AtomicReplace(target.ConceptID, next); err != nil {
				return err
			}
		}
		// The response describes the bytes saved under this lock, even if another writer follows.
		result.Concept = conceptFromDoc(target.Mount, doc, next)
		if input.Brief || input.Diff {
			if issues == nil {
				issues = []ValidationIssue{}
			}
			result.Receipt = &EditReceipt{Path: target.Path, Revision: result.Concept.Revision, Changed: changed, Summary: summary, Validation: EditValidation{Scope: "document_frontmatter", Valid: true, Issues: issues}}
			if input.Diff {
				diff := patchpkg.Diff(target.Path, string(data), string(next))
				result.Receipt.Diff = &diff
			}
		}
		return nil
	})
	if err != nil {
		return ConceptResult{}, NormalizeError(err)
	}
	return result, nil
}

func (w *LocalWorkspace) Rename(ctx context.Context, oldPath string, newPath string, opts RenameOptions) (RenameResult, error) {
	_, target, err := w.resolveExistingConceptWrite(oldPath)
	if err != nil {
		return RenameResult{}, err
	}
	_, newTarget, err := w.resolveForConceptWrite(newPath)
	if err != nil {
		return RenameResult{}, err
	}
	_ = ctx
	if opts.ExpectedRevision == "" {
		return RenameResult{}, NewError(ErrRevisionRequired, "Expected revision is required")
	}
	if target.Mount.MountPath != newTarget.Mount.MountPath {
		return RenameResult{}, errorf(ErrInvalidPath, "Rename must stay within one mounted bundle")
	}
	if err := w.ensureWritable(target.Mount); err != nil {
		return RenameResult{}, err
	}
	store, err := storage.NewLocal(target.Mount.SourcePath)
	if err != nil {
		return RenameResult{}, NormalizeError(err)
	}
	oldFile, err := store.ConceptFile(target.ConceptID)
	if err != nil {
		return RenameResult{}, NormalizeError(err)
	}
	newFile, err := store.ConceptFile(newTarget.ConceptID)
	if err != nil {
		return RenameResult{}, NormalizeError(err)
	}
	var warnings []ValidationIssue
	err = w.withWorkspaceLocks([]string{oldFile, newFile}, func() error {
		data, _, err := store.ReadConcept(target.ConceptID)
		if err != nil {
			return err
		}
		if revision.DigestBytes(data) != opts.ExpectedRevision {
			return revisionMismatch(target.Path, opts.ExpectedRevision, revision.DigestBytes(data))
		}
		if _, err := os.Stat(newFile); err == nil {
			return NewError(ErrConceptAlreadyExist, "Destination concept already exists")
		}
		warnings = w.backlinkWarnings(target.Mount, target.Path)
		return store.RenameConcept(target.ConceptID, newTarget.ConceptID)
	})
	if err != nil {
		return RenameResult{}, NormalizeError(err)
	}
	concept, err := w.readConcept(target.Mount, newTarget.ConceptID)
	if err != nil {
		return RenameResult{}, err
	}
	return RenameResult{Concept: concept, Warnings: warnings}, nil
}

func (w *LocalWorkspace) Delete(ctx context.Context, inputPath string, opts DeleteOptions) (DeleteResult, error) {
	_, target, err := w.resolveExistingConceptWrite(inputPath)
	if err != nil {
		return DeleteResult{}, err
	}
	_ = ctx
	if opts.ExpectedRevision == "" {
		return DeleteResult{}, NewError(ErrRevisionRequired, "Expected revision is required")
	}
	if err := w.ensureWritable(target.Mount); err != nil {
		return DeleteResult{}, err
	}
	store, err := storage.NewLocal(target.Mount.SourcePath)
	if err != nil {
		return DeleteResult{}, NormalizeError(err)
	}
	file, err := store.ConceptFile(target.ConceptID)
	if err != nil {
		return DeleteResult{}, NormalizeError(err)
	}
	err = w.withWorkspaceLocks([]string{file}, func() error {
		data, _, err := store.ReadConcept(target.ConceptID)
		if err != nil {
			return err
		}
		if revision.DigestBytes(data) != opts.ExpectedRevision {
			return revisionMismatch(target.Path, opts.ExpectedRevision, revision.DigestBytes(data))
		}
		return store.DeleteConcept(target.ConceptID)
	})
	if err != nil {
		return DeleteResult{}, NormalizeError(err)
	}
	return DeleteResult{Path: target.Path, Deleted: true}, nil
}

func (w *LocalWorkspace) Deprecate(ctx context.Context, inputPath string, opts DeprecateOptions) (ConceptResult, error) {
	if opts.Reason == "" {
		return ConceptResult{}, errorf(ErrValidationFailed, "Deprecation reason is required")
	}
	fields := map[string]any{"status": "deprecated", "deprecated_reason": opts.Reason}
	if opts.Replacement != "" {
		_, current, err := w.resolveReadable(ctx, inputPath)
		if err != nil {
			return ConceptResult{}, err
		}
		_, successor, err := w.resolveReadable(ctx, opts.Replacement)
		if err != nil {
			return ConceptResult{}, err
		}
		if current.Mount.OKFVersion != "0.3" || successor.Kind != TargetConcept ||
			current.Path == successor.Path || current.Mount.MountPath != successor.Mount.MountPath ||
			okf.IsReservedFile(successor.ConceptID+".md") {
			return ConceptResult{}, NewError(ErrInvalidPath, "Replacement must be a different concept in the same OKF 0.3 bundle")
		}
		fields["superseded_by"] = escapedBundlePath(successor.ConceptID + ".md")
	}
	return w.Patch(ctx, inputPath, PatchConceptInput{
		ExpectedRevision: opts.ExpectedRevision,
		Set:              fields,
		AppendSections: map[string]string{
			"Deprecation": opts.Reason,
		},
	})
}

func (w *LocalWorkspace) Mount(ctx context.Context, source string, mountPath string, opts MountOptions) (MountResult, error) {
	if w.opts.OKFBundle != "" {
		return MountResult{}, NewError(ErrSourceReadOnly, "Standalone OKF bundles are read-only")
	}
	normalized, err := vfs.ValidateMountPath(mountPath)
	if err != nil {
		return MountResult{}, NormalizeError(err)
	}
	classification, err := vfs.ClassifySource(source)
	if err != nil {
		return MountResult{}, NormalizeError(err)
	}
	kind := classification.Kind
	if opts.Kind != "" && opts.Kind != kind {
		return MountResult{}, NewError(ErrUnsupportedSource, "Mount source kind does not match its syntax")
	}
	if opts.Writable && kind != vfs.SourceKindLocal {
		if kind == vfs.SourceKindGit {
			return MountResult{}, NewError(ErrSourceReadOnly, "Git sources are always read-only.")
		}
		if kind == vfs.SourceKindFactile {
			return MountResult{}, NewError(ErrSourceReadOnly, "Hosted Factile sources are always read-only.")
		}
		return MountResult{}, NewError(ErrSourceReadOnly, "Only local sources can be mounted writable")
	}
	if kind == vfs.SourceKindLocal && (opts.RefSet || opts.Ref != "" || opts.RevisionSet || opts.Revision != "") {
		return MountResult{}, NewError(ErrValidationFailed, "Ref and revision selectors require a Git or Factile source")
	}
	context, err := w.resolvedWorkspace()
	if err != nil {
		return MountResult{}, NormalizeError(err)
	}
	op, err := w.forProject(ctx, "")
	if err != nil {
		return MountResult{}, err
	}
	if op.checked != nil {
		for _, m := range op.checked.mounts {
			if m.ProjectSource != nil && (mountIntersectsScope(m.MountPath, normalized) || m.Source == source) {
				return MountResult{}, errorf(ErrAmbiguousTarget, "Mount conflicts with project source %s.", m.MountPath)
			}
		}
	}
	root := context.RootBundleDir
	descriptorPath, err := vfs.MountDescriptorPath(root, normalized)
	if err != nil {
		return MountResult{}, NormalizeError(err)
	}
	var result MountResult
	err = w.withWorkspaceLocks([]string{descriptorPath}, func() error {
		if err := ensureRootMountTargetAvailable(root, normalized); err != nil {
			return err
		}
		sourcePath, err := w.resolveMountSource(ctx, context, source, normalized, kind, filepath.Dir(descriptorPath), opts)
		if err != nil {
			return err
		}
		validated, err := vfs.ValidateWorkspaceMount(context, vfs.Mount{
			MountPath:  normalized,
			Source:     source,
			Kind:       kind,
			SourcePath: sourcePath,
		})
		if err != nil {
			return err
		}
		sourcePath = validated.SourcePath
		resolved := applyMountMetadataDefaults(sourcePath, normalized, opts)
		mount := vfs.Mount{
			MountPath:    normalized,
			Source:       source,
			Writable:     resolved.Writable,
			Title:        resolved.Title,
			Description:  resolved.Description,
			WhenToUse:    resolved.WhenToUse,
			WhenNotToUse: resolved.WhenNotToUse,
			Version:      resolved.Version,
			Ref:          resolved.Ref,
			Revision:     resolved.Revision,
			VersionSet:   resolved.VersionSet,
			RefSet:       resolved.RefSet,
			RevisionSet:  resolved.RevisionSet,
			Trust:        resolved.Trust,
		}
		written, err := vfs.WriteMountDescriptorFile(root, mount)
		if err != nil {
			return err
		}
		if written.Kind == vfs.SourceKindFactile {
			if status, statusErr := w.remoteSourceStatus(written); statusErr == nil {
				written.SourceStatus = &status
			}
		}
		result = MountResult{Mount: written}
		return nil
	})
	if err != nil {
		return MountResult{}, NormalizeError(err)
	}
	return result, nil
}

func (w *LocalWorkspace) Unmount(ctx context.Context, mountPath string, opts UnmountOptions) (UnmountResult, error) {
	if w.opts.OKFBundle != "" {
		return UnmountResult{}, NewError(ErrSourceReadOnly, "Standalone OKF bundles are read-only")
	}
	_, _ = ctx, opts
	normalized, err := vfs.ValidateMountPath(mountPath)
	if err != nil {
		return UnmountResult{}, NormalizeError(err)
	}
	context, err := w.resolvedWorkspace()
	if err != nil {
		return UnmountResult{}, NormalizeError(err)
	}
	descriptorPath, err := vfs.MountDescriptorPath(context.RootBundleDir, normalized)
	if err != nil {
		return UnmountResult{}, NormalizeError(err)
	}
	result := UnmountResult{MountPath: normalized}
	err = w.withWorkspaceLocks([]string{descriptorPath}, func() error {
		if err := os.Remove(descriptorPath); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		result.Removed = true
		return nil
	})
	if err != nil {
		return UnmountResult{}, NormalizeError(err)
	}
	return result, nil
}

func (w *LocalWorkspace) ListMounts(ctx context.Context) (MountListResult, error) {
	w, err := w.forInspection(ctx, "/")
	if err != nil {
		return MountListResult{}, err
	}
	mounts, err := w.mounts()
	if err != nil {
		return MountListResult{}, NormalizeError(err)
	}
	out := make([]vfs.Mount, 0, len(mounts))
	for _, mount := range mounts {
		if mount.MountPath == "/" {
			continue
		}
		if mount.Kind == vfs.SourceKindGit {
			status, statusErr := w.gitSourceStatus(mount)
			if statusErr != nil {
				status = invalidGitStatus(mount)
				mount.Source = status.Source
			}
			mount.SourceStatus = &status
		} else if mount.Kind == vfs.SourceKindFactile && mount.ProjectSource == nil {
			status, statusErr := w.remoteSourceStatus(mount)
			if statusErr != nil {
				status = invalidRemoteStatus(mount)
			}
			mount.SourceStatus = &status
		}
		out = append(out, mount)
	}
	result := MountListResult{Mounts: out, ProjectCheck: w.projectCheck()}
	if w.checked != nil && w.checked.client != nil {
		result.Project = &w.checked.detail
	}
	return result, nil
}

func (w *LocalWorkspace) Refresh(ctx context.Context, mountPath string) (RefreshResult, error) {
	if w.opts.OKFBundle != "" {
		return RefreshResult{}, NewError(ErrSourceReadOnly, "Standalone OKF bundles are read-only")
	}
	normalized, err := vfs.ValidateMountPath(mountPath)
	if err != nil {
		return RefreshResult{}, NormalizeError(err)
	}
	w, err = w.projectOperation(ctx, normalized, projectOptions{refresh: true})
	if err != nil {
		return RefreshResult{}, err
	}
	mounts, err := w.mounts()
	if err != nil {
		return RefreshResult{}, NormalizeError(err)
	}
	mount, ok := mountByPath(mounts, normalized)
	if !ok {
		return RefreshResult{}, NewError(ErrMountNotFound, "Mount not found: "+normalized)
	}
	if mount.ProjectSource != nil {
		outcome := "unchanged"
		if mount.ProjectUpdated {
			outcome = "updated"
		}
		return RefreshResult{MountPath: mount.MountPath, Status: *mount.SourceStatus, Outcome: outcome}, nil
	}
	if mount.Kind == vfs.SourceKindFactile {
		workspace, err := w.resolvedWorkspace()
		if err != nil {
			return RefreshResult{}, NormalizeError(err)
		}
		client, err := w.remoteClient()
		if err != nil {
			return RefreshResult{}, err
		}
		cache, err := remotesource.OpenCache(workspace, client)
		if err != nil {
			return RefreshResult{}, NormalizeError(err)
		}
		result, err := cache.Refresh(ctx, remoteIntent(mount))
		if err != nil {
			return RefreshResult{}, NormalizeError(err)
		}
		return RefreshResult{MountPath: result.MountPath, Outcome: result.Outcome, Status: result.Status, Warning: result.Warning}, nil
	}
	if mount.Kind != vfs.SourceKindGit {
		return RefreshResult{}, NewError(ErrUnsupportedSource, "Only Git and Factile mounts can be refreshed")
	}
	workspace, err := w.resolvedWorkspace()
	if err != nil {
		return RefreshResult{}, NormalizeError(err)
	}
	cache, err := gitsource.OpenCache(workspace, gitsource.NewRunner())
	if err != nil {
		return RefreshResult{}, NormalizeError(err)
	}
	result, err := cache.Refresh(ctx, gitIntent(mount))
	if err != nil {
		return RefreshResult{}, normalizeGitSourceError(err)
	}
	return RefreshResult{MountPath: result.MountPath, Outcome: result.Outcome, Status: result.Status, Warning: result.Warning}, nil
}

func (w *LocalWorkspace) InspectBundle(ctx context.Context, source string) (BundleInspectResult, error) {
	if strings.HasPrefix(source, "factile://") {
		return w.inspectRemoteBundle(ctx, source)
	}
	store, err := storage.NewLocal(source)
	if err != nil {
		return BundleInspectResult{}, NormalizeError(err)
	}

	manifest, manifestErr := vfs.LoadManifest(store.Root)
	if manifestErr != nil && !errors.Is(manifestErr, os.ErrNotExist) || manifestErr == nil && manifest.Bundle == nil {
		return BundleInspectResult{}, NewError(ErrInvalidBundle, "Source directory has an invalid bundle factile.toml.")
	}
	mount := vfs.SelectOKF(vfs.Mount{MountPath: "/inspect", Source: source, SourcePath: store.Root, Kind: "local"}, manifest.Bundle == nil)
	result := BundleInspectResult{Source: source, Kind: "local", Metadata: mount.BundleMetadata}
	if manifest.Bundle != nil {
		result.Title, result.Description = manifest.Bundle.Title, manifest.Bundle.Description
	}
	if mount.BundleMetadata != nil {
		setIfBlank(&result.Title, mount.BundleMetadata.Title)
		setIfBlank(&result.Description, mount.BundleMetadata.Description)
	}
	items, issues, err := w.validateMountScope(mount, "")
	if err != nil {
		return BundleInspectResult{}, err
	}
	for _, item := range items {
		result.Concepts = append(result.Concepts, item.Summary)
	}
	result.Issues = issues
	result.PlausibleOKF = len(items) > 0 || mount.BundleMetadata != nil ||
		manifest.Bundle != nil && fileExists(filepath.Join(store.Root, "index.md"))
	if !result.PlausibleOKF && manifest.Bundle == nil {
		return BundleInspectResult{}, NewError(ErrInvalidBundle, "Source directory has no valid bundle factile.toml, typed concepts, or portable root metadata.")
	}
	return result, nil
}

func (w *LocalWorkspace) FindBundles(ctx context.Context, startPath string) (BundleFindResult, error) {
	_ = ctx
	if startPath == "" {
		startPath = "."
	}
	abs, err := filepath.Abs(startPath)
	if err != nil {
		return BundleFindResult{}, NormalizeError(err)
	}
	var sources []string
	err = filepath.WalkDir(abs, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			return nil
		}
		name := d.Name()
		if name == vfs.StateDirname || name == ".git" || (strings.HasPrefix(name, ".") && p != abs) {
			return filepath.SkipDir
		}
		manifest, manifestErr := vfs.LoadManifest(p)
		if manifestErr == nil && manifest.Bundle != nil {
			sources = append(sources, p)
		} else if errors.Is(manifestErr, os.ErrNotExist) &&
			vfs.SelectOKF(vfs.Mount{SourcePath: p}, true).BundleMetadata != nil {
			sources = append(sources, p)
		}
		return nil
	})
	if err != nil {
		return BundleFindResult{}, NormalizeError(err)
	}
	sort.Strings(sources)
	return BundleFindResult{StartPath: startPath, Sources: sources}, nil
}

type scopedConcept struct {
	acquiredQuoted bool
	Concept        Concept
	Summary        ConceptSummary
}

type scopedSet struct {
	workspace     *LocalWorkspace
	ProjectIssues []remotesource.ProjectIssue
	Path          string
	Paths         []string
	Concepts      []scopedConcept
	Summaries     []ConceptSummary
	Mounts        []vfs.Mount
}

func (w *LocalWorkspace) scope(ctx context.Context, inputPath string) (scopedSet, error) {
	if inputPath == "" {
		inputPath = "/"
	}
	normalized, err := vfs.NormalizePath(inputPath)
	if err != nil {
		return scopedSet{}, NormalizeError(err)
	}
	w, err = w.forProject(ctx, normalized)
	if err != nil {
		return scopedSet{}, err
	}
	mounts, err := w.mountsForScope(ctx, normalized)
	if err != nil {
		return scopedSet{}, NormalizeError(err)
	}
	scoped := scopedSet{Path: normalized, Mounts: mounts, workspace: w}
	if w.checked != nil {
		scoped.ProjectIssues = w.checked.detail.Issues
	}
	target, err := vfs.Resolve(mounts, normalized)
	if err != nil {
		selected := mountsForVirtualPath(mounts, normalized)
		if len(selected) == 0 {
			return scopedSet{}, NormalizeError(err)
		}
		for _, mount := range selected {
			if err := ensureReadable(mount); err != nil {
				return scopedSet{}, err
			}
			items, err := w.scopeForMount(mount, "")
			if err != nil {
				return scopedSet{}, err
			}
			scoped.Concepts = append(scoped.Concepts, items...)
		}
	} else if target.Kind == TargetVirtualRoot {
		for _, mount := range mounts {
			if err := ensureReadable(mount); err != nil {
				return scopedSet{}, err
			}
			items, err := w.scopeForMount(mount, "")
			if err != nil {
				return scopedSet{}, err
			}
			scoped.Concepts = append(scoped.Concepts, items...)
		}
	} else {
		if err := ensureReadable(target.Mount); err != nil {
			return scopedSet{}, err
		}
		if target.Kind == TargetConcept {
			concept, err := w.readConcept(target.Mount, target.ConceptID)
			if err != nil {
				return scopedSet{}, err
			}
			summary := summaryFromConcept(concept)
			scoped.Concepts = append(scoped.Concepts, scopedConcept{Concept: concept, Summary: summary})
			scoped.Summaries = append(scoped.Summaries, summary)
			return scoped, nil
		}
		prefix := target.ConceptID
		items, err := w.scopeForMount(target.Mount, prefix)
		if err != nil {
			return scopedSet{}, err
		}
		scoped.Concepts = append(scoped.Concepts, items...)
		for _, mount := range mountsForVirtualPath(mounts, normalized) {
			if err := ensureReadable(mount); err != nil {
				return scopedSet{}, err
			}
			items, err := w.scopeForMount(mount, "")
			if err != nil {
				return scopedSet{}, err
			}
			scoped.Concepts = append(scoped.Concepts, items...)
		}
	}
	sort.Slice(scoped.Concepts, func(i, j int) bool {
		return scoped.Concepts[i].Concept.Path < scoped.Concepts[j].Concept.Path
	})
	for _, item := range scoped.Concepts {
		scoped.Summaries = append(scoped.Summaries, item.Summary)
	}
	return scoped, nil
}

func (w *LocalWorkspace) scopeForMount(mount vfs.Mount, prefix string) ([]scopedConcept, error) {
	store, err := storeForMount(mount)
	if err != nil {
		return nil, NormalizeError(err)
	}
	ids, err := store.ListConceptIDs(prefix)
	if err != nil {
		return nil, NormalizeError(err)
	}
	items := make([]scopedConcept, 0, len(ids))
	for _, id := range ids {
		concept, err := w.readConcept(mount, id)
		if err != nil {
			if mount.Portable && (ErrorCode(err) == ErrConceptNotFound || ErrorCode(err) == ErrOKFParse) {
				continue
			}
			return nil, err
		}
		items = append(items, scopedConcept{Concept: concept, Summary: summaryFromConcept(concept)})
	}
	return items, nil
}

func (w *LocalWorkspace) readConcept(mount vfs.Mount, conceptID string) (Concept, error) {
	store, err := storeForMount(mount)
	if err != nil {
		return Concept{}, NormalizeError(err)
	}
	data, _, err := store.ReadConcept(conceptID)
	if err != nil {
		return Concept{}, NormalizeError(err)
	}
	doc, err := okf.ParseConcept(conceptID, data)
	if err != nil {
		return Concept{}, NormalizeError(err)
	}
	if mount.Portable && !okf.IsReservedFile(conceptID+".md") && !typedConcept(doc) {
		return Concept{}, errorf(ErrConceptNotFound, "Concept not found: %s", cleanVirtualJoin(mount.MountPath, conceptID))
	}
	concept := conceptFromDoc(mount, doc, data)
	if mount.ProjectName != "" {
		concept.Origin = concept.origin
	}
	return concept, nil
}

func (w *LocalWorkspace) summaryForID(store storage.Local, mount vfs.Mount, conceptID string) (ConceptSummary, error) {
	data, _, err := store.ReadConcept(conceptID)
	if err != nil {
		return ConceptSummary{}, err
	}
	doc, err := okf.ParseConcept(conceptID, data)
	if err != nil {
		return ConceptSummary{}, err
	}
	if mount.Portable && !typedConcept(doc) {
		return ConceptSummary{}, errorf(ErrConceptNotFound, "Concept not found: %s", cleanVirtualJoin(mount.MountPath, conceptID))
	}
	return summaryFromDoc(mount, doc, data), nil
}

func immediateMountFolders(mounts []vfs.Mount, current string) []FolderSummary {
	seen := map[string]bool{}
	var folders []FolderSummary
	for _, mount := range mounts {
		if mount.MountPath == current {
			continue
		}
		child, ok := immediateChildPath(current, mount.MountPath)
		if !ok || seen[child] {
			continue
		}
		seen[child] = true
		folders = append(folders, FolderSummary{Path: child, Title: titleFromPath(child)})
	}
	return folders
}

func mountsForVirtualPath(mounts []vfs.Mount, current string) []vfs.Mount {
	var selected []vfs.Mount
	for _, mount := range mounts {
		if current == "/" || strings.HasPrefix(mount.MountPath, current+"/") {
			selected = append(selected, mount)
		}
	}
	sort.Slice(selected, func(i, j int) bool {
		return selected[i].MountPath < selected[j].MountPath
	})
	return selected
}

func mountByPath(mounts []vfs.Mount, mountPath string) (vfs.Mount, bool) {
	for _, mount := range mounts {
		if mount.MountPath == mountPath {
			return mount, true
		}
	}
	return vfs.Mount{}, false
}

func mountMatchesPath(mountPath string, normalized string) bool {
	if mountPath == "/" {
		return normalized != "/"
	}
	return normalized == mountPath || strings.HasPrefix(normalized, mountPath+"/")
}

func mountRelativePath(mount vfs.Mount, normalized string) string {
	if mount.MountPath == "/" {
		return strings.TrimPrefix(normalized, "/")
	}
	return strings.TrimPrefix(normalized, mount.MountPath+"/")
}

func immediateChildPath(current string, candidate string) (string, bool) {
	if current == "/" {
		rest := strings.TrimPrefix(candidate, "/")
		if rest == "" {
			return "", false
		}
		first := strings.Split(rest, "/")[0]
		return "/" + first, true
	}
	if !strings.HasPrefix(candidate, current+"/") {
		return "", false
	}
	rest := strings.TrimPrefix(candidate, current+"/")
	if rest == "" {
		return "", false
	}
	first := strings.Split(rest, "/")[0]
	return current + "/" + first, true
}

func immediateConceptEntry(current string, candidate string) (string, bool, bool) {
	if current == "/" {
		rest := strings.TrimPrefix(candidate, "/")
		if rest == "" {
			return "", false, false
		}
		if !strings.Contains(rest, "/") {
			return candidate, true, true
		}
		first := strings.Split(rest, "/")[0]
		return "/" + first, false, true
	}
	if !strings.HasPrefix(candidate, current+"/") {
		return "", false, false
	}
	rest := strings.TrimPrefix(candidate, current+"/")
	if rest == "" {
		return "", false, false
	}
	if !strings.Contains(rest, "/") {
		return candidate, true, true
	}
	first := strings.Split(rest, "/")[0]
	return current + "/" + first, false, true
}

func documentSummaryFromConcept(summary ConceptSummary) DocumentSummary {
	return DocumentSummary{
		Path:        summary.Path,
		Type:        summary.Type,
		Title:       summary.Title,
		Description: summary.Description,
		Tags:        summary.Tags,
		Resource:    summary.Resource,
		Revision:    summary.Revision,
	}
}

func sortFolderSummaries(folders []FolderSummary) {
	sort.Slice(folders, func(i, j int) bool {
		return folders[i].Path < folders[j].Path
	})
}

func sortDocumentSummaries(documents []DocumentSummary) {
	sort.Slice(documents, func(i, j int) bool {
		return documents[i].Path < documents[j].Path
	})
}

func titleFromPath(p string) string {
	base := path.Base(p)
	base = strings.ReplaceAll(base, "-", " ")
	base = strings.ReplaceAll(base, "_", " ")
	parts := strings.Fields(base)
	for i, part := range parts {
		if part == "" {
			continue
		}
		parts[i] = strings.ToUpper(part[:1]) + part[1:]
	}
	return strings.Join(parts, " ")
}

func summaryFromConcept(concept Concept) ConceptSummary {
	kind := okf.StringField(concept.Frontmatter, "type")
	if forwardingField(concept) != "" {
		kind = "Forwarding Stub"
	}
	return ConceptSummary{
		Origin:      concept.Origin,
		Path:        concept.Path,
		ConceptID:   concept.ConceptID,
		Type:        kind,
		Title:       okf.StringField(concept.Frontmatter, "title"),
		Description: okf.StringField(concept.Frontmatter, "description"),
		Tags:        okf.StringSliceField(concept.Frontmatter, "tags"),
		Resource:    okf.StringField(concept.Frontmatter, "resource"),
		Revision:    concept.Revision,
	}
}

func summaryFromDoc(mount vfs.Mount, doc okf.Document, data []byte) ConceptSummary {
	concept := conceptFromDoc(mount, doc, data)
	return summaryFromConcept(concept)
}

func conceptFromDoc(mount vfs.Mount, doc okf.Document, data []byte) Concept {
	return conceptSources(Concept{origin: contextOrigin(mount), portable: mount.Portable,
		Path:        cleanVirtualJoin(mount.MountPath, doc.ConceptID),
		ConceptID:   doc.ConceptID,
		Revision:    revision.DigestBytes(data),
		Frontmatter: doc.Frontmatter,
		Markdown:    doc.Markdown,
	}, mount)
}

func validateScope(scope scopedSet) []ValidationIssue {
	var issues []ValidationIssue
	byPath := map[string]bool{}
	for _, item := range scope.Concepts {
		byPath[item.Concept.Path] = true
		issues = append(issues, validateDocument(item.Concept.Path, okf.Document{
			ConceptID:   item.Concept.ConceptID,
			Frontmatter: item.Concept.Frontmatter,
			Markdown:    item.Concept.Markdown,
		})...)
	}
	for _, item := range scope.Concepts {
		for _, link := range conceptLinks(item) {
			target, ok := resolveConceptLink(item, link, scope.Mounts)
			if ok && missingLink(item, link, target, byPath) {
				issues = append(issues, linkIssue(item, link))
			}
		}
	}
	return issues
}

func (w *LocalWorkspace) validateMountScope(mount vfs.Mount, prefix string) ([]scopedConcept, []ValidationIssue, error) {
	store, err := storeForMount(mount)
	if err != nil {
		return nil, nil, NormalizeError(err)
	}
	ids, err := store.ListDocumentIDs(prefix)
	if err != nil {
		return nil, nil, NormalizeError(err)
	}
	var concepts []scopedConcept
	issues := []ValidationIssue{}
	for _, id := range ids {
		item, conceptIssues, err := w.validateConcept(mount, id)
		if err != nil {
			return nil, nil, err
		}
		if item != nil && !okf.IsReservedFile(id+".md") {
			concepts = append(concepts, *item)
		}
		issues = append(issues, conceptIssues...)
	}
	return concepts, issues, nil
}

func (w *LocalWorkspace) validateConcept(mount vfs.Mount, conceptID string) (*scopedConcept, []ValidationIssue, error) {
	store, err := storeForMount(mount)
	if err != nil {
		return nil, nil, NormalizeError(err)
	}
	data, _, err := store.ReadConcept(conceptID)
	if err != nil {
		return nil, nil, NormalizeError(err)
	}
	logical := cleanVirtualJoin(mount.MountPath, conceptID)
	reserved := okf.IsReservedFile(conceptID + ".md")
	doc, err := okf.ParseConcept(conceptID, data)
	if err != nil {
		issue := ValidationIssue{Severity: "error", Code: ErrOKFParse, Path: logical, Message: err.Error()}
		delimited := okf.FrontmatterStarts(string(data))
		if delimited && errors.Is(err, okf.ErrMissingFrontmatter) {
			issue.Message = "Unclosed YAML frontmatter. Add a line containing only --- before the Markdown body."
		}
		switch {
		case reserved:
			issue.Code = "invalid_reserved_file"
			if conceptID != "index" && delimited {
				issue.Message = reservedFrontmatterMessage
			}
		case !mount.Portable:
			issue.ConceptID = conceptID
		case errors.Is(err, okf.ErrMissingFrontmatter) && !delimited:
			issue.Severity, issue.Code, issue.Message = "warning", "not_a_concept", "Markdown has no concept frontmatter"
		}
		return nil, []ValidationIssue{issue}, nil
	}
	if mount.Portable && !reserved && !typedConcept(doc) {
		return nil, []ValidationIssue{{Severity: "warning", Code: "not_a_concept", Path: logical, Message: "Markdown has no nonempty concept type"}}, nil
	}
	concept := conceptFromDoc(mount, doc, data)
	item := validationItem(concept, data)
	// The physical root determines which index may carry metadata, regardless of reader mode.
	if reserved {
		return &item, portableReservedIssues(mount, doc), nil
	}
	if mount.Portable {
		return &item, portableValidation(concept), nil
	}
	return &item, validateDocument(concept.Path, doc), nil
}

func linkIssues(concepts []scopedConcept, mounts []vfs.Mount) []ValidationIssue {
	byPath := map[string]bool{}
	for _, item := range concepts {
		byPath[item.Concept.Path] = true
	}
	return linkIssuesAgainst(concepts, byPath, mounts)
}

func localRootLinkIssues(concepts []scopedConcept, mounts []vfs.Mount) []ValidationIssue {
	byPath := map[string]bool{}
	for _, item := range concepts {
		byPath[item.Concept.Path] = true
	}
	rootSource := ""
	for _, mount := range mounts {
		if mount.MountPath == "/" {
			rootSource = mount.SourcePath
			break
		}
	}
	var issues []ValidationIssue
	for _, item := range concepts {
		for _, link := range conceptLinks(item) {
			target, ok := resolveConceptLink(item, link, mounts)
			if !ok || !missingLink(item, link, target, byPath) || (link.Kind != "source_reference" && (localReservedFileExists(rootSource, target) || coveredByNonRootMount(target, mounts))) {
				continue
			}
			issues = append(issues, linkIssue(item, link))
		}
	}
	return issues
}

func localReservedFileExists(rootSource, target string) bool {
	if rootSource == "" || target == "/" || !okf.IsReservedFile(path.Base(target)+".md") {
		return false
	}
	filename := filepath.Join(rootSource, filepath.FromSlash(strings.TrimPrefix(target, "/"))+".md")
	info, err := os.Lstat(filename)
	return err == nil && info.Mode().IsRegular()
}

func coveredByNonRootMount(target string, mounts []vfs.Mount) bool {
	for _, mount := range mounts {
		if mount.MountPath != "/" && mountMatchesPath(mount.MountPath, target) {
			return true
		}
	}
	return false
}

func linkIssuesAgainst(concepts []scopedConcept, byPath map[string]bool, mounts []vfs.Mount) []ValidationIssue {
	var issues []ValidationIssue
	for _, item := range concepts {
		for _, link := range conceptLinks(item) {
			target, ok := resolveConceptLink(item, link, mounts)
			if !ok || !missingLink(item, link, target, byPath) {
				continue
			}
			if link.Kind != "source_reference" {
				resolved, err := vfs.Resolve(mounts, target)
				if err == nil && resolved.Kind == TargetConcept {
					continue
				}
			}
			issues = append(issues, linkIssue(item, link))
		}
	}
	return issues
}

func linkIssuesWithinScopes(concepts []scopedConcept, scopes []string, mounts []vfs.Mount) []ValidationIssue {
	byPath := map[string]bool{}
	for _, item := range concepts {
		byPath[item.Concept.Path] = true
	}
	var issues []ValidationIssue
	for _, item := range concepts {
		for _, link := range conceptLinks(item) {
			target, ok := resolveConceptLink(item, link, mounts)
			if !ok || !pathInAnyScope(target, scopes) || !missingLink(item, link, target, byPath) {
				continue
			}
			issues = append(issues, linkIssue(item, link))
		}
	}
	return issues
}

func pathInAnyScope(candidate string, scopes []string) bool {
	for _, scope := range scopes {
		if scope == "/" || candidate == scope || strings.HasPrefix(candidate, scope+"/") {
			return true
		}
	}
	return false
}

func validateDocument(path string, doc okf.Document) []ValidationIssue {
	var issues []ValidationIssue
	if okf.IsReservedFile(doc.ConceptID + ".md") {
		if diagnostic := okf.IndexDiagnostic(doc); diagnostic != nil {
			severity := "warning"
			if diagnostic.Code == "invalid_reserved_file" {
				severity = "error"
			}
			issues = append(issues, ValidationIssue{Severity: severity, Code: diagnostic.Code, Message: diagnostic.Message, Path: path})
		}
		return issues
	}
	for _, diagnostic := range okf.MetadataDiagnostics(doc.Frontmatter) {
		issues = append(issues, ValidationIssue{Severity: "warning", Code: diagnostic.Code, Message: diagnostic.Message, Path: path, ConceptID: doc.ConceptID, Details: map[string]any{"field": diagnostic.Field}})
	}

	_, _, sourceDiagnostics := okf.SourceReferences(doc.ConceptID, doc.Frontmatter, doc.Markdown, func(string) bool { return true })
	for _, diagnostic := range sourceDiagnostics {
		issues = append(issues, ValidationIssue{Severity: "warning", Code: diagnostic.Code, Message: diagnostic.Message, Path: path, ConceptID: doc.ConceptID, Details: map[string]any{"field": diagnostic.Field}})
	}
	conceptType, _ := doc.Frontmatter["type"].(string)
	if !okf.IsReservedFile(doc.ConceptID+".md") && strings.TrimSpace(conceptType) == "" {
		issues = append(issues, ValidationIssue{
			Severity:  "error",
			Code:      "missing_type",
			Message:   "Concept frontmatter must include non-empty type",
			Path:      path,
			ConceptID: doc.ConceptID,
		})
	}
	return issues
}

type mkdirFiles struct {
	storage []storage.ScaffoldFile
	logical []string
}

func mkdirScaffoldFiles(logicalPath string, rel string, opts MkdirOptions) mkdirFiles {
	if opts.Bundle {
		opts.Log = true
		opts.Overview = true
	}
	title := strings.TrimSpace(opts.Title)
	if title == "" {
		title = titleFromPath(logicalPath)
	}
	var files mkdirFiles
	add := func(name string, data []byte) {
		files.storage = append(files.storage, storage.ScaffoldFile{Name: name, Data: data})
		files.logical = append(files.logical, path.Join(logicalPath, name))
	}
	add("index.md", mkdirIndexMarkdown(title))
	if opts.Log {
		add("log.md", mkdirLogMarkdown(title))
	}
	if opts.Overview {
		add("overview.md", mkdirOverviewMarkdown(rel, title))
	}
	return files
}

func mkdirIndexMarkdown(title string) []byte {
	return []byte("# " + title + "\n")
}

func mkdirLogMarkdown(title string) []byte {
	return []byte("# " + title + " Log\n\n## " + time.Now().UTC().Format("2006-01-02") + "\n\n- Created directory scaffold.\n")
}

func mkdirOverviewMarkdown(rel string, title string) []byte {
	overviewTitle := title + " Overview"
	return okf.Serialize(okf.Document{
		ConceptID: rel + "/overview",
		Frontmatter: map[string]any{
			"type":      "Reference",
			"title":     overviewTitle,
			"generated": GeneratedMetadata(time.Now()),
		},
		Order:    []string{"type", "title"},
		Markdown: "# " + overviewTitle + "\n",
	})
}

func loadRegistryForMutation(registryPath string) ([]vfs.Mount, error) {
	mounts, err := vfs.LoadRegistryFile(registryPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	return mounts, nil
}

func ensureRootMountTargetAvailable(root string, mountPath string) error {
	rel := strings.TrimPrefix(mountPath, "/")
	dir := filepath.Join(root, filepath.FromSlash(rel))
	if dirExistsLocal(dir) {
		return errorf(ErrAmbiguousTarget, "Path is both root path and mount: %s", mountPath)
	}
	for p := mountPath; p != "/"; p = path.Dir(p) {
		if fileExists(filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(p, "/"))+".md")) {
			return errorf(ErrAmbiguousTarget, "Local concept %s conflicts with mount %s.", p, mountPath)
		}
	}
	return nil
}

func dirExistsLocal(name string) bool {
	info, err := os.Stat(name)
	return err == nil && info.IsDir()
}

func validationError(issues []ValidationIssue) *AppError {
	return &AppError{Code: ErrValidationFailed, Message: "Validation failed", Details: map[string]any{"issues": issues}}
}

func hasErrors(issues []ValidationIssue) bool {
	for _, issue := range issues {
		if issue.Severity == "error" {
			return true
		}
	}
	return false
}

func (w *LocalWorkspace) backlinkWarnings(mount vfs.Mount, oldPath string) []ValidationIssue {
	items, err := w.scopeForMount(mount, "")
	if err != nil {
		return nil
	}
	var warnings []ValidationIssue
	for _, item := range items {
		for _, link := range conceptLinks(item) {
			target, ok := resolveConceptLink(item, link, nil)
			if ok && target == oldPath {
				warnings = append(warnings, ValidationIssue{
					Severity:  "warning",
					Code:      "backlink_not_updated",
					Message:   "Rename does not update links in Phase 1",
					Path:      item.Concept.Path,
					ConceptID: item.Concept.ConceptID,
				})
			}
		}
	}
	return warnings
}

func (w *LocalWorkspace) resolve(inputPath string) ([]vfs.Mount, vfs.Target, error) {
	mounts, err := w.mounts()
	if err != nil {
		return nil, vfs.Target{}, NormalizeError(err)
	}
	target, err := vfs.Resolve(mounts, inputPath)
	if err != nil {
		return nil, vfs.Target{}, NormalizeError(err)
	}
	return mounts, target, nil
}

func (w *LocalWorkspace) resolveReadable(ctx context.Context, inputPath string) ([]vfs.Mount, vfs.Target, error) {
	normalized, err := vfs.NormalizePath(inputPath)
	if err != nil {
		return nil, vfs.Target{}, NormalizeError(err)
	}
	mounts, err := w.mountsForTarget(ctx, normalized)
	if err != nil {
		return nil, vfs.Target{}, err
	}
	target, err := vfs.Resolve(mounts, normalized)
	if err != nil {
		return nil, vfs.Target{}, NormalizeError(err)
	}
	return mounts, target, nil
}

func (w *LocalWorkspace) resolveForConceptWrite(inputPath string) ([]vfs.Mount, vfs.Target, error) {
	mounts, err := w.mounts()
	if err != nil {
		return nil, vfs.Target{}, NormalizeError(err)
	}
	normalized, err := vfs.NormalizePath(inputPath)
	if err != nil {
		return nil, vfs.Target{}, NormalizeError(err)
	}
	for _, m := range mounts {
		if m.ProjectSource != nil && strings.HasPrefix(m.MountPath, normalized+"/") {
			return nil, vfs.Target{}, errorf(ErrAmbiguousTarget, "A concept here would hide project mount %s.", m.MountPath)
		}
	}
	target, err := vfs.Resolve(mounts, normalized)
	if err == nil && target.Kind == TargetConcept {
		return nil, vfs.Target{}, NewError(ErrConceptAlreadyExist, "Concept already exists: "+normalized)
	}
	if err != nil {
		var vfsErr *vfs.Error
		if errors.As(err, &vfsErr) && vfsErr.Code != ErrMountNotFound {
			return nil, vfs.Target{}, NormalizeError(err)
		}
	}
	selected, conceptID, err := w.mountAndConceptID(mounts, normalized)
	if err != nil {
		return nil, vfs.Target{}, err
	}
	return mounts, vfs.Target{Kind: TargetConcept, Path: normalized, Mount: selected, ConceptID: conceptID, Exists: false}, nil
}

func (w *LocalWorkspace) resolveForDirectoryWrite(inputPath string) ([]vfs.Mount, vfs.Target, error) {
	mounts, err := w.mounts()
	if err != nil {
		return nil, vfs.Target{}, NormalizeError(err)
	}
	normalized, err := vfs.NormalizePath(inputPath)
	if err != nil {
		return nil, vfs.Target{}, NormalizeError(err)
	}
	if normalized == "/" {
		return nil, vfs.Target{}, errorf(ErrInvalidPath, "Directory path must not be /")
	}
	selected, rel, err := w.mountAndRelativePath(mounts, normalized)
	if err != nil {
		return nil, vfs.Target{}, err
	}
	if rel == "" {
		return nil, vfs.Target{}, NewError(ErrPathAlreadyExists, "Path already exists: "+normalized)
	}
	if selected.Kind != "" && selected.Kind != "local" {
		if err := w.ensureWritable(selected); err != nil {
			return nil, vfs.Target{}, err
		}
	}
	target, err := vfs.Resolve(mounts, normalized)
	if err != nil {
		return nil, vfs.Target{}, NormalizeError(err)
	}
	switch target.Kind {
	case TargetConcept:
		return nil, vfs.Target{}, NewError(ErrConceptAlreadyExist, "Concept already exists: "+normalized)
	case TargetPath:
		if target.Exists {
			return nil, vfs.Target{}, NewError(ErrPathAlreadyExists, "Path already exists: "+normalized)
		}
	case TargetBundle:
		return nil, vfs.Target{}, NewError(ErrPathAlreadyExists, "Path already exists: "+normalized)
	default:
		return nil, vfs.Target{}, errorf(ErrInvalidPath, "Invalid directory path: %s", normalized)
	}
	target.Mount = selected
	target.RelPath = rel
	target.ConceptID = rel
	return mounts, target, nil
}

func (w *LocalWorkspace) ensureDirectoryParent(mounts []vfs.Mount, target vfs.Target) error {
	parentPath := path.Dir(target.Path)
	if parentPath == "." {
		parentPath = "/"
	}
	if parentPath == "/" && target.Mount.MountPath == "/" {
		return nil
	}
	parent, err := vfs.Resolve(mounts, parentPath)
	if err != nil {
		return NormalizeError(err)
	}
	if parent.Kind == TargetVirtualRoot {
		if target.Mount.MountPath == "/" {
			return nil
		}
		return errorf(ErrMountNotFound, "Parent path not found: %s", parentPath)
	}
	if parent.Kind == TargetConcept {
		return errorf(ErrInvalidPath, "Parent path is a concept: %s", parentPath)
	}
	if !parent.Exists {
		return errorf(ErrMountNotFound, "Parent path not found: %s", parentPath)
	}
	if parent.Mount.MountPath != target.Mount.MountPath {
		return errorf(ErrMountNotFound, "Parent path not found in target source: %s", parentPath)
	}
	if parent.Kind != TargetPath && parent.Kind != TargetBundle {
		return errorf(ErrInvalidPath, "Parent path is not a directory: %s", parentPath)
	}
	return nil
}

func (w *LocalWorkspace) resolveExistingConceptWrite(inputPath string) ([]vfs.Mount, vfs.Target, error) {
	mounts, err := w.mounts()
	if err != nil {
		return nil, vfs.Target{}, NormalizeError(err)
	}
	normalized, err := vfs.NormalizePath(inputPath)
	if err != nil {
		return nil, vfs.Target{}, NormalizeError(err)
	}
	selected, _, err := w.mountAndRelativePath(mounts, normalized)
	if err != nil {
		return nil, vfs.Target{}, err
	}
	if selected.Kind == vfs.SourceKindGit || selected.Kind == vfs.SourceKindFactile {
		return nil, vfs.Target{}, w.ensureWritable(selected)
	}
	mounts, target, err := w.resolve(inputPath)
	if err != nil {
		return nil, vfs.Target{}, err
	}
	if target.Kind != TargetConcept {
		return nil, vfs.Target{}, errorf(ErrConceptNotFound, "Concept not found: %s", target.Path)
	}
	return mounts, target, nil
}

func (w *LocalWorkspace) mountAndConceptID(mounts []vfs.Mount, normalized string) (vfs.Mount, string, error) {
	selected, conceptID, err := w.mountAndRelativePath(mounts, normalized)
	if err != nil {
		return vfs.Mount{}, "", err
	}
	if conceptID == "" {
		return vfs.Mount{}, "", errorf(ErrPathIsNotConcept, "Path is not a concept: %s", normalized)
	}
	return selected, conceptID, nil
}

func (w *LocalWorkspace) mountAndRelativePath(mounts []vfs.Mount, normalized string) (vfs.Mount, string, error) {
	var selected *vfs.Mount
	for i := range mounts {
		mount := mounts[i]
		if mountMatchesPath(mount.MountPath, normalized) {
			if selected == nil || len(mount.MountPath) > len(selected.MountPath) {
				selected = &mounts[i]
			}
		}
	}
	if selected == nil {
		return vfs.Mount{}, "", NewError(ErrMountNotFound, "Mount not found for path: "+normalized)
	}
	if normalized == selected.MountPath {
		return *selected, "", nil
	}
	rel := mountRelativePath(*selected, normalized)
	if rel == "" || strings.Contains(rel, "..") {
		return vfs.Mount{}, "", errorf(ErrInvalidPath, "Invalid path: %s", normalized)
	}
	return *selected, rel, nil
}

func (w *LocalWorkspace) localMounts() ([]vfs.Mount, error) {
	if w.referenceMounts != nil {
		return append([]vfs.Mount(nil), w.referenceMounts...), nil
	}
	context, err := w.resolvedWorkspace()
	if err != nil {
		return nil, err
	}
	if w.opts.OKFBundle != "" {
		return []vfs.Mount{vfs.SelectOKF(vfs.Mount{
			MountPath: "/", Kind: vfs.SourceKindLocal, Source: ".", SourcePath: context.RootBundleDir,
		}, true)}, nil
	}
	mounts, err := vfs.LoadWorkspaceMounts(context)
	for index, mount := range mounts {
		mounts[index] = vfs.SelectOKF(mount, false)
	}
	return mounts, err
}

func (w *LocalWorkspace) ensureWritable(mount vfs.Mount) error {
	if mount.Kind == vfs.SourceKindGit || mount.Kind == vfs.SourceKindFactile {
		return NewError(ErrSourceReadOnly, "Source is read-only: "+mount.MountPath)
	}
	if w.opts.ReadOnly || !mount.Writable || mount.Portable && mount.OKFVersion != "0.3" {
		return NewError(ErrSourceReadOnly, "Source is read-only: "+mount.MountPath)
	}
	return ensureLocal(mount)
}

func ensureReadable(mount vfs.Mount) error {
	if mount.Kind != "" && mount.Kind != vfs.SourceKindLocal && mount.Kind != vfs.SourceKindGit && mount.Kind != vfs.SourceKindFactile {
		return NewError(ErrUnsupportedSource, "Unsupported source kind: "+mount.Kind)
	}
	if mount.SourcePath == "" {
		return NewError(ErrUnsupportedSource, "Source is not materialized: "+mount.MountPath)
	}
	return nil
}

func ensureLocal(mount vfs.Mount) error {
	if mount.Kind != "" && mount.Kind != "local" {
		return NewError(ErrUnsupportedSource, "Unsupported source kind: "+mount.Kind)
	}
	return nil
}

func fileExists(name string) bool {
	_, err := os.Stat(name)
	return err == nil
}

func cleanVirtualJoin(basePath, id string) string {
	return path.Clean(basePath + "/" + strings.TrimPrefix(id, "/"))
}

func asAppError(err error) *AppError {
	var app *AppError
	if errors.As(err, &app) {
		return app
	}
	return nil
}

var _ Workspace = (*LocalWorkspace)(nil)
