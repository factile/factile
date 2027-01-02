package mcpserver

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/factile/factile/pkg/factile"
	"github.com/factile/factile/pkg/remotesource"
)

const (
	materialCapability   = "dev.factile/materials"
	maxMaterialFileBytes = 1 << 20
	materialLookup       = "factile_material_lookup"
	materialFetch        = "factile_material_fetch"
)

func isMaterialTool(name string) bool {
	return name == materialLookup || name == materialFetch
}

func negotiateMaterials(params json.RawMessage) int {
	var input map[string]any
	decoder := json.NewDecoder(bytes.NewReader(params))
	decoder.UseNumber()
	if decoder.Decode(&input) != nil {
		return 0
	}
	capabilities, _ := input["capabilities"].(map[string]any)
	experimental, _ := capabilities["experimental"].(map[string]any)
	offer, _ := experimental[materialCapability].(map[string]any)
	n, ok := offer["max_file_bytes"].(json.Number)
	if len(offer) != 2 || offer["version"] != "1" || !ok || strings.ContainsAny(n.String(), "-.eE") {
		return 0
	}
	// An integer wider than uint64 also exceeds our supported limit.
	limit, _ := strconv.ParseUint(n.String(), 10, 64)
	return int(min(limit, maxMaterialFileBytes))
}

func materialTools() []Tool {
	properties := func() map[string]any {
		return map[string]any{
			"material_id": stringSchema("Material ID."),
			"source_uri":  stringSchema("Restrict to this hosted source in the workspace."),
			"ref":         stringSchema("Select this channel head instead of a revision."),
			"revision":    stringSchema("Select this immutable revision instead of a ref."),
		}
	}
	fetch := properties()
	fetch["material_version"] = stringSchema("Exact accepted Material version.")
	fetch["file"] = stringSchema("Exact filename in the record.")
	tools := []Tool{
		tool(materialLookup, "Locate an accessible Material record by ID without downloading files.", objectSchema(properties(), "material_id")),
		tool(materialFetch, "Retrieve one named file from an exact accepted Material version.", objectSchema(fetch, "material_id", "material_version", "file")),
	}
	for _, tool := range tools {
		tool.InputSchema["not"] = map[string]any{"required": []string{"ref", "revision"}}
	}
	return tools
}

func (s *Server) callMaterial(ctx context.Context, name string, args map[string]any) (any, error) {
	invalid := factile.NewError("invalid_request", "Invalid Material arguments.")
	values := map[string]string{}
	for key, raw := range args {
		switch key {
		case "material_id", "source_uri", "ref", "revision":
		case "material_version", "file":
			if name != materialFetch {
				return nil, invalid
			}
		default:
			return nil, invalid
		}
		value, ok := raw.(string)
		if !ok || strings.TrimSpace(value) == "" || strings.ContainsRune(value, 0) {
			return nil, invalid
		}
		values[key] = value
	}
	req := remotesource.MaterialFetch{
		MaterialLookup: remotesource.MaterialLookup{
			MaterialID: values["material_id"], SourceURI: values["source_uri"],
			Ref: values["ref"], Revision: values["revision"],
		},
		MaterialVersion: values["material_version"], File: values["file"],
		MaxFileBytes: s.materialLimit,
	}
	w, ok := s.workspace.(*factile.LocalWorkspace)
	if !ok {
		return nil, factile.NewError(factile.ErrSourceNotFound, "Source not found.")
	}
	if name == materialLookup {
		if err := req.MaterialLookup.Validate(); err != nil {
			return nil, err
		}
		return w.LookupMaterial(ctx, req.MaterialLookup, "")
	}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	content, err := w.FetchMaterial(ctx, req, "")
	if err != nil {
		return nil, err
	}
	return map[string]string{
		"material_id": req.MaterialID, "material_version": req.MaterialVersion, "file": req.File,
		"bytes_base64": base64.StdEncoding.EncodeToString(content),
	}, nil
}

// Keep project paths, selectors and untrusted upstream messages out of protocol errors.
func materialFailure(err error) *rpcError {
	app, _ := factile.NormalizeError(err).(*factile.AppError)
	if app == nil {
		app = factile.NewError(factile.ErrRemoteSourceUnavailable, "")
	}
	code, message := -32053, "Material request unavailable."
	switch app.Code {
	case "invalid_request", factile.ErrInvalidSourceURI, factile.ErrInvalidSourceSelector, factile.ErrInvalidPath, factile.ErrValidationFailed:
		code, message = -32602, "Invalid Material arguments."
	case factile.ErrAuthRequired:
		code, message = -32001, "Authentication required."
	case factile.ErrPermissionDenied, factile.ErrEntitlementDenied:
		code, message = -32003, "Permission denied."
	case factile.ErrSourceNotFound, factile.ErrRevisionNotAvailable, "material_unavailable", factile.ErrMountNotFound, factile.ErrConceptNotFound:
		code, message = -32004, "Requested Material unavailable."
	case factile.ErrAmbiguousSource, factile.ErrAmbiguousTarget:
		code, message = -32009, "Select one source with source_uri."
	case "project_revision_changed":
		code, message = -32009, "Project knowledge changed. Refresh the mount and read the record again."
	case factile.ErrRateLimited:
		code, message = -32029, "Request rate limited."
	case "material_too_large":
		message = "File exceeds the negotiated limit."
	case "authentication_unavailable", factile.ErrRemoteSourceUnavailable, "project_incomplete":
		// Preserve the known availability code without upstream text.
	default:
		app = factile.NewError(factile.ErrRemoteSourceUnavailable, "")
	}
	return &rpcError{Code: code, Message: message, Data: map[string]any{
		"code": app.Code, "message": message, "details": remotesource.MaterialReadDetails(app.Code, app.Details),
	}}
}
