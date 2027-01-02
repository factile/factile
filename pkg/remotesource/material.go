package remotesource

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	maxMaterialBytes       = 32 << 20 // Entire multipart request, including framing.
	MaxMaterialFiles       = 32
	MaxMaterialRecordBytes = 5 << 20
)

var (
	materialID      = regexp.MustCompile(`^mat_[A-Za-z0-9_-]+$`)
	materialVersion = regexp.MustCompile(`^ver_[A-Za-z0-9_-]+$`)
	materialKey     = regexp.MustCompile(`^[!-~]{1,128}$`)
)

type MaterialFile struct {
	File    string    `json:"file"`
	Format  string    `json:"format"`
	Content io.Reader `json:"-"`
}

type MaterialStage struct {
	SourceURI       string         `json:"source_uri"`
	Channel         string         `json:"channel"`
	MaterialID      string         `json:"material_id,omitempty"`
	ExpectedVersion string         `json:"expected_version,omitempty"`
	Files           []MaterialFile `json:"files"`
}

type MaterialAcceptance struct {
	SourceURI        string  `json:"source_uri"`
	Channel          string  `json:"channel"`
	Path             string  `json:"path"`
	MoveFrom         string  `json:"move_from,omitempty"`
	KeepOld          bool    `json:"keep_old,omitempty"`
	ExpectedRevision *string `json:"expected_revision"`
	ExpectedVersion  *string `json:"expected_version"`
	Record           string  `json:"record"`
}

type MaterialReceipt struct {
	MaterialID      string `json:"material_id"`
	MaterialVersion string `json:"material_version"`
}

type MaterialLocator struct {
	MaterialReceipt
	SourceURI      string `json:"source_uri"`
	Revision       string `json:"revision"`
	Path           string `json:"path"`
	RecordRevision string `json:"record_revision"`
}

type MaterialLookup struct {
	MaterialID     string `json:"material_id"`
	SourceURI      string `json:"source_uri,omitempty"`
	Ref            string `json:"ref,omitempty"`
	Revision       string `json:"revision,omitempty"`
	SessionChannel string `json:"-"` // Restrict history independently of a voluntary selector.
}

type MaterialFetch struct {
	MaterialLookup
	MaterialVersion string `json:"material_version"`
	File            string `json:"file"`
	MaxFileBytes    int    `json:"-"` // Optional negotiated limit, enforced locally.
}

func validMaterialSource(source string) bool {
	uri, err := ParseSourceURI(source)
	return err == nil && uri.Raw == source
}

func validMaterialName(file string) bool {
	return utf8.ValidString(file) && strings.TrimSpace(file) != "" && file != "." && file != ".." &&
		!strings.ContainsAny(file, "/\\") && !hasControlChars(file)
}

func (r MaterialReceipt) valid() bool {
	return materialID.MatchString(r.MaterialID) && materialVersion.MatchString(r.MaterialVersion)
}

func (l MaterialLocator) valid() bool {
	return l.MaterialReceipt.valid() && validMaterialSource(l.SourceURI) && validRemoteRevision(l.Revision) &&
		strings.HasPrefix(l.Path, "/") && l.Path != "/" && path.Clean(l.Path) == l.Path && !strings.Contains(l.Path, "\\") &&
		!hasControlChars(l.Path) && strings.TrimSpace(l.RecordRevision) != "" && !hasControlChars(l.RecordRevision)
}

func checkCapture(source, channel, key string) error {
	if !validMaterialSource(source) {
		return materialError(ErrInvalidSourceURI)
	}
	if !validRemoteRef(channel) || !materialKey.MatchString(key) {
		return materialError("invalid_request")
	}
	return nil
}

func (c *Client) StageMaterial(ctx context.Context, req MaterialStage, key string) (MaterialReceipt, error) {
	var out MaterialReceipt
	if err := checkCapture(req.SourceURI, req.Channel, key); err != nil {
		return out, err
	}
	if len(req.Files) == 0 || len(req.Files) > MaxMaterialFiles ||
		((req.MaterialID != "" || req.ExpectedVersion != "") && (!materialID.MatchString(req.MaterialID) || !materialVersion.MatchString(req.ExpectedVersion))) {
		return out, materialError("invalid_request")
	}
	meta, err := json.Marshal(req)
	if err != nil || len(meta) > 64<<10 {
		return out, materialError("invalid_request")
	}

	// Buffer one bounded request for Content-Length and a possible authentication refresh.
	var buf bytes.Buffer
	form := multipart.NewWriter(&buf)
	part, err := form.CreatePart(textproto.MIMEHeader{
		"Content-Disposition": {`form-data; name="metadata"`},
		"Content-Type":        {"application/json"},
	})
	if err != nil {
		return out, materialError("invalid_request")
	}
	_, _ = part.Write(meta)
	for _, file := range req.Files {
		if file.Content == nil || !utf8.ValidString(file.File) || !utf8.ValidString(file.Format) {
			return out, materialError("invalid_request")
		}
		// The ordered manifest carries the actual names. Never send a local path.
		part, err = form.CreateFormFile("file", "original")
		if err != nil {
			return out, materialError("invalid_request")
		}
		if _, err = io.Copy(part, io.LimitReader(file.Content, int64(maxMaterialBytes-buf.Len()+1))); err != nil {
			return out, &Error{Code: "invalid_request", Message: "Cannot read the complete upload."}
		}
		if buf.Len() > maxMaterialBytes {
			break
		}
	}
	if form.Close() != nil || buf.Len() > maxMaterialBytes {
		return out, &Error{Code: "invalid_request", Message: "The complete multipart upload must fit within 32 MiB."}
	}
	headers := http.Header{"Idempotency-Key": {key}, "Content-Type": {form.FormDataContentType()}}
	raw, err := c.materialRequest(ctx, "stage", nil, headers, buf.Bytes(), 0)
	if err != nil {
		return out, err
	}
	if json.Unmarshal(raw, &out) != nil || !out.valid() || (req.MaterialID != "" && out.MaterialID != req.MaterialID) {
		return MaterialReceipt{}, materialError(ErrRemoteSourceUnavailable)
	}
	return out, nil
}

func (c *Client) AcceptMaterial(ctx context.Context, req MaterialAcceptance, key string) (MaterialLocator, error) {
	var out MaterialLocator
	if err := checkCapture(req.SourceURI, req.Channel, key); err != nil {
		return out, err
	}
	if !utf8.ValidString(req.Record) || len(req.Record) > MaxMaterialRecordBytes || !utf8.ValidString(req.Path) || !utf8.ValidString(req.MoveFrom) ||
		(req.KeepOld && req.MoveFrom == "") || (req.MoveFrom != "" && (req.ExpectedRevision == nil || req.ExpectedVersion == nil)) ||
		(req.ExpectedRevision != nil && !validRemoteRevision(*req.ExpectedRevision)) || (req.ExpectedVersion != nil && !materialVersion.MatchString(*req.ExpectedVersion)) {
		return out, materialError("invalid_request")
	}
	body, err := json.Marshal(req)
	if err != nil || len(body) > maxMaterialBytes {
		return out, materialError("invalid_request")
	}
	headers := http.Header{"Idempotency-Key": {key}, "Content-Type": {"application/json"}}
	raw, err := c.materialRequest(ctx, "accept", nil, headers, body, 0)
	if err != nil {
		return out, err
	}
	if json.Unmarshal(raw, &out) != nil || !out.valid() || out.SourceURI != req.SourceURI || out.Path != req.Path {
		return MaterialLocator{}, materialError(ErrRemoteSourceUnavailable)
	}
	return out, nil
}

func (req MaterialLookup) Validate() error {
	if !materialID.MatchString(req.MaterialID) {
		return materialError("invalid_request")
	}
	if req.SourceURI != "" && !validMaterialSource(req.SourceURI) {
		return materialError(ErrInvalidSourceURI)
	}
	if req.Ref != "" && req.Revision != "" {
		return materialError(ErrInvalidSourceSelector)
	}
	if req.SessionChannel != "" && !validRemoteRef(req.SessionChannel) {
		return materialError(ErrInvalidSourceSelector)
	}
	if req.Ref != "" && !validRemoteRef(req.Ref) || req.Revision != "" && !validRemoteRevision(req.Revision) {
		return materialError("invalid_request")
	}
	return nil
}

func (req MaterialFetch) Validate() error {
	if !materialVersion.MatchString(req.MaterialVersion) || !validMaterialName(req.File) {
		return materialError("invalid_request")
	}
	return req.MaterialLookup.Validate()
}

func (req MaterialLookup) query() url.Values {
	query := url.Values{"material_id": {req.MaterialID}}
	setIfNotEmpty(query, "source_uri", req.SourceURI)
	setIfNotEmpty(query, "ref", req.Ref)
	setIfNotEmpty(query, "revision", req.Revision)
	return query
}

func (c *Client) LookupMaterial(ctx context.Context, req MaterialLookup) (MaterialLocator, error) {
	var out MaterialLocator
	if err := req.Validate(); err != nil {
		return out, err
	}
	raw, err := c.materialRequest(ctx, "lookup", req.query(), req.headers(), nil, 0)
	if err != nil {
		return out, err
	}
	if json.Unmarshal(raw, &out) != nil || !out.valid() || out.MaterialID != req.MaterialID ||
		(req.SourceURI != "" && out.SourceURI != req.SourceURI) || (req.Revision != "" && out.Revision != req.Revision) {
		return MaterialLocator{}, materialError(ErrRemoteSourceUnavailable)
	}
	return out, nil
}

func (c *Client) FetchMaterial(ctx context.Context, req MaterialFetch) ([]byte, error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}
	query := req.query()
	query.Set("material_version", req.MaterialVersion)
	query.Set("file", req.File)
	return c.materialRequest(ctx, "file", query, req.headers(), nil, req.MaxFileBytes)
}
