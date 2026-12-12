package remotesource

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

const (
	SelectorDefault  = "default"
	SelectorRef      = "ref"
	SelectorRevision = "revision"

	ErrInvalidSourceURI        = "invalid_source_uri"
	ErrInvalidSourceSelector   = "invalid_source_selector"
	ErrSourceNotFound          = "source_not_found"
	ErrAmbiguousSource         = "ambiguous_source"
	ErrRevisionNotAvailable    = "revision_not_available"
	ErrAuthRequired            = "auth_required"
	ErrPermissionDenied        = "permission_denied"
	ErrEntitlementDenied       = "entitlement_denied"
	ErrRateLimited             = "rate_limited"
	ErrRemoteSourceUnavailable = "remote_source_unavailable"
	ErrCacheMiss               = "cache_miss"
	ErrSourceReadOnly          = "source_read_only"
	ErrValidationFailed        = "validation_failed"
	ErrConceptNotFound         = "concept_not_found"
	ErrInvalidPath             = "invalid_path"
)

var registrySlugPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$`)

// Error represents a Remote Source REST Contract v1 or cache error.
type Error struct {
	Code              string         `json:"code"`
	Message           string         `json:"message"`
	Details           map[string]any `json:"details,omitempty"`
	StatusCode        int            `json:"-"`
	RetryAfterSeconds int            `json:"-"`
}

func (e *Error) Error() string {
	return e.Message
}

// SourceURI is a parsed Hosted Source Projection Contract v1 URI: factile://<publisher>/<source>.
type SourceURI struct {
	Raw       string
	Publisher string
	Source    string
}

// Intent captures the mount descriptor intent for a factile:// remote source.
type Intent struct {
	MountPath   string
	Source      string
	Version     string
	Ref         string
	Revision    string
	VersionSet  bool
	RefSet      bool
	RevisionSet bool
	Writable    bool
}

// ParseSourceURI validates and parses a hosted Factile URI (factile://<publisher>/<source>).
func ParseSourceURI(raw string) (SourceURI, error) {
	if raw == "" || strings.TrimSpace(raw) != raw || hasControlChars(raw) {
		return SourceURI{}, &Error{
			Code:    ErrInvalidSourceURI,
			Message: fmt.Sprintf("Invalid hosted source URI: %s", raw),
			Details: map[string]any{"source_uri": raw},
		}
	}
	parsed, err := url.Parse(raw)
	if err != nil ||
		parsed.Scheme != "factile" ||
		parsed.User != nil ||
		parsed.Host == "" ||
		strings.Contains(parsed.Host, ":") ||
		parsed.RawQuery != "" ||
		parsed.Fragment != "" ||
		strings.Contains(raw, "?") ||
		strings.Contains(raw, "#") {
		return SourceURI{}, &Error{
			Code:    ErrInvalidSourceURI,
			Message: fmt.Sprintf("Invalid hosted source URI: %s", raw),
			Details: map[string]any{"source_uri": raw},
		}
	}
	publisher := parsed.Host
	sourceSlug := strings.TrimPrefix(parsed.Path, "/")
	if sourceSlug == "" || strings.Contains(sourceSlug, "/") || parsed.Path != "/"+sourceSlug {
		return SourceURI{}, &Error{
			Code:    ErrInvalidSourceURI,
			Message: fmt.Sprintf("Invalid hosted source URI: %s", raw),
			Details: map[string]any{"source_uri": raw},
		}
	}
	if !registrySlugPattern.MatchString(publisher) || !registrySlugPattern.MatchString(sourceSlug) {
		return SourceURI{}, &Error{
			Code:    ErrInvalidSourceURI,
			Message: fmt.Sprintf("Invalid hosted source URI: %s", raw),
			Details: map[string]any{"source_uri": raw},
		}
	}
	return SourceURI{
		Raw:       "factile://" + publisher + "/" + sourceSlug,
		Publisher: publisher,
		Source:    sourceSlug,
	}, nil
}

type parsedSelector struct {
	mode     string
	ref      string
	revision string
}

// ValidateMountIntent validates a factile:// mount descriptor's source URI, read-only rule, and selectors.
func ValidateMountIntent(intent Intent) error {
	_, _, err := validateIntent(intent)
	return err
}

func validateIntent(intent Intent) (SourceURI, parsedSelector, error) {
	if intent.Writable {
		return SourceURI{}, parsedSelector{}, &Error{
			Code:    ErrSourceReadOnly,
			Message: "Hosted Factile sources are always read-only.",
		}
	}
	uri, err := ParseSourceURI(intent.Source)
	if err != nil {
		return SourceURI{}, parsedSelector{}, err
	}
	if intent.VersionSet || strings.TrimSpace(intent.Version) != "" {
		return SourceURI{}, parsedSelector{}, &Error{
			Code:    ErrInvalidSourceSelector,
			Message: "Hosted Factile mounts use --ref or --revision rather than version selectors.",
			Details: map[string]any{"source_uri": uri.Raw},
		}
	}
	hasRef := intent.RefSet || intent.Ref != ""
	hasRevision := intent.RevisionSet || intent.Revision != ""
	if hasRef && hasRevision {
		return SourceURI{}, parsedSelector{}, &Error{
			Code:    ErrInvalidSourceSelector,
			Message: "ref and revision are mutually exclusive",
			Details: map[string]any{"source_uri": uri.Raw},
		}
	}
	if hasRef {
		if !validRemoteRef(intent.Ref) {
			return SourceURI{}, parsedSelector{}, &Error{
				Code:    ErrInvalidSourceSelector,
				Message: fmt.Sprintf("Invalid remote ref selector: %q", intent.Ref),
				Details: map[string]any{"source_uri": uri.Raw, "ref": intent.Ref},
			}
		}
		return uri, parsedSelector{mode: SelectorRef, ref: intent.Ref}, nil
	}
	if hasRevision {
		if !validRemoteRevision(intent.Revision) {
			return SourceURI{}, parsedSelector{}, &Error{
				Code:    ErrInvalidSourceSelector,
				Message: fmt.Sprintf("Invalid remote revision selector: %q", intent.Revision),
				Details: map[string]any{"source_uri": uri.Raw, "revision": intent.Revision},
			}
		}
		return uri, parsedSelector{mode: SelectorRevision, revision: intent.Revision}, nil
	}
	return uri, parsedSelector{mode: SelectorDefault}, nil
}

func validRemoteRef(ref string) bool {
	if ref == "" || strings.TrimSpace(ref) != ref || hasControlChars(ref) {
		return false
	}
	if strings.ContainsAny(ref, "/\\ \t\r\n?#") || strings.Contains(ref, "..") {
		return false
	}
	return true
}

func validRemoteRevision(rev string) bool {
	if rev == "" || strings.TrimSpace(rev) != rev || hasControlChars(rev) {
		return false
	}
	if strings.ContainsAny(rev, "/\\ \t\r\n?#") || strings.Contains(rev, "..") {
		return false
	}
	return true
}

func hasControlChars(value string) bool {
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}
