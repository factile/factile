package factile

import (
	"context"
	"sort"
	"strings"

	"github.com/factile/factile/pkg/remotesource"
	"github.com/factile/factile/pkg/vfs"
)

func (w *LocalWorkspace) remoteClient() (*remotesource.Client, error) {
	if w.opts.RemoteClient != nil {
		return w.opts.RemoteClient, nil
	}
	client, err := remotesource.NewDefaultClient()
	if err != nil {
		return nil, NormalizeError(err)
	}
	return client, nil
}

func remoteIntent(mount vfs.Mount) remotesource.Intent {
	return remotesource.Intent{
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

func (w *LocalWorkspace) remoteSourceStatus(mount vfs.Mount) (vfs.SourceStatus, error) {
	workspace, err := w.resolvedWorkspace()
	if err != nil {
		return vfs.SourceStatus{}, err
	}
	cache, err := remotesource.OpenCacheForStatus(workspace, nil)
	if err != nil {
		return vfs.SourceStatus{}, err
	}
	return cache.Status(remoteIntent(mount))
}

func invalidRemoteStatus(mount vfs.Mount) vfs.SourceStatus {
	mode := remotesource.SelectorDefault
	if mount.RefSet || mount.Ref != "" {
		mode = remotesource.SelectorRef
	} else if mount.RevisionSet || mount.Revision != "" {
		mode = remotesource.SelectorRevision
	}
	return vfs.SourceStatus{
		MountPath:      mount.MountPath,
		Source:         mount.Source,
		Kind:           vfs.SourceKindFactile,
		SelectorMode:   mode,
		IntentRef:      mount.Ref,
		IntentRevision: mount.Revision,
		LastErrorCode:  ErrValidationFailed,
	}
}

func invalidRemoteMountIssue(mountPath string, err error) ValidationIssue {
	issue := ValidationIssue{
		Severity: "error",
		Code:     ErrValidationFailed,
		Message:  "Remote mount configuration is invalid",
		Path:     mountPath,
	}
	if appErr := asAppError(NormalizeError(err)); appErr != nil {
		if appErr.Code != "" {
			issue.Code = appErr.Code
		}
		if appErr.Message != "" {
			issue.Message = appErr.Message
		}
		issue.Details = appErr.Details
	}
	return issue
}

func (w *LocalWorkspace) inspectRemoteBundle(ctx context.Context, source string) (BundleInspectResult, error) {
	if _, err := remotesource.ParseSourceURI(source); err != nil {
		return BundleInspectResult{}, NormalizeError(err)
	}
	client, err := w.remoteClient()
	if err != nil {
		return BundleInspectResult{}, err
	}
	resolved, _, err := client.Resolve(ctx, remotesource.ResolveRequest{
		SourceURI:             source,
		IncludeBundleMetadata: true,
	})
	if err != nil {
		return BundleInspectResult{}, NormalizeError(err)
	}
	rev := resolved.Resolved.Revision
	result := BundleInspectResult{
		Source:      source,
		Kind:        vfs.SourceKindFactile,
		Title:       resolved.Source.Title,
		Description: resolved.Source.Description,
		Metadata:    resolved.Source.BundleMetadata,
	}
	if result.Metadata != nil {
		setIfBlank(&result.Title, result.Metadata.Title)
		setIfBlank(&result.Description, result.Metadata.Description)
	}

	queue := []string{"/"}
	visited := map[string]bool{"/": true}
	var concepts []ConceptSummary
	for len(queue) > 0 {
		dir := queue[0]
		queue = queue[1:]
		listResp, _, listErr := client.List(ctx, remotesource.ListRequest{
			SourceURI: source,
			Path:      dir,
			Revision:  rev,
		})
		if listErr != nil {
			return BundleInspectResult{}, NormalizeError(listErr)
		}
		for _, folder := range listResp.Folders {
			if folder.Path != "" && !visited[folder.Path] {
				visited[folder.Path] = true
				queue = append(queue, folder.Path)
			}
		}
		for _, doc := range listResp.Documents {
			docType := doc.Type
			if docType == "" {
				docType = "Concept"
			}
			concepts = append(concepts, ConceptSummary{
				Path:        doc.Path,
				ConceptID:   strings.TrimPrefix(doc.Path, "/"),
				Type:        docType,
				Title:       doc.Title,
				Description: doc.Description,
				Tags:        doc.Tags,
				Resource:    doc.Resource,
				Revision:    doc.Revision,
			})
		}
	}
	sort.Slice(concepts, func(i, j int) bool {
		return concepts[i].Path < concepts[j].Path
	})
	result.Concepts = concepts

	if valResp, _, valErr := client.Validate(ctx, remotesource.ValidateRequest{
		SourceURI: source,
		Path:      "/",
		Revision:  rev,
	}); valErr == nil {
		for _, issue := range valResp.Issues {
			result.Issues = append(result.Issues, ValidationIssue{
				Severity:  issue.Severity,
				Code:      issue.Code,
				Message:   issue.Message,
				Path:      issue.Path,
				ConceptID: issue.ConceptID,
				Details:   issue.Details,
			})
		}
	}

	result.PlausibleOKF = len(result.Concepts) > 0 || result.Metadata != nil || result.Title != ""
	return result, nil
}
