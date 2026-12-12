package publisher

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/factile/factile/pkg/cloudauth"
	"github.com/factile/factile/pkg/factile"
	"github.com/factile/factile/pkg/remotesource"
)

const maxPublisherResponseBytes = 4 << 20

var channelSlugPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$`)

// Client publishes validated OKF bundle archives to a Factile server's /api/v1/publisher API.
type Client struct {
	Auth      *cloudauth.Client
	ServerURL string
}

// NewDefaultClient creates a publisher client backed by the default cloudauth client.
func NewDefaultClient() (*Client, error) {
	authClient, err := cloudauth.NewDefaultClient()
	if err != nil {
		return nil, err
	}
	return &Client{Auth: authClient}, nil
}

// PublishOptions configures factile publish.
type PublishOptions struct {
	BundleDir   string
	Target      string // factile://<publisher>/<bundle>
	Channel     string // default "stable" when !NoPromote
	NoPromote   bool
	Visibility  string // "", "private", "public"
	Server      string
	Org         string
	Title       string
	Description string
	DryRun      bool
}

// ValidationSummary summarizes server or local validation counts.
type ValidationSummary struct {
	Valid        bool                      `json:"valid"`
	IssueCount   int                       `json:"issue_count"`
	ErrorCount   int                       `json:"error_count"`
	WarningCount int                       `json:"warning_count"`
	Issues       []factile.ValidationIssue `json:"issues,omitempty"`
}

// PublishResult is the safe, secret-free output of factile publish.
type PublishResult struct {
	DryRun           bool              `json:"dry_run"`
	SourceURI        string            `json:"source_uri"`
	Publisher        string            `json:"publisher"`
	Bundle           string            `json:"bundle"`
	BundleDir        string            `json:"bundle_dir"`
	Server           string            `json:"server,omitempty"`
	Revision         string            `json:"revision,omitempty"`
	ContentHash      string            `json:"content_hash"`
	ArtifactBytes    int               `json:"artifact_bytes"`
	ExpandedBytes    int               `json:"expanded_bytes"`
	FileCount        int               `json:"file_count"`
	ConceptCount     int               `json:"concept_count"`
	Channel          string            `json:"channel,omitempty"`
	Promoted         bool              `json:"promoted"`
	Visibility       string            `json:"visibility,omitempty"`
	CreatedNamespace bool              `json:"created_namespace,omitempty"`
	CreatedBundle    bool              `json:"created_bundle,omitempty"`
	Validation       ValidationSummary `json:"validation"`
}

// Publish runs local OKF preflight and deterministic archive packaging, then (unless DryRun)
// uploads the archive to Factile Cloud, promotes the target channel, and updates visibility.
func (c *Client) Publish(ctx context.Context, opts PublishOptions) (PublishResult, error) {
	uri, err := remotesource.ParseSourceURI(strings.TrimSpace(opts.Target))
	if err != nil {
		return PublishResult{}, factile.NormalizeError(err)
	}

	channel := strings.TrimSpace(opts.Channel)
	if !opts.NoPromote && channel == "" {
		channel = "stable"
	}
	if !opts.NoPromote && !channelSlugPattern.MatchString(channel) {
		return PublishResult{}, factile.NewError(factile.ErrValidationFailed, fmt.Sprintf("Invalid channel slug: %q", channel))
	}
	if opts.NoPromote {
		channel = ""
	}

	visibility := strings.TrimSpace(opts.Visibility)
	if visibility != "" && visibility != "private" && visibility != "public" {
		return PublishResult{}, factile.NewError(factile.ErrValidationFailed, "Visibility must be 'private' or 'public'.")
	}
	if visibility != "" && opts.NoPromote {
		return PublishResult{}, factile.NewError(factile.ErrValidationFailed, "Setting --visibility requires promoting a ready channel (cannot combine with --no-promote).")
	}

	prepared, err := PrepareBundle(ctx, opts.BundleDir)
	if err != nil {
		return PublishResult{}, err
	}

	localSummary := summarizeIssues(prepared.Issues)
	result := PublishResult{
		DryRun:        opts.DryRun,
		SourceURI:     uri.Raw,
		Publisher:     uri.Publisher,
		Bundle:        uri.Source,
		BundleDir:     prepared.BundleDir,
		ContentHash:   prepared.ContentHash,
		ArtifactBytes: prepared.ArtifactBytes,
		ExpandedBytes: prepared.ExpandedBytes,
		FileCount:     prepared.FileCount,
		ConceptCount:  prepared.ConceptCount,
		Channel:       channel,
		Visibility:    visibility,
		Validation:    localSummary,
	}

	if opts.DryRun {
		if c != nil && c.Auth != nil {
			if srv, srvErr := c.resolveServer(opts.Server); srvErr == nil {
				result.Server = srv
			}
		}
		return result, nil
	}

	if c == nil || c.Auth == nil {
		return PublishResult{}, factile.NewError(factile.ErrRemoteSourceUnavailable, "Publisher client is not initialized.")
	}
	server, err := c.resolveServer(opts.Server)
	if err != nil {
		return PublishResult{}, err
	}
	result.Server = server

	tok, err := c.Auth.EnsureToken(ctx, server)
	if err != nil {
		return PublishResult{}, factile.NormalizeError(err)
	}
	orgID := tok.OrganizationID
	if strings.TrimSpace(opts.Org) != "" {
		resolvedOrgID, resolveErr := c.resolveOrgID(ctx, server, tok, strings.TrimSpace(opts.Org))
		if resolveErr != nil {
			return PublishResult{}, resolveErr
		}
		orgID = resolvedOrgID
	}

	session := &publishSession{
		client: c,
		server: server,
		token:  tok,
		orgID:  orgID,
	}

	// 1. Ensure publisher namespace exists in this organization.
	nsPath := "/api/v1/publisher/namespaces/" + url.PathEscape(uri.Publisher)
	var nsResp map[string]any
	status, err := session.doJSON(ctx, http.MethodGet, nsPath, nil, "", &nsResp)
	if err != nil {
		if status == http.StatusNotFound {
			createBody := map[string]any{
				"publisher_slug": uri.Publisher,
				"display_name":   displayNameFromSlug(uri.Publisher),
			}
			if _, createErr := session.doJSON(ctx, http.MethodPost, "/api/v1/publisher/namespaces", createBody, "", &nsResp); createErr != nil {
				return PublishResult{}, createErr
			}
			result.CreatedNamespace = true
		} else {
			return PublishResult{}, err
		}
	}

	// 2. Ensure bundle exists under the publisher namespace.
	bundlePath := fmt.Sprintf("/api/v1/publisher/bundles/%s/%s", url.PathEscape(uri.Publisher), url.PathEscape(uri.Source))
	var bundleResp struct {
		Visibility     string `json:"visibility"`
		DefaultChannel string `json:"default_channel"`
		Title          string `json:"title"`
		Description    string `json:"description"`
	}
	status, err = session.doJSON(ctx, http.MethodGet, bundlePath, nil, "", &bundleResp)
	if err != nil {
		if status == http.StatusNotFound {
			bundleTitle := strings.TrimSpace(opts.Title)
			if bundleTitle == "" {
				bundleTitle = prepared.Title
			}
			if bundleTitle == "" {
				bundleTitle = displayNameFromSlug(uri.Source)
			}
			bundleDesc := strings.TrimSpace(opts.Description)
			if bundleDesc == "" {
				bundleDesc = prepared.Description
			}
			defaultChannel := channel
			if defaultChannel == "" {
				defaultChannel = "stable"
			}
			createBundleBody := map[string]any{
				"publisher_slug":  uri.Publisher,
				"bundle_slug":     uri.Source,
				"title":           bundleTitle,
				"description":     bundleDesc,
				"visibility":      "draft",
				"default_channel": defaultChannel,
			}
			if _, createErr := session.doJSON(ctx, http.MethodPost, "/api/v1/publisher/bundles", createBundleBody, "", &bundleResp); createErr != nil {
				return PublishResult{}, createErr
			}
			result.CreatedBundle = true
		} else {
			return PublishResult{}, err
		}
	}

	// 3. Upload deterministic archive with Idempotency-Key.
	uploadPath := bundlePath + "/revisions"
	uploadKey := fmt.Sprintf("publish:%s/%s:%s", uri.Publisher, uri.Source, prepared.ContentHash)
	var revResp struct {
		Revision    string `json:"revision"`
		Status      string `json:"status"`
		ContentHash string `json:"content_hash"`
		Validation  *struct {
			Valid        bool `json:"valid"`
			IssueCount   int  `json:"issue_count"`
			ErrorCount   int  `json:"error_count"`
			WarningCount int  `json:"warning_count"`
		} `json:"validation"`
	}
	if err := session.uploadArchive(ctx, uploadPath, uploadKey, prepared.Archive, &revResp); err != nil {
		return PublishResult{}, err
	}

	result.Revision = revResp.Revision
	if revResp.ContentHash != "" {
		result.ContentHash = revResp.ContentHash
	}
	if revResp.Validation != nil {
		result.Validation = ValidationSummary{
			Valid:        revResp.Validation.Valid,
			IssueCount:   revResp.Validation.IssueCount,
			ErrorCount:   revResp.Validation.ErrorCount,
			WarningCount: revResp.Validation.WarningCount,
			Issues:       prepared.Issues,
		}
	}

	// Never move channels or change visibility if the server marked the revision failed!
	if revResp.Status != "ready" {
		issues := session.fetchRevisionValidationIssues(ctx, bundlePath, revResp.Revision)
		msg := fmt.Sprintf("Server rejected bundle revision %s (status=%s); channel was not promoted.", revResp.Revision, revResp.Status)
		if len(issues) > 0 {
			msg = formatServerValidationErrorMessage(revResp.Revision, issues)
		}
		return PublishResult{}, &factile.AppError{
			Code:    ErrOKFValidationFailed,
			Message: msg,
			Details: map[string]any{
				"source_uri": uri.Raw,
				"revision":   revResp.Revision,
				"status":     revResp.Status,
				"issues":     issues,
			},
		}
	}

	// 4. Promote channel (if enabled).
	if channel != "" {
		promotePath := fmt.Sprintf("%s/channels/%s/promote", bundlePath, url.PathEscape(channel))
		promoteKey := fmt.Sprintf("promote:%s/%s:%s:%s", uri.Publisher, uri.Source, channel, revResp.Revision)
		var promoteResp map[string]any
		if _, err := session.doJSON(ctx, http.MethodPost, promotePath, map[string]any{"revision": revResp.Revision}, promoteKey, &promoteResp); err != nil {
			return PublishResult{}, err
		}
		result.Promoted = true
	}

	// 5. Update visibility (or explicit title/description metadata) after promotion.
	patchBody := map[string]any{}
	if visibility != "" && visibility != bundleResp.Visibility {
		patchBody["visibility"] = visibility
	}
	if strings.TrimSpace(opts.Title) != "" && strings.TrimSpace(opts.Title) != bundleResp.Title {
		patchBody["title"] = strings.TrimSpace(opts.Title)
	}
	if strings.TrimSpace(opts.Description) != "" && strings.TrimSpace(opts.Description) != bundleResp.Description {
		patchBody["description"] = strings.TrimSpace(opts.Description)
	}
	if len(patchBody) > 0 {
		var patched struct {
			Visibility string `json:"visibility"`
		}
		if _, err := session.doJSON(ctx, http.MethodPatch, bundlePath, patchBody, "", &patched); err != nil {
			return PublishResult{}, err
		}
		if patched.Visibility != "" {
			result.Visibility = patched.Visibility
		}
	} else if result.Visibility == "" {
		result.Visibility = bundleResp.Visibility
	}

	return result, nil
}

func (c *Client) resolveServer(explicit string) (string, error) {
	raw := strings.TrimSpace(explicit)
	if raw == "" {
		raw = strings.TrimSpace(c.ServerURL)
	}
	srv, err := c.Auth.ResolveServer(raw)
	if err != nil {
		return "", factile.NormalizeError(err)
	}
	return srv, nil
}

func (c *Client) resolveOrgID(ctx context.Context, server string, tok cloudauth.ActiveToken, orgSlug string) (string, error) {
	principal, err := c.Auth.FetchPrincipal(ctx, server, tok.AccessToken, "")
	if err != nil {
		return "", factile.NormalizeError(err)
	}
	for _, org := range principal.Organizations {
		if strings.EqualFold(org.Slug, orgSlug) || org.OrganizationID == orgSlug {
			return org.OrganizationID, nil
		}
	}
	return "", factile.NewError(factile.ErrPermissionDenied, fmt.Sprintf("Organization %q was not found in your active Factile memberships.", orgSlug))
}

type publishSession struct {
	client *Client
	server string
	token  cloudauth.ActiveToken
	orgID  string
}

func (s *publishSession) doJSON(
	ctx context.Context,
	method string,
	endpointPath string,
	body any,
	idempotencyKey string,
	out any,
) (int, error) {
	var encoded []byte
	var err error
	if body != nil {
		encoded, err = json.Marshal(body)
		if err != nil {
			return 0, factile.NewError(factile.ErrValidationFailed, "Failed to encode publisher request.")
		}
	}
	return s.doRequest(ctx, method, endpointPath, "application/json", encoded, idempotencyKey, out)
}

func (s *publishSession) uploadArchive(
	ctx context.Context,
	endpointPath string,
	idempotencyKey string,
	archiveBytes []byte,
	out any,
) error {
	var multipartBuf bytes.Buffer
	writer := multipart.NewWriter(&multipartBuf)
	if err := writer.WriteField("artifact_type", "archive"); err != nil {
		return err
	}
	part, err := writer.CreateFormFile("file", "bundle.zip")
	if err != nil {
		return err
	}
	if _, err := part.Write(archiveBytes); err != nil {
		return err
	}
	if err := writer.Close(); err != nil {
		return err
	}
	_, reqErr := s.doRequest(ctx, http.MethodPost, endpointPath, writer.FormDataContentType(), multipartBuf.Bytes(), idempotencyKey, out)
	return reqErr
}

func (s *publishSession) doRequest(
	ctx context.Context,
	method string,
	endpointPath string,
	contentType string,
	payload []byte,
	idempotencyKey string,
	out any,
) (int, error) {
	endpoint := s.server + endpointPath
	for attempt := 0; attempt < 2; attempt++ {
		var bodyReader io.Reader
		if payload != nil {
			bodyReader = bytes.NewReader(payload)
		}
		req, err := http.NewRequestWithContext(ctx, method, endpoint, bodyReader)
		if err != nil {
			return 0, factile.NewError(factile.ErrValidationFailed, "Invalid publisher request URL.")
		}
		req.Header.Set("Accept", "application/json")
		if contentType != "" && payload != nil {
			req.Header.Set("Content-Type", contentType)
		}
		if idempotencyKey != "" {
			req.Header.Set("Idempotency-Key", idempotencyKey)
		}
		if s.token.AccessToken != "" {
			req.Header.Set("Authorization", "Bearer "+s.token.AccessToken)
		}
		if s.orgID != "" {
			req.Header.Set("Factile-Organization-Id", s.orgID)
		}

		resp, err := s.client.Auth.HTTPClient.Do(req)
		if err != nil {
			return 0, factile.NewError(factile.ErrRemoteSourceUnavailable, fmt.Sprintf("Could not reach Factile server %s: %v", s.server, err))
		}
		rawBody, readErr := io.ReadAll(io.LimitReader(resp.Body, maxPublisherResponseBytes+1))
		resp.Body.Close()
		if readErr != nil {
			return resp.StatusCode, factile.NewError(factile.ErrRemoteSourceUnavailable, "Failed to read publisher response.")
		}
		if len(rawBody) > maxPublisherResponseBytes {
			return resp.StatusCode, factile.NewError(factile.ErrRemoteSourceUnavailable, "Publisher response exceeded size limit.")
		}

		if resp.StatusCode == http.StatusUnauthorized && attempt == 0 && s.token.Source == "stored" {
			refreshed, refreshErr := s.client.Auth.ForceRefresh(ctx, s.server)
			if refreshErr != nil {
				return resp.StatusCode, factile.NormalizeError(refreshErr)
			}
			s.token = refreshed
			if s.orgID == "" {
				s.orgID = refreshed.OrganizationID
			}
			continue
		}

		if resp.StatusCode >= 400 {
			return resp.StatusCode, parsePublisherAPIError(resp.StatusCode, rawBody)
		}
		if out != nil && len(rawBody) > 0 {
			if err := json.Unmarshal(rawBody, out); err != nil {
				return resp.StatusCode, factile.NewError(factile.ErrRemoteSourceUnavailable, "Malformed JSON response from publisher API.")
			}
		}
		return resp.StatusCode, nil
	}
	return http.StatusUnauthorized, factile.NewError(factile.ErrAuthRequired, "Authentication required. Run 'factile auth login' to sign in.")
}

func (s *publishSession) fetchRevisionValidationIssues(ctx context.Context, bundlePath, revision string) []factile.ValidationIssue {
	if revision == "" {
		return nil
	}
	valPath := fmt.Sprintf("%s/revisions/%s/validation", bundlePath, url.PathEscape(revision))
	var payload struct {
		Validation struct {
			Issues []factile.ValidationIssue `json:"issues"`
		} `json:"validation"`
	}
	if _, err := s.doJSON(ctx, http.MethodGet, valPath, nil, "", &payload); err != nil {
		return nil
	}
	return payload.Validation.Issues
}

func parsePublisherAPIError(status int, body []byte) error {
	var envelope struct {
		Error *struct {
			Code    string         `json:"code"`
			Message string         `json:"message"`
			Details map[string]any `json:"details"`
		} `json:"error"`
		Detail string `json:"detail"`
	}
	_ = json.Unmarshal(body, &envelope)
	code := ""
	message := ""
	var details map[string]any
	if envelope.Error != nil {
		code = strings.TrimSpace(envelope.Error.Code)
		message = strings.TrimSpace(envelope.Error.Message)
		details = envelope.Error.Details
	}
	if message == "" && strings.TrimSpace(envelope.Detail) != "" {
		message = strings.TrimSpace(envelope.Detail)
	}
	if code == "" {
		switch status {
		case http.StatusUnauthorized:
			code = factile.ErrAuthRequired
		case http.StatusForbidden:
			code = factile.ErrPermissionDenied
		case http.StatusNotFound:
			code = "bundle_not_found"
		case http.StatusTooManyRequests:
			code = factile.ErrRateLimited
		case http.StatusConflict:
			code = factile.ErrValidationFailed
		default:
			if status >= 500 {
				code = factile.ErrRemoteSourceUnavailable
			} else {
				code = factile.ErrValidationFailed
			}
		}
	}
	if code == factile.ErrAuthRequired && !strings.Contains(message, "factile auth login") {
		if message == "" {
			message = "Authentication required to publish."
		}
		message = strings.TrimRight(message, ".") + ". Run 'factile auth login' to sign in."
	}
	if message == "" {
		message = fmt.Sprintf("Publisher API request failed (HTTP %d).", status)
	}
	return &factile.AppError{
		Code:    code,
		Message: message,
		Details: details,
	}
}

func summarizeIssues(issues []factile.ValidationIssue) ValidationSummary {
	summary := ValidationSummary{Valid: true, IssueCount: len(issues), Issues: issues}
	for _, issue := range issues {
		switch issue.Severity {
		case "error":
			summary.ErrorCount++
			summary.Valid = false
		case "warning":
			summary.WarningCount++
		}
	}
	return summary
}

func formatServerValidationErrorMessage(revision string, issues []factile.ValidationIssue) string {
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
		return fmt.Sprintf("Server validation failed for revision %s; channel was not promoted.", revision)
	}
	return fmt.Sprintf("Server validation failed for revision %s (%d error(s), first: %s); channel was not promoted.", revision, errCount, first)
}

func displayNameFromSlug(slug string) string {
	parts := strings.Split(slug, "-")
	for i, part := range parts {
		if part == "" {
			continue
		}
		parts[i] = strings.ToUpper(part[:1]) + part[1:]
	}
	out := strings.TrimSpace(strings.Join(parts, " "))
	if out == "" {
		return slug
	}
	return out
}

// IsValidationError reports whether err is a local or remote validation/preflight rejection.
func IsValidationError(err error) bool {
	var app *factile.AppError
	if !errors.As(err, &app) {
		return false
	}
	switch app.Code {
	case ErrOKFValidationFailed, ErrSecretDetected, ErrUnsafeSymlink, ErrUnsafeArchivePath, ErrUnsupportedArtifact, factile.ErrValidationFailed:
		return true
	default:
		return false
	}
}
