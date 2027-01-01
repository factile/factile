package publisher

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/factile/factile/pkg/factile"
	"github.com/factile/factile/pkg/okf"
	"github.com/factile/factile/pkg/vfs"
)

const (
	MaxArtifactBytes = 32 * 1024 * 1024
	MaxExpandedBytes = 64 * 1024 * 1024
	MaxFileBytes     = 5 * 1024 * 1024
	MaxFileCount     = 2000
)

const (
	ErrSecretDetected         = "secret_detected"
	ErrUnsafeSymlink          = "unsafe_symlink"
	ErrUnsafeArchivePath      = "unsafe_archive_path"
	ErrUnsupportedArtifact    = "unsupported_artifact"
	ErrOKFValidationFailed    = "okf_validation_failed"
	ErrInvalidPublishTarget   = "invalid_source_uri"
	ErrInvalidVisibility      = "validation_failed"
	ErrPublisherAlreadyExists = "publisher_already_exists"
)

// PackagedFile describes one file included in the deterministic publish archive.
type PackagedFile struct {
	Path   string `json:"path"`
	Size   int    `json:"size"`
	SHA256 string `json:"sha256"`
}

// PreparedBundle holds the validated local bundle metadata and deterministic ZIP archive bytes.
type PreparedBundle struct {
	BundleDir     string                    `json:"bundle_dir"`
	Title         string                    `json:"title,omitempty"`
	Description   string                    `json:"description,omitempty"`
	ContentHash   string                    `json:"content_hash"`
	ArtifactBytes int                       `json:"artifact_bytes"`
	ExpandedBytes int                       `json:"expanded_bytes"`
	FileCount     int                       `json:"file_count"`
	ConceptCount  int                       `json:"concept_count"`
	Files         []PackagedFile            `json:"files"`
	Issues        []factile.ValidationIssue `json:"issues,omitempty"`
	Archive       []byte                    `json:"-"`
}

var (
	secretBasenames = map[string]bool{
		".env":             true,
		".netrc":           true,
		".npmrc":           true,
		".pypirc":          true,
		"credentials.json": true,
		"id_rsa":           true,
		"id_dsa":           true,
		"id_ecdsa":         true,
		"id_ed25519":       true,
		"secrets.json":     true,
		"secrets.yaml":     true,
		"secrets.yml":      true,
		"secrets.toml":     true,
	}
	secretExtensions = map[string]bool{
		".pem": true,
		".key": true,
		".p12": true,
		".pfx": true,
		".jks": true,
	}
	secretContentPatterns = []*regexp.Regexp{
		regexp.MustCompile(`-----BEGIN (?:RSA |EC |DSA |OPENSSH |PGP )?PRIVATE KEY-----`),
		regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
		regexp.MustCompile(`\bghp_[A-Za-z0-9]{36,}\b`),
		regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{22,}\b`),
		regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}\b`),
	}
)

// PrepareBundle validates a local OKF bundle directory (rejecting symlinks, secrets,
// oversize files, and invalid OKF) and constructs a deterministic ZIP archive.
func PrepareBundle(ctx context.Context, bundleDir string) (PreparedBundle, error) {
	absDir, err := filepath.Abs(bundleDir)
	if err != nil {
		return PreparedBundle{}, factile.NormalizeError(err)
	}
	info, err := os.Lstat(absDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return PreparedBundle{}, factile.NewError(factile.ErrInvalidBundle, "Bundle directory not found: "+bundleDir)
		}
		return PreparedBundle{}, factile.NormalizeError(err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return PreparedBundle{}, &factile.AppError{
			Code:    ErrUnsafeSymlink,
			Message: "Bundle directory must not be a symbolic link.",
			Details: map[string]any{"path": bundleDir},
		}
	}
	if !info.IsDir() {
		return PreparedBundle{}, factile.NewError(factile.ErrInvalidBundle, "Bundle path is not a directory: "+bundleDir)
	}

	// Read optional bundle title/description from factile.toml or index.md.
	var title, description string
	if manifest, mErr := vfs.LoadManifest(absDir); mErr == nil && manifest.Bundle != nil {
		title = strings.TrimSpace(manifest.Bundle.Title)
		description = strings.TrimSpace(manifest.Bundle.Description)
	}
	selected := vfs.SelectOKF(vfs.Mount{SourcePath: absDir}, true)
	if selected.BundleMetadata != nil {
		if title == "" {
			title = strings.TrimSpace(selected.BundleMetadata.Title)
		}
		if description == "" {
			description = strings.TrimSpace(selected.BundleMetadata.Description)
		}
	}

	type collectedFile struct {
		rel  string
		data []byte
		sha  string
	}
	var collected []collectedFile
	expandedBytes := 0
	hasMarkdown := false
	conceptCount := 0

	walkErr := filepath.WalkDir(absDir, func(current string, entry fs.DirEntry, wErr error) error {
		if wErr != nil {
			return wErr
		}
		if current == absDir {
			return nil
		}
		relOS, err := filepath.Rel(absDir, current)
		if err != nil {
			return err
		}
		rel := filepath.ToSlash(relOS)
		base := entry.Name()
		lowerBase := strings.ToLower(base)

		// Skip VCS and workspace state directories before descending.
		if entry.IsDir() {
			if base == ".git" || base == vfs.StateDirname {
				return filepath.SkipDir
			}
			if lowerBase == ".aws" || lowerBase == ".ssh" {
				return &factile.AppError{
					Code:    ErrSecretDetected,
					Message: "Refusing to publish sensitive directory: " + rel,
					Details: map[string]any{"path": rel, "reason": "sensitive_directory"},
				}
			}
			if strings.HasPrefix(base, ".") {
				return filepath.SkipDir
			}
		}

		// Explicitly check Lstat to reject all symlinks inside the bundle.
		fi, err := os.Lstat(current)
		if err != nil {
			return err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return &factile.AppError{
				Code:    ErrUnsafeSymlink,
				Message: "Refusing to publish symbolic link: " + rel,
				Details: map[string]any{"path": rel},
			}
		}
		if fi.IsDir() {
			return nil
		}
		if !fi.Mode().IsRegular() {
			return &factile.AppError{
				Code:    ErrUnsupportedArtifact,
				Message: "Refusing to publish non-regular file: " + rel,
				Details: map[string]any{"path": rel},
			}
		}

		// Reject secret filenames even if they start with a dot (e.g., .env, .npmrc).
		if isSecretFilename(lowerBase) {
			return &factile.AppError{
				Code:    ErrSecretDetected,
				Message: "Refusing to publish potential secret file: " + rel,
				Details: map[string]any{"path": rel, "reason": "secret_filename"},
			}
		}

		// Exclude workspace/OS control files from portable OKF bundle artifacts.
		if isExcludedBundleFile(rel, base, lowerBase) {
			return nil
		}

		if err := validateSafeArchiveRelPath(rel); err != nil {
			return err
		}

		if len(collected) >= MaxFileCount {
			return &factile.AppError{
				Code:    ErrUnsupportedArtifact,
				Message: fmt.Sprintf("Bundle exceeds maximum file limit (%d files).", MaxFileCount),
				Details: map[string]any{"max_files": MaxFileCount},
			}
		}
		if fi.Size() > MaxFileBytes {
			return &factile.AppError{
				Code:    ErrUnsupportedArtifact,
				Message: fmt.Sprintf("File %s exceeds maximum file size (%d bytes).", rel, MaxFileBytes),
				Details: map[string]any{"path": rel, "size": fi.Size(), "max_file_bytes": MaxFileBytes},
			}
		}
		if expandedBytes+int(fi.Size()) > MaxExpandedBytes {
			return &factile.AppError{
				Code:    ErrUnsupportedArtifact,
				Message: fmt.Sprintf("Bundle exceeds maximum expanded size (%d bytes).", MaxExpandedBytes),
				Details: map[string]any{"max_expanded_bytes": MaxExpandedBytes},
			}
		}

		data, err := os.ReadFile(current)
		if err != nil {
			return err
		}
		if len(data) > MaxFileBytes {
			return &factile.AppError{
				Code:    ErrUnsupportedArtifact,
				Message: fmt.Sprintf("File %s exceeds maximum file size (%d bytes).", rel, MaxFileBytes),
				Details: map[string]any{"path": rel},
			}
		}
		expandedBytes += len(data)
		if expandedBytes > MaxExpandedBytes {
			return &factile.AppError{
				Code:    ErrUnsupportedArtifact,
				Message: fmt.Sprintf("Bundle exceeds maximum expanded size (%d bytes).", MaxExpandedBytes),
				Details: map[string]any{"max_expanded_bytes": MaxExpandedBytes},
			}
		}

		// Scan UTF-8 text files for high-confidence secret material.
		if utf8.Valid(data) {
			if reason := detectSecretContent(data); reason != "" {
				return &factile.AppError{
					Code:    ErrSecretDetected,
					Message: fmt.Sprintf("Refusing to publish file containing potential secret (%s): %s", reason, rel),
					Details: map[string]any{"path": rel, "reason": reason},
				}
			}
		}

		if strings.HasSuffix(rel, ".md") {
			hasMarkdown = true
			if conceptID, ok := okf.ConceptIDFromRel(rel); ok {
				if doc, parseErr := okf.ParseConcept(conceptID, data); parseErr == nil {
					if typ, ok := doc.Frontmatter["type"].(string); ok && strings.TrimSpace(typ) != "" {
						conceptCount++
					}
				}
			}
		}

		sum := sha256.Sum256(data)
		collected = append(collected, collectedFile{
			rel:  rel,
			data: data,
			sha:  hex.EncodeToString(sum[:]),
		})
		return nil
	})
	if walkErr != nil {
		return PreparedBundle{}, factile.NormalizeError(walkErr)
	}

	if len(collected) == 0 || !hasMarkdown {
		return PreparedBundle{}, &factile.AppError{
			Code:    ErrUnsupportedArtifact,
			Message: "Bundle directory does not contain any OKF Markdown files.",
			Details: map[string]any{"bundle_dir": absDir},
		}
	}

	// Run Factile's OKF validator against the standalone portable bundle before packaging.
	ws := factile.NewWorkspace(factile.WorkspaceOptions{OKFBundle: absDir, IncludeConceptSchemas: true})
	valResult, err := ws.Validate(ctx, "/", factile.ValidateOptions{})
	if err != nil {
		return PreparedBundle{}, factile.NormalizeError(err)
	}
	if !valResult.Valid {
		return PreparedBundle{}, &factile.AppError{
			Code:    ErrOKFValidationFailed,
			Message: formatValidationErrorMessage(valResult.Issues),
			Details: map[string]any{
				"bundle_dir": absDir,
				"issues":     valResult.Issues,
			},
		}
	}
	if conceptCount == 0 {
		return PreparedBundle{}, &factile.AppError{
			Code:    ErrOKFValidationFailed,
			Message: "Bundle must contain at least one valid OKF concept document with a non-empty type.",
			Details: map[string]any{"bundle_dir": absDir},
		}
	}

	// Sort deterministically and build a reproducible ZIP archive.
	sort.Slice(collected, func(i, j int) bool {
		return collected[i].rel < collected[j].rel
	})

	var archiveBuf bytes.Buffer
	zw := zip.NewWriter(&archiveBuf)
	files := make([]PackagedFile, 0, len(collected))
	fixedModTime := time.Unix(0, 0).UTC()
	for _, item := range collected {
		hdr := &zip.FileHeader{
			Name:     item.rel,
			Method:   zip.Deflate,
			Modified: fixedModTime,
		}
		hdr.SetMode(0o644)
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			_ = zw.Close()
			return PreparedBundle{}, err
		}
		if _, err := w.Write(item.data); err != nil {
			_ = zw.Close()
			return PreparedBundle{}, err
		}
		files = append(files, PackagedFile{
			Path:   item.rel,
			Size:   len(item.data),
			SHA256: item.sha,
		})
	}
	if err := zw.Close(); err != nil {
		return PreparedBundle{}, err
	}

	archiveBytes := archiveBuf.Bytes()
	if len(archiveBytes) > MaxArtifactBytes {
		return PreparedBundle{}, &factile.AppError{
			Code:    ErrUnsupportedArtifact,
			Message: fmt.Sprintf("Packaged bundle archive (%d bytes) exceeds maximum artifact limit (%d bytes).", len(archiveBytes), MaxArtifactBytes),
			Details: map[string]any{"artifact_bytes": len(archiveBytes), "max_artifact_bytes": MaxArtifactBytes},
		}
	}
	archiveDigest := sha256.Sum256(archiveBytes)
	contentHash := "sha256:" + hex.EncodeToString(archiveDigest[:])

	return PreparedBundle{
		BundleDir:     absDir,
		Title:         title,
		Description:   description,
		ContentHash:   contentHash,
		ArtifactBytes: len(archiveBytes),
		ExpandedBytes: expandedBytes,
		FileCount:     len(files),
		ConceptCount:  conceptCount,
		Files:         files,
		Issues:        valResult.Issues,
		Archive:       archiveBytes,
	}, nil
}

func isSecretFilename(lowerBase string) bool {
	if secretBasenames[lowerBase] {
		return true
	}
	if strings.HasPrefix(lowerBase, ".env.") && lowerBase != ".env.example" && lowerBase != ".env.sample" && lowerBase != ".env.template" {
		return true
	}
	ext := strings.ToLower(path.Ext(lowerBase))
	return secretExtensions[ext]
}

func isExcludedBundleFile(rel, base, lowerBase string) bool {
	if lowerBase == ".ds_store" || lowerBase == "thumbs.db" {
		return true
	}
	if strings.HasPrefix(base, ".") {
		return true
	}
	if strings.HasSuffix(lowerBase, ".mount.toml") {
		return true
	}
	if rel == vfs.ManifestFilename || lowerBase == vfs.ProjectFilename {
		return true
	}
	return false
}

func validateSafeArchiveRelPath(rel string) error {
	if rel == "" || strings.HasPrefix(rel, "/") || strings.Contains(rel, "\\") {
		return &factile.AppError{
			Code:    ErrUnsafeArchivePath,
			Message: "Unsafe archive path: " + rel,
			Details: map[string]any{"path": rel},
		}
	}
	for _, r := range rel {
		if r < 0x20 || r == 0x7f {
			return &factile.AppError{
				Code:    ErrUnsafeArchivePath,
				Message: "Unsafe archive path: " + rel,
				Details: map[string]any{"path": rel},
			}
		}
	}
	cleaned := path.Clean(rel)
	if cleaned != rel || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return &factile.AppError{
			Code:    ErrUnsafeArchivePath,
			Message: "Unsafe archive path: " + rel,
			Details: map[string]any{"path": rel},
		}
	}
	for _, seg := range strings.Split(cleaned, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".") {
			return &factile.AppError{
				Code:    ErrUnsafeArchivePath,
				Message: "Unsafe archive path: " + rel,
				Details: map[string]any{"path": rel},
			}
		}
	}
	return nil
}

func detectSecretContent(data []byte) string {
	for _, pattern := range secretContentPatterns {
		if pattern.Match(data) {
			return "embedded_credential"
		}
	}
	return ""
}

func formatValidationErrorMessage(issues []factile.ValidationIssue) string {
	var errCount int
	var first string
	for _, issue := range issues {
		if issue.Severity == "error" {
			errCount++
			if first == "" {
				if issue.Path != "" {
					first = fmt.Sprintf("%s: %s (%s)", issue.Path, issue.Message, issue.Code)
				} else {
					first = fmt.Sprintf("%s (%s)", issue.Message, issue.Code)
				}
			}
		}
	}
	if errCount == 0 {
		return "Local OKF bundle validation failed."
	}
	if errCount == 1 {
		return "Local OKF bundle validation failed: " + first
	}
	return fmt.Sprintf("Local OKF bundle validation failed with %d errors (first: %s).", errCount, first)
}
