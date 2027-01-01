package factile

import (
	"context"
	"errors"
	"strings"

	"github.com/factile/factile/pkg/gitsource"
	"github.com/factile/factile/pkg/remotesource"
	"github.com/factile/factile/pkg/vfs"
)

func (w *LocalWorkspace) mountsForTarget(ctx context.Context, normalized string) ([]vfs.Mount, error) {
	mounts, err := w.mountsAt(ctx, normalized)
	if err != nil {
		return nil, NormalizeError(err)
	}
	selected := -1
	for index := range mounts {
		if mountMatchesPath(mounts[index].MountPath, normalized) &&
			(selected < 0 || len(mounts[index].MountPath) > len(mounts[selected].MountPath)) {
			selected = index
		}
	}
	if selected < 0 || !isRemoteManagedMount(mounts[selected].Kind) {
		return mounts, nil
	}
	return w.hydrateMountIndexes(ctx, mounts, []int{selected})
}

func isRemoteManagedMount(kind string) bool {
	return kind == vfs.SourceKindGit || kind == vfs.SourceKindFactile
}

func (w *LocalWorkspace) mountsForScope(ctx context.Context, normalized string) ([]vfs.Mount, error) {
	mounts, err := w.mountsAt(ctx, normalized)
	if err != nil {
		return nil, NormalizeError(err)
	}
	var indexes []int
	for index, mount := range mounts {
		if !isRemoteManagedMount(mount.Kind) {
			continue
		}
		if normalized == "/" || mountMatchesPath(mount.MountPath, normalized) || strings.HasPrefix(mount.MountPath, normalized+"/") {
			indexes = append(indexes, index)
		}
	}
	return w.hydrateMountIndexes(ctx, mounts, indexes)
}

func (w *LocalWorkspace) mountsForValidationScope(ctx context.Context, normalized string) ([]vfs.Mount, []ValidationIssue, map[string]bool, error) {
	mounts, err := w.mountsAt(ctx, normalized)
	if err != nil {
		return nil, nil, nil, NormalizeError(err)
	}
	invalid := map[string]bool{}
	var issues []ValidationIssue
	var gitIndexes []int
	var remoteIndexes []int
	for index, mount := range mounts {
		if mount.ProjectSource != nil || !isRemoteManagedMount(mount.Kind) || !mountIntersectsScope(mount.MountPath, normalized) {
			continue
		}
		if mount.Kind == vfs.SourceKindGit {
			if err := gitsource.ValidateMountIntent(gitIntent(mount)); err != nil {
				invalid[mount.MountPath] = true
				issues = append(issues, invalidGitMountIssue(mount.MountPath))
				continue
			}
			gitIndexes = append(gitIndexes, index)
			continue
		}
		if err := remotesource.ValidateMountIntent(remoteIntent(mount)); err != nil {
			invalid[mount.MountPath] = true
			issues = append(issues, invalidRemoteMountIssue(mount.MountPath, err))
			continue
		}
		remoteIndexes = append(remoteIndexes, index)
	}
	if len(gitIndexes) == 0 && len(remoteIndexes) == 0 {
		return mounts, issues, invalid, nil
	}
	workspace, err := w.resolvedWorkspace()
	if err != nil {
		return nil, nil, nil, NormalizeError(err)
	}
	if len(gitIndexes) > 0 {
		cache, err := gitsource.OpenCache(workspace, gitsource.NewRunner())
		if err != nil {
			normalizedErr := normalizeGitSourceError(err)
			if ErrorCode(normalizedErr) != ErrValidationFailed {
				return nil, nil, nil, normalizedErr
			}
			for _, index := range gitIndexes {
				mountPath := mounts[index].MountPath
				invalid[mountPath] = true
				issues = append(issues, invalidGitMountIssue(mountPath))
			}
		} else {
			for _, index := range gitIndexes {
				mount := mounts[index]
				resolution, err := cache.Resolve(ctx, gitIntent(mount))
				if err != nil {
					normalizedErr := normalizeGitSourceError(err)
					if ErrorCode(normalizedErr) == ErrValidationFailed {
						invalid[mount.MountPath] = true
						issue := invalidGitMountIssue(mount.MountPath)
						var appErr *AppError
						if errors.As(normalizedErr, &appErr) {
							issue.Message = appErr.Message
							issue.Details = appErr.Details
						}
						issues = append(issues, issue)
						continue
					}
					return nil, nil, nil, normalizedErr
				}
				mount.SourcePath = resolution.SourcePath
				mount.SourceStatus = &resolution.Status
				mounts[index] = vfs.SelectOKF(mount, false)
			}
		}
	}
	if len(remoteIndexes) > 0 {
		client, err := w.remoteClient()
		if err != nil {
			return nil, nil, nil, err
		}
		cache, err := remotesource.OpenCache(workspace, client)
		if err != nil {
			return nil, nil, nil, NormalizeError(err)
		}
		for _, index := range remoteIndexes {
			mount := mounts[index]
			resolution, err := cache.Resolve(ctx, remoteIntent(mount))
			if err != nil {
				normalizedErr := NormalizeError(err)
				code := ErrorCode(normalizedErr)
				if code == ErrValidationFailed || code == ErrInvalidSourceURI || code == ErrInvalidSourceSelector || code == ErrSourceReadOnly {
					invalid[mount.MountPath] = true
					issues = append(issues, invalidRemoteMountIssue(mount.MountPath, normalizedErr))
					continue
				}
				return nil, nil, nil, normalizedErr
			}
			mount.SourcePath = resolution.SourcePath
			mount.SourceStatus = &resolution.Status
			mounts[index] = vfs.SelectOKF(mount, false)
		}
	}
	return mounts, issues, invalid, nil
}

func mountIntersectsScope(mountPath string, normalized string) bool {
	return normalized == "/" || mountMatchesPath(mountPath, normalized) || strings.HasPrefix(mountPath, normalized+"/")
}

func invalidGitMountIssue(mountPath string) ValidationIssue {
	return ValidationIssue{
		Severity: "error",
		Code:     ErrValidationFailed,
		Message:  "Git mount configuration is invalid",
		Path:     mountPath,
	}
}

func (w *LocalWorkspace) hydrateMountIndexes(ctx context.Context, mounts []vfs.Mount, indexes []int) ([]vfs.Mount, error) {
	if len(indexes) == 0 || w.referenceMounts != nil {
		return mounts, nil
	}
	workspace, err := w.resolvedWorkspace()
	if err != nil {
		return nil, NormalizeError(err)
	}
	var gitCache *gitsource.Cache
	var remoteCache *remotesource.Cache
	for _, index := range indexes {
		mount := mounts[index]
		if mount.ProjectSource != nil {
			continue
		}
		switch mount.Kind {
		case vfs.SourceKindGit:
			if gitCache == nil {
				gitCache, err = gitsource.OpenCache(workspace, gitsource.NewRunner())
				if err != nil {
					return nil, NormalizeError(err)
				}
			}
			resolution, err := gitCache.Resolve(ctx, gitIntent(mount))
			if err != nil {
				return nil, normalizeGitSourceError(err)
			}
			mount.SourcePath = resolution.SourcePath
			mount.SourceStatus = &resolution.Status
			mounts[index] = vfs.SelectOKF(mount, false)
		case vfs.SourceKindFactile:
			if remoteCache == nil {
				client, clientErr := w.remoteClient()
				if clientErr != nil {
					return nil, clientErr
				}
				remoteCache, err = remotesource.OpenCache(workspace, client)
				if err != nil {
					return nil, NormalizeError(err)
				}
			}
			resolution, err := remoteCache.Resolve(ctx, remoteIntent(mount))
			if err != nil {
				return nil, NormalizeError(err)
			}
			mount.SourcePath = resolution.SourcePath
			mount.SourceStatus = &resolution.Status
			mounts[index] = vfs.SelectOKF(mount, false)
		}
	}
	return mounts, nil
}

// cachedLinkMounts also resolves links into cached Git and Factile bundles outside a scan's scope.
func (w *LocalWorkspace) cachedLinkMounts(mounts []vfs.Mount) []vfs.Mount {
	var gitCache *gitsource.Cache
	var remoteCache *remotesource.Cache
	copied := false
	for index, mount := range mounts {
		if mount.ProjectSource != nil || !isRemoteManagedMount(mount.Kind) || mount.SourcePath != "" {
			continue
		}
		if mount.Kind == vfs.SourceKindGit {
			if gitCache == nil {
				workspace, err := w.resolvedWorkspace()
				if err != nil {
					return mounts
				}
				gitCache, err = gitsource.OpenCacheForStatus(workspace, gitsource.NewRunner())
				if err != nil {
					continue
				}
			}
			resolution, err := gitCache.CachedResolution(gitIntent(mount))
			if err == nil && resolution.SourcePath != "" {
				if !copied {
					mounts = append([]vfs.Mount(nil), mounts...)
					copied = true
				}
				mount.SourcePath = resolution.SourcePath
				mount.SourceStatus = &resolution.Status
				mounts[index] = vfs.SelectOKF(mount, false)
			}
			continue
		}
		if remoteCache == nil {
			workspace, err := w.resolvedWorkspace()
			if err != nil {
				return mounts
			}
			remoteCache, err = remotesource.OpenCacheForStatus(workspace, nil)
			if err != nil {
				continue
			}
		}
		resolution, err := remoteCache.CachedResolution(remoteIntent(mount))
		if err == nil && resolution.SourcePath != "" {
			if !copied {
				mounts = append([]vfs.Mount(nil), mounts...)
				copied = true
			}
			mount.SourcePath = resolution.SourcePath
			mount.SourceStatus = &resolution.Status
			mounts[index] = vfs.SelectOKF(mount, false)
		}
	}
	return mounts
}

func normalizeGitSourceError(err error) error {
	var selection *gitsource.SelectionError
	if errors.As(err, &selection) {
		return &AppError{Code: ErrValidationFailed, Message: selection.Error(), Details: map[string]any{"reason": selection.Reason}}
	}
	switch {
	case errors.Is(err, gitsource.ErrGitAuthentication):
		return &AppError{
			Code:    ErrRemoteSourceUnavailable,
			Message: "Git authentication failed. Factile cannot prompt for credentials. Configure a Git credential helper for HTTPS or use an SSH URL with an authorized key. Retry the mount command, or run factile refresh <mount-path> for an existing mount.",
			Details: map[string]any{"reason": "authentication_failed"},
		}
	case errors.Is(err, gitsource.ErrGitSourceLocked):
		return NewError(ErrSourceReadOnly, "Git sources are always read-only.")
	case errors.Is(err, gitsource.ErrInvalidIntent):
		return NewError(ErrValidationFailed, "Git source selector is invalid.")
	case errors.Is(err, gitsource.ErrInvalidCache), errors.Is(err, gitsource.ErrSnapshotSymlink):
		return NewError(ErrValidationFailed, "Git source configuration is invalid")
	case errors.Is(err, gitsource.ErrGitUnavailable), errors.Is(err, gitsource.ErrGitTimeout), errors.Is(err, gitsource.ErrGitCommand):
		return NewError(ErrRemoteSourceUnavailable, "Git source is unavailable and no cached snapshot exists.")
	case errors.Is(err, gitsource.ErrRemoteSourceUnavailable):
		return NewError(ErrRemoteSourceUnavailable, "Git source is unavailable and no cached snapshot exists.")
	case errors.Is(err, gitsource.ErrRevisionNotAvailable):
		return NewError(ErrRevisionNotAvailable, "Requested Git ref or revision is not available.")
	default:
		return NormalizeError(err)
	}
}

func (w *LocalWorkspace) resolveMountSource(ctx context.Context, workspace vfs.WorkspaceContext, source, mountPath, kind, localBase string, opts MountOptions) (string, error) {
	if kind == vfs.SourceKindLocal {
		return resolveMountSourcePath(source, localBase)
	}
	if kind == vfs.SourceKindFactile {
		intent := remotesource.Intent{
			MountPath:   mountPath,
			Source:      source,
			Version:     opts.Version,
			Ref:         opts.Ref,
			Revision:    opts.Revision,
			VersionSet:  opts.VersionSet,
			RefSet:      opts.RefSet,
			RevisionSet: opts.RevisionSet,
			Writable:    opts.Writable,
		}
		if err := remotesource.ValidateMountIntent(intent); err != nil {
			return "", NormalizeError(err)
		}
		client, err := w.remoteClient()
		if err != nil {
			return "", err
		}
		cache, err := remotesource.OpenCache(workspace, client)
		if err != nil {
			return "", NormalizeError(err)
		}
		if _, err := cache.Refresh(ctx, intent); err != nil {
			return "", NormalizeError(err)
		}
		resolution, err := cache.Resolve(ctx, intent)
		if err != nil {
			return "", NormalizeError(err)
		}
		return resolution.SourcePath, nil
	}
	intent := gitsource.Intent{
		MountPath:   mountPath,
		Source:      source,
		Version:     opts.Version,
		Ref:         opts.Ref,
		Revision:    opts.Revision,
		VersionSet:  opts.VersionSet,
		RefSet:      opts.RefSet,
		RevisionSet: opts.RevisionSet,
		Writable:    opts.Writable,
	}
	if err := gitsource.ValidateMountIntent(intent); err != nil {
		return "", normalizeGitSourceError(err)
	}
	cache, err := gitsource.OpenCache(workspace, gitsource.NewRunner())
	if err != nil {
		return "", NormalizeError(err)
	}
	refreshed, err := cache.Refresh(ctx, intent)
	if err != nil {
		return "", normalizeGitSourceError(err)
	}
	if refreshed.Status.LastErrorCode == ErrValidationFailed {
		if refreshed.Status.LastErrorReason == "" {
			return "", normalizeGitSourceError(gitsource.ErrInvalidCache)
		}
		return "", normalizeGitSourceError(&gitsource.SelectionError{Reason: refreshed.Status.LastErrorReason})
	}
	resolution, err := cache.Resolve(ctx, intent)
	if err != nil {
		return "", normalizeGitSourceError(err)
	}
	return resolution.SourcePath, nil
}

func (w *LocalWorkspace) gitSourceStatus(mount vfs.Mount) (vfs.SourceStatus, error) {
	workspace, err := w.resolvedWorkspace()
	if err != nil {
		return vfs.SourceStatus{}, err
	}
	cache, err := gitsource.OpenCacheForStatus(workspace, gitsource.NewRunner())
	if err != nil {
		return vfs.SourceStatus{}, err
	}
	return cache.Status(gitIntent(mount))
}

func gitIntent(mount vfs.Mount) gitsource.Intent {
	return gitsource.Intent{
		MountPath:   mount.MountPath,
		Source:      mount.Source,
		Version:     mount.Version,
		Ref:         mount.Ref,
		Revision:    mount.Revision,
		VersionSet:  mount.VersionSet,
		RefSet:      mount.RefSet,
		RevisionSet: mount.RevisionSet,
		Writable:    mount.Writable,
	}
}

func invalidGitStatus(mount vfs.Mount) vfs.SourceStatus {
	mode := gitsource.SelectorHead
	if mount.RefSet || mount.Ref != "" {
		mode = gitsource.SelectorRef
	} else if mount.RevisionSet || mount.Revision != "" {
		mode = gitsource.SelectorRevision
	}
	return vfs.SourceStatus{
		MountPath:      mount.MountPath,
		Source:         safeGitSource(mount.Source),
		Kind:           vfs.SourceKindGit,
		SelectorMode:   mode,
		IntentRef:      mount.Ref,
		IntentRevision: mount.Revision,
		LastErrorCode:  ErrValidationFailed,
	}
}

func safeGitSource(source string) string {
	if err := gitsource.ValidateSource(source); err != nil {
		return "[redacted]"
	}
	return source
}
