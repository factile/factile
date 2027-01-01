package factile

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/factile/factile/pkg/cloudauth"
	"github.com/factile/factile/pkg/okf"
	"github.com/factile/factile/pkg/patch"
	"github.com/factile/factile/pkg/remotesource"
	"github.com/factile/factile/pkg/storage"
	"github.com/factile/factile/pkg/vfs"
)

const (
	ErrInvalidPath       = "invalid_path"
	ErrMountNotFound     = "mount_not_found"
	ErrNoActiveWorkspace = vfs.ErrNoActiveWorkspace
	ErrInvalidWorkspace  = vfs.ErrInvalidWorkspace
	ErrInvalidBundle     = vfs.ErrInvalidBundle
	// Deprecated: retained only for Root Layout v1 compatibility evidence.
	ErrNoActiveRoot            = "no_active_root"
	ErrAmbiguousTarget         = "ambiguous_target"
	ErrConceptNotFound         = "concept_not_found"
	ErrConceptAlreadyExist     = "concept_already_exists"
	ErrPathAlreadyExists       = "path_already_exists"
	ErrPathIsNotConcept        = "path_is_not_concept"
	ErrPathIsNotBundle         = "path_is_not_bundle"
	ErrRevisionRequired        = "revision_required"
	ErrRevisionMismatch        = "revision_mismatch"
	ErrChannelMismatch         = "channel_mismatch"
	ErrBundleLinkMismatch      = "bundle_link_mismatch"
	ErrSourceReadOnly          = "source_read_only"
	ErrValidationFailed        = "validation_failed"
	ErrLockTimeout             = "lock_timeout"
	ErrPartialFailure          = "partial_failure"
	ErrUnsafeSourcePath        = "unsafe_source_path"
	ErrOKFParse                = "okf_parse_error"
	ErrSectionNotFound         = "section_not_found"
	ErrSectionAmbiguous        = "section_ambiguous"
	ErrTextNotFound            = "text_not_found"
	ErrTextAmbiguous           = "text_ambiguous"
	ErrInvalidPatch            = "invalid_patch"
	ErrUnsupportedSource       = "unsupported_source"
	ErrUnsupportedCommand      = "unsupported_command"
	ErrRemoteSourceUnavailable = "remote_source_unavailable"
	ErrRevisionNotAvailable    = "revision_not_available"
	ErrAuthRequired            = "auth_required"
	ErrPermissionDenied        = "permission_denied"
	ErrEntitlementDenied       = "entitlement_denied"
	ErrRateLimited             = "rate_limited"
	ErrSourceNotFound          = "source_not_found"
	ErrAmbiguousSource         = "ambiguous_source"
	ErrInvalidSourceURI        = "invalid_source_uri"
	ErrInvalidSourceSelector   = "invalid_source_selector"
	ErrCacheMiss               = "cache_miss"
)

type AppError struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details,omitempty"`
}

func (e *AppError) Error() string {
	return e.Message
}

func NewError(code, message string) *AppError {
	return &AppError{Code: code, Message: message}
}

func ErrorCode(err error) string {
	var app *AppError
	if errors.As(err, &app) {
		return app.Code
	}
	return "general_failure"
}

func NormalizeError(err error) error {
	if err == nil {
		return nil
	}
	var app *AppError
	if errors.As(err, &app) {
		return app
	}
	var authErr *cloudauth.Error
	if errors.As(err, &authErr) {
		return &AppError{Code: authErr.Code, Message: authErr.Message, Details: authErr.Details}
	}
	var remErr *remotesource.Error
	if errors.As(err, &remErr) {
		return &AppError{Code: remErr.Code, Message: remErr.Message, Details: remErr.Details}
	}
	var patchErr *patch.Error
	if errors.As(err, &patchErr) {
		return NewError(patchErr.Code, patchErr.Message)
	}
	var vfsErr *vfs.Error
	if errors.As(err, &vfsErr) {
		var details map[string]any
		if len(vfsErr.Details) > 0 {
			details = make(map[string]any, len(vfsErr.Details))
			for key, value := range vfsErr.Details {
				details[key] = value
			}
		}
		return &AppError{Code: vfsErr.Code, Message: vfsErr.Message, Details: details}
	}
	if errors.Is(err, os.ErrNotExist) {
		return NewError(ErrConceptNotFound, "Concept not found")
	}
	if errors.Is(err, os.ErrExist) {
		return NewError(ErrConceptAlreadyExist, "Concept already exists")
	}
	if errors.Is(err, storage.ErrUnsafePath) {
		return NewError(ErrUnsafeSourcePath, err.Error())
	}
	if errors.Is(err, storage.ErrLockTimeout) {
		return NewError(ErrLockTimeout, err.Error())
	}
	if errors.Is(err, okf.ErrMissingFrontmatter) || errors.Is(err, okf.ErrInvalidFrontmatter) {
		return NewError(ErrOKFParse, err.Error())
	}
	if strings.Contains(err.Error(), "lock timeout") {
		return NewError(ErrLockTimeout, err.Error())
	}
	return err
}

func errorf(code, format string, args ...any) *AppError {
	return NewError(code, fmt.Sprintf(format, args...))
}

func revisionMismatch(path, expected, current string) *AppError {
	return &AppError{Code: ErrRevisionMismatch, Message: "Revision mismatch; read the document and reapply the intended edits using its revision", Details: map[string]any{"path": path, "expected_revision": expected, "current_revision": current}}
}
