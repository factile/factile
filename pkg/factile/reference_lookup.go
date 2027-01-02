package factile

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/factile/factile/internal/atomicfile"
	"github.com/factile/factile/pkg/cloudauth"
	"github.com/factile/factile/pkg/vfs"
)

type ReferenceTarget struct {
	Workspace *LocalWorkspace
	Path      string
	Section   string
	temporary string
}

func (t ReferenceTarget) Close() {
	if t.temporary != "" {
		os.RemoveAll(t.temporary)
	}
}

func registryDirectory() (string, error) {
	dir, err := cloudauth.DefaultConfigDir()
	return filepath.Join(dir, "workspaces"), err
}

// Keep one private, independently replaceable entry for each CLI workspace.
// Only the CLI opts into this discovery mechanism. Reader servers never use it.
func (w *LocalWorkspace) Remember() error {
	ws, err := w.resolvedWorkspace()
	if err != nil || ws.WorkspaceDir == "" {
		return err
	}
	dir, err := registryDirectory()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	name := filepath.Join(dir, fmt.Sprintf("%x.json", sha256.Sum256([]byte(ws.WorkspaceDir))))
	data, _ := json.Marshal(ws.WorkspaceDir)
	if existing, err := os.ReadFile(name); err == nil && bytes.Equal(existing, data) {
		return nil
	}
	return atomicfile.Write(name, data, 0600)
}

type bundleMatch struct {
	ws     *LocalWorkspace
	mounts []vfs.Mount
	mount  vfs.Mount
}

func matchesBundle(ref Reference, m vfs.Mount) bool {
	b := referenceBundle(m)
	if b == nil {
		return false
	}
	if ref.ID != "" {
		return ref.ID == b.ID
	}
	return ref.Bundle == b.Name || (m.Kind == vfs.SourceKindFactile && ref.Cloud != "" && m.Source == "factile://"+ref.Cloud && ref.Bundle == path.Base(ref.Cloud))
}

func (w *LocalWorkspace) referenceMatches(ctx context.Context, ref Reference) ([]bundleMatch, error) {
	op, err := w.forProject(ctx, "/")
	if err != nil {
		return nil, NormalizeError(err)
	}
	mounts, err := op.mounts()
	if err != nil {
		return nil, NormalizeError(err)
	}
	mounts = w.cachedLinkMounts(mounts)
	partial := op.checked != nil && len(op.checked.detail.Issues) > 0
	var result []bundleMatch
	for _, m := range mounts {
		if !matchesBundle(ref, m) {
			continue
		}
		// A Cloud locator in a connected project cannot fall back to
		// a similarly named checkout or a different publisher.
		if op.checked != nil && ref.Cloud != "" && m.Source != "factile://"+ref.Cloud {
			continue
		}
		// With a missing selection a Git hint must identify the checkout.
		if partial && ref.Git != "" {
			if git, _ := referenceLocation(ctx, m); git != ref.Git {
				continue
			}
		}
		if partial && m.ProjectSource == nil && ref.ID == "" && ref.Git == "" && ref.Cloud == "" {
			return nil, NewError(ErrAmbiguousTarget, "Some project sources are unavailable. Use a direct local path or a reference with a source or bundle ID.")
		}
		result = append(result, bundleMatch{w, mounts, m})
	}
	return result, nil
}

func registeredMatches(ctx context.Context, ref Reference) []bundleMatch {
	dir, err := registryDirectory()
	if err != nil {
		return nil
	}
	files, _ := os.ReadDir(dir)
	var matches []bundleMatch
	seen := map[string]bool{}
	for _, f := range files {
		if !f.Type().IsRegular() || !strings.HasSuffix(f.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, f.Name()))
		var workspace string
		if err != nil || json.Unmarshal(data, &workspace) != nil || !filepath.IsAbs(workspace) {
			continue
		}
		ws := NewWorkspace(WorkspaceOptions{Workspace: workspace, ReadOnly: true})
		candidates, _ := ws.referenceMatches(ctx, ref)
		for _, candidate := range candidates {
			key := candidate.mount.SourcePath
			if !seen[key] {
				seen[key] = true
				matches = append(matches, candidate)
			}
		}
	}
	return matches
}

// An explicit source distinguishes legacy bundles named alike. A known
// conflicting source must not shadow a matching registered checkout.
func preferReferenceSource(ctx context.Context, ref Reference, matches []bundleMatch) []bundleMatch {
	if ref.Git == "" && ref.Cloud == "" {
		return matches
	}
	var preferred, other []bundleMatch
	for _, match := range matches {
		git, cloud := referenceLocation(ctx, match.mount)
		if (git != "" && git == ref.Git) || (cloud != "" && cloud == ref.Cloud) {
			preferred = append(preferred, match)
		} else if ref.ID != "" || ((git == "" || ref.Git == "") && (cloud == "" || ref.Cloud == "")) {
			other = append(other, match)
		}
	}
	if len(preferred) > 0 {
		return preferred
	}
	return other
}

func (w *LocalWorkspace) ResolveReference(ctx context.Context, raw string, registry bool) (ReferenceTarget, error) {
	ref, err := ParseReference(raw)
	if err != nil {
		return ReferenceTarget{}, err
	}
	matches, err := w.referenceMatches(ctx, ref)
	if err != nil && !(registry && ErrorCode(err) == ErrNoActiveWorkspace) {
		return ReferenceTarget{}, err
	}
	matches = preferReferenceSource(ctx, ref, matches)
	if len(matches) == 0 && registry {
		// A connected checkout must not pick up a removed selection from a
		// different workspace remembered on this machine.
		if ws, err := w.resolvedWorkspace(); err == nil && ws.WorkspaceDir != "" {
			binding, err := vfs.LoadProject(ws.WorkspaceDir)
			if err != nil {
				return ReferenceTarget{}, NormalizeError(err)
			}
			registry = binding == nil
		}
		if registry {
			matches = preferReferenceSource(ctx, ref, registeredMatches(ctx, ref))
		}
	}
	if len(matches) == 0 {
		message := "Bundle not found. Select a matching checkout with --workspace or run factile status there."
		if ref.Git != "" {
			message += " Git source: " + ref.Git
		}
		if ref.Cloud != "" {
			message += " Cloud source: factile://" + ref.Cloud
		}
		return ReferenceTarget{}, NewError(ErrMountNotFound, message)
	}
	if len(matches) > 1 {
		return ReferenceTarget{}, NewError(ErrAmbiguousTarget, "Several bundles match this reference. Select a checkout with --workspace, use Copy link with source, or include a bundle ID.")
	}
	match := matches[0]
	m := match.mount
	target := ReferenceTarget{Workspace: match.ws, Path: path.Join(m.MountPath, ref.Path), Section: ref.Section}
	if ref.Revision != "" || ref.Ref != "" {
		if m.Kind == vfs.SourceKindLocal {
			dir, sha, err := gitReferenceSnapshot(ctx, m.SourcePath, ref)
			if err != nil {
				return ReferenceTarget{}, err
			}
			target.temporary = dir
			m.SourcePath = dir
			m.SourceStatus = &vfs.SourceStatus{SelectedRevision: sha}
			if !matchesBundle(ref, m) {
				target.Close()
				return ReferenceTarget{}, NewError(ErrRevisionNotAvailable, "The bundle identity differs at this revision.")
			}
			m = vfs.SelectOKF(m, false)
		} else if m.SourceStatus == nil || (ref.Revision != "" && m.SourceStatus.SelectedRevision != ref.Revision) ||
			(ref.Ref != "" && m.SourceStatus.IntentRef != ref.Ref) {
			return ReferenceTarget{}, NewError(ErrRevisionNotAvailable, "The requested source version is not cached.")
		}
	}
	// Use the selected materialization throughout the read, even for floating mounts.
	if isRemoteManagedMount(m.Kind) || target.temporary != "" {
		opts := match.ws.opts
		opts.ReadOnly = true
		target.Workspace = NewWorkspace(opts)
		target.Workspace.session = match.ws.session
		target.Workspace.projectPin = m.ProjectSource
		for i, other := range match.mounts {
			if other.MountPath == m.MountPath {
				match.mounts[i] = m
			}
			// A reference may outlive this request. Never retain a materialized
			// project mount as an unchecked reference to private content.
			if m.ProjectSource == nil && other.ProjectSource == nil {
				target.Workspace.referenceMounts = append(target.Workspace.referenceMounts, match.mounts[i])
			}
		}
	}
	t, err := vfs.Resolve(match.mounts, target.Path)
	if err != nil {
		target.Close()
		return ReferenceTarget{}, NormalizeError(err)
	}
	if target.Path != "/" && (!t.Exists || t.Mount.MountPath != m.MountPath) {
		target.Close()
		return ReferenceTarget{}, NewError(ErrConceptNotFound, "The requested path is not in this bundle.")
	}
	target.Path = t.Path
	return target, nil
}
