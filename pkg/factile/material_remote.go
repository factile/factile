package factile

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/factile/factile/internal/atomicfile"
	"github.com/factile/factile/pkg/remotesource"
	"github.com/factile/factile/pkg/vfs"
)

type materialTarget struct {
	client *remotesource.Client
	mount  vfs.Mount
	paths  []string
}

func hiddenMaterial() error {
	return NewError(ErrSourceNotFound, "Source not found.")
}

// A standalone invocation can ask the server for the owner by ID. Inside a
// hosted selection, bind the operation to one visible source before sending it.
func (w *LocalWorkspace) materialTarget(ctx context.Context, source, view string) (materialTarget, error) {
	return w.materialTargetAt(ctx, source, view, "")
}

func (w *LocalWorkspace) materialTargetAt(ctx context.Context, source, view, mountPath string) (materialTarget, error) {
	var target materialTarget
	if w.opts.OKFBundle != "" {
		return target, hiddenMaterial()
	}
	if view != "" {
		if strings.TrimSpace(view) == "" {
			return target, hiddenMaterial()
		}
		_, paths, err := w.selectedViewPaths("/", view)
		if err != nil {
			return target, err
		}
		if len(paths) == 0 {
			return target, hiddenMaterial()
		}
		target.paths = paths
	}

	// A reader session observes changes through the normal project snapshot
	// check. A single CLI operation needs only the current project selection.
	scope := ""
	if w.session != nil {
		scope = "/"
	}
	op, err := w.forProject(ctx, scope)
	standalone := ErrorCode(NormalizeError(err)) == ErrNoActiveWorkspace && w.opts.Workspace == "" && w.projectPin == nil
	if standalone && w.session != nil {
		return target, hiddenMaterial()
	}
	if err != nil && !standalone {
		return target, err
	}
	if !standalone {
		var mounts []vfs.Mount
		if op.checked != nil {
			mounts = op.checked.mounts
		} else {
			mounts, err = op.localMounts()
			if err != nil {
				return target, NormalizeError(err)
			}
		}
		scoped := w.session != nil || op.checked != nil || w.referenceMounts != nil || view != ""
		for _, m := range mounts {
			if m.Kind != vfs.SourceKindFactile {
				continue
			}
			scoped = true
			if source != "" && m.Source != source || mountPath != "" && m.MountPath != mountPath || w.projectPin != nil && m.MountPath != w.projectPin.MountPath {
				continue
			}
			if view != "" && !slices.ContainsFunc(target.paths, func(p string) bool { return mountIntersectsScope(m.MountPath, p) }) {
				continue
			}
			if target.mount.Source != "" {
				return target, NewError(ErrAmbiguousSource, "Select one hosted source with --source or narrow the view.")
			}
			// A reference workspace freezes even a floating mount at the
			// snapshot used to resolve the reference.
			if w.referenceMounts != nil && m.Revision == "" {
				if m.SourceStatus == nil || m.SourceStatus.SelectedRevision == "" {
					return target, hiddenMaterial()
				}
				m.Ref, m.Revision = "", m.SourceStatus.SelectedRevision
			}
			target.mount = m
		}
		if scoped && target.mount.Source == "" {
			return target, hiddenMaterial()
		}
		if op.checked != nil {
			target.client = op.checked.client
			return target, nil
		}
	}
	client, err := w.remoteClient()
	if err != nil {
		return target, err
	}
	target.client, err = client.MaterialSession(ctx)
	return target, NormalizeError(err)
}

func (w *LocalWorkspace) captureClient(ctx context.Context, source, channel string) (*remotesource.Client, error) {
	if w.opts.ReadOnly || w.opts.OKFBundle != "" || w.referenceMounts != nil || w.projectPin != nil {
		return nil, NewError(ErrSourceReadOnly, "This workspace is read-only.")
	}
	target, err := w.materialTarget(ctx, source, "")
	if err != nil {
		return nil, err
	}
	m := target.mount
	if m.ProjectSource != nil {
		if m.ProjectSource.Policy != "follow" || channel != m.ProjectSource.Ref {
			return nil, NewError(ErrSourceReadOnly, "Capture requires the selected project channel.")
		}
	} else if m.Revision != "" || m.Ref != "" && m.Ref != channel {
		return nil, NewError(ErrSourceReadOnly, "Capture cannot change a pinned source or another channel.")
	}
	return target.client, nil
}

func (w *LocalWorkspace) StageMaterial(ctx context.Context, req remotesource.MaterialStage, key string) (remotesource.MaterialReceipt, error) {
	client, err := w.captureClient(ctx, req.SourceURI, req.Channel)
	if err != nil {
		return remotesource.MaterialReceipt{}, err
	}
	out, err := client.StageMaterial(ctx, req, key)
	return out, NormalizeError(err)
}

func (w *LocalWorkspace) AcceptMaterial(ctx context.Context, req remotesource.MaterialAcceptance, key string) (remotesource.MaterialLocator, error) {
	client, err := w.captureClient(ctx, req.SourceURI, req.Channel)
	if err != nil {
		return remotesource.MaterialLocator{}, err
	}
	out, err := client.AcceptMaterial(ctx, req, key)
	return out, NormalizeError(err)
}

// Never replace an immutable workspace selection with the caller's selector.
func (t materialTarget) selectRecord(ctx context.Context, req *remotesource.MaterialLookup) error {
	if req.Ref != "" && req.Revision != "" {
		return NewError(ErrInvalidSourceSelector, "Choose either a ref or a revision.")
	}
	if t.mount.Source == "" {
		return nil
	}
	req.SourceURI = t.mount.Source
	if t.mount.Revision == "" {
		// Keep the mount's channel separate from an explicit request for its head.
		if t.mount.Ref == "@default" {
			return NewError(ErrInvalidSourceSelector, "Omit the mount ref to follow the default channel.")
		}
		req.SessionChannel = t.mount.Ref
		if req.SessionChannel == "" {
			req.SessionChannel = "@default"
		}
		return nil
	}
	conflict := req.Ref != "" || req.Revision != "" && req.Revision != t.mount.Revision
	req.Ref, req.Revision = "", t.mount.Revision
	if conflict {
		// Check the pin first so a selector cannot distinguish a hidden ID.
		if _, err := t.lookup(ctx, *req); err != nil {
			return err
		}
		return NewError(ErrRevisionNotAvailable, "The selector is outside the selected snapshot.")
	}
	return nil
}

func (t materialTarget) lookup(ctx context.Context, req remotesource.MaterialLookup) (remotesource.MaterialLocator, error) {
	locator, err := t.client.LookupMaterial(ctx, req)
	if err != nil {
		err = NormalizeError(err)
		if t.mount.Revision != "" && ErrorCode(err) == ErrRevisionNotAvailable {
			return remotesource.MaterialLocator{}, hiddenMaterial()
		}
		return remotesource.MaterialLocator{}, err
	}
	workspacePath := strings.TrimSuffix(t.mount.MountPath, "/") + locator.Path
	if len(t.paths) > 0 && !slices.ContainsFunc(t.paths, func(p string) bool { return mountMatchesPath(p, workspacePath) }) {
		return remotesource.MaterialLocator{}, hiddenMaterial()
	}
	return locator, nil
}

func (w *LocalWorkspace) LookupMaterial(ctx context.Context, req remotesource.MaterialLookup, view string) (remotesource.MaterialLocator, error) {
	target, err := w.materialTarget(ctx, req.SourceURI, view)
	if err == nil {
		err = target.selectRecord(ctx, &req)
	}
	if err != nil {
		return remotesource.MaterialLocator{}, err
	}
	return target.lookup(ctx, req)
}

// FetchMaterial returns only a complete, authenticated transfer. It never caches originals.
func (w *LocalWorkspace) FetchMaterial(ctx context.Context, req remotesource.MaterialFetch, view string) ([]byte, error) {
	target, err := w.materialTarget(ctx, req.SourceURI, view)
	if err == nil {
		err = target.selectRecord(ctx, &req.MaterialLookup)
	}
	if err != nil {
		return nil, err
	}
	if view != "" || target.mount.Revision != "" {
		locator, err := target.lookup(ctx, req.MaterialLookup)
		if err != nil {
			return nil, err
		}
		if locator.MaterialVersion != req.MaterialVersion {
			return nil, NewError("material_unavailable", "The file is unavailable at the selected revision.")
		}
		// Bind the file request to the same visible record even if the ref moves.
		req.Ref, req.Revision = "", locator.Revision
	} else if req.SessionChannel != "" {
		// Require channel support before requesting bytes. A scoped missing
		// record can still have an authorized historical file after removal.
		if _, err := target.lookup(ctx, req.MaterialLookup); err != nil && ErrorCode(err) != ErrSourceNotFound {
			return nil, err
		}
	}
	content, err := target.client.FetchMaterial(ctx, req)
	return content, NormalizeError(err)
}

// MaterialSource identifies the hosted snapshot behind a mounted record.
type MaterialSource struct {
	SourceURI string `json:"source_uri"`
	Revision  string `json:"revision"`
	Path      string `json:"path"`
}

func (c Concept) MaterialSource() *MaterialSource {
	id, _ := c.Frontmatter["material_id"].(string)
	if c.Frontmatter["type"] != "Material" || strings.TrimSpace(id) == "" || c.origin["kind"] != vfs.SourceKindFactile ||
		c.origin["revision"] == "" || c.origin["source_uri"] == "" {
		return nil
	}
	return &MaterialSource{SourceURI: c.origin["source_uri"], Revision: c.origin["revision"], Path: "/" + c.ConceptID}
}

type MaterialFileInput struct {
	Path            string `json:"path"`
	View            string `json:"view,omitempty"`
	SourceRevision  string `json:"source_revision"`
	RecordRevision  string `json:"record_revision"`
	MaterialID      string `json:"material_id"`
	MaterialVersion string `json:"material_version"`
	File            string `json:"file"`
}

// FetchRecordFile derives authority from the current mount, never from a
// browser selector or a source claimed in frontmatter. The local revision is
// a content digest. Server locators use their own record revisions.
func (w *LocalWorkspace) FetchRecordFile(ctx context.Context, input MaterialFileInput) ([]byte, error) {
	result, err := w.Read(ctx, input.Path, ReadOptions{})
	if err != nil {
		return nil, err
	}
	c := result.Concept
	source := c.MaterialSource()
	if source == nil || c.Path != input.Path || c.Revision != input.RecordRevision ||
		source.Revision != input.SourceRevision || c.Frontmatter["material_id"] != input.MaterialID ||
		c.Frontmatter["material_version"] != input.MaterialVersion {
		return nil, hiddenMaterial()
	}
	req := remotesource.MaterialFetch{
		MaterialLookup:  remotesource.MaterialLookup{SourceURI: source.SourceURI, Revision: source.Revision, MaterialID: input.MaterialID},
		MaterialVersion: input.MaterialVersion, File: input.File,
	}
	if err := req.Validate(); err != nil {
		return nil, hiddenMaterial()
	}
	target, err := w.materialTargetAt(ctx, source.SourceURI, input.View, c.origin["bundle_path"])
	if err != nil {
		return nil, err
	}
	if target.mount.Source != source.SourceURI || target.mount.MountPath != c.origin["bundle_path"] {
		return nil, hiddenMaterial()
	}
	if err := target.selectRecord(ctx, &req.MaterialLookup); err != nil {
		return nil, err
	}
	locator, err := target.lookup(ctx, req.MaterialLookup)
	if err != nil {
		return nil, err
	}
	if locator.Path != source.Path || locator.MaterialVersion != input.MaterialVersion {
		return nil, hiddenMaterial()
	}
	content, err := target.client.FetchMaterial(ctx, req)
	return content, NormalizeError(err)
}

// SaveMaterial publishes a private sibling file with a no-replace link. A
// transfer, write or close failure leaves no partial file at the destination.
func (w *LocalWorkspace) SaveMaterial(ctx context.Context, req remotesource.MaterialFetch, view, output string) (int, error) {
	dir, err := filepath.Abs(filepath.Dir(output))
	if err == nil {
		dir, err = filepath.EvalSymlinks(dir)
	}
	if err != nil || output == "" || output == "-" || filepath.Base(output) == "." || filepath.Base(output) == ".." || os.IsPathSeparator(output[len(output)-1]) {
		return 0, NewError(ErrInvalidPath, "Choose a new file in an existing directory.")
	}
	if err := w.checkMaterialDirectory(dir); err != nil {
		return 0, err
	}
	dest := filepath.Join(dir, filepath.Base(output))
	if _, err := os.Lstat(dest); !os.IsNotExist(err) {
		return 0, NewError(ErrPathAlreadyExists, "Choose an unused output filename.")
	}
	content, err := w.FetchMaterial(ctx, req, view)
	if err != nil {
		return 0, err
	}
	if ctx.Err() != nil {
		return 0, NewError(ErrRemoteSourceUnavailable, "Transfer canceled.")
	}
	created, err := atomicfile.Create(dest, content, 0o600)
	if err != nil {
		return 0, NewError(ErrPartialFailure, "Cannot save the complete file. Choose a directory that supports hard links.")
	}
	if !created {
		return 0, NewError(ErrPathAlreadyExists, "Choose an unused output filename.")
	}
	return len(content), nil
}

func (w *LocalWorkspace) checkMaterialDirectory(dir string) error {
	denied := NewError(ErrSourceReadOnly, "Save the original outside Factile state and read-only mounts.")
	for p := dir; p != filepath.Dir(p); p = filepath.Dir(p) {
		if strings.EqualFold(filepath.Base(p), ".factile") || strings.EqualFold(filepath.Base(p), ".git") {
			return denied
		}
	}
	mounts, err := w.localMounts()
	if err != nil && ErrorCode(NormalizeError(err)) != ErrNoActiveWorkspace {
		return NormalizeError(err)
	}
	for _, m := range mounts {
		if m.SourcePath != "" && !w.effectiveWritable(m) {
			root, err := filepath.EvalSymlinks(m.SourcePath)
			if err != nil {
				root = m.SourcePath
			}
			if rel, err := filepath.Rel(root, dir); err == nil && filepath.IsLocal(rel) {
				return denied
			}
		}
	}
	return nil
}
