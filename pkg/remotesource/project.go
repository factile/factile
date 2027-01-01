package remotesource

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/factile/factile/pkg/vfs"
)

type ProjectIssue struct {
	Code     string `json:"code"`
	Message  string `json:"message"`
	Required bool   `json:"required"`
}

type ProjectDetail struct {
	OrganizationSlug string `json:"organization_slug"`
	Project          struct {
		ID                    string `json:"project_id"`
		AgentProposalsEnabled bool   `json:"agent_proposals_enabled"`
		Slug                  string `json:"slug"`
		Title                 string `json:"title"`
		Version               int    `json:"version"`
	} `json:"project"`
	Sources  []vfs.ProjectSource `json:"sources"`
	Issues   []ProjectIssue      `json:"issues"`
	Complete bool                `json:"complete"`
}

func (p ProjectDetail) Reference() vfs.ProjectReference {
	return vfs.ProjectReference{Name: p.OrganizationSlug + "/" + p.Project.Slug, ID: p.Project.ID}
}

// organizationSession binds one operation to the user's server, account and
// requested organization without changing their saved organization.
func (c *Client) organizationSession(ctx context.Context, org string) (*Client, error) {
	server, err := c.Server()
	if err != nil {
		return nil, err
	}
	tok, err := c.Auth.EnsureToken(ctx, server)
	if err != nil {
		return nil, mapAuthError(err)
	}
	if tok.Source == "stored" && (tok.OrganizationSlug != org || tok.OrganizationID == "") {
		principal, err := c.Auth.FetchPrincipal(ctx, server, tok.AccessToken, "")
		if err != nil && mapAuthError(err).Code == ErrAuthRequired {
			tok, err = c.Auth.ForceRefreshFor(ctx, server, &tok)
			if err == nil {
				principal, err = c.Auth.FetchPrincipal(ctx, server, tok.AccessToken, "")
			}
		}
		if err != nil {
			return nil, mapAuthError(err)
		}
		if tok.PrincipalID != "" && principal.PrincipalID != tok.PrincipalID {
			return nil, &Error{Code: ErrPermissionDenied, Message: "The active Factile account does not match the signed-in account."}
		}
		tok.OrganizationID = ""
		for _, candidate := range principal.Organizations {
			if candidate.Slug == org {
				tok.OrganizationID = candidate.OrganizationID
				break
			}
		}
		if tok.OrganizationID == "" {
			return nil, &Error{Code: ErrPermissionDenied, Message: "Organization unavailable to this account."}
		}
	}
	return &Client{Auth: c.Auth, ServerURL: server, projectToken: &tok}, nil
}

// Project binds the catalog request and all snapshot reads in this operation to
// the same authenticated server and organization. Neither comes from a URL in a checkout.
func (c *Client) Project(ctx context.Context, ref vfs.ProjectReference) (*Client, ProjectDetail, error) {
	var p ProjectDetail
	if !vfs.ValidProjectName(ref.Name) {
		return nil, p, &Error{Code: ErrValidationFailed, Message: "Expected organization/project."}
	}
	org, slug, _ := strings.Cut(ref.Name, "/")
	session, err := c.organizationSession(ctx, org)
	if err != nil {
		return nil, p, err
	}
	_, err = session.doJSON(ctx, http.MethodGet, "/api/v1/catalog/projects/"+slug, nil, nil, "", &p)
	if err != nil {
		return nil, ProjectDetail{}, err
	}
	actual := p.Reference()
	if !actual.Valid() || actual.Name != ref.Name || (ref.ID != "" && actual.ID != ref.ID) {
		return nil, ProjectDetail{}, &Error{Code: ErrPermissionDenied, Message: "Project identity does not match the requested organization and project. Check your active Factile account."}
	}
	return session, p, nil
}

type RelatedChange struct {
	Path             string `json:"path"`
	ProposedMarkdown string `json:"proposed_markdown"`
	Title            string `json:"title,omitempty"`
	Type             string `json:"type,omitempty"`
}

type ProposalRequest struct {
	ProjectID        string          `json:"project_id,omitempty"`
	SourceURI        string          `json:"source_uri,omitempty"`
	ExpectedOrigin   string          `json:"expected_origin,omitempty"`
	Kind             string          `json:"kind,omitempty"`
	Trigger          string          `json:"trigger,omitempty"`
	Impact           string          `json:"impact,omitempty"`
	Uncertainty      string          `json:"uncertainty,omitempty"`
	Title            string          `json:"title,omitempty"`
	Type             string          `json:"type,omitempty"`
	Related          []RelatedChange `json:"related,omitempty"`
	BundleLinkID     string          `json:"bundle_link_id"`
	Path             string          `json:"path"`
	ExpectedRevision string          `json:"expected_revision"`
	ExpectedChannel  string          `json:"expected_channel"`
	Reason           string          `json:"reason"`
	Evidence         string          `json:"evidence"`
	ProposedMarkdown string          `json:"proposed_markdown,omitempty"`
}

type Proposal struct {
	ProposalRequest
	GitCommit       string `json:"git_commit,omitempty"`
	Version         int    `json:"version,omitempty"`
	ID              string `json:"proposal_id"`
	Origin          string `json:"origin"`
	Status          string `json:"status"`
	CanReview       bool   `json:"can_review"`
	Instructions    string `json:"instructions,omitempty"`
	CurrentMarkdown string `json:"current_markdown,omitempty"`
}

func (c *Client) Propose(ctx context.Context, request ProposalRequest) (Proposal, error) {
	var result Proposal
	if c.projectToken == nil {
		return result, &Error{Code: ErrAuthRequired, Message: "Connect to a project before proposing a change."}
	}
	_, err := c.doJSON(ctx, http.MethodPost, "/api/v1/catalog/proposals", nil, request, "", &result)
	if err != nil {
		return Proposal{}, err
	}
	if request.Kind != "" && (result.Status == "duplicate" || result.Status == "unchanged") {
		return Proposal{Status: result.Status}, nil
	}
	if request.Kind != "" && (result.ProjectID != request.ProjectID || result.SourceURI != request.SourceURI ||
		result.Origin != request.ExpectedOrigin || result.Kind != request.Kind || result.CanReview ||
		result.Reason != request.Reason || result.Evidence != request.Evidence ||
		result.Trigger != request.Trigger || result.Impact != request.Impact || result.Uncertainty != request.Uncertainty ||
		result.Title != request.Title || result.Type != request.Type || result.ProposedMarkdown != request.ProposedMarkdown ||
		!slices.Equal(result.Related, request.Related) ||
		(result.Status == "pending") != (result.Origin == "cloud")) {
		return Proposal{}, &Error{Code: ErrRemoteSourceUnavailable, Message: "Unexpected contribution receipt."}
	}
	if result.ID == "" || result.BundleLinkID != request.BundleLinkID || result.Path != request.Path ||
		result.ExpectedRevision != request.ExpectedRevision || result.ExpectedChannel != request.ExpectedChannel ||
		(result.Status != "pending" && result.Status != "handoff") {
		return Proposal{}, &Error{Code: ErrRemoteSourceUnavailable, Message: "Unexpected proposal receipt. Check the project before retrying."}
	}
	return result, nil
}
