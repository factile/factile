package remotesource

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"reflect"
	"slices"
	"strings"

	"github.com/factile/factile/pkg/cloudauth"
	"github.com/factile/factile/pkg/vfs"
)

// ProjectSetupRequest is deliberately narrower than the catalog editor.
// Existing audience, repositories, policies and selections are never replaced by input.
type ProjectSetupRequest struct {
	ProjectID string `json:"project_id,omitempty"`
	Create    *struct {
		Title       string   `json:"title"`
		Description string   `json:"description"`
		GroupIDs    []string `json:"group_ids"`
	} `json:"create,omitempty"`
	Add []setupChoice `json:"add,omitempty"`
}

type setupChoice struct {
	BaseID   string `json:"knowledge_base_id"`
	Relation string `json:"relation"`
	Policy   string `json:"policy"`
	Required *bool  `json:"required"`
}

type selection struct {
	setupChoice
	Pins    map[string]string `json:"pins"`
	GroupID string            `json:"group_id,omitempty"`
}

type setupBase struct {
	catalogBase
	Available bool `json:"available"`
	Links     []struct {
		ID       string `json:"bundle_link_id"`
		URI      string `json:"source_uri"`
		Ref      string `json:"ref,omitempty"`
		Revision string `json:"revision"`
		Origin   string `json:"origin"`
		Path     string `json:"path"`
	} `json:"links"`
}

type setupDetail struct {
	OrganizationSlug string `json:"organization_slug"`
	Project          struct {
		catalogProject
		Version               int      `json:"version"`
		Description           string   `json:"description"`
		Repositories          []string `json:"repositories"`
		UnavailableGroups     bool     `json:"has_unavailable_groups"`
		AllowProposals        bool     `json:"allow_agent_proposals"`
		AgentProposalsEnabled bool     `json:"agent_proposals_enabled"`
	} `json:"project"`
	Selections []selection `json:"selections"`
	setupResolution
}

type setupResolution struct {
	Inherited []selection         `json:"inherited"`
	Sources   []vfs.ProjectSource `json:"sources"`
	Issues    []ProjectIssue      `json:"issues"`
	Complete  bool                `json:"complete"`
}

type setupState struct {
	Slug           string       `json:"slug"`
	CloudAppURL    string       `json:"cloud_app_url"`
	PrincipalID    string       `json:"principal_id"`
	OrganizationID string       `json:"organization_id"`
	Direct         bool         `json:"direct"`
	Admin          bool         `json:"admin"`
	Publish        bool         `json:"publish"`
	Revision       string       `json:"revision"`
	Detail         *setupDetail `json:"detail"`
	Receipt        *struct {
		ProjectID string `json:"project_id"`
		Version   int    `json:"version"`
		Revision  string `json:"revision"`
		Before    string `json:"before_revision"`
	} `json:"receipt,omitempty"`
}

type projectWrite struct {
	Slug          string      `json:"slug,omitempty"`
	Version       int         `json:"version,omitempty"`
	Title         string      `json:"title"`
	Description   string      `json:"description"`
	Repositories  []string    `json:"repositories"`
	GroupIDs      []string    `json:"group_ids"`
	Selections    []selection `json:"selections"`
	SetupRevision string      `json:"setup_revision"`
}

// SetupCheckout binds approval to local effects. No path or file is sent to Server.
type SetupCheckout struct {
	Root           string                `json:"root"`
	Bundle         string                `json:"root_bundle"`
	Binding        *vfs.ProjectReference `json:"binding"`
	Files          []string              `json:"files"`
	Mounts         []string              `json:"mounts"`
	MountRevision  string                `json:"mount_revision"`
	BundleRevision string                `json:"bundle_manifest_revision,omitempty"`
	IgnoreRevision string                `json:"ignore_revision,omitempty"`
}

type ProjectSetup struct {
	Server                string              `json:"server"`
	Name                  string              `json:"name"`
	URL                   string              `json:"project_url"`
	Access                *setupState         `json:"access"`
	CanManage             bool                `json:"can_manage"`
	Audience              string              `json:"metadata_audience"`
	DefaultsVersion       int                 `json:"defaults_version"`
	OrganizationProposals bool                `json:"organization_allows_agent_proposals"`
	Defaults              []selection         `json:"defaults"`
	Teams                 []catalogGroup      `json:"teams"`
	Knowledge             []setupBase         `json:"knowledge"`
	Action                string              `json:"action"`
	Requested             ProjectSetupRequest `json:"requested"`
	Change                *projectWrite       `json:"change,omitempty"`
	Resolution            *setupResolution    `json:"resolution,omitempty"`
	Checkout              *SetupCheckout      `json:"checkout"`
	Handoff               string              `json:"handoff,omitempty"`
	Approval              string              `json:"approval,omitempty"`
	Status                string              `json:"status"`
	Verified              *ProjectDetail      `json:"verified,omitempty"`
}

func setupHash(values ...any) string {
	data, _ := json.Marshal(values)
	return fmt.Sprintf("sha256:%x", sha256.Sum256(data))
}

func setupConflict(message string) *Error {
	return &Error{Code: "revision_mismatch", Message: message}
}

// Cloud can run at a different origin from the API. These URLs are for
// people only. All authenticated requests stay on the original server.
func cloudAppURL(server, value string) string {
	base, err := cloudauth.ValidateServerURL(value)
	if err == nil && !strings.ContainsAny(value, "?#%\\") && strings.HasSuffix(base, "/orgs") {
		if u, err := url.Parse(base); err == nil && u.Hostname() != "" && path.Clean(u.Path) == u.Path && u.EscapedPath() == u.Path {
			return base
		}
	}
	return strings.TrimRight(server, "/") + "/app/orgs"
}

// SetupProject previews by default. The reviewed digest is valid for one account,
// request, catalog revision and checkout. A receipt proves a previous write even
// if its response was lost. Never infer creation from a matching slug or title.
func (c *Client) SetupProject(ctx context.Context, name string, request ProjectSetupRequest, local *SetupCheckout, apply string) (*Client, ProjectSetup, error) {
	var plan ProjectSetup
	if !vfs.ValidProjectName(name) || (request.ProjectID == "") == (request.Create == nil) {
		return nil, plan, &Error{Code: ErrValidationFailed, Message: "Specify organization/project and exactly one of create or project_id."}
	}
	org, slug, _ := strings.Cut(name, "/")
	session, err := c.organizationSession(ctx, org)
	if err != nil {
		return nil, plan, err
	}
	plan = ProjectSetup{Server: session.ServerURL, Name: name, Requested: request, Checkout: local, Status: "preview"}
	key := ""
	if apply != "" {
		key = setupHash(plan.Server, name, request, apply)
	}
	index, err := session.setupCatalog(ctx, org, slug, key)
	if err != nil {
		if remote, ok := err.(*Error); ok && (remote.StatusCode == http.StatusForbidden || remote.Code == "setup_unsupported") {
			base, _ := remote.Details["cloud_app_url"].(string)
			plan.URL = cloudAppURL(plan.Server, base) + "/" + org + "/projects"
			if request.ProjectID != "" {
				plan.URL += "/" + slug
			}
			return nil, plan, &Error{Code: remote.Code, Message: remote.Message + " Ask an authorized owner or administrator to check existing projects, the exact request and the resulting ID at " + plan.URL, Details: map[string]any{"requested": request, "name": name}}
		}
		return nil, plan, err
	}
	s := index.Setup
	s.CloudAppURL = cloudAppURL(plan.Server, s.CloudAppURL)
	plan.URL = s.CloudAppURL + "/" + org + "/projects"
	if request.ProjectID != "" || s.Detail != nil {
		plan.URL += "/" + slug
	}
	recovered := s.Receipt != nil
	revision := s.Revision
	if recovered {
		if apply == "" || !s.matchesReceipt() {
			return nil, plan, setupConflict("Project setup was saved but changed since then. Review the current project by ID before continuing.")
		}
		revision = s.Receipt.Before
	}
	if err := plan.plan(index, request, recovered); err != nil {
		return nil, plan, err
	}
	if plan.Change != nil && plan.Handoff == "" {
		if err := session.resolveSetup(ctx, &plan); err != nil {
			return nil, plan, err
		}
	} else if s.Detail != nil {
		plan.Resolution = &s.Detail.setupResolution
	}
	if plan.Handoff != "" {
		plan.Status = "blocked"
		// A member may see only part of the audience or selection. Hand off
		// the requested additions, never a partial replacement document.
		plan.Change = nil
		if apply != "" {
			code := ErrPermissionDenied
			if plan.Action == "select" {
				code = "project_incomplete"
			}
			return nil, plan, &Error{Code: code, Message: plan.Handoff, Details: map[string]any{"requested": request, "name": name}}
		}
		return nil, plan, nil
	}
	workspace := ""
	if local != nil {
		workspace = setupHash(local.Root, local.Bundle, local.MountRevision)
	}
	remoteApproval := setupHash(plan.Server, name, s.PrincipalID, s.OrganizationID, revision, request, plan.Resolution, workspace)
	approval := remoteApproval
	if local != nil {
		// A completed connection changes its own binding and file list. Only
		// the same root with no pending file changes can replay that part.
		approval += "." + setupHash(local)
	}
	if apply == "" {
		plan.Approval = approval
		return nil, plan, nil
	}
	completed := local != nil && local.Binding != nil && len(local.Files) == 0 && plan.Change == nil &&
		strings.HasPrefix(apply, remoteApproval+".") && len(apply) == len(approval)
	if apply != approval && !completed {
		return nil, plan, setupConflict("Account, catalog, request or checkout differs from the preview. Review a new preview before applying.")
	}
	if recovered {
		if plan.Change != nil {
			return nil, plan, setupConflict("Previous project setup no longer matches the request.")
		}
		plan.Status = "reconciled"
	} else if plan.Change != nil {
		current, err := session.saveSetup(ctx, org, slug, key, plan)
		if err != nil {
			return nil, plan, err
		}
		s = current
		plan.Status = "saved"
		plan.URL = plan.Access.CloudAppURL + "/" + org + "/projects/" + slug
	} else {
		plan.Status = "selected"
	}
	// Read through the same project endpoint used by connect and compare the
	// entire effective selection, including inherited sources and issues.
	var detail setupDetail
	_, err = session.doJSON(ctx, http.MethodGet, projectsPath+"/"+slug, nil, nil, "", &detail)
	if err != nil || !reflect.DeepEqual(&detail, s.Detail) {
		return nil, plan, &Error{Code: ErrRemoteSourceUnavailable, Message: "Could not confirm the current project. Check access at " + plan.URL + " and retry the same approved request before connecting.", Details: map[string]any{"status": plan.Status, "project_id": s.Detail.Project.ID}}
	}
	v := ProjectDetail{OrganizationSlug: org, Sources: detail.Sources, Issues: detail.Issues, Complete: detail.Complete}
	v.Project.ID, v.Project.Slug, v.Project.Version = detail.Project.ID, slug, detail.Project.Version
	v.Project.Title, v.Project.AgentProposalsEnabled = detail.Project.Title, detail.Project.AgentProposalsEnabled
	plan.Verified = &v
	return session, plan, nil
}

func (s *setupState) matchesReceipt() bool {
	return s.Detail != nil && s.Receipt != nil && s.Revision == s.Receipt.Revision &&
		s.Detail.Project.ID == s.Receipt.ProjectID && s.Detail.Project.Version == s.Receipt.Version
}

func (c *Client) resolveSetup(ctx context.Context, plan *ProjectSetup) error {
	// Only already visible IDs and selections go to the read-only resolver.
	// Keep proposed project text and checkout details out of the preview request.
	change := plan.Change
	input := map[string]any{"setup_revision": change.SetupRevision, "group_ids": change.GroupIDs, "selections": change.Selections}
	var resolution setupResolution
	meta, err := c.doJSON(ctx, http.MethodPost, projectsPath+"/"+plan.Access.Slug+"/setup-preview", nil, input, "", &resolution)
	if err != nil {
		switch meta.StatusCode {
		case http.StatusForbidden:
			plan.Handoff = "Server denied the preview. Ask a direct human owner or administrator with factile.read and factile.publish to review the requested change at " + plan.URL
			return nil
		case http.StatusNotFound, http.StatusMethodNotAllowed:
			return &Error{Code: "setup_unsupported", Message: "Server cannot verify the proposed selection. Ask an authorized administrator to confirm the project and requested selections at " + plan.URL, Details: map[string]any{"requested": plan.Requested, "name": plan.Name}}
		default:
			return err
		}
	}
	if meta.StatusCode != http.StatusOK || resolution.Inherited == nil || resolution.Sources == nil || resolution.Issues == nil {
		return invalidCatalog
	}
	plan.Resolution = &resolution
	if !resolution.Complete || len(resolution.Issues) > 0 {
		plan.Handoff = "Ask an administrator to review unavailable knowledge or conflicting revisions, including inherited defaults, at " + plan.URL + ". Check access, publication and pins before retrying. Preserve restrictions."
	}
	return nil
}

func (c *Client) saveSetup(ctx context.Context, org, slug, key string, plan ProjectSetup) (*setupState, error) {
	method, path := http.MethodPost, projectsPath
	if plan.Action == "update" {
		method, path = http.MethodPut, projectsPath+"/"+slug
	}
	var saved setupDetail
	meta, err := c.doJSONWithKey(ctx, method, path, nil, plan.Change, "", &saved, key)
	if meta.StatusCode == http.StatusForbidden {
		return nil, &Error{Code: ErrPermissionDenied, Message: "Server denied project management. Ask a direct human owner or administrator with factile.read and factile.publish to review the change at " + plan.URL, Details: map[string]any{"change": plan.Change}}
	}
	if err != nil && meta.StatusCode >= 400 && meta.StatusCode < 500 {
		return nil, err
	}
	// On transport failure reconcile once, without sending a second mutation.
	index, readErr := c.setupCatalog(ctx, org, slug, key)
	s := index.Setup
	if readErr != nil || !s.matchesReceipt() || s.Receipt.Before != plan.Access.Revision ||
		s.OrganizationID != plan.Access.OrganizationID || s.PrincipalID != plan.Access.PrincipalID {
		return nil, &Error{Code: ErrRemoteSourceUnavailable, Message: "Write outcome uncertain. Retry this exact approved request to check its receipt. Never create a replacement."}
	}
	d, w := s.Detail, plan.Change
	p := d.Project
	if (err == nil && !reflect.DeepEqual(&saved, d)) || !reflect.DeepEqual(&d.setupResolution, plan.Resolution) || p.Version != w.Version+1 ||
		(w.Version > 0 && p.ID != plan.Access.Detail.Project.ID) ||
		p.Title != w.Title || p.Description != w.Description || !slices.Equal(p.Repositories, w.Repositories) ||
		!slices.Equal(p.GroupIDs, w.GroupIDs) || !reflect.DeepEqual(d.Selections, w.Selections) {
		return nil, setupConflict("Saved project differs from the approved selection. Inspect the project by ID before connecting.")
	}
	return s, nil
}

func (c *Client) setupCatalog(ctx context.Context, org, slug, key string) (catalogPage, error) {
	index, err := c.catalogPages(ctx, org, slug, key)
	if err != nil {
		return catalogPage{}, err
	}
	s := index.Setup
	if s == nil {
		return catalogPage{}, &Error{Code: "setup_unsupported", Message: "This server cannot verify a project setup preview."}
	}
	tok := c.projectToken
	if s.Slug != slug || s.PrincipalID == "" || s.OrganizationID == "" ||
		(tok.PrincipalID != "" && s.PrincipalID != tok.PrincipalID) || (tok.OrganizationID != "" && s.OrganizationID != tok.OrganizationID) {
		return catalogPage{}, &Error{Code: ErrPermissionDenied, Message: "The setup account or organization does not match the requested session."}
	}
	if index.DefaultsVersion == nil || index.Groups == nil || s.Revision == "" ||
		index.CanManage != (s.Direct && s.Admin && s.Publish) {
		return catalogPage{}, invalidCatalog
	}
	found := false
	for _, p := range index.Projects {
		if p.Slug == slug {
			d := s.Detail
			if d == nil || d.OrganizationSlug != org || !reflect.DeepEqual(d.Project.catalogProject, p) ||
				d.Project.Version < 1 || d.Project.GroupIDs == nil || d.Project.Repositories == nil ||
				d.Selections == nil || d.Inherited == nil || d.Sources == nil || d.Issues == nil {
				return catalogPage{}, invalidCatalog
			}
			found = true
		}
	}
	if found != (s.Detail != nil) {
		return catalogPage{}, invalidCatalog
	}
	return index, nil
}

func (p *ProjectSetup) plan(index catalogPage, request ProjectSetupRequest, recovered bool) error {
	s := index.Setup
	d := s.Detail
	p.Access, p.CanManage = s, index.CanManage
	p.DefaultsVersion, p.OrganizationProposals = *index.DefaultsVersion, index.AllowProposals
	p.Teams = index.Groups
	p.Defaults = []selection{}
	p.Knowledge = []setupBase{}
	for _, def := range index.Defaults {
		p.Defaults = append(p.Defaults, selection{setupChoice{def.KnowledgeBaseID, "uses", def.Policy, def.Required}, def.Pins, def.GroupID})
	}
	p.Action = "select"
	write := projectWrite{SetupRevision: s.Revision}
	if d == nil {
		if request.Create == nil || recovered {
			return &Error{Code: ErrPermissionDenied, Message: "Project not visible. Ask an administrator to confirm organization, project ID and access at " + p.URL + ". Do not create a replacement.", Details: map[string]any{"requested": request}}
		}
		create := request.Create
		if create.GroupIDs == nil || create.Title == "" || strings.TrimSpace(create.Title) != create.Title || hasControlChars(create.Title) ||
			strings.TrimSpace(create.Description) != create.Description {
			return &Error{Code: ErrValidationFailed, Message: "Creation requires a title and explicit group_ids. An empty array shares project metadata across the organization."}
		}
		for _, other := range index.Projects {
			if strings.EqualFold(create.Title, other.Title) {
				return &Error{Code: ErrAmbiguousSource, Message: "A visible project has this title. Confirm its stable project ID or choose a distinct title."}
			}
		}
		for i, id := range create.GroupIDs {
			if slices.Contains(create.GroupIDs[:i], id) || !slices.ContainsFunc(index.Groups, func(g catalogGroup) bool { return g.ID == id }) {
				return &Error{Code: ErrValidationFailed, Message: "Choose distinct visible teams by group ID."}
			}
		}
		p.Action = "create"
		write.Slug, write.Title, write.Description, write.GroupIDs = s.Slug, create.Title, create.Description, create.GroupIDs
		write.Repositories, write.Selections = []string{}, []selection{}
	} else {
		project := d.Project
		if request.ProjectID != project.ID && !recovered {
			return &Error{Code: ErrAmbiguousSource, Message: "A name cannot establish identity. Confirm the visible project_id and preview selection by ID."}
		}
		write.Version, write.Title, write.Description = project.Version, project.Title, project.Description
		write.Repositories, write.GroupIDs, write.Selections = project.Repositories, project.GroupIDs, slices.Clone(d.Selections)
	}
	if p.Checkout != nil && p.Checkout.Binding != nil && (d == nil || p.Checkout.Binding.Name != p.Name || p.Checkout.Binding.ID != d.Project.ID) {
		return setupConflict("Checkout binding differs from the reviewed project. Resolve the mismatch before setup.")
	}
	p.Audience = "organization"
	if len(write.GroupIDs) > 0 || (d != nil && d.Project.UnavailableGroups) {
		p.Audience = "restricted"
	}
	for i, choice := range request.Add {
		if choice.Required == nil || (choice.Policy != "follow" && choice.Policy != "pin") ||
			(choice.Relation != "uses" && choice.Relation != "maintains") ||
			slices.ContainsFunc(request.Add[:i], func(other setupChoice) bool { return choice.BaseID == other.BaseID }) {
			return &Error{Code: ErrValidationFailed, Message: "Specify each knowledge base once with relation, policy and required."}
		}
		pos := slices.IndexFunc(index.KnowledgeBases, func(b setupBase) bool { return b.ID == choice.BaseID })
		if pos < 0 || !index.KnowledgeBases[pos].Available || len(index.KnowledgeBases[pos].Links) == 0 {
			return &Error{Code: ErrPermissionDenied, Message: "Knowledge unavailable. Ask the source owner to check access and publication for the requested knowledge base at " + s.CloudAppURL + "/" + index.OrganizationSlug + "/library. Project selection grants no access.", Details: map[string]any{"requested": choice}}
		}
		base := index.KnowledgeBases[pos]
		prev := slices.IndexFunc(write.Selections, func(old selection) bool { return old.BaseID == choice.BaseID })
		add := selection{setupChoice: choice, Pins: map[string]string{}}
		for _, link := range base.Links {
			if _, err := ParseSourceURI(link.URI); err != nil || link.ID == "" || !validRemoteRevision(link.Revision) {
				return invalidCatalog
			}
			if prev < 0 && choice.Relation == "maintains" && (base.MaintainedBy != "" || link.Origin == "external") {
				return &Error{Code: ErrValidationFailed, Message: "Only unclaimed knowledge owned by this organization can be maintained."}
			}
			if choice.Policy == "pin" {
				add.Pins[link.ID] = link.Revision
			}
		}
		if prev >= 0 {
			if !reflect.DeepEqual(write.Selections[prev], add) {
				p.Handoff = "An existing selection differs. Ask an administrator to review its pins, policy, requirement and responsibility at " + p.URL + ". Setup cannot replace it. Select by ID without this addition to retain it."
			}
			continue
		}
		// Only an identical organization-wide default covers the whole
		// project. Team defaults depend on the individual reader.
		if slices.ContainsFunc(p.Defaults, func(def selection) bool { return reflect.DeepEqual(def, add) }) {
			continue
		}
		write.Selections = append(write.Selections, add)
		if d != nil {
			p.Action = "update"
		}
	}
	// A new project inherits defaults even when the user requests no additions.
	for _, base := range index.KnowledgeBases {
		if slices.ContainsFunc(p.Defaults, func(def selection) bool { return def.BaseID == base.ID }) ||
			slices.ContainsFunc(write.Selections, func(sel selection) bool { return sel.BaseID == base.ID }) {
			p.Knowledge = append(p.Knowledge, base)
		}
	}
	if p.Action != "select" {
		p.Change = &write
		var missing []string
		if !s.Direct {
			missing = append(missing, "direct human authorization")
		}
		if !s.Admin {
			missing = append(missing, "owner or administrator membership")
		}
		if !s.Publish {
			missing = append(missing, "factile.publish")
		}
		if len(missing) > 0 {
			p.Handoff = "Missing " + strings.Join(missing, " and ") + ". Ask an authorized owner or administrator to review the exact change at " + p.URL + ". Confirm the resulting project ID and selections before connecting."
		} else if d != nil && (d.Project.UnavailableGroups || len(d.Issues) != 0) {
			p.Handoff = "Ask an administrator to resolve unavailable teams or knowledge at " + p.URL + " before adding selections. Preserve restrictions."
		}
	} else if !d.Complete {
		p.Handoff = "Required knowledge is unavailable. Ask the maintainer to check this reader's access, publication and pins at " + p.URL + ". Keep the existing restrictions and retry by project ID."
	}
	return nil
}
