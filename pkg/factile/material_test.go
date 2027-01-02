package factile_test

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/factile/factile/pkg/factile"
	"github.com/factile/factile/pkg/publisher"
	"github.com/factile/factile/pkg/remotesource"
)

func TestMaterialReferenceFreezesFloatingMount(t *testing.T) {
	ctx := t.Context()
	mock, server := newMockCloudServer(t)
	t.Setenv("FACTILE_CONFIG_DIR", t.TempDir())
	t.Setenv("FACTILE_TOKEN", mock.token)
	t.Setenv("FACTILE_SERVER", server.URL)
	// Offline reference discovery can resolve a cached public Guide. The
	// subsequent online lookup must stay at that snapshot and hide the ID.
	const source = "factile://public/open-guides"
	var lookups atomic.Int32
	server.Config.Handler.(*http.ServeMux).HandleFunc("/api/v1/materials/", func(w http.ResponseWriter, r *http.Request) {
		lookups.Add(1)
		q := r.URL.Query()
		if q.Get("source_uri") != source || q.Get("revision") != "sha256:cloudrev1" || q.Has("ref") || r.Header.Get("Factile-Material-Channel") != "" {
			t.Error("reference widened beyond its resolved snapshot")
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/api/v1/materials/lookup" {
			t.Error("hidden ID reached file transfer")
		}
		w.WriteHeader(404)
		fmt.Fprint(w, `{"error":{"code":"source_not_found","message":"hidden"}}`)
	})
	root := t.TempDir()
	writeRootConfig(t, root)
	ws := factile.NewWorkspace(factile.WorkspaceOptions{WorkDir: root})
	if _, err := ws.Mount(ctx, source, "/company", factile.MountOptions{Ref: "stable", RefSet: true}); err != nil {
		t.Fatal(err)
	}
	ref, err := ws.ResolveReference(ctx, "#open-guides/standards/deploy?cloud=public/open-guides", false)
	if err != nil {
		t.Fatal(err)
	}
	defer ref.Close()
	session := ref.Workspace.NewReaderSession()
	for _, rev := range []string{"", "sha256:cloudrev1", "sha256:cloudrev2"} {
		lookup := remotesource.MaterialLookup{MaterialID: "mat_later", Revision: rev}
		if _, err := session.LookupMaterial(ctx, lookup, ""); factile.ErrorCode(err) != factile.ErrSourceNotFound {
			t.Fatal(err)
		}
		req := remotesource.MaterialFetch{MaterialLookup: lookup, MaterialVersion: "ver_new", File: "data"}
		if _, err := session.FetchMaterial(ctx, req, ""); factile.ErrorCode(err) != factile.ErrSourceNotFound {
			t.Fatal(err)
		}
	}
	if lookups.Load() != 6 {
		t.Error("each read must check the pin")
	}
}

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
	checkCards := func() {
		t.Helper()
		brief, err := w.List(ctx, "/", factile.ListOptions{Brief: true})
		if err != nil {
			t.Fatal(err)
		}
		types := map[string]string{}
		for _, card := range brief.Cards {
			types[card.Path] = card.Type
			stat, err := w.Stat(ctx, card.Path, factile.StatOptions{})
			if err != nil || stat.Card.Type != card.Type {
				t.Fatal(stat, err)
			}
		}
		if types["/old"] != "Forwarding Stub" || types["/new name"] != "Material" {
			t.Fatal(types)
		}
		search, err := w.Search(ctx, "/", "Measurements", factile.SearchOptions{})
		if err != nil || len(search.Results) != 2 {
			t.Fatal(search, err)
		}
		for _, hit := range search.Results {
			if hit.Concept.Type != types[hit.Concept.Path] {
				t.Fatal(hit)
			}
		}
	}
	checkCards()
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
	checkCards()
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

func TestMaterialBrowserBindsMountedRecord(t *testing.T) {
	ctx := t.Context()
	mock, server := newMockCloudServer(t)
	t.Setenv("FACTILE_CONFIG_DIR", t.TempDir())
	t.Setenv("FACTILE_TOKEN", mock.token)
	t.Setenv("FACTILE_SERVER", server.URL)
	const source = "factile://acme/standards"
	const rev = "sha256:cloudrev1"
	const path = "/standards/deploy"
	mock.revisions[rev][path].Frontmatter["type"] = "Material"
	mock.revisions[rev][path].Frontmatter["material_id"] = "mat_example"
	mock.revisions[rev][path].Frontmatter["material_version"] = "ver_a"
	mock.revisions[rev][path].Frontmatter["files"] = []any{map[string]any{"file": "One.txt", "format": "text"}}
	var lookups, files atomic.Int32
	server.Config.Handler.(*http.ServeMux).HandleFunc("/api/v1/materials/", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("source_uri") != source || q.Get("revision") != rev || q.Get("material_id") != "mat_example" || q.Has("ref") || r.Header.Get("Factile-Material-Channel") != "" {
			t.Error("expected only the selected pin")
		}
		if r.URL.Path == "/api/v1/materials/lookup" {
			lookups.Add(1)
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"material_id":"mat_example","material_version":"ver_a","revision":"sha256:cloudrev1","source_uri":"factile://acme/standards","path":"/standards/deploy","record_revision":"server:1"}`)
			return
		}
		if q.Get("file") != "One.txt" || q.Get("material_version") != "ver_a" {
			t.Error("wrong file")
		}
		files.Add(1)
		w.Header().Set("Content-Type", "application/octet-stream")
		fmt.Fprint(w, "data")
	})
	root := t.TempDir()
	writeRootConfig(t, root)
	mustWriteWorkspace(t, filepath.Join(root, "local.md"), strings.Replace(sampleRecord, "tags:", "source_uri: factile://acme/standards\nrevision: sha256:cloudrev1\ntags:", 1))
	w := factile.NewWorkspace(factile.WorkspaceOptions{WorkDir: root})
	if _, err := w.Mount(ctx, source, "/pinned", factile.MountOptions{Revision: rev, RevisionSet: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Mount(ctx, source, "/other", factile.MountOptions{Ref: "stable", RefSet: true}); err != nil {
		t.Fatal(err)
	}
	got, err := w.Read(ctx, "/pinned"+path, factile.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	origin := got.Concept.MaterialSource()
	if origin == nil || origin.Path != path || origin.Revision != rev || origin.SourceURI != source {
		t.Fatal(origin)
	}
	pointer := got.Concept
	pointer.Frontmatter = map[string]any{"type": "Material", "status": "deprecated", "replaced_by": "/next"}
	if pointer.MaterialSource() != nil {
		t.Fatal("legacy forwarding pointer acquired Material source")
	}
	local, err := w.Read(ctx, "/local", factile.ReadOptions{})
	if err != nil || local.Concept.MaterialSource() != nil {
		t.Fatal("local record acquired authority", err)
	}
	input := factile.MaterialFileInput{Path: got.Concept.Path, RecordRevision: got.Concept.Revision, SourceRevision: rev, MaterialID: "mat_example", MaterialVersion: "ver_a", File: "One.txt"}
	for _, mutate := range []func(*factile.MaterialFileInput){
		func(i *factile.MaterialFileInput) { i.Path = "/local"; i.RecordRevision = local.Concept.Revision },
		func(i *factile.MaterialFileInput) { i.SourceRevision = "sha256:cloudrev2" },
		func(i *factile.MaterialFileInput) { i.RecordRevision = "stale" },
		func(i *factile.MaterialFileInput) { i.MaterialVersion = "ver_other" },
		func(i *factile.MaterialFileInput) { i.View = "unknown" },
	} {
		bad := input
		mutate(&bad)
		if _, err := w.FetchRecordFile(ctx, bad); err == nil {
			t.Fatal("accepted invalid selector")
		}
	}
	if lookups.Load() != 0 || files.Load() != 0 {
		t.Fatal("implicit request")
	}
	data, err := w.FetchRecordFile(ctx, input)
	if err != nil || string(data) != "data" || files.Load() != 1 || lookups.Load() != 1 {
		t.Fatalf("file %q, %v", data, err)
	}
}
