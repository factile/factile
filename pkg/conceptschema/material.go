package conceptschema

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

//go:embed material.json
var materialStandard []byte

// MaterialStandard runs independently of definitions discovered in a bundle.
// Its compiler and evaluation budget are local to one validation.
type MaterialStandard struct {
	schema *jsonschema.Schema
	budget *budget
}

// Check returns the first failing JSON pointer, or an empty pointer on success.
func (m *MaterialStandard) Check(ctx context.Context, fields map[string]any, quoted bool) (field string, err error) {
	if fields["type"] != "Material" {
		return "/type", nil
	}
	defer recoverResource(&err)
	if m.schema == nil {
		m.budget = &budget{ctx, maxWork}
		c := compiler(m.budget)
		doc, err := decodeJSON(materialStandard)
		if err != nil {
			return "", err
		}
		if err := c.AddResource(resourceURL, doc); err != nil {
			return "", err
		}
		m.schema, err = c.Compile(resourceURL)
		if err != nil {
			return "", err
		}
	}
	m.budget.estimate(m.schema, fields, 0, 0)
	if err := m.schema.Validate(fields); err != nil {
		var invalid *jsonschema.ValidationError
		if !errors.As(err, &invalid) {
			return "", err
		}
		return fieldDiagnostics(invalid, "", Summary{})[0].Field, nil
	}
	stamp := fields["acquired"].(string)
	instant, err := time.Parse(time.RFC3339Nano, stamp)
	if !quoted || err != nil || instant.Year() == 0 || strings.HasSuffix(stamp, "-00:00") {
		return "/acquired", nil
	}
	// time.Parse accepts rollover offsets such as +24:00 and -01:60.
	if n := len(stamp); !strings.HasSuffix(stamp, "Z") && (stamp[n-5:n-3] > "23" || stamp[n-2:] > "59") {
		return "/acquired", nil
	}
	seen := map[string]bool{}
	for i, entry := range fields["files"].([]any) {
		name := entry.(map[string]any)["file"].(string)
		if seen[name] {
			return fmt.Sprintf("/files/%d/file", i), nil
		}
		seen[name] = true
	}
	return "", nil
}
