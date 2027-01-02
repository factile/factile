package remotesource

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/factile/factile/pkg/okf"
	"github.com/factile/factile/pkg/storage"
	"github.com/factile/factile/pkg/vfs"
)

const (
	cacheStateVersion     = 1
	snapshotFormatVersion = 2
	defaultCacheTTL       = time.Hour
	maxMaterializedDir    = 2000
	maxMaterializedDoc    = 2000
)

// Cache manages immutable remote source revision snapshots under .factile/cache/remote/<mount-key>/<revision>/.
type Cache struct {
	WorkspaceDir string
	StateDir     string
	base         string
	projectScope string
	client       *Client
	now          func() time.Time
}

// Entry identifies the local cache paths for one remote mount.
type Entry struct {
	Key          string
	MountPath    string
	Source       string
	Dir          string
	StatePath    string
	UpdateTarget string
}

// State is the non-secret cache metadata persisted at .factile/cache/remote/<mount-key>/state.json.
type State struct {
	Version           int    `json:"version"`
	SnapshotFormat    int    `json:"snapshot_format,omitempty"`
	Key               string `json:"key"`
	MountPath         string `json:"mount_path"`
	Source            string `json:"source"`
	SelectorMode      string `json:"selector_mode,omitempty"`
	Ref               string `json:"ref,omitempty"`
	RequestedRevision string `json:"requested_revision,omitempty"`
	ResolvedRef       string `json:"resolved_ref,omitempty"`
	ResolvedRevision  string `json:"resolved_revision,omitempty"`
	SelectedDir       string `json:"selected_dir,omitempty"`
	ContentHash       string `json:"content_hash,omitempty"`
	ProjectInventory  string `json:"project_inventory,omitempty"`
	ETag              string `json:"etag,omitempty"`
	Visibility        string `json:"visibility,omitempty"`
	Title             string `json:"title,omitempty"`
	Description       string `json:"description,omitempty"`
	TTLSeconds        int    `json:"ttl_seconds,omitempty"`
	LastAttemptAt     string `json:"last_attempt_at,omitempty"`
	LastSuccessAt     string `json:"last_success_at,omitempty"`
	LastErrorCode     string `json:"last_error_code,omitempty"`
	LastErrorReason   string `json:"last_error_reason,omitempty"`
}

// Resolution describes a materialized remote revision ready for workspace reads.
type Resolution struct {
	SourcePath string           `json:"source_path"`
	Status     vfs.SourceStatus `json:"status"`
	Updated    bool             `json:"updated"`
}

// RefreshResult reports the outcome of refreshing one remote mount.
type RefreshResult struct {
	MountPath string             `json:"mount_path"`
	Outcome   string             `json:"outcome"`
	Status    vfs.SourceStatus   `json:"status"`
	Warning   *vfs.SourceWarning `json:"warning,omitempty"`
}

// OpenCache opens and initializes .factile/cache/remote (with .factile/cache/.gitignore).
func OpenCache(workspace vfs.WorkspaceContext, client *Client) (*Cache, error) {
	return openCache(workspace, client, true)
}

// OpenCacheWithClock opens an initialized remote cache with a custom clock (for tests).
func OpenCacheWithClock(workspace vfs.WorkspaceContext, client *Client, now func() time.Time) (*Cache, error) {
	cache, err := openCache(workspace, client, true)
	if err != nil {
		return nil, err
	}
	if now != nil {
		cache.now = now
	}
	return cache, nil
}

// OpenCacheForStatus opens the remote cache read-only without creating directories or hitting the network.
func OpenCacheForStatus(workspace vfs.WorkspaceContext, client *Client) (*Cache, error) {
	return openCache(workspace, client, false)
}

func openCache(workspace vfs.WorkspaceContext, client *Client, initialize bool) (*Cache, error) {
	base, err := vfs.StatePath(workspace, "cache/remote")
	if err != nil {
		return nil, err
	}
	cacheDir := filepath.Dir(base)
	if initialize {
		cacheDir, err = vfs.EnsureStateDirectory(workspace, "cache")
		if err != nil {
			return nil, err
		}
		if err := atomicWriteFile(filepath.Join(cacheDir, ".gitignore"), []byte("*\n"), 0o600); err != nil {
			return nil, err
		}
		base, err = vfs.EnsureStateDirectory(workspace, "cache/remote")
		if err != nil {
			return nil, err
		}
	} else {
		for _, dir := range []string{workspace.StateDir, cacheDir, base} {
			if err := requireSafeDirectory(dir); err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, err
			}
		}
	}
	return &Cache{
		WorkspaceDir: workspace.WorkspaceDir,
		StateDir:     workspace.StateDir,
		base:         base,
		client:       client,
		now:          time.Now,
	}, nil
}

// ResolveProject always verifies access online, even for an already cached pin.
// Project snapshots never share cache keys with descriptors or other servers.
func (c *Cache) ResolveProject(ctx context.Context, ref vfs.ProjectReference, intent Intent) (Resolution, error) {
	if c.client == nil || c.client.projectToken == nil || !ref.Valid() || intent.Revision == "" {
		return Resolution{}, &Error{Code: ErrValidationFailed, Message: "Project reads require an authenticated session and an exact revision."}
	}
	scoped := *c
	scoped.projectScope = c.client.ServerURL + "\x00" + ref.Name + "\x00" + ref.ID + "\x00"
	result, _, err := scoped.sync(ctx, intent, true)
	return result, err
}

// ConflictsWithProject only vetoes local substitutes. Cache state never grants
// access, establishes requirements or supplies content for a disconnected project.
func (c *Cache) ConflictsWithProject(conflict func(string) bool) bool {
	dirs, err := os.ReadDir(c.base)
	if err != nil {
		return !errors.Is(err, os.ErrNotExist)
	}
	for _, dir := range dirs {
		if !dir.IsDir() {
			continue
		}
		state, found, err := c.loadState(Entry{StatePath: filepath.Join(c.base, dir.Name(), "state.json")})
		if err != nil {
			return true
		}
		if found && state.ProjectInventory != "" {
			mount, err := vfs.ValidateMountPath(state.MountPath)
			if err != nil || conflict(mount) {
				return true
			}
		}
	}
	return false
}

func (c *Cache) entryPaths(mountPath, source string) (Entry, error) {
	normalized, err := vfs.ValidateMountPath(mountPath)
	if err != nil {
		return Entry{}, err
	}
	uri, err := ParseSourceURI(source)
	if err != nil {
		return Entry{}, err
	}
	digest := sha256.Sum256([]byte(c.projectScope + normalized + "\x00" + uri.Raw))
	key := hex.EncodeToString(digest[:])
	dir := filepath.Join(c.base, key)
	if err := validateManagedPath(c.base, dir); err != nil {
		return Entry{}, err
	}
	return Entry{
		Key:          key,
		MountPath:    normalized,
		Source:       uri.Raw,
		Dir:          dir,
		StatePath:    filepath.Join(dir, "state.json"),
		UpdateTarget: filepath.Join(dir, "update.lock"),
	}, nil
}

func (c *Cache) ensureEntry(mountPath, source string) (Entry, error) {
	entry, err := c.entryPaths(mountPath, source)
	if err != nil {
		return Entry{}, err
	}
	if err := ensurePrivateDirectory(entry.Dir); err != nil {
		return Entry{}, err
	}
	return entry, nil
}

// Status returns read-only cache status for a remote mount without creating directories or calling the network.
func (c *Cache) Status(intent Intent) (vfs.SourceStatus, error) {
	status, _, err := c.cachedStatus(intent)
	return status, err
}

// CachedResolution returns an already-cached snapshot without contacting the server.
func (c *Cache) CachedResolution(intent Intent) (Resolution, error) {
	status, sourcePath, err := c.cachedStatus(intent)
	if err != nil {
		return Resolution{}, err
	}
	if !status.SnapshotAvailable || sourcePath == "" {
		return Resolution{}, &Error{
			Code:    ErrCacheMiss,
			Message: "Remote source is not cached: " + intent.Source,
			Details: map[string]any{"source_uri": intent.Source},
		}
	}
	return Resolution{SourcePath: sourcePath, Status: status}, nil
}

func (c *Cache) cachedStatus(intent Intent) (vfs.SourceStatus, string, error) {
	uri, selected, err := validateIntent(intent)
	if err != nil {
		return vfs.SourceStatus{}, "", err
	}
	entry, err := c.entryPaths(intent.MountPath, uri.Raw)
	if err != nil {
		return vfs.SourceStatus{}, "", err
	}
	state, ok, err := c.loadState(entry)
	if err != nil {
		return vfs.SourceStatus{}, "", err
	}
	if !ok {
		return vfs.SourceStatus{
			MountPath:      entry.MountPath,
			Source:         entry.Source,
			Kind:           vfs.SourceKindFactile,
			SelectorMode:   selected.mode,
			IntentRef:      selected.ref,
			IntentRevision: selected.revision,
			RefreshDue:     true,
		}, "", nil
	}
	status, sourcePath := c.statusFromState(entry, state, selected, c.now().UTC())
	// Status can report a local snapshot, but offline link scans cannot authorize private content.
	if state.Visibility != "public" {
		sourcePath = ""
	}
	return status, sourcePath, nil
}

// Resolve returns a materialized local directory for the remote mount, checking access to non-public snapshots
// even while their content is fresh or pinned.
func (c *Cache) Resolve(ctx context.Context, intent Intent) (Resolution, error) {
	resolution, _, err := c.sync(ctx, intent, false)
	return resolution, err
}

// Refresh forces a remote check (cache_mode=refresh) against the server and updates the cache when
// a mutable ref advances. Pinned revisions stay immutable. Auth/access errors always fail closed.
func (c *Cache) Refresh(ctx context.Context, intent Intent) (RefreshResult, error) {
	_, result, err := c.sync(ctx, intent, true)
	return result, err
}

func (c *Cache) sync(ctx context.Context, intent Intent, force bool) (Resolution, RefreshResult, error) {
	uri, selected, err := validateIntent(intent)
	if err != nil {
		return Resolution{}, RefreshResult{}, err
	}
	if c.client == nil {
		return Resolution{}, RefreshResult{}, &Error{
			Code:    ErrRemoteSourceUnavailable,
			Message: "Remote source client is not configured.",
			Details: map[string]any{"source_uri": uri.Raw},
		}
	}
	entry, err := c.ensureEntry(intent.MountPath, uri.Raw)
	if err != nil {
		return Resolution{}, RefreshResult{}, err
	}

	var outRes Resolution
	var outRef RefreshResult
	lockErr := storage.WithFileLock(entry.UpdateTarget, func() error {
		var syncErr error
		outRes, outRef, syncErr = c.syncLocked(ctx, entry, uri, selected, force)
		return syncErr
	})
	return outRes, outRef, lockErr
}

func (c *Cache) syncLocked(ctx context.Context, entry Entry, uri SourceURI, selected parsedSelector, force bool) (Resolution, RefreshResult, error) {
	now := c.now().UTC()
	state, hasState, err := c.loadState(entry)
	if err != nil {
		// Corrupted cache state can be replaced on refresh, but reject symlinks.
		if !errors.Is(err, errCorruptCacheState) {
			return Resolution{}, RefreshResult{}, err
		}
		state = State{}
		hasState = false
	}

	var cachedStatus vfs.SourceStatus
	var cachedPath string
	if hasState {
		cachedStatus, cachedPath = c.statusFromState(entry, state, selected, now)
	}

	if !force && cachedStatus.SnapshotAvailable && cachedPath != "" && !cachedStatus.RefreshDue {
		needsUpgrade := !stateHasCurrentSnapshot(state)
		if state.Visibility != "public" || needsUpgrade {
			// Check the exact cached revision without moving a floating channel ahead of its TTL.
			verified, meta, err := c.client.Resolve(ctx, ResolveRequest{
				SourceURI:             uri.Raw,
				Revision:              state.ResolvedRevision,
				MountPath:             entry.MountPath,
				IncludeBundleMetadata: needsUpgrade,
			})
			if err != nil {
				return c.handleSyncFailure(entry, state, hasState, selected, cachedPath, cachedStatus, force, now, err)
			}
			if verified.Source.SourceURI != uri.Raw || verified.Resolved.Revision != state.ResolvedRevision ||
				(state.ContentHash != "" && verified.Resolved.ContentHash != state.ContentHash) {
				return Resolution{}, RefreshResult{}, &Error{
					Code: ErrRevisionNotAvailable, Message: "Server did not confirm the cached source revision.",
				}
			}
			if needsUpgrade {
				return c.upgradeCachedSnapshotLocked(ctx, entry, state, selected, verified, meta, cachedPath, cachedStatus, now)
			}
		}
		res := Resolution{SourcePath: cachedPath, Status: cachedStatus, Updated: false}
		return res, RefreshResult{MountPath: entry.MountPath, Outcome: "unchanged", Status: cachedStatus}, nil
	}

	cacheMode := "default"
	if force {
		cacheMode = "refresh"
	}
	ifNoneMatch := ""
	if hasState && stateMatchesIntent(state, selected) && cachedStatus.SnapshotAvailable && stateHasCurrentSnapshot(state) {
		ifNoneMatch = state.ETag
	}

	resolved, meta, resolveErr := c.client.Resolve(ctx, ResolveRequest{
		SourceURI:             uri.Raw,
		Ref:                   selected.ref,
		Revision:              selected.revision,
		MountPath:             entry.MountPath,
		CacheMode:             cacheMode,
		IfNoneMatch:           ifNoneMatch,
		IncludeBundleMetadata: true,
	})
	if resolveErr != nil {
		return c.handleSyncFailure(entry, state, hasState, selected, cachedPath, cachedStatus, force, now, resolveErr)
	}

	if c.projectScope != "" && (resolved.Source.SourceURI != uri.Raw ||
		resolved.Resolved.Revision != selected.revision ||
		(meta.SourceRevision != "" && meta.SourceRevision != selected.revision) ||
		(state.ResolvedRevision == selected.revision && state.ContentHash != "" && state.ContentHash != resolved.Resolved.ContentHash)) {
		return Resolution{}, RefreshResult{}, &Error{Code: ErrRevisionNotAvailable, Message: "Server did not confirm the selected project source revision."}
	}
	targetRevision := strings.TrimSpace(resolved.Resolved.Revision)
	if targetRevision == "" {
		targetRevision = meta.SourceRevision
	}
	if targetRevision == "" {
		return Resolution{}, RefreshResult{}, &Error{
			Code:    ErrRemoteSourceUnavailable,
			Message: "Remote server returned an empty revision identifier.",
			Details: map[string]any{"source_uri": uri.Raw},
		}
	}
	if selected.mode == SelectorRevision && targetRevision != selected.revision {
		return Resolution{}, RefreshResult{}, &Error{
			Code:    ErrRevisionNotAvailable,
			Message: fmt.Sprintf("Remote server returned revision %q instead of pinned revision %q.", targetRevision, selected.revision),
			Details: map[string]any{"source_uri": uri.Raw, "revision": selected.revision},
		}
	}

	revDirName := snapshotDirName(targetRevision)
	revPath := filepath.Join(entry.Dir, revDirName)
	if err := validateManagedPath(entry.Dir, revPath); err != nil {
		return Resolution{}, RefreshResult{}, err
	}

	previousRevision := ""
	if hasState && stateMatchesIntent(state, selected) && cachedStatus.SnapshotAvailable {
		previousRevision = state.ResolvedRevision
	}

	dirErr := requireSafeDirectory(revPath)
	if dirErr != nil && !errors.Is(dirErr, os.ErrNotExist) {
		return Resolution{}, RefreshResult{}, dirErr
	}
	// Older project snapshots predate listing validation. Rebuild them and
	// any cache missing files, even when the immutable revision is unchanged.
	inventory := ""
	materializedNow := dirErr != nil
	if c.projectScope != "" && !materializedNow {
		inventory, err = projectInventory(revPath)
		materializedNow = err != nil || state.ResolvedRevision != targetRevision || inventory != state.ProjectInventory
	}
	if materializedNow {
		if err := c.materializeRevision(ctx, entry, resolved, targetRevision, revPath); err != nil {
			if resolved.Source.Visibility != "" {
				state.Visibility = resolved.Source.Visibility
			}
			return c.handleSyncFailure(entry, state, hasState, selected, cachedPath, cachedStatus, force, now, err)
		}
		if c.projectScope != "" {
			inventory, err = projectInventory(revPath)
			if err != nil {
				return Resolution{}, RefreshResult{}, err
			}
		}
	}

	ttlSeconds := resolved.Cache.TTLSeconds
	if ttlSeconds <= 0 {
		ttlSeconds = int(defaultCacheTTL / time.Second)
	}
	etag := resolved.Cache.ETag
	if etag == "" {
		etag = meta.SourceETag
	}
	if etag == "" {
		etag = targetRevision
	}
	nowStr := now.Format(time.RFC3339)
	newState := State{
		Version:           cacheStateVersion,
		SnapshotFormat:    snapshotFormatVersion,
		Key:               entry.Key,
		MountPath:         entry.MountPath,
		Source:            entry.Source,
		SelectorMode:      selected.mode,
		Ref:               selected.ref,
		RequestedRevision: selected.revision,
		ResolvedRef:       resolved.Resolved.Ref,
		ResolvedRevision:  targetRevision,
		SelectedDir:       revDirName,
		ContentHash:       resolved.Resolved.ContentHash,
		ProjectInventory:  inventory,
		ETag:              etag,
		Visibility:        resolved.Source.Visibility,
		Title:             resolved.Source.Title,
		Description:       resolved.Source.Description,
		TTLSeconds:        ttlSeconds,
		LastAttemptAt:     nowStr,
		LastSuccessAt:     nowStr,
		LastErrorCode:     "",
		LastErrorReason:   "",
	}
	if err := c.saveState(entry, newState); err != nil {
		return Resolution{}, RefreshResult{}, err
	}

	status, sourcePath := c.statusFromState(entry, newState, selected, now)
	changed := previousRevision != targetRevision || materializedNow || (hasState && !stateHasCurrentSnapshot(state))
	outcome := "unchanged"
	if changed {
		outcome = "updated"
	}
	resolution := Resolution{SourcePath: sourcePath, Status: status, Updated: changed}
	refresh := RefreshResult{MountPath: entry.MountPath, Outcome: outcome, Status: status}
	return resolution, refresh, nil
}

func (c *Cache) upgradeCachedSnapshotLocked(
	ctx context.Context,
	entry Entry,
	state State,
	selected parsedSelector,
	verified ResolveResponse,
	meta ResponseMeta,
	cachedPath string,
	cachedStatus vfs.SourceStatus,
	now time.Time,
) (Resolution, RefreshResult, error) {
	if verified.Source.Visibility != "" {
		state.Visibility = verified.Source.Visibility
	}
	revDirName := snapshotDirName(state.ResolvedRevision)
	revPath := filepath.Join(entry.Dir, revDirName)
	if err := validateManagedPath(entry.Dir, revPath); err != nil {
		return Resolution{}, RefreshResult{}, err
	}

	materializedNow := false
	if err := requireSafeDirectory(revPath); errors.Is(err, os.ErrNotExist) {
		if err := c.materializeRevision(ctx, entry, verified, state.ResolvedRevision, revPath); err != nil {
			return c.handleSyncFailure(entry, state, true, selected, cachedPath, cachedStatus, false, now, err)
		}
		materializedNow = true
	} else if err != nil {
		return Resolution{}, RefreshResult{}, err
	}

	newState := state
	newState.Version = cacheStateVersion
	newState.SnapshotFormat = snapshotFormatVersion
	newState.SelectedDir = revDirName
	if verified.Source.Title != "" {
		newState.Title = verified.Source.Title
	}
	if verified.Source.Description != "" {
		newState.Description = verified.Source.Description
	}
	if newState.ContentHash == "" && verified.Resolved.ContentHash != "" {
		newState.ContentHash = verified.Resolved.ContentHash
	}
	if newState.ETag == "" {
		if verified.Cache.ETag != "" {
			newState.ETag = verified.Cache.ETag
		} else if meta.SourceETag != "" {
			newState.ETag = meta.SourceETag
		} else {
			newState.ETag = state.ResolvedRevision
		}
	}
	newState.LastAttemptAt = now.Format(time.RFC3339)
	newState.LastErrorCode = ""
	newState.LastErrorReason = ""
	if err := c.saveState(entry, newState); err != nil {
		return Resolution{}, RefreshResult{}, err
	}

	status, sourcePath := c.statusFromState(entry, newState, selected, now)
	updated := materializedNow || state.SelectedDir != revDirName
	outcome := "unchanged"
	if updated {
		outcome = "updated"
	}
	res := Resolution{SourcePath: sourcePath, Status: status, Updated: updated}
	return res, RefreshResult{MountPath: entry.MountPath, Outcome: outcome, Status: status}, nil
}

func (c *Cache) handleSyncFailure(
	entry Entry,
	state State,
	hasState bool,
	selected parsedSelector,
	cachedPath string,
	cachedStatus vfs.SourceStatus,
	force bool,
	now time.Time,
	cause error,
) (Resolution, RefreshResult, error) {
	remErr := asRemoteError(cause)
	nowStr := now.Format(time.RFC3339)
	if hasState {
		state.LastAttemptAt = nowStr
		state.LastErrorCode = remErr.Code
		state.LastErrorReason = errorReason(remErr)
		_ = c.saveState(entry, state)
	}

	// Auth, permission, entitlement, and explicit refresh failures ALWAYS fail closed.
	failClosed := force ||
		remErr.Code == ErrAuthRequired ||
		remErr.Code == ErrPermissionDenied ||
		remErr.Code == ErrEntitlementDenied ||
		remErr.Code == ErrSourceNotFound ||
		remErr.Code == ErrRevisionNotAvailable ||
		remErr.Code == ErrInvalidSourceURI ||
		remErr.Code == ErrInvalidSourceSelector

	if !failClosed && state.Visibility == "public" && cachedStatus.SnapshotAvailable && cachedPath != "" {
		warning := &vfs.SourceWarning{
			Code:      remErr.Code,
			Message:   "Using cached remote snapshot because refresh failed: " + remErr.Message,
			MountPath: entry.MountPath,
		}
		cachedStatus.Stale = true
		cachedStatus.LastAttemptAt = nowStr
		cachedStatus.LastErrorCode = remErr.Code
		cachedStatus.LastErrorReason = errorReason(remErr)
		cachedStatus.Warning = warning
		return Resolution{SourcePath: cachedPath, Status: cachedStatus},
			RefreshResult{MountPath: entry.MountPath, Outcome: "stale", Status: cachedStatus, Warning: warning},
			nil
	}

	return Resolution{}, RefreshResult{}, remErr
}

// projectInventory verifies the complete local projection before reuse.
// The name and length delimit each file in the digest.
func projectInventory(root string) (string, error) {
	h := sha256.New()
	err := filepath.WalkDir(root, func(filename string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return &Error{Code: ErrValidationFailed, Message: "Unexpected entry in project snapshot."}
		}
		f, err := os.Open(filename)
		if err != nil {
			return err
		}
		defer f.Close()
		fmt.Fprintf(h, "%q %d\n", filename[len(root):], info.Size())
		n, err := io.Copy(h, f)
		if err != nil {
			return err
		}
		if n != info.Size() {
			return &Error{Code: ErrValidationFailed, Message: "Project snapshot changed during verification."}
		}
		return nil
	})
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), err
}

func (c *Cache) materializeRevision(
	ctx context.Context,
	entry Entry,
	resolved ResolveResponse,
	revision string,
	destDir string,
) error {
	stageDir, err := os.MkdirTemp(entry.Dir, ".stage-*")
	if err != nil {
		return err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(stageDir)
		}
	}()
	if err := os.Chmod(stageDir, 0o700); err != nil {
		return err
	}

	queue := []string{"/"}
	visitedDirs := map[string]bool{"/": true}
	docPaths := []string{}
	docRevisions := map[string]string{}

	for len(queue) > 0 {
		dir := queue[0]
		queue = queue[1:]

		listResp, meta, err := c.client.List(ctx, ListRequest{
			SourceURI: entry.Source,
			Path:      dir,
			Revision:  revision,
		})
		if err != nil {
			return err
		}
		if c.projectScope != "" {
			if meta.SourceRevision != revision {
				return &Error{Code: ErrRevisionNotAvailable, Message: "Project listing does not confirm the requested source revision."}
			}
			if listResp.Path != dir || listResp.Folders == nil || listResp.Documents == nil ||
				len(listResp.Cards) != 0 || (dir != "/" && len(listResp.Folders)+len(listResp.Documents) == 0) {
				return &Error{Code: ErrRemoteSourceUnavailable, Message: "Incomplete or mismatched project directory listing."}
			}
		}
		for _, folder := range listResp.Folders {
			normFolder, normErr := vfs.NormalizePath(folder.Path)
			if c.projectScope != "" && (normErr != nil || normFolder != folder.Path || path.Dir(normFolder) != dir || visitedDirs[normFolder]) {
				return &Error{Code: ErrRemoteSourceUnavailable, Message: "Invalid or repeated project folder in directory listing."}
			}
			if normErr != nil || normFolder == "/" {
				continue
			}
			if !visitedDirs[normFolder] {
				if len(visitedDirs) >= maxMaterializedDir {
					return &Error{
						Code:    ErrRemoteSourceUnavailable,
						Message: "Remote source exceeded maximum folder limit during materialization.",
						Details: map[string]any{"source_uri": entry.Source},
					}
				}
				visitedDirs[normFolder] = true
				queue = append(queue, normFolder)
			}
		}
		for _, doc := range listResp.Documents {
			normDoc, normErr := vfs.NormalizePath(doc.Path)
			_, seen := docRevisions[normDoc]
			if c.projectScope != "" && (normErr != nil || normDoc != doc.Path || path.Dir(normDoc) != dir || visitedDirs[normDoc] || seen) {
				return &Error{Code: ErrRemoteSourceUnavailable, Message: "Invalid or repeated project document in directory listing."}
			}
			if normErr != nil || normDoc == "/" {
				continue
			}
			if !seen {
				if len(docRevisions) >= maxMaterializedDoc {
					return &Error{
						Code:    ErrRemoteSourceUnavailable,
						Message: "Remote source exceeded maximum document limit during materialization.",
						Details: map[string]any{"source_uri": entry.Source},
					}
				}
				docRevisions[normDoc] = doc.Revision
				docPaths = append(docPaths, normDoc)
			}
		}
	}

	sort.Strings(docPaths)
	wroteIndex := false
	for _, docPath := range docPaths {
		readResp, meta, err := c.client.Read(ctx, ReadRequest{
			SourceURI: entry.Source,
			Path:      docPath,
			Revision:  revision,
		})
		if err != nil {
			return err
		}
		conceptID := strings.TrimPrefix(docPath, "/")
		if c.projectScope != "" && (meta.SourceRevision != revision || readResp.Concept.Path != docPath ||
			readResp.Concept.ConceptID != conceptID || readResp.Concept.Revision == "" ||
			(docRevisions[docPath] != "" && readResp.Concept.Revision != docRevisions[docPath])) {
			return &Error{Code: ErrRevisionNotAvailable, Message: "Project document does not match the requested path and source revision."}
		}
		relFile, err := okf.RelFromConceptID(conceptID)
		if err != nil || (c.projectScope != "" && relFile != conceptID+".md") {
			return &Error{
				Code:    ErrRemoteSourceUnavailable,
				Message: fmt.Sprintf("Remote source returned unsafe concept path: %s", docPath),
				Details: map[string]any{"source_uri": entry.Source, "path": docPath},
			}
		}
		targetPath := filepath.Join(stageDir, filepath.FromSlash(relFile))
		if err := validateManagedPath(stageDir, targetPath); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(targetPath), 0o700); err != nil {
			return err
		}
		content := serializeRemoteConcept(conceptID, readResp.Concept)
		if err := os.WriteFile(targetPath, content, 0o600); err != nil {
			return err
		}
		if relFile == "index.md" {
			wroteIndex = true
		}
	}

	if !wroteIndex {
		if indexBytes := synthesizeBundleIndex(resolved.Source); len(indexBytes) > 0 {
			indexPath := filepath.Join(stageDir, "index.md")
			if err := os.WriteFile(indexPath, indexBytes, 0o600); err != nil {
				return err
			}
		}
	}

	// The entry update lock is held. Only retire an incomplete snapshot
	// after its replacement has passed every list and read check.
	var previous string
	if c.projectScope != "" && snapshotDirExists(destDir) {
		previous = stageDir + ".old"
		if err := os.Rename(destDir, previous); err != nil {
			return err
		}
	}
	if err := os.Rename(stageDir, destDir); err != nil {
		if previous != "" {
			_ = os.Rename(previous, destDir)
		}
		if c.projectScope == "" && snapshotDirExists(destDir) {
			// Another process materialized the exact same immutable revision concurrently.
			return nil
		}
		return err
	}
	cleanup = false
	if previous != "" {
		_ = os.RemoveAll(previous)
	}
	return nil
}

func serializeRemoteConcept(conceptID string, concept ConceptPayload) []byte {
	fm := normalizeNumberMap(concept.Frontmatter)
	if len(fm) == 0 && okf.IsReservedFile(conceptID+".md") {
		return []byte(strings.ReplaceAll(concept.Markdown, "\r\n", "\n"))
	}
	if fm == nil {
		fm = map[string]any{}
	}
	// The Reader already supplies the exact body, including any leading blank line.
	header := okf.Serialize(okf.Document{HasFrontmatter: true, ConceptID: conceptID, Frontmatter: fm})
	return append(header, concept.Markdown...)
}

func synthesizeBundleIndex(source ResolveSourceInfo) []byte {
	fm := map[string]any{}
	order := []string{}
	add := func(key, value string) {
		if strings.TrimSpace(value) == "" {
			return
		}
		fm[key] = strings.TrimSpace(value)
		order = append(order, key)
	}
	title := source.Title
	description := source.Description
	if source.BundleMetadata != nil {
		if source.BundleMetadata.OKFVersion != "" {
			add("okf_version", source.BundleMetadata.OKFVersion)
		}
		if source.BundleMetadata.Title != "" {
			title = source.BundleMetadata.Title
		}
		if source.BundleMetadata.Description != "" {
			description = source.BundleMetadata.Description
		}
		// Only synthesize SPDX licenses; file-path licenses aren't projected as concepts.
		if source.BundleMetadata.License != "" && source.BundleMetadata.LicenseKind != "file" {
			add("license", source.BundleMetadata.License)
		}
	}
	add("title", title)
	add("description", description)
	if len(fm) == 0 {
		return nil
	}
	heading := title
	if heading == "" {
		heading = source.Source
	}
	if heading == "" {
		heading = "Knowledge Base"
	}
	body := "# " + heading + "\n"
	if description != "" {
		body += "\n" + description + "\n"
	}
	return okf.Serialize(okf.Document{
		HasFrontmatter: true,
		ConceptID:      "index",
		Frontmatter:    fm,
		Order:          order,
		Markdown:       body,
	})
}

func (c *Cache) statusFromState(entry Entry, state State, selected parsedSelector, now time.Time) (vfs.SourceStatus, string) {
	status := vfs.SourceStatus{
		MountPath:       entry.MountPath,
		Source:          entry.Source,
		Kind:            vfs.SourceKindFactile,
		SelectorMode:    selected.mode,
		IntentRef:       selected.ref,
		IntentRevision:  selected.revision,
		LastAttemptAt:   state.LastAttemptAt,
		LastSuccessAt:   state.LastSuccessAt,
		LastErrorCode:   state.LastErrorCode,
		LastErrorReason: state.LastErrorReason,
	}
	if !stateMatchesIntent(state, selected) || state.ResolvedRevision == "" || state.SelectedDir == "" || strings.ContainsAny(state.SelectedDir, "/\\") {
		status.RefreshDue = true
		return status, ""
	}
	snapshotPath := filepath.Join(entry.Dir, state.SelectedDir)
	if err := validateManagedPath(entry.Dir, snapshotPath); err != nil || !snapshotDirExists(snapshotPath) {
		status.RefreshDue = true
		return status, ""
	}
	status.SelectedRevision = state.ResolvedRevision
	status.SnapshotAvailable = true
	if selected.mode == SelectorRevision {
		status.RefreshDue = false
		return status, snapshotPath
	}
	ttl := defaultCacheTTL
	if state.TTLSeconds > 0 {
		ttl = time.Duration(state.TTLSeconds) * time.Second
	}
	lastSuccess, err := time.Parse(time.RFC3339, state.LastSuccessAt)
	if err != nil || !now.Before(lastSuccess.Add(ttl)) {
		status.RefreshDue = true
	}
	return status, snapshotPath
}

func stateMatchesIntent(state State, selected parsedSelector) bool {
	if state.SelectorMode != selected.mode {
		return false
	}
	switch selected.mode {
	case SelectorRef:
		return state.Ref == selected.ref
	case SelectorRevision:
		return state.RequestedRevision == selected.revision && state.ResolvedRevision == selected.revision
	default:
		return true
	}
}

var errCorruptCacheState = errors.New("corrupt remote cache state")

func (c *Cache) loadState(entry Entry) (State, bool, error) {
	info, err := os.Lstat(entry.StatePath)
	if errors.Is(err, os.ErrNotExist) {
		return State{}, false, nil
	}
	if err != nil {
		return State{}, false, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return State{}, false, &Error{Code: ErrValidationFailed, Message: "Remote cache state file is not a regular file."}
	}
	data, err := os.ReadFile(entry.StatePath)
	if err != nil {
		return State{}, false, err
	}
	var state State
	if err := json.Unmarshal(data, &state); err != nil || state.Version != cacheStateVersion {
		return State{}, false, errCorruptCacheState
	}
	return state, true, nil
}

func (c *Cache) saveState(entry Entry, state State) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	if err := enc.Encode(state); err != nil {
		return err
	}
	return atomicWriteFile(entry.StatePath, buf.Bytes(), 0o600)
}

func snapshotDirName(revision string) string {
	return fmt.Sprintf("v%d-%s", snapshotFormatVersion, safeRevisionDir(revision))
}

func stateHasCurrentSnapshot(state State) bool {
	return state.SnapshotFormat == snapshotFormatVersion &&
		state.ResolvedRevision != "" &&
		state.SelectedDir == snapshotDirName(state.ResolvedRevision)
}

func safeRevisionDir(revision string) string {
	sanitized := strings.ReplaceAll(revision, ":", "-")
	clean := true
	for _, r := range sanitized {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-') {
			clean = false
			break
		}
	}
	if clean && sanitized != "" && sanitized != "." && sanitized != ".." && len(sanitized) <= 120 && !strings.HasPrefix(sanitized, ".") {
		return sanitized
	}
	digest := sha256.Sum256([]byte(revision))
	return "rev-" + hex.EncodeToString(digest[:16])
}

func snapshotDirExists(dir string) bool {
	info, err := os.Lstat(dir)
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeSymlink == 0 && info.IsDir()
}

func requireSafeDirectory(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return &Error{Code: ErrValidationFailed, Message: "Cache path is not a safe directory."}
	}
	return nil
}

func ensurePrivateDirectory(dir string) error {
	if err := requireSafeDirectory(dir); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return requireSafeDirectory(dir)
}

func validateManagedPath(base, target string) error {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return &Error{Code: ErrValidationFailed, Message: "Cache path escaped managed directory."}
	}
	slashed := path.Clean(filepath.ToSlash(rel))
	if slashed == "." || slashed == ".." || strings.HasPrefix(slashed, "../") || filepath.IsAbs(rel) {
		return &Error{Code: ErrValidationFailed, Message: "Cache path escaped managed directory."}
	}
	return nil
}

func atomicWriteFile(filename string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(filename)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, filename); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func asRemoteError(err error) *Error {
	if err == nil {
		return nil
	}
	var remErr *Error
	if errors.As(err, &remErr) {
		return remErr
	}
	return mapAuthError(err)
}

func errorReason(err *Error) string {
	if err == nil {
		return ""
	}
	if err.Details != nil {
		if reason, ok := err.Details["reason"].(string); ok && reason != "" {
			return reason
		}
	}
	return err.Code
}
