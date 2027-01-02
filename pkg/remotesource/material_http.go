package remotesource

import (
	"bytes"
	"context"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
)

// MaterialSession binds a multi-request operation to the active account and organization.
func (c *Client) MaterialSession(ctx context.Context) (*Client, error) {
	if c != nil && c.projectToken != nil {
		return c, nil
	}
	server, err := c.Server()
	if err != nil {
		return nil, materialError(mapAuthError(err).Code)
	}
	token, err := c.Auth.EnsureToken(ctx, server)
	if err != nil {
		return nil, materialError(mapAuthError(err).Code)
	}
	return &Client{Auth: c.Auth, ServerURL: server, projectToken: &token}, nil
}

const materialChannelHeader = "Factile-Material-Channel"

func (req MaterialLookup) headers() http.Header {
	headers := http.Header{}
	if req.SessionChannel != "" {
		headers.Set(materialChannelHeader, req.SessionChannel)
	}
	return headers
}

func (c *Client) materialRequest(ctx context.Context, operation string, query url.Values, headers http.Header, body []byte, maxFileBytes int) ([]byte, error) {
	session, err := c.MaterialSession(ctx)
	if err != nil {
		return nil, err
	}
	endpoint := session.ServerURL + "/api/v1/materials/" + operation
	method := http.MethodPost
	if query != nil {
		method = http.MethodGet
		endpoint += "?" + query.Encode()
	}
	accept := "application/json"
	if operation == "file" {
		accept = "application/octet-stream"
	}
	// A custom client must not replay a bearer or an upload on a redirect.
	httpClient := *session.Auth.HTTPClient
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
		if err != nil {
			return nil, materialError(ErrRemoteSourceUnavailable)
		}
		req.Header = headers.Clone()
		req.Header.Set("Accept", accept)
		req.Header.Set("Accept-Encoding", "identity")
		token := session.projectToken
		req.Header.Set("Authorization", "Bearer "+token.AccessToken)
		if token.OrganizationID != "" {
			req.Header.Set("Factile-Organization-Id", token.OrganizationID)
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			return nil, materialError(ErrRemoteSourceUnavailable)
		}
		if resp.StatusCode == http.StatusUnauthorized && attempt == 0 && token.Source == "stored" {
			resp.Body.Close()
			next, err := session.Auth.ForceRefreshFor(ctx, session.ServerURL, token)
			if err != nil {
				return nil, materialError(mapAuthError(err).Code)
			}
			next.OrganizationID = token.OrganizationID
			*token = next
			continue
		}
		defer resp.Body.Close()
		if channel := headers.Get(materialChannelHeader); channel != "" {
			if ack := resp.Header.Values(materialChannelHeader); len(ack) != 1 || ack[0] != channel {
				return nil, materialError(ErrRemoteSourceUnavailable)
			}
		}
		if resp.StatusCode >= 400 {
			raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
			return nil, materialResponseError(resp, raw)
		}
		kind, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
		if resp.StatusCode != http.StatusOK || err != nil || kind != accept || resp.Header.Get("Content-Range") != "" || resp.Header.Get("Content-Encoding") != "" {
			return nil, materialError(ErrRemoteSourceUnavailable)
		}
		return readMaterialBody(resp, operation, maxFileBytes)
	}
}

func readMaterialBody(resp *http.Response, operation string, maxFileBytes int) ([]byte, error) {
	limit := int64(maxRemoteBodyBytes)
	negotiated := operation == "file" && maxFileBytes > 0 && maxFileBytes <= maxMaterialBytes
	if operation == "file" {
		limit = maxMaterialBytes
		if negotiated {
			limit = int64(maxFileBytes)
		}
		// EOF on a close-delimited HTTP/1 response cannot prove completeness.
		if resp.ContentLength < 0 && resp.ProtoMajor == 1 && len(resp.TransferEncoding) == 0 {
			return nil, materialError(ErrRemoteSourceUnavailable)
		}
	}
	if negotiated && resp.ContentLength > limit {
		return nil, &Error{Code: "material_too_large", Message: "File exceeds the negotiated limit."}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if negotiated && int64(len(data)) > limit {
		return nil, &Error{Code: "material_too_large", Message: "File exceeds the negotiated limit."}
	}
	if err != nil || int64(len(data)) > limit || resp.ContentLength >= 0 && int64(len(data)) != resp.ContentLength {
		return nil, materialError(ErrRemoteSourceUnavailable)
	}
	return data, nil
}

var materialMessages = map[string]string{
	"invalid_request":            "Check the Material inputs, key and upload size.",
	ErrInvalidPath:               "Use a valid, extensionless concept path in the target bundle.",
	ErrInvalidSourceURI:          "Use a hosted factile://publisher/source URI.",
	ErrInvalidSourceSelector:     "Choose either a ref or an immutable revision.",
	ErrRevisionNotAvailable:      "The selected revision is unavailable.",
	ErrAuthRequired:              "Sign in with factile auth login.",
	"authentication_unavailable": "Authentication is temporarily unavailable.",
	ErrPermissionDenied:          "Permission denied.",
	ErrEntitlementDenied:         "Access is unavailable.",
	ErrSourceNotFound:            "Source not found.",
	ErrSourceReadOnly:            "Source is read-only. For Git, submit only the OKF record through repository review.",
	ErrRateLimited:               "Request rate limited.",
	"revision_mismatch":          "The source changed. Inspect its head and reconcile the record before submitting again.",
	"material_version_mismatch":  "The file set changed. Look up the Material and compare versions before submitting again.",
	"idempotency_key_conflict":   "This key already identifies a different request. Use a new key for changed input.",
	ErrValidationFailed:          "Check the Material record and ordered manifest.",
	"association_mismatch":       "Check the staged IDs, destination and ordered files against the record.",
	"material_unavailable":       "The requested file is unavailable at that version.",
	ErrRemoteSourceUnavailable:   "Could not complete the Material request. Check the connection and server response.",
}

func materialError(code string) *Error {
	if materialMessages[code] == "" {
		code = ErrRemoteSourceUnavailable
	}
	return &Error{Code: code, Message: materialMessages[code]}
}

var (
	requestIDPattern = regexp.MustCompile(`^req_[a-zA-Z0-9_-]{8,120}$`)
	fieldPattern     = regexp.MustCompile(`^/[a-zA-Z0-9_/-]{0,256}$`)
	bucketPattern    = regexp.MustCompile(`^[a-zA-Z0-9_.:-]{1,128}$`)
)

// Original bytes, tokens, private identifiers and untrusted server text stay out of errors.
func materialResponseError(resp *http.Response, raw []byte) error {
	seconds, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
	remote := parseRemoteError(resp.StatusCode, raw, ResponseMeta{RetryAfter: seconds}, "", true)
	err := materialError(remote.Code)
	err.StatusCode = resp.StatusCode
	details := MaterialReadDetails(err.Code, remote.Details)
	if err.Code == ErrValidationFailed {
		if field, ok := remote.Details["field"].(string); ok && fieldPattern.MatchString(field) {
			details["field"] = field
			err.Message += " Field " + field
		}
	}
	if err.Code == ErrRateLimited {
		if _, ok := details["retry_after_seconds"]; !ok && seconds > 0 {
			details["retry_after_seconds"] = seconds
		}
		err.RetryAfterSeconds = seconds
	}
	err.Details = details
	return err
}

// MaterialReadDetails limits both remote and workspace failures to public diagnostics.
func MaterialReadDetails(code string, input map[string]any) map[string]any {
	details := make(map[string]any)
	if id, ok := input["request_id"].(string); ok && requestIDPattern.MatchString(id) {
		details["request_id"] = id
	}
	if code == ErrRateLimited {
		if bucket, ok := input["bucket"].(string); ok && bucketPattern.MatchString(bucket) {
			details["bucket"] = bucket
		}
		switch value := input["retry_after_seconds"].(type) {
		case int64:
			if value >= 0 {
				details["retry_after_seconds"] = value
			}
		case int:
			if value >= 0 {
				details["retry_after_seconds"] = value
			}
		}
	}
	return details
}
