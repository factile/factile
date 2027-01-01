package factile_test

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/factile/factile/pkg/factile"
	"github.com/factile/factile/pkg/publisher"
)

const sampleRecord = `---
type: Material
material_id: mat_example
material_version: ver_a
title: Measurements
description: Two instruments
tags: [sample, readings]
acquired: '2024-02-29T12:00:00.25+23:59'
files:
  - {file: One.txt, format: text}
  - {file: one.txt, format: text}
---
Notes supplied by the author.
`

func reviewProfile(kind, id string) string {
	return fmt.Sprintf(`{
		"$schema":"https://json-schema.org/draft/2020-12/schema",
		"x-factile-concept-schema":{"format":"concept-schema/v1","id":%q,"concept_type":%q},
		"type":"object","additionalProperties":true,"properties":{"type":{"const":%q}},
		"required":["type","reviewer"]
	}`, id, kind, kind)
}

func TestMaterialStandard(t *testing.T) {
	root := t.TempDir()
	writeRootConfig(t, root)
	w := factile.NewWorkspace(factile.WorkspaceOptions{WorkDir: root})
	check := func(record string, submit bool) factile.ValidationResult {
		t.Helper()
		mustWriteWorkspace(t, filepath.Join(root, "sample.md"), record)
		r, err := w.Validate(context.Background(), "/sample", factile.ValidateOptions{MaterialSubmission: submit})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	for _, tc := range []struct{ before, after, field string }{
		{"", "", ""},
		{"type: Material", "type: Material\nstatus: deprecated", ""},
		{"one.txt", "One.txt", "/files/1/file"},
		{"one.txt", "../one.txt", "/files/1/file"},
		{"one.txt, format: text", "one.txt", "/files/1/format"},
		{"readings", `" "`, "/tags/1"},
		{"'2024-02-29T12:00:00.25+23:59'", "2024-02-29T12:00:00.25+23:59", "/acquired"},
		{"acquired: '2024-02-29T12:00:00.25+23:59'", "time: &t '2024-02-29T12:00:00Z'\nacquired: *t", ""},
		{"acquired: '2024-02-29T12:00:00.25+23:59'", "time: &t 2024-02-29T12:00:00Z\nacquired: *t", "/acquired"},
		{"acquired:", "key: &k acquired\n*k :", ""},
		{"2024-02-29T12:00:00.25+23:59", "0001-01-01T00:00:00+23:59", ""},
		{"2024-02-29T12:00:00.25+23:59", "9999-12-31T23:59:59.123456789Z", ""},
		{"2024-02-29", "2023-02-29", "/acquired"},
		{"+23:59", "+24:00", "/acquired"},
		{"+23:59", "-00:00", "/acquired"},
		{"type: Material", "type: Guide", "/type"},
		{"type: Material", "type: Material\nresource: other", "/resource"},
	} {
		r := check(strings.Replace(sampleRecord, tc.before, tc.after, 1), true)
		a := r.Materials["/sample"]
		if r.Valid != (tc.field == "") || a.Field != tc.field || a.Association != "unconfirmed" || a.Availability != "unconfirmed" {
			t.Errorf("after %q: %+v, issues %v", tc.after, a, r.Issues)
		}
	}
	if r := check("---\ntype: Guide\n---\nNotes\n", false); !r.Valid || len(r.Materials) > 0 {
		t.Fatal(r)
	}
	profile := filepath.Join(root, "concept-schemas", "example.schema.json")
	mustWriteWorkspace(t, profile, reviewProfile("Material", "example"))
	r := check(sampleRecord, false)
	if a := r.Materials["/sample"]; r.Valid || !r.OKF.Valid || a.Standard != "passed" || a.Profile != "failed" || a.Field != "/reviewer" {
		t.Fatal(r)
	}
	r = check(strings.Replace(sampleRecord, "type: Material", "type: Material\nreviewer: Team", 1), false)
	if !r.Valid || r.Materials["/sample"].Profile != "passed" {
		t.Fatal(r)
	}
	mustWriteWorkspace(t, profile, strings.Replace(reviewProfile("Material", "example"), `,"reviewer"`, "", 1))
	r = check(strings.Replace(sampleRecord, "2024", "0000", 1), false)
	if r.ConceptSchemas[0].Result.EvaluatedConcepts != 0 {
		t.Fatal("profile evaluated despite standard failure")
	}
	if a := r.Materials["/sample"]; r.Valid || a.Standard != "failed" || a.Profile != "not_applicable" {
		t.Fatal(r)
	}
}

func TestMaterialProfileBlockedBySharedID(t *testing.T) {
	for _, first := range []string{"Guide", "Material"} {
		t.Run(first+" first", func(t *testing.T) {
			root := t.TempDir()
			writeRootConfig(t, root)
			mustWriteWorkspace(t, filepath.Join(root, "sample.md"), sampleRecord)
			for _, kind := range []string{"Guide", "Material"} {
				name := "second"
				if kind == first {
					name = "first"
				}
				mustWriteWorkspace(t, filepath.Join(root, "concept-schemas", name+".schema.json"), reviewProfile(kind, "shared"))
			}
			w := factile.NewWorkspace(factile.WorkspaceOptions{WorkDir: root})
			r, err := w.Validate(context.Background(), "/sample", factile.ValidateOptions{})
			if err != nil || r.Valid || r.Materials["/sample"].Profile != "not_applicable" {
				t.Fatal(r, err)
			}
			report := r.ConceptSchemas[0].Result
			if report.EvaluatedConcepts != 0 || len(report.Issues) != 1 || report.Issues[0].Code != "duplicate_concept_schema_id" {
				t.Fatal(report)
			}
		})
	}
}

func TestMaterialValidationRespectsProfileScope(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	writeRootConfig(t, root)
	mustWriteWorkspace(t, filepath.Join(root, "index.md"), "---\nokf_version: \"0.3\"\n---\n")
	mustWriteWorkspace(t, filepath.Join(root, "overview.md"), "---\ntype: Guide\ntitle: Intro\n---\n")
	for _, kind := range []string{"Guide", "Material"} {
		mustWriteWorkspace(t, filepath.Join(root, "concept-schemas", kind+".schema.json"), reviewProfile(kind, kind))
	}
	workspace := factile.NewWorkspace(factile.WorkspaceOptions{WorkDir: root})
	bare := factile.NewWorkspace(factile.WorkspaceOptions{OKFBundle: root})
	baseOnly := func(field string) {
		t.Helper()
		rootResult, err := workspace.ValidateRootBundle(ctx)
		if err != nil {
			t.Fatal(err)
		}
		bareResult, err := bare.Validate(ctx, "/", factile.ValidateOptions{})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range []factile.ValidationResult{rootResult, bareResult} {
			if r.Valid != (field == "") || len(r.ConceptSchemas) != 0 || r.Materials["/sample"].Field != field {
				t.Fatal(r)
			}
		}
	}
	baseOnly("")
	mustWriteWorkspace(t, filepath.Join(root, "sample.md"), sampleRecord)
	baseOnly("")
	r, err := workspace.Validate(ctx, "/", factile.ValidateOptions{})
	if err != nil || r.Valid || r.ConceptSchemas[0].Result.EvaluatedConcepts != 2 || r.Materials["/sample"].Profile != "failed" {
		t.Fatal(r, err)
	}
	r, err = bare.Validate(ctx, "/sample", factile.ValidateOptions{MaterialSubmission: true})
	if err != nil || r.Valid || r.Materials["/sample"].Field != "/reviewer" {
		t.Fatal(r, err)
	}
	mustWriteWorkspace(t, filepath.Join(root, "overview.md"), "---\ntype: Guide\ntitle: Intro\nreviewer: Team\n---\n")
	if _, err := publisher.PrepareBundle(ctx, root); factile.ErrorCode(err) != publisher.ErrOKFValidationFailed {
		t.Fatal(err)
	}
	mustWriteWorkspace(t, filepath.Join(root, "sample.md"), strings.Replace(sampleRecord, "2024", "0000", 1))
	baseOnly("/acquired")
	mustWriteWorkspace(t, filepath.Join(root, "sample.md"), "---\ntype: Forwarding Stub\n---\n")
	baseOnly("/superseded_by")
}

func TestMaterialMoveAndLegacyPointers(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	writeRootConfig(t, root)
	mustWriteWorkspace(t, filepath.Join(root, "index.md"), "---\nokf_version: \"0.3\"\n---\n")
	old := filepath.Join(root, "old.md")
	mustWriteWorkspace(t, old, sampleRecord)
	w := factile.NewWorkspace(factile.WorkspaceOptions{WorkDir: root})
	move, err := w.MoveWithLinks("/old", "/new name", "", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.MoveWithLinks("/old", "/new name", move.Plan, true); err != nil {
		t.Fatal(err)
	}
	read, err := w.Read(ctx, "/old", factile.ReadOptions{})
	if err != nil || read.Concept.Frontmatter["type"] != "Forwarding Stub" || read.Concept.Frontmatter["material_id"] != nil {
		t.Fatal(read, err)
	}
	validate := func(submit bool) factile.ValidationResult {
		r, err := w.Validate(ctx, "/old", factile.ValidateOptions{MaterialSubmission: submit})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := validate(false); !r.Valid || r.Materials["/old"].Kind != "stub" || r.Materials["/new name"].Standard != "passed" {
		t.Fatal(r)
	}
	if r := validate(true); r.Valid || r.Materials["/old"].Field != "/type" {
		t.Fatal(r)
	}
	const legacy = `---
type: Material
title: Measurements
status: deprecated
replaced_by: /new name
generated: {by: 'process:factile-server', at: '2024-02-29T00:00:00Z'}
---
Moved to [/new name](/new name).
`
	mustWriteWorkspace(t, old, legacy)
	raw, err := w.Read(ctx, "/old", factile.ReadOptions{})
	if err != nil || raw.Concept.Frontmatter["type"] != "Material" {
		t.Fatal(raw, err)
	}
	listed, err := w.List(ctx, "/", factile.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	types := map[string]string{}
	for _, doc := range listed.Documents {
		types[doc.Path] = doc.Type
	}
	if types["/old"] != "Forwarding Stub" || types["/new name"] != "Material" {
		t.Fatal(types)
	}
	if r := validate(false); !r.Valid || r.Materials["/old"].Kind != "stub" {
		t.Fatal(r)
	}
	if r := validate(true); r.Valid || r.Materials["/old"].Field != "/material_id" {
		t.Fatal(r)
	}
	mustWriteWorkspace(t, filepath.Join(root, "new name.md"), strings.Replace(sampleRecord, "files:", "other:", 1))
	if r := validate(false); r.Valid || r.Materials["/new name"].Field != "/files" {
		t.Fatal(r)
	}
	mustWriteWorkspace(t, old, strings.ReplaceAll(legacy, "/new name", "/old"))
	if r := validate(false); r.Valid || r.Materials["/old"].Field != "/replaced_by" {
		t.Fatal(r)
	}
}
