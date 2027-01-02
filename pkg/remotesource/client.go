package remotesource

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/factile/factile/pkg/cloudauth"
	"github.com/factile/factile/pkg/vfs"
)

const maxRemoteBodyBytes = 16 << 20

// Client implements the Remote Source REST Contract v1 against a Factile server.
type Client struct {
	Auth         *cloudauth.Client
	ServerURL    string
	projectToken *cloudauth.ActiveToken
}

// NewDefaultClient creates a remote source client backed by the default cloudauth client.
func NewDefaultClient() (*Client, error) {
	authClient, err := cloudauth.NewDefaultClient()
	if err != nil {
		return nil, err
	}
	return &Client{Auth: authClient}, nil
}

// ResponseMeta captures Remote Source REST Contract v1 transport headers.
type ResponseMeta struct {
	StatusCode     int
	SourceRevision string
	SourceETag     string
	RetryAfter     int
}

type ResolveRequest struct {
	SourceURI             string
	Ref                   string
	Revision              string
	MountPath             string
	CacheMode             string
	IfNoneMatch           string
	IncludeBundleMetadata bool
}

type ResolveSourceInfo struct {
	SourceURI      string              `json:"source_uri"`
	Kind           string              `json:"kind"`
	Publisher      string              `json:"publisher,omitempty"`
	Source         string              `json:"source,omitempty"`
	Title          string              `json:"title,omitempty"`
	Description    string              `json:"description,omitempty"`
	DefaultRef     string              `json:"default_ref,omitempty"`
	Visibility     string              `json:"visibility"`
	Profile        string              `json:"profile,omitempty"`
	BundleMetadata *vfs.BundleMetadata `json:"bundle_metadata,omitempty"`
}

type ResolvedRevisionInfo struct {
	Ref         string `json:"ref,omitempty"`
	Revision    string `json:"revision"`
	ContentHash string `json:"content_hash"`
	ResolvedAt  string `json:"resolved_at"`
}

type ResolveCacheInfo struct {
	Status      string `json:"status"`
	ETag        string `json:"etag,omitempty"`
	TTLSeconds  int    `json:"ttl_seconds,omitempty"`
	MatchedETag *bool  `json:"matched_etag,omitempty"`
}

type ResolveLockInfo struct {
	Source      string `json:"source"`
	Kind        string `json:"kind"`
	Ref         string `json:"ref,omitempty"`
	Revision    string `json:"revision"`
	ContentHash string `json:"content_hash"`
	ResolvedAt  string `json:"resolved_at"`
	MountPath   string `json:"mount_path,omitempty"`
}

type ResolveResponse struct {
	Source   ResolveSourceInfo    `json:"source"`
	Resolved ResolvedRevisionInfo `json:"resolved"`
	Cache    ResolveCacheInfo     `json:"cache"`
	Lock     ResolveLockInfo      `json:"lock"`
}

type ListRequest struct {
	SourceURI   string
	Path        string
	Ref         string
	Revision    string
	Brief       bool
	CacheMode   string
	IfNoneMatch string
	View        string
}

type FolderSummary struct {
	Path        string `json:"path"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
}

type DocumentSummary struct {
	Path        string   `json:"path"`
	Type        string   `json:"type,omitempty"`
	Title       string   `json:"title,omitempty"`
	Description string   `json:"description,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	Resource    string   `json:"resource,omitempty"`
	Revision    string   `json:"revision,omitempty"`
}

type ListResponse struct {
	Path      string            `json:"path"`
	Folders   []FolderSummary   `json:"folders,omitempty"`
	Documents []DocumentSummary `json:"documents,omitempty"`
	Cards     []map[string]any  `json:"cards,omitempty"`
}

type StatRequest struct {
	SourceURI   string
	Path        string
	Ref         string
	Revision    string
	CacheMode   string
	IfNoneMatch string
}

type StatResponse struct {
	Card map[string]any `json:"card"`
}

type ReadRequest struct {
	SourceURI     string
	Path          string
	Ref           string
	Revision      string
	CacheMode     string
	IfNoneMatch   string
	IncludeReview bool
	EvaluatedAt   string
}

type ConceptPayload struct {
	Path        string         `json:"path"`
	ConceptID   string         `json:"concept_id"`
	Revision    string         `json:"revision"`
	Frontmatter map[string]any `json:"frontmatter"`
	Markdown    string         `json:"markdown"`
}

type ReadResponse struct {
	Concept ConceptPayload `json:"concept"`
}

type SearchRequest struct {
	SourceURI   string `json:"source_uri"`
	Path        string `json:"path"`
	Query       string `json:"query"`
	Ref         string `json:"ref,omitempty"`
	Revision    string `json:"revision,omitempty"`
	CacheMode   string `json:"cache_mode,omitempty"`
	IfNoneMatch string `json:"if_none_match,omitempty"`
	View        string `json:"view,omitempty"`
}

type ContextRequest struct {
	SourceURI   string `json:"source_uri"`
	Path        string `json:"path"`
	Query       string `json:"query"`
	MaxTokens   int    `json:"max_tokens,omitempty"`
	Depth       int    `json:"depth,omitempty"`
	CurrentOnly bool   `json:"current_only,omitempty"`
	EvaluatedAt string `json:"evaluated_at,omitempty"`
	Ref         string `json:"ref,omitempty"`
	Revision    string `json:"revision,omitempty"`
	CacheMode   string `json:"cache_mode,omitempty"`
	IfNoneMatch string `json:"if_none_match,omitempty"`
	View        string `json:"view,omitempty"`
}

type GraphRequest struct {
	SourceURI   string
	Path        string
	Depth       int
	Ref         string
	Revision    string
	CacheMode   string
	IfNoneMatch string
	View        string
}

type ValidateRequest struct {
	SourceURI   string
	Path        string
	Ref         string
	Revision    string
	CacheMode   string
	IfNoneMatch string
	View        string
}

type ValidateIssue struct {
	Severity  string         `json:"severity"`
	Code      string         `json:"code"`
	Message   string         `json:"message"`
	Path      string         `json:"path,omitempty"`
	ConceptID string         `json:"concept_id,omitempty"`
	Details   map[string]any `json:"details,omitempty"`
}

type ValidateResponse struct {
	Path   string          `json:"path"`
	Valid  bool            `json:"valid"`
	Issues []ValidateIssue `json:"issues"`
}

// Server resolves the configured Factile server base URL.
func (c *Client) Server() (string, error) {
	if c == nil || c.Auth == nil {
		return "", &Error{Code: ErrRemoteSourceUnavailable, Message: "Remote source client is not initialized."}
	}
	server, err := c.Auth.ResolveServer(c.ServerURL)
	if err != nil {
		return "", mapAuthError(err)
	}
	return server, nil
}

func (c *Client) Resolve(ctx context.Context, req ResolveRequest) (ResolveResponse, ResponseMeta, error) {
	if _, err := ParseSourceURI(req.SourceURI); err != nil {
		return ResolveResponse{}, ResponseMeta{}, err
	}
	if req.Ref != "" && req.Revision != "" {
		return ResolveResponse{}, ResponseMeta{}, &Error{
			Code:    ErrInvalidSourceSelector,
			Message: "ref and revision are mutually exclusive",
			Details: map[string]any{"source_uri": req.SourceURI},
		}
	}
	query := url.Values{"source_uri": {req.SourceURI}}
	setIfNotEmpty(query, "ref", req.Ref)
	setIfNotEmpty(query, "revision", req.Revision)
	setIfNotEmpty(query, "mount_path", req.MountPath)
	setIfNotEmpty(query, "cache_mode", req.CacheMode)
	setIfNotEmpty(query, "if_none_match", req.IfNoneMatch)
	if req.IncludeBundleMetadata {
		query.Set("include_bundle_metadata", "true")
	}
	var out ResolveResponse
	meta, err := c.doJSON(ctx, http.MethodGet, "/api/v1/sources/resolve", query, nil, req.SourceURI, &out)
	return out, meta, err
}

func (c *Client) List(ctx context.Context, req ListRequest) (ListResponse, ResponseMeta, error) {
	if _, err := ParseSourceURI(req.SourceURI); err != nil {
		return ListResponse{}, ResponseMeta{}, err
	}
	if req.Ref != "" && req.Revision != "" {
		return ListResponse{}, ResponseMeta{}, &Error{
			Code:    ErrInvalidSourceSelector,
			Message: "ref and revision are mutually exclusive",
			Details: map[string]any{"source_uri": req.SourceURI},
		}
	}
	p := req.Path
	if p == "" {
		p = "/"
	}
	query := url.Values{
		"source_uri": {req.SourceURI},
		"path":       {p},
	}
	setIfNotEmpty(query, "ref", req.Ref)
	setIfNotEmpty(query, "revision", req.Revision)
	setIfNotEmpty(query, "cache_mode", req.CacheMode)
	setIfNotEmpty(query, "if_none_match", req.IfNoneMatch)
	setIfNotEmpty(query, "view", req.View)
	if req.Brief {
		query.Set("brief", "true")
	}
	var out ListResponse
	// Full project listings omit cards. Distinguish omission from an explicit
	// null, which is invalid for an array field.
	if c.projectToken != nil && !req.Brief {
		out.Cards = []map[string]any{}
	}
	meta, err := c.doJSON(ctx, http.MethodGet, "/api/v1/reader/list", query, nil, req.SourceURI, &out)
	if err == nil && c.projectToken != nil && !req.Brief && out.Cards == nil {
		return ListResponse{}, meta, &Error{Code: ErrRemoteSourceUnavailable, Message: "Invalid cards in project directory listing."}
	}
	return out, meta, err
}

func (c *Client) Stat(ctx context.Context, req StatRequest) (StatResponse, ResponseMeta, error) {
	if _, err := ParseSourceURI(req.SourceURI); err != nil {
		return StatResponse{}, ResponseMeta{}, err
	}
	p := req.Path
	if p == "" {
		p = "/"
	}
	query := url.Values{
		"source_uri": {req.SourceURI},
		"path":       {p},
	}
	setIfNotEmpty(query, "ref", req.Ref)
	setIfNotEmpty(query, "revision", req.Revision)
	setIfNotEmpty(query, "cache_mode", req.CacheMode)
	setIfNotEmpty(query, "if_none_match", req.IfNoneMatch)
	var out StatResponse
	meta, err := c.doJSON(ctx, http.MethodGet, "/api/v1/reader/stat", query, nil, req.SourceURI, &out)
	return out, meta, err
}

func (c *Client) Read(ctx context.Context, req ReadRequest) (ReadResponse, ResponseMeta, error) {
	if _, err := ParseSourceURI(req.SourceURI); err != nil {
		return ReadResponse{}, ResponseMeta{}, err
	}
	if req.Ref != "" && req.Revision != "" {
		return ReadResponse{}, ResponseMeta{}, &Error{
			Code:    ErrInvalidSourceSelector,
			Message: "ref and revision are mutually exclusive",
			Details: map[string]any{"source_uri": req.SourceURI},
		}
	}
	query := url.Values{
		"source_uri": {req.SourceURI},
		"path":       {req.Path},
	}
	setIfNotEmpty(query, "ref", req.Ref)
	setIfNotEmpty(query, "revision", req.Revision)
	setIfNotEmpty(query, "cache_mode", req.CacheMode)
	setIfNotEmpty(query, "if_none_match", req.IfNoneMatch)
	if req.IncludeReview {
		query.Set("include_review", "true")
	}
	setIfNotEmpty(query, "evaluated_at", req.EvaluatedAt)
	// An empty Markdown body is valid. An omitted or null body must never
	// become an approved empty document.
	var out struct {
		Concept struct {
			ConceptPayload
			Markdown *string `json:"markdown"`
		} `json:"concept"`
	}
	meta, err := c.doJSON(ctx, http.MethodGet, "/api/v1/reader/read", query, nil, req.SourceURI, &out)
	if err != nil {
		return ReadResponse{}, meta, err
	}
	if c.projectToken != nil && (out.Concept.Markdown == nil || out.Concept.Frontmatter == nil) {
		return ReadResponse{}, meta, &Error{Code: ErrRemoteSourceUnavailable, Message: "Incomplete project document."}
	}
	concept := out.Concept.ConceptPayload
	if out.Concept.Markdown != nil {
		concept.Markdown = *out.Concept.Markdown
	}
	return ReadResponse{Concept: concept}, meta, nil
}

func (c *Client) Search(ctx context.Context, req SearchRequest) (map[string]any, ResponseMeta, error) {
	if _, err := ParseSourceURI(req.SourceURI); err != nil {
		return nil, ResponseMeta{}, err
	}
	if req.Path == "" {
		req.Path = "/"
	}
	var out map[string]any
	meta, err := c.doJSON(ctx, http.MethodPost, "/api/v1/reader/search", nil, req, req.SourceURI, &out)
	return out, meta, err
}

func (c *Client) Context(ctx context.Context, req ContextRequest) (map[string]any, ResponseMeta, error) {
	if _, err := ParseSourceURI(req.SourceURI); err != nil {
		return nil, ResponseMeta{}, err
	}
	if req.Path == "" {
		req.Path = "/"
	}
	var out map[string]any
	meta, err := c.doJSON(ctx, http.MethodPost, "/api/v1/reader/context", nil, req, req.SourceURI, &out)
	return out, meta, err
}

func (c *Client) Graph(ctx context.Context, req GraphRequest) (map[string]any, ResponseMeta, error) {
	if _, err := ParseSourceURI(req.SourceURI); err != nil {
		return nil, ResponseMeta{}, err
	}
	p := req.Path
	if p == "" {
		p = "/"
	}
	query := url.Values{
		"source_uri": {req.SourceURI},
		"path":       {p},
	}
	if req.Depth > 0 {
		query.Set("depth", strconv.Itoa(req.Depth))
	}
	setIfNotEmpty(query, "ref", req.Ref)
	setIfNotEmpty(query, "revision", req.Revision)
	setIfNotEmpty(query, "cache_mode", req.CacheMode)
	setIfNotEmpty(query, "if_none_match", req.IfNoneMatch)
	setIfNotEmpty(query, "view", req.View)
	var out map[string]any
	meta, err := c.doJSON(ctx, http.MethodGet, "/api/v1/reader/graph", query, nil, req.SourceURI, &out)
	return out, meta, err
}

func (c *Client) Validate(ctx context.Context, req ValidateRequest) (ValidateResponse, ResponseMeta, error) {
	if _, err := ParseSourceURI(req.SourceURI); err != nil {
		return ValidateResponse{}, ResponseMeta{}, err
	}
	p := req.Path
	if p == "" {
		p = "/"
	}
	query := url.Values{
		"source_uri": {req.SourceURI},
		"path":       {p},
	}
	setIfNotEmpty(query, "ref", req.Ref)
	setIfNotEmpty(query, "revision", req.Revision)
	setIfNotEmpty(query, "cache_mode", req.CacheMode)
	setIfNotEmpty(query, "if_none_match", req.IfNoneMatch)
	setIfNotEmpty(query, "view", req.View)
	var out ValidateResponse
	meta, err := c.doJSON(ctx, http.MethodGet, "/api/v1/reader/validate", query, nil, req.SourceURI, &out)
	return out, meta, err
}

func (c *Client) doJSON(
	ctx context.Context,
	method string,
	endpointPath string,
	query url.Values,
	payload any,
	sourceURI string,
	out any,
) (ResponseMeta, error) {
	return c.doJSONWithKey(ctx, method, endpointPath, query, payload, sourceURI, out, "")
}

func (c *Client) doJSONWithKey(ctx context.Context, method, endpointPath string, query url.Values, payload any, sourceURI string, out any, key string) (ResponseMeta, error) {
	server, err := c.Server()
	if err != nil {
		return ResponseMeta{}, err
	}
	var tok cloudauth.ActiveToken
	hasToken := c.projectToken != nil
	if hasToken {
		tok = *c.projectToken
	} else {
		tok, hasToken, err = c.Auth.OptionalToken(ctx, server)
		if err != nil {
			return ResponseMeta{}, mapAuthError(err)
		}
	}

	var encodedBody []byte
	if payload != nil {
		encodedBody, err = json.Marshal(payload)
		if err != nil {
			return ResponseMeta{}, &Error{Code: ErrValidationFailed, Message: "Failed to encode remote source request."}
		}
	}

	endpoint := server + endpointPath
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}

	for attempt := 0; attempt < 2; attempt++ {
		var bodyReader io.Reader
		if encodedBody != nil {
			bodyReader = bytes.NewReader(encodedBody)
		}
		httpReq, err := http.NewRequestWithContext(ctx, method, endpoint, bodyReader)
		if err != nil {
			return ResponseMeta{}, &Error{Code: ErrValidationFailed, Message: "Invalid remote source request URL."}
		}
		httpReq.Header.Set("Accept", "application/json")
		if key != "" {
			httpReq.Header.Set("Idempotency-Key", key)
		}
		if encodedBody != nil {
			httpReq.Header.Set("Content-Type", "application/json")
		}
		if hasToken && tok.AccessToken != "" {
			httpReq.Header.Set("Authorization", "Bearer "+tok.AccessToken)
			if tok.OrganizationID != "" {
				httpReq.Header.Set("Factile-Organization-Id", tok.OrganizationID)
			}
		}

		resp, err := c.Auth.HTTPClient.Do(httpReq)
		if err != nil {
			return ResponseMeta{}, &Error{
				Code:    ErrRemoteSourceUnavailable,
				Message: fmt.Sprintf("Could not reach Factile server %s: %v", server, err),
				Details: map[string]any{"source_uri": sourceURI},
			}
		}
		rawBody, readErr := io.ReadAll(io.LimitReader(resp.Body, maxRemoteBodyBytes+1))
		resp.Body.Close()
		if readErr != nil {
			return ResponseMeta{}, &Error{
				Code:    ErrRemoteSourceUnavailable,
				Message: "Failed to read remote source response.",
				Details: map[string]any{"source_uri": sourceURI},
			}
		}
		if len(rawBody) > maxRemoteBodyBytes {
			return ResponseMeta{}, &Error{
				Code:    ErrRemoteSourceUnavailable,
				Message: "Remote source response exceeded maximum size limit.",
				Details: map[string]any{"source_uri": sourceURI},
			}
		}

		meta := ResponseMeta{
			StatusCode:     resp.StatusCode,
			SourceRevision: strings.TrimSpace(resp.Header.Get("Factile-Source-Revision")),
			SourceETag:     strings.TrimSpace(resp.Header.Get("Factile-Source-ETag")),
		}
		if retryAfter := strings.TrimSpace(resp.Header.Get("Retry-After")); retryAfter != "" {
			if seconds, parseErr := strconv.Atoi(retryAfter); parseErr == nil && seconds >= 0 {
				meta.RetryAfter = seconds
			}
		}

		if resp.StatusCode == http.StatusUnauthorized && attempt == 0 && hasToken && tok.Source == "stored" {
			refreshed, refreshErr := c.Auth.ForceRefreshFor(ctx, server, c.projectToken)
			if refreshErr != nil {
				return meta, mapAuthError(refreshErr)
			}
			if c.projectToken != nil {
				refreshed.OrganizationID = tok.OrganizationID
				*c.projectToken = refreshed
			}
			tok = refreshed
			continue
		}

		if resp.StatusCode >= 400 {
			return meta, parseRemoteError(resp.StatusCode, rawBody, meta, sourceURI, hasToken)
		}

		dec := json.NewDecoder(bytes.NewReader(rawBody))
		dec.UseNumber()
		if err := dec.Decode(out); err != nil || (c.projectToken != nil && dec.Decode(new(any)) != io.EOF) {
			return meta, &Error{
				Code:    ErrRemoteSourceUnavailable,
				Message: "Malformed JSON response from remote source.",
				Details: map[string]any{"source_uri": sourceURI},
			}
		}
		return meta, nil
	}

	return ResponseMeta{}, &Error{
		Code:    ErrAuthRequired,
		Message: fmt.Sprintf("Authentication required for %s. Run 'factile auth login' to sign in.", sourceURI),
		Details: map[string]any{"source_uri": sourceURI},
	}
}

func parseRemoteError(status int, body []byte, meta ResponseMeta, sourceURI string, authenticated bool) *Error {
	var envelope struct {
		Error *struct {
			Code    string         `json:"code"`
			Message string         `json:"message"`
			Details map[string]any `json:"details"`
		} `json:"error"`
		Detail string `json:"detail"`
	}
	if len(body) > 0 {
		dec := json.NewDecoder(bytes.NewReader(body))
		dec.UseNumber()
		_ = dec.Decode(&envelope)
	}

	code := ""
	message := ""
	var details map[string]any
	if envelope.Error != nil {
		code = strings.TrimSpace(envelope.Error.Code)
		message = strings.TrimSpace(envelope.Error.Message)
		details = normalizeNumberMap(envelope.Error.Details)
	}
	if message == "" && strings.TrimSpace(envelope.Detail) != "" {
		message = strings.TrimSpace(envelope.Detail)
	}
	if code == "" {
		switch status {
		case http.StatusUnauthorized:
			code = ErrAuthRequired
		case http.StatusForbidden:
			code = ErrPermissionDenied
		case http.StatusNotFound:
			code = ErrSourceNotFound
		case http.StatusConflict:
			code = ErrAmbiguousSource
		case http.StatusTooManyRequests:
			code = ErrRateLimited
		case http.StatusBadRequest, http.StatusUnprocessableEntity:
			code = ErrValidationFailed
		default:
			if status >= 500 {
				code = ErrRemoteSourceUnavailable
			} else {
				code = ErrValidationFailed
			}
		}
	}
	if details == nil && sourceURI != "" {
		details = map[string]any{"source_uri": sourceURI}
	}
	if code == ErrAuthRequired {
		if !authenticated {
			if message == "" {
				message = fmt.Sprintf("Authentication required for %s.", sourceURI)
			}
			if !strings.Contains(message, "factile auth login") {
				message = strings.TrimRight(message, ".") + ". Run 'factile auth login' to sign in."
			}
		} else if !strings.Contains(message, "factile auth login") {
			if message == "" {
				message = fmt.Sprintf("Authentication failed for %s.", sourceURI)
			}
			message = strings.TrimRight(message, ".") + ". Run 'factile auth login' to sign in again."
		}
	} else if code == ErrSourceNotFound && !authenticated && sourceURI != "" {
		if message == "" {
			message = fmt.Sprintf("Remote source not found: %s.", sourceURI)
		}
		if !strings.Contains(message, "factile auth login") {
			message = strings.TrimRight(message, ".") + ". If this is a private source, run 'factile auth login'."
		}
	} else if code == ErrRateLimited && meta.RetryAfter > 0 {
		if details == nil {
			details = map[string]any{}
		}
		if _, ok := details["retry_after_seconds"]; !ok {
			details["retry_after_seconds"] = meta.RetryAfter
		}
	}
	if message == "" {
		message = fmt.Sprintf("Remote source request failed (HTTP %d).", status)
	}
	return &Error{
		Code:              code,
		Message:           message,
		Details:           details,
		StatusCode:        status,
		RetryAfterSeconds: meta.RetryAfter,
	}
}

func mapAuthError(err error) *Error {
	if err == nil {
		return nil
	}
	var remErr *Error
	if errors.As(err, &remErr) {
		return remErr
	}
	var authErr *cloudauth.Error
	if errors.As(err, &authErr) {
		return &Error{
			Code:    authErr.Code,
			Message: authErr.Message,
			Details: authErr.Details,
		}
	}
	return &Error{
		Code:    ErrRemoteSourceUnavailable,
		Message: err.Error(),
	}
}

func setIfNotEmpty(values url.Values, key, val string) {
	if strings.TrimSpace(val) != "" {
		values.Set(key, strings.TrimSpace(val))
	}
}

func normalizeJSONNumbers(value any) any {
	switch typed := value.(type) {
	case json.Number:
		if i, err := typed.Int64(); err == nil {
			return i
		}
		if f, err := typed.Float64(); err == nil {
			return f
		}
		return typed.String()
	case map[string]any:
		return normalizeNumberMap(typed)
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = normalizeJSONNumbers(item)
		}
		return out
	default:
		return value
	}
}

func normalizeNumberMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = normalizeJSONNumbers(v)
	}
	return out
}
