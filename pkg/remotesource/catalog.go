package remotesource

import (
	"context"
	"net/http"
	"net/url"
	"reflect"

	"github.com/factile/factile/pkg/vfs"
)

// Catalog is the visible project index. Keep the discovery result independent
// of the server's management fields, repositories and source details.
type Catalog struct {
	OrganizationSlug string           `json:"organization_slug"`
	Projects         []catalogProject `json:"projects"`
	KnowledgeBases   []catalogBase    `json:"knowledge_bases"`
	Defaults         []catalogDefault `json:"defaults"`
}

type catalogProject struct {
	ID       string   `json:"project_id"`
	Slug     string   `json:"slug"`
	Title    string   `json:"title"`
	GroupIDs []string `json:"group_ids,omitempty"`
}
type catalogBase struct {
	ID           string   `json:"knowledge_base_id"`
	LibrarySlug  string   `json:"library_slug"`
	Slug         string   `json:"knowledge_base_slug"`
	Title        string   `json:"title"`
	MaintainedBy string   `json:"maintained_by,omitempty"`
	UsedBy       []string `json:"used_by,omitempty"`
}
type catalogDefault struct {
	KnowledgeBaseID string `json:"knowledge_base_id"`
	GroupID         string `json:"group_id,omitempty"`
	GroupName       string `json:"group_name,omitempty"`
	Policy          string `json:"policy"`
	Required        *bool  `json:"required"`
}

type catalogGroup struct {
	ID   string `json:"group_id"`
	Name string `json:"name"`
}

type catalogPage struct {
	OrganizationSlug string           `json:"organization_slug"`
	Projects         []catalogProject `json:"projects"`
	KnowledgeBases   []setupBase      `json:"knowledge_bases"`
	Defaults         []struct {
		catalogDefault
		Pins map[string]string `json:"pins"`
	} `json:"defaults"`
	Groups          []catalogGroup `json:"groups"`
	Setup           *setupState    `json:"setup"`
	CanManage       bool           `json:"can_manage"`
	AllowProposals  bool           `json:"allow_agent_proposals"`
	DefaultsVersion *int           `json:"defaults_version"`
	HasMore         bool           `json:"has_more"`
	NextCursor      string         `json:"next_cursor"`
}

const projectsPath = "/api/v1/catalog/projects"

var invalidCatalog = &Error{Code: ErrRemoteSourceUnavailable, Message: "Incomplete or invalid Factile catalog response."}

func (c *Client) Catalog(ctx context.Context, org string) (Catalog, error) {
	if len(org) > 100 || !registrySlugPattern.MatchString(org) {
		return Catalog{}, &Error{Code: ErrValidationFailed, Message: "Expected an organization slug for --org."}
	}
	session, err := c.organizationSession(ctx, org)
	if err != nil {
		return Catalog{}, err
	}
	response, err := session.catalogPages(ctx, org, "", "")
	if err != nil {
		return Catalog{}, err
	}
	index := Catalog{OrganizationSlug: org, Projects: response.Projects, KnowledgeBases: []catalogBase{}, Defaults: []catalogDefault{}}
	for _, base := range response.KnowledgeBases {
		index.KnowledgeBases = append(index.KnowledgeBases, base.catalogBase)
	}
	for _, d := range response.Defaults {
		index.Defaults = append(index.Defaults, d.catalogDefault)
	}
	return index, nil
}

func (c *Client) catalogPages(ctx context.Context, org, slug, key string) (catalogPage, error) {
	query := url.Values{}
	if slug != "" {
		query.Set("setup", slug)
	}
	var index catalogPage
	seen := map[string]bool{}
	for {
		var page catalogPage
		meta, err := c.doJSONWithKey(ctx, http.MethodGet, projectsPath, query, nil, "", &page, key)
		if err != nil {
			return catalogPage{}, err
		}
		if page.OrganizationSlug != org {
			return catalogPage{}, &Error{Code: ErrPermissionDenied, Message: "Catalog organization does not match --org. Check your active Factile account."}
		}
		// Only explicit empty lists establish that nothing is visible.
		if meta.StatusCode != http.StatusOK || page.Projects == nil || page.KnowledgeBases == nil || page.Defaults == nil ||
			page.HasMore != (page.NextCursor != "") || seen[page.NextCursor] || hasControlChars(page.NextCursor) {
			return catalogPage{}, invalidCatalog
		}
		if len(seen) == 0 {
			index = page
		} else {
			if !reflect.DeepEqual(index.Setup, page.Setup) || !reflect.DeepEqual(index.DefaultsVersion, page.DefaultsVersion) ||
				index.CanManage != page.CanManage || index.AllowProposals != page.AllowProposals {
				return catalogPage{}, invalidCatalog
			}
			index.Projects = append(index.Projects, page.Projects...)
			index.KnowledgeBases = append(index.KnowledgeBases, page.KnowledgeBases...)
			index.Defaults = append(index.Defaults, page.Defaults...)
			index.Groups = append(index.Groups, page.Groups...)
		}
		if !page.HasMore {
			break
		}
		seen[page.NextCursor] = true
		query.Set("cursor", page.NextCursor)
	}
	projects := make(map[string]bool, len(index.Projects))
	ids := make(map[string]bool, len(index.Projects))
	for _, p := range index.Projects {
		ref := vfs.ProjectReference{Name: org + "/" + p.Slug, ID: p.ID}
		if !ref.Valid() || projects[p.Slug] || ids[p.ID] {
			return catalogPage{}, invalidCatalog
		}
		projects[p.Slug], ids[p.ID] = true, true
	}
	bases := make(map[string]bool, len(index.KnowledgeBases))
	for _, base := range index.KnowledgeBases {
		if base.ID == "" || hasControlChars(base.ID) || bases[base.ID] ||
			!registrySlugPattern.MatchString(base.LibrarySlug) || !registrySlugPattern.MatchString(base.Slug) ||
			(base.MaintainedBy != "" && !projects[base.MaintainedBy]) {
			return catalogPage{}, invalidCatalog
		}
		for _, slug := range base.UsedBy {
			if !projects[slug] {
				return catalogPage{}, invalidCatalog
			}
		}
		bases[base.ID] = true
	}
	// Name the teams that have visible defaults without listing unrelated teams.
	teams := make(map[string]string, len(index.Groups))
	for _, group := range index.Groups {
		teams[group.ID] = group.Name
	}
	for i, d := range index.Defaults {
		if !bases[d.KnowledgeBaseID] || d.Required == nil || (d.Policy != "follow" && d.Policy != "pin") {
			return catalogPage{}, invalidCatalog
		}
		index.Defaults[i].GroupName = teams[d.GroupID]
	}
	return index, nil
}
