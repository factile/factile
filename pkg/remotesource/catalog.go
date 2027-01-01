package remotesource

import (
	"context"
	"net/http"

	"github.com/factile/factile/pkg/vfs"
)

// Catalog is the visible project index. Keep the discovery result independent
// of the server's management fields, repositories and source details.
type Catalog struct {
	OrganizationSlug string `json:"organization_slug"`
	Projects         []struct {
		ID       string   `json:"project_id"`
		Slug     string   `json:"slug"`
		Title    string   `json:"title"`
		GroupIDs []string `json:"group_ids,omitempty"`
	} `json:"projects"`
	KnowledgeBases []struct {
		ID           string   `json:"knowledge_base_id"`
		LibrarySlug  string   `json:"library_slug"`
		Slug         string   `json:"knowledge_base_slug"`
		Title        string   `json:"title"`
		MaintainedBy string   `json:"maintained_by,omitempty"`
		UsedBy       []string `json:"used_by,omitempty"`
	} `json:"knowledge_bases"`
	Defaults []struct {
		KnowledgeBaseID string `json:"knowledge_base_id"`
		GroupID         string `json:"group_id,omitempty"`
		GroupName       string `json:"group_name,omitempty"`
		Policy          string `json:"policy"`
		Required        *bool  `json:"required"`
	} `json:"defaults"`
}

func (c *Client) Catalog(ctx context.Context, org string) (Catalog, error) {
	if len(org) > 100 || !registrySlugPattern.MatchString(org) {
		return Catalog{}, &Error{Code: ErrValidationFailed, Message: "Expected an organization slug for --org."}
	}
	session, err := c.organizationSession(ctx, org)
	if err != nil {
		return Catalog{}, err
	}
	var response struct {
		Catalog
		Groups []struct {
			ID   string `json:"group_id"`
			Name string `json:"name"`
		} `json:"groups"`
	}
	_, err = session.doJSON(ctx, http.MethodGet, "/api/v1/catalog/projects", nil, nil, "", &response)
	if err != nil {
		return Catalog{}, err
	}
	index := response.Catalog
	if index.OrganizationSlug != org {
		return Catalog{}, &Error{Code: ErrPermissionDenied, Message: "Catalog organization does not match --org. Check your active Factile account."}
	}
	// Only explicit empty lists establish that nothing is visible.
	invalid := &Error{Code: ErrRemoteSourceUnavailable, Message: "Incomplete or invalid Factile catalog response."}
	if index.Projects == nil || index.KnowledgeBases == nil || index.Defaults == nil {
		return Catalog{}, invalid
	}
	projects := make(map[string]bool, len(index.Projects))
	ids := make(map[string]bool, len(index.Projects))
	for _, p := range index.Projects {
		ref := vfs.ProjectReference{Name: org + "/" + p.Slug, ID: p.ID}
		if !ref.Valid() || projects[p.Slug] || ids[p.ID] {
			return Catalog{}, invalid
		}
		projects[p.Slug], ids[p.ID] = true, true
	}
	bases := make(map[string]bool, len(index.KnowledgeBases))
	for _, base := range index.KnowledgeBases {
		if base.ID == "" || hasControlChars(base.ID) || bases[base.ID] ||
			!registrySlugPattern.MatchString(base.LibrarySlug) || !registrySlugPattern.MatchString(base.Slug) ||
			(base.MaintainedBy != "" && !projects[base.MaintainedBy]) {
			return Catalog{}, invalid
		}
		for _, slug := range base.UsedBy {
			if !projects[slug] {
				return Catalog{}, invalid
			}
		}
		bases[base.ID] = true
	}
	// Name the teams that have visible defaults without listing unrelated teams.
	teams := make(map[string]string, len(response.Groups))
	for _, group := range response.Groups {
		teams[group.ID] = group.Name
	}
	for i, d := range index.Defaults {
		if !bases[d.KnowledgeBaseID] || d.Required == nil || (d.Policy != "follow" && d.Policy != "pin") {
			return Catalog{}, invalid
		}
		index.Defaults[i].GroupName = teams[d.GroupID]
	}
	return index, nil
}
