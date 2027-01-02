package factile

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/factile/factile/pkg/remotesource"
	"github.com/factile/factile/pkg/vfs"
)

// A checked project belongs to one operation, never to an MCP session. Nested
// calls (e.g. a view or list cards) use the same authorized, immutable revisions.
type checkedProject struct {
	check  *ProjectCheck
	detail remotesource.ProjectDetail
	mounts []vfs.Mount
	client *remotesource.Client
}

// NewReaderSession tracks only the revisions seen by this reader. Credentials
// and permission decisions are intentionally not retained between calls.
func (w *LocalWorkspace) NewReaderSession() *LocalWorkspace {
	reader := NewWorkspace(w.opts)
	reader.projectPin = w.projectPin
	reader.referenceMounts = w.referenceMounts
	reader.session = &projectSession{seen: make(map[string]string)}
	return reader
}

type projectSession struct {
	mu   sync.Mutex
	seen map[string]string
}

func (s *projectSession) observe(mounts []vfs.Mount, scope string, refresh bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, mount := range mounts {
		if mount.ProjectSource == nil || mount.SourceStatus == nil {
			continue
		}
		previous := s.seen[mount.MountPath]
		if previous != "" && previous != mount.Revision {
			if !refresh || scope != mount.MountPath {
				return &AppError{
					Code:    "project_revision_changed",
					Message: fmt.Sprintf("Project knowledge at %s changed from %s to %s. Call factile_refresh with this mount_path, then re-read the affected evidence.", mount.MountPath, previous, mount.Revision),
					Details: map[string]any{"mount_path": mount.MountPath, "previous_revision": previous, "current_revision": mount.Revision},
				}
			}
			mounts[i].ProjectUpdated = true
		}
		s.seen[mount.MountPath] = mount.Revision
	}
	return nil
}

type projectOptions struct {
	inspect bool
	refresh bool
	view    []string
}

func (w *LocalWorkspace) forProject(ctx context.Context, scope string) (*LocalWorkspace, error) {
	return w.projectOperation(ctx, scope, projectOptions{})
}

// Only direct inspection may fall back to independently configured local files.
// Queries across sources, references, refresh and writes still require the live selection.
func (w *LocalWorkspace) forInspection(ctx context.Context, scope string, view ...string) (*LocalWorkspace, error) {
	return w.projectOperation(ctx, scope, projectOptions{inspect: true, view: view})
}

func (w *LocalWorkspace) localInspection(ctx context.Context, scope string, opts projectOptions, err error, selected ...vfs.ProjectSource) (*LocalWorkspace, error) {
	view := opts.view
	if !opts.inspect || w.projectPin != nil || (view != nil && len(view) == 0) {
		return nil, err
	}
	check := &ProjectCheck{Scope: "local", Code: ErrorCode(err), RequiredAccess: "unknown"}
	switch check.Code {
	case ErrAuthRequired:
		check.Message = "Local only. Sign in to check Cloud access and required project knowledge."
	case ErrPermissionDenied, ErrEntitlementDenied, ErrSourceNotFound, "project_not_found":
		check.Message = "Local only. Check your account and project access. Required knowledge is unknown."
	case ErrRemoteSourceUnavailable, ErrRateLimited, "authentication_unavailable":
		check.Message = "Local only. Cloud is unavailable. Retry to check required project knowledge."
	case "project_incomplete":
		if scope == "/" && view == nil {
			return nil, err
		}
		check.RequiredAccess = "blocked"
		check.Message = "Local only. Required project knowledge is unavailable. Check access and pinned revisions."
	default:
		return nil, err
	}
	ws, _ := w.resolvedWorkspace()
	mounts, loadErr := w.localMounts()
	if loadErr != nil {
		return nil, NormalizeError(loadErr)
	}
	for _, source := range selected {
		if projectMountInScope(source.MountPath, scope, view) {
			return nil, err
		}
	}
	// The catalog may omit an unavailable source. Only unqualified root
	// diagnostics can skip a hosted descriptor in the requested scope.
	if scope != "/" || view != nil {
		for _, m := range mounts {
			if m.Kind == vfs.SourceKindFactile && projectMountInScope(m.MountPath, scope, view) {
				return nil, err
			}
		}
	}
	mounts = slices.DeleteFunc(mounts, func(m vfs.Mount) bool { return m.Kind != vfs.SourceKindLocal })
	if w.shadowsProject(ws, mounts, scope, view) {
		return nil, err
	}
	if view == nil && scope != "/" {
		target, resolveErr := vfs.Resolve(mounts, scope)
		if resolveErr != nil || !target.Exists {
			return nil, err
		}
	}
	for i, m := range mounts {
		if projectMountInScope(m.MountPath, scope, view) {
			checkout := localCheckoutStatus(ctx, ws, m)
			mounts[i].LocalCheckout = &checkout
		}
	}
	op := NewWorkspace(w.opts)
	op.opts.Workspace, op.opts.ReadOnly = ws.WorkspaceDir, true
	op.checked = &checkedProject{mounts: mounts, check: check}
	return op, nil
}

// Views narrow a command to the intersection of its path and the view paths.
func projectMountInScope(mount, scope string, view []string) bool {
	if view == nil {
		return mountIntersectsScope(mount, scope)
	}
	return slices.ContainsFunc(view, func(p string) bool { return mountIntersectsScope(mount, p) })
}

// The catalog deliberately omits hidden sources. Earlier paths can rule out
// a local collision, but must never appear in a response to the reader.
func (w *LocalWorkspace) shadowsProject(ws vfs.WorkspaceContext, mounts []vfs.Mount, scope string, view []string) bool {
	conflict := func(mount string) bool {
		if !projectMountInScope(mount, scope, view) {
			return false
		}
		// An explicit view cannot be satisfied by a local parent directory
		// if a project mount selected by the view is unavailable.
		if view != nil {
			m, ok := mountByPath(mounts, mount)
			return !ok || m.ProjectSource == nil || m.SourceStatus == nil
		}
		if ensureRootMountTargetAvailable(ws.RootBundleDir, mount) != nil {
			return true
		}
		return slices.ContainsFunc(mounts, func(m vfs.Mount) bool {
			return m.MountPath != "/" && m.ProjectSource == nil && mountIntersectsScope(m.MountPath, mount)
		})
	}
	if w.session != nil {
		w.session.mu.Lock()
		for mount := range w.session.seen {
			if conflict(mount) {
				w.session.mu.Unlock()
				return true
			}
		}
		w.session.mu.Unlock()
	}
	cache, err := remotesource.OpenCacheForStatus(ws, nil)
	return err != nil || cache.ConflictsWithProject(conflict)
}

func (w *LocalWorkspace) projectCheck() *ProjectCheck {
	if w.checked == nil {
		return nil
	}
	return w.checked.check
}

func (w *LocalWorkspace) projectOperation(ctx context.Context, scope string, opts projectOptions) (*LocalWorkspace, error) {
	if w.checked != nil || w.referenceMounts != nil || w.opts.OKFBundle != "" {
		return w, nil
	}
	ws, err := w.resolvedWorkspace()
	if err != nil {
		return nil, NormalizeError(err)
	}
	ref, err := vfs.LoadProject(ws.WorkspaceDir)
	if err != nil {
		return nil, NormalizeError(err)
	}
	if ref == nil {
		if w.projectPin != nil {
			return nil, NewError(ErrRevisionNotAvailable, "Project reference is no longer available.")
		}
		return w, nil
	}
	remote, err := w.remoteClient()
	if err != nil {
		return w.localInspection(ctx, scope, opts, err)
	}
	client, detail, err := remote.Project(ctx, *ref)
	if err != nil {
		return w.localInspection(ctx, scope, opts, NormalizeError(err))
	}
	view := opts.view
	checked, err := w.checkProjectWithCache(ctx, client, detail, scope, ws, ws, view...)
	if err != nil {
		// With a complete catalog only in-scope sources are fetched.
		// A failure fetching one must never become a local-only success.
		if CheckProjectCoverage(detail) == nil {
			return nil, err
		}
		return w.localInspection(ctx, scope, opts, err, detail.Sources...)
	}
	if len(checked.detail.Issues) != 0 {
		if w.shadowsProject(ws, checked.mounts, scope, view) {
			return nil, NewError(ErrAmbiguousTarget, "A local path may overlap unavailable project knowledge. Check access before using this scope.")
		}
		checked.check = &ProjectCheck{Scope: "available", RequiredAccess: "unchecked", Code: "project_partial",
			Message: "Available sources only. Some optional project knowledge is unavailable. Check access and publication."}
	}
	if scope == "/" && view == nil {
		if checked.check == nil {
			checked.check = &ProjectCheck{Scope: "project", Message: "Selected sources checked. This does not establish freshness or coverage for your task."}
			if len(checked.detail.Sources) == 0 {
				checked.check.Message = "No project sources selected. Only workspace sources were checked."
			}
		}
		checked.check.RequiredAccess = "none"
		for _, s := range checked.detail.Sources {
			if s.Required {
				checked.check.RequiredAccess = "passed"
				break
			}
		}
	} else if scope != "" {
		if checked.check == nil {
			checked.check = &ProjectCheck{Scope: "scoped", RequiredAccess: "unchecked"}
		}
		checked.check.Message = strings.TrimSpace(checked.check.Message + " Scoped result. Required access across the project was not checked.")
	}
	if pin := w.projectPin; pin != nil {
		m, ok := mountByPath(checked.mounts, pin.MountPath)
		if !ok || m.ProjectSource == nil || m.ProjectSource.BundleLinkID != pin.BundleLinkID || m.Revision != pin.Revision || m.Source != pin.SourceURI {
			return nil, NewError(ErrRevisionNotAvailable, "The selected project no longer supplies this reference revision.")
		}
	}
	if w.session != nil {
		if err := w.session.observe(checked.mounts, scope, opts.refresh); err != nil {
			return nil, err
		}
	}
	op := NewWorkspace(w.opts)
	op.opts.Workspace = ws.WorkspaceDir
	op.checked = checked
	return op, nil
}

func (w *LocalWorkspace) mountsAt(ctx context.Context, scope string) ([]vfs.Mount, error) {
	op, err := w.forProject(ctx, scope)
	if err != nil {
		return nil, err
	}
	if op.checked != nil {
		return append([]vfs.Mount(nil), op.checked.mounts...), nil
	}
	return w.localMounts()
}

func (w *LocalWorkspace) mounts() ([]vfs.Mount, error) {
	return w.mountsAt(context.Background(), "")
}

// CheckProjectCoverage prevents a partial selection being treated as complete.
func CheckProjectCoverage(p remotesource.ProjectDetail) error {
	missing := !p.Complete
	var messages []string
	for _, issue := range p.Issues {
		if issue.Required {
			missing = true
			messages = append(messages, issue.Message)
		}
	}
	if !missing {
		return nil
	}
	message := "Required project knowledge is unavailable. Checks relying on it cannot be completed reliably."
	if len(messages) > 0 {
		message += " " + strings.Join(messages, " ")
	}
	return &AppError{Code: "project_incomplete", Message: message, Details: map[string]any{"issues": p.Issues, "complete": false}}
}

// NewProjectStage creates a private temporary workspace outside the checkout.
// The caller removes WorkspaceDir when the join finishes.
func NewProjectStage(checkout string) (vfs.WorkspaceContext, error) {
	var empty vfs.WorkspaceContext
	root, err := os.Stat(checkout)
	if err != nil {
		return empty, err
	}
	base, err := filepath.Abs(os.TempDir())
	if err != nil {
		return empty, err
	}
	base, err = filepath.EvalSymlinks(base)
	if err != nil {
		return empty, err
	}
	// TMPDIR can point into this checkout or its enclosing Git worktree.
	for dir := base; ; dir = filepath.Dir(dir) {
		info, err := os.Stat(dir)
		if err != nil {
			return empty, err
		}
		// An empty .git in a shared temp directory is unrelated. A Git
		// directory has HEAD. A nonempty file can point to a separate gitdir.
		marker := filepath.Join(dir, ".git")
		git, err := os.Lstat(marker)
		worktree := !os.IsNotExist(err)
		if err == nil && git.IsDir() {
			_, err = os.Lstat(filepath.Join(marker, "HEAD"))
			worktree = !os.IsNotExist(err)
		} else if err == nil && git.Mode().IsRegular() {
			worktree = git.Size() > 0
		}
		if os.SameFile(info, root) || worktree {
			return empty, NewError(ErrInvalidWorkspace, "Choose a temporary directory outside the checkout and any Git worktree before connecting.")
		}
		if filepath.Dir(dir) == dir {
			break
		}
	}
	temp, err := os.MkdirTemp(base, ".factile-connect-*")
	if err != nil {
		return empty, err
	}
	return vfs.WorkspaceContext{WorkspaceDir: temp, StateDir: filepath.Join(temp, vfs.StateDirname)}, nil
}

func checkProjectBinding(dir string, expected vfs.ProjectReference) (*vfs.ProjectReference, error) {
	ref, err := vfs.LoadProject(dir)
	if err != nil {
		return nil, NormalizeError(err)
	}
	if ref != nil && *ref != expected {
		return nil, NewError(ErrInvalidWorkspace, "Workspace is already connected to a different project. Check factile.project.toml.")
	}
	return ref, nil
}

// Connect verifies the selection and materializes it before recording any binding.
func (w *LocalWorkspace) Connect(ctx context.Context, client *remotesource.Client, detail remotesource.ProjectDetail) (remotesource.ProjectDetail, error) {
	if w.opts.ReadOnly || w.opts.OKFBundle != "" {
		return remotesource.ProjectDetail{}, NewError(ErrSourceReadOnly, "Workspace is read-only.")
	}
	ws, err := w.resolvedWorkspace()
	if err != nil {
		return remotesource.ProjectDetail{}, NormalizeError(err)
	}
	ref, err := checkProjectBinding(ws.WorkspaceDir, detail.Reference())
	if err != nil {
		return remotesource.ProjectDetail{}, err
	}

	// A first join (including a clone with a shared binding) may fail on a
	// later required source. Keep downloads separate from existing state.
	cache := ws
	remote := filepath.Join(ws.StateDir, "cache", "remote")
	_, statErr := os.Lstat(remote)
	stageDownloads := len(detail.Sources) > 0 && (ref == nil || os.IsNotExist(statErr))
	if stageDownloads {
		if _, err := remotesource.OpenCacheForStatus(ws, nil); err != nil {
			return remotesource.ProjectDetail{}, NormalizeError(err)
		}
		cache, err = NewProjectStage(ws.WorkspaceDir)
		if err != nil {
			return remotesource.ProjectDetail{}, err
		}
		defer os.RemoveAll(cache.WorkspaceDir)
	}
	checked, err := w.checkProjectWithCache(ctx, client, detail, "/", ws, cache)
	if err != nil {
		return remotesource.ProjectDetail{}, err
	}
	if stageDownloads {
		if _, err := checkProjectBinding(ws.WorkspaceDir, detail.Reference()); err != nil {
			return remotesource.ProjectDetail{}, err
		}
		if _, err := remotesource.OpenCache(ws, client); err != nil {
			return remotesource.ProjectDetail{}, NormalizeError(err)
		}
	}
	if err := vfs.BindProject(ws, detail.Reference()); err != nil {
		return remotesource.ProjectDetail{}, NormalizeError(err)
	}
	if stageDownloads {
		// Reuse only new entries. The next authorized read can rebuild them.
		staged := filepath.Join(cache.StateDir, "cache", "remote")
		entries, _ := os.ReadDir(staged)
		for _, entry := range entries {
			dst := filepath.Join(remote, entry.Name())
			if _, err := os.Lstat(dst); os.IsNotExist(err) {
				_ = os.Rename(filepath.Join(staged, entry.Name()), dst)
			}
		}
	}
	return checked.detail, nil
}

func (w *LocalWorkspace) checkProjectWithCache(ctx context.Context, client *remotesource.Client, detail remotesource.ProjectDetail, scope string, ws, cache vfs.WorkspaceContext, view ...string) (*checkedProject, error) {
	if err := CheckProjectCoverage(detail); err != nil {
		return nil, err
	}
	mounts, err := w.localMounts()
	if err != nil {
		return nil, NormalizeError(err)
	}
	ref := detail.Reference()
	for i, m := range mounts {
		mounts[i].ProjectName = ref.Name
		if scope != "" && m.Kind == vfs.SourceKindLocal && projectMountInScope(m.MountPath, scope, view) {
			checkout := localCheckoutStatus(ctx, ws, m)
			mounts[i].LocalCheckout = &checkout
		}
	}
	mounts, err = composeProjectMounts(ws.RootBundleDir, ref.Name, mounts, detail.Sources)
	if err != nil {
		return nil, err
	}
	return materializeProject(ctx, cache, client, detail, mounts, scope, view...)
}

// StageProject checks the planned root, including any existing descriptors,
// but keeps downloads in a disposable workspace until initialization succeeds.
func StageProject(ctx context.Context, target, stage vfs.WorkspaceContext, client *remotesource.Client, detail remotesource.ProjectDetail) (remotesource.ProjectDetail, error) {
	var empty remotesource.ProjectDetail
	if err := CheckProjectCoverage(detail); err != nil {
		return empty, err
	}
	if _, err := remotesource.OpenCacheForStatus(target, nil); err != nil {
		return empty, NormalizeError(err)
	}
	var mounts []vfs.Mount
	if _, err := os.Lstat(target.RootBundleDir); err == nil {
		mounts, err = vfs.LoadWorkspaceMounts(target)
		if err != nil {
			return empty, NormalizeError(err)
		}
	} else if !os.IsNotExist(err) {
		return empty, err
	}
	mounts, err := composeProjectMounts(target.RootBundleDir, detail.Reference().Name, mounts, detail.Sources)
	if err != nil {
		return empty, err
	}
	for _, m := range mounts {
		if mountMatchesPath("/index", m.MountPath) || mountMatchesPath("/overview", m.MountPath) {
			return empty, errorf(ErrAmbiguousTarget, "An initial workspace document would hide mount %s.", m.MountPath)
		}
	}
	checked, err := materializeProject(ctx, stage, client, detail, mounts, "/")
	if err != nil {
		return empty, err
	}
	if _, err := checkProjectBinding(target.WorkspaceDir, detail.Reference()); err != nil {
		return empty, err
	}
	return checked.detail, nil
}

func materializeProject(ctx context.Context, ws vfs.WorkspaceContext, client *remotesource.Client, detail remotesource.ProjectDetail, mounts []vfs.Mount, scope string, view ...string) (*checkedProject, error) {
	ref := detail.Reference()
	var cache *remotesource.Cache
	var err error
	detail.Sources = make([]vfs.ProjectSource, 0, len(detail.Sources))
	visible := mounts[:0]
	for _, mount := range mounts {
		if mount.ProjectSource == nil {
			visible = append(visible, mount)
			continue
		}
		if scope != "" && projectMountInScope(mount.MountPath, scope, view) {
			if cache == nil {
				cache, err = remotesource.OpenCache(ws, client)
				if err != nil {
					return nil, NormalizeError(err)
				}
			}
			resolved, err := cache.ResolveProject(ctx, ref, remoteIntent(mount))
			if err != nil {
				err = NormalizeError(err)
				var app *AppError
				if !errors.As(err, &app) {
					return nil, err
				}
				// Source access may have changed since the catalog response.
				detail.Issues = append(detail.Issues, remotesource.ProjectIssue{Code: app.Code, Message: "Selected project source unavailable. Check access and revision.", Required: mount.ProjectSource.Required})
				if mount.ProjectSource.Required {
					return nil, CheckProjectCoverage(detail)
				}
				if view != nil || mountMatchesPath(mount.MountPath, scope) {
					return nil, NewError(app.Code, "Selected project source unavailable. Check access and revision.")
				}
				continue
			}
			mount.ProjectUpdated = resolved.Updated
			mount.SourcePath = resolved.SourcePath
			mount.SourceStatus = &resolved.Status
			mount = vfs.SelectOKF(mount, false)
		}
		detail.Sources = append(detail.Sources, *mount.ProjectSource)
		visible = append(visible, mount)
	}
	sort.Slice(visible, func(i, j int) bool { return visible[i].MountPath < visible[j].MountPath })
	return &checkedProject{detail: detail, mounts: visible, client: client}, nil
}

// Check the entire selection before downloading anything. Identical immutable
// sources appear once and a required selection always stays required.
func composeProjectMounts(root, name string, mounts []vfs.Mount, sources []vfs.ProjectSource) ([]vfs.Mount, error) {
nextSource:
	for _, source := range sources {
		normalized, err := vfs.ValidateMountPath(source.MountPath)
		if err != nil || normalized != source.MountPath || source.BundleLinkID == "" || source.KnowledgeBaseID == "" ||
			(source.Policy != "follow" && source.Policy != "pin") || (source.Relation != "uses" && source.Relation != "maintains") ||
			(source.Origin != "cloud" && source.Origin != "git" && source.Origin != "external") {
			return nil, NewError(ErrValidationFailed, "Invalid project source or mount path.")
		}
		mount := vfs.Mount{
			MountPath: source.MountPath, Source: source.SourceURI, Kind: vfs.SourceKindFactile,
			Revision: source.Revision, RevisionSet: true, ProjectName: name, ProjectSource: &source,
		}
		if err := remotesource.ValidateMountIntent(remoteIntent(mount)); err != nil {
			return nil, NormalizeError(err)
		}
		for index, other := range mounts {
			if other.MountPath == "/" {
				continue
			}
			if other.Source == source.SourceURI {
				if other.Revision != source.Revision {
					return nil, errorf(ErrAmbiguousSource, "Conflicting selections for %s: %s at %s and %s at %s (%s). Align the project or workspace versions.", source.SourceURI, other.MountPath, other.Revision, source.MountPath, source.Revision, source.Policy)
				}
				if other.ProjectSource != nil {
					other.ProjectSource.Required = other.ProjectSource.Required || source.Required
				} else {
					// Keep an identical descriptor's path and file intact.
					if err := ensureRootMountTargetAvailable(root, other.MountPath); err != nil {
						return nil, err
					}
					source.MountPath = other.MountPath
					mount.MountPath = other.MountPath
					mounts[index] = mount
				}
				continue nextSource
			}
			if mountIntersectsScope(other.MountPath, source.MountPath) {
				return nil, errorf(ErrAmbiguousTarget, "Project mount %s conflicts with %s. Resolve the overlapping selection before connecting.", source.MountPath, other.MountPath)
			}
		}
		if err := ensureRootMountTargetAvailable(root, mount.MountPath); err != nil {
			return nil, err
		}
		mounts = append(mounts, mount)
	}
	return mounts, nil
}

// CheckProposalTarget lets the CLI reject missing selectors before reading stdin.
func CheckProposalTarget(req remotesource.ProposalRequest) error {
	if strings.TrimSpace(req.BundleLinkID) == "" || strings.TrimSpace(req.ExpectedRevision) == "" || strings.TrimSpace(req.ExpectedChannel) == "" {
		return NewError(ErrRevisionRequired, "Run factile read <path> --json. Provide --link from concept.origin.bundle_link_id, --rev from concept.origin.revision and --channel from concept.origin.channel.")
	}
	return nil
}

func (w *LocalWorkspace) Propose(ctx context.Context, inputPath string, req remotesource.ProposalRequest) (remotesource.Proposal, error) {
	var empty remotesource.Proposal
	if w.opts.ReadOnly || w.opts.OKFBundle != "" {
		return empty, NewError(ErrSourceReadOnly, "Workspace is read-only.")
	}
	if err := CheckProposalTarget(req); err != nil {
		return empty, err
	}
	correction := req.Kind == "" || req.Kind == "correction"
	if strings.TrimSpace(req.Reason) == "" || strings.TrimSpace(req.Evidence) == "" || (correction && strings.TrimSpace(req.ProposedMarkdown) == "") {
		return empty, NewError(ErrValidationFailed, "A proposal requires a reason, evidence and proposed Markdown.")
	}
	normalized, err := vfs.NormalizePath(inputPath)
	if err != nil {
		return empty, NormalizeError(err)
	}
	op, err := w.forProject(ctx, normalized)
	if err != nil {
		return empty, err
	}
	if op.checked == nil {
		return empty, NewError(ErrInvalidWorkspace, "Run factile connect before proposing a change.")
	}
	target, err := vfs.Resolve(op.checked.mounts, normalized)
	if err != nil {
		return empty, NormalizeError(err)
	}
	src := target.Mount.ProjectSource
	if src == nil {
		return empty, NewError(ErrUnsupportedSource, "Select an approved project document. For local Git changes, use the repository review process.")
	}
	if src.BundleLinkID != req.BundleLinkID {
		return empty, &AppError{
			Code: ErrBundleLinkMismatch, Message: "The bundle link changed. Read the current document and confirm its destination before resubmitting.",
			Details: map[string]any{"expected_bundle_link_id": req.BundleLinkID, "current_bundle_link_id": src.BundleLinkID},
		}
	}
	if src.Channel() != req.ExpectedChannel {
		return empty, &AppError{
			Code: ErrChannelMismatch, Message: "The destination changed. Read the current document and confirm its channel before resubmitting.",
			Details: map[string]any{"expected_channel": req.ExpectedChannel, "current_channel": src.Channel()},
		}
	}
	if src.Revision != req.ExpectedRevision {
		return empty, &AppError{Code: ErrRevisionMismatch, Message: "The project source has changed. Read the current document and reconcile your proposal.", Details: map[string]any{"expected_revision": req.ExpectedRevision, "current_revision": src.Revision}}
	}
	if req.Kind != "" {
		project := op.checked.detail.Project
		if !project.AgentProposalsEnabled {
			return empty, NewError(ErrPermissionDenied, "Automatic contributions are disabled for this project.")
		}
		if src.Policy != "follow" || req.ProjectID != project.ID || src.SourceURI != req.SourceURI || src.Origin != req.ExpectedOrigin {
			return empty, NewError(ErrSourceReadOnly, "Check the project, following source and owner before submitting.")
		}
		if !slices.Contains([]string{"correction", "gap", "contradiction", "review"}, req.Kind) ||
			!slices.Contains([]string{"instruction", "decision", "discovery", "implementation", "incident"}, req.Trigger) ||
			strings.TrimSpace(req.Impact) == "" || strings.TrimSpace(req.Uncertainty) == "" || len(req.Related) > 9 ||
			(!correction && (req.Title != "" || req.Type != "" || req.ProposedMarkdown != "" || len(req.Related) != 0)) {
			return empty, NewError(ErrValidationFailed, "Check contribution kind, trigger, impact, uncertainty and changes.")
		}
		seen := map[string]bool{}
		check := func(target vfs.Target, title, typ string) error {
			if target.Mount.ProjectSource == nil || target.Mount.ProjectSource.BundleLinkID != src.BundleLinkID ||
				target.ConceptID == "" || seen[target.ConceptID] || (title == "") != (typ == "") ||
				(title != "" && target.Exists) || (title == "" && req.Kind != "gap" && (target.Kind != TargetConcept || !target.Exists)) {
				return NewError(ErrValidationFailed, "Choose distinct documents under one project link. Supply title and type only for new documents.")
			}
			for other := range seen {
				if strings.HasPrefix(target.ConceptID, other+"/") || strings.HasPrefix(other, target.ConceptID+"/") {
					return NewError(ErrValidationFailed, "A document cannot contain another proposed document.")
				}
			}
			seen[target.ConceptID] = true
			return nil
		}
		if err := check(target, req.Title, req.Type); err != nil {
			return empty, err
		}
		req.Related = slices.Clone(req.Related)
		for i, change := range req.Related {
			sibling, err := vfs.Resolve(op.checked.mounts, change.Path)
			if err != nil {
				return empty, NormalizeError(err)
			}
			if err := check(sibling, change.Title, change.Type); err != nil {
				return empty, err
			}
			if strings.TrimSpace(change.ProposedMarkdown) == "" {
				return empty, NewError(ErrValidationFailed, "A related change needs Markdown.")
			}
			req.Related[i].Path = "/" + sibling.ConceptID
		}
	} else if target.Kind != TargetConcept || !target.Exists {
		return empty, NewError(ErrConceptNotFound, "Select an existing project document.")
	}
	req.Path = "/" + target.ConceptID
	result, err := op.checked.client.Propose(ctx, req)
	if err == nil && result.Status == "handoff" && req.Kind != "" && result.GitCommit != src.GitCommit {
		return empty, NewError(ErrRevisionMismatch, "The handoff commit changed. Recheck the owning repository before preparing a review.")
	}
	return result, NormalizeError(err)
}
