package cloudauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"
)

const (
	DeviceGrantType   = "urn:ietf:params:oauth:grant-type:device_code"
	refreshSkewWindow = 60 * time.Second
)

// Error represents a structured authentication or server error without leaking secrets.
type Error struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details,omitempty"`
}

func (e *Error) Error() string {
	return e.Message
}

// CLIConfig is the public discovery metadata returned by GET /api/v1/auth/cli-config.
type CLIConfig struct {
	Server                         string   `json:"server"`
	Issuer                         string   `json:"issuer"`
	Resource                       string   `json:"resource"`
	ClientID                       string   `json:"client_id"`
	Scopes                         []string `json:"scopes"`
	AuthorizationServerMetadataURL string   `json:"authorization_server_metadata_url"`
	DeviceAuthorizationEndpoint    string   `json:"device_authorization_endpoint"`
	TokenEndpoint                  string   `json:"token_endpoint"`
	RevocationEndpoint             string   `json:"revocation_endpoint"`
}

// DeviceAuthorization is the RFC 8628 device authorization response.
type DeviceAuthorization struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete,omitempty"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

// OrganizationSummary describes one active Factile organization visible to the caller.
type OrganizationSummary struct {
	OrganizationID string `json:"organization_id"`
	Slug           string `json:"slug"`
	Name           string `json:"name"`
	Level          string `json:"level"`
	IsPersonal     bool   `json:"is_personal"`
}

// PrincipalInfo is the non-secret principal profile returned by /api/v1/auth/principal.
type PrincipalInfo struct {
	Kind           string                `json:"kind"`
	PrincipalID    string                `json:"principal_id"`
	OrganizationID string                `json:"organization_id,omitempty"`
	PrimaryEmail   string                `json:"primary_email,omitempty"`
	DisplayName    string                `json:"display_name,omitempty"`
	Organizations  []OrganizationSummary `json:"organizations,omitempty"`
}

// ActiveToken is an in-memory bearer token ready for an API call.
// Never serialize this struct to CLI output or workspace files.
type ActiveToken struct {
	Server           string
	AccessToken      string
	PrincipalID      string
	OrganizationID   string
	OrganizationSlug string
	Source           string // "stored" or "env"
	Refreshed        bool
}

// LoginOptions configures factile auth login.
type LoginOptions struct {
	Server              string
	Org                 string
	DeferOrganization   bool // Onboarding checks membership without changing the saved default.
	ExpectedPrincipalID string
}

// LoginResult is the safe, secret-free output of factile auth login.
type LoginResult struct {
	Server           string                `json:"server"`
	Issuer           string                `json:"issuer"`
	PrincipalID      string                `json:"principal_id"`
	PrincipalKind    string                `json:"principal_kind"`
	Email            string                `json:"email,omitempty"`
	DisplayName      string                `json:"display_name,omitempty"`
	OrganizationID   string                `json:"organization_id,omitempty"`
	OrganizationSlug string                `json:"organization_slug,omitempty"`
	OrganizationName string                `json:"organization_name,omitempty"`
	Organizations    []OrganizationSummary `json:"organizations,omitempty"`
	Scopes           []string              `json:"scopes,omitempty"`
	ExpiresAt        string                `json:"expires_at,omitempty"`
	Storage          string                `json:"storage"`
}

// StatusOptions configures factile auth status.
type StatusOptions struct {
	Server   string
	Offline  bool
	Unscoped bool // Inspect all memberships independently of the stored organization.
}

// StatusResult is the safe, secret-free output of factile auth status.
type StatusResult struct {
	Authenticated    bool                  `json:"authenticated"`
	State            string                `json:"state"` // "authenticated", "logged_out", "expired", "revoked", "unreachable", "permission_denied"
	Source           string                `json:"source,omitempty"`
	Server           string                `json:"server"`
	Issuer           string                `json:"issuer,omitempty"`
	PrincipalID      string                `json:"principal_id,omitempty"`
	PrincipalKind    string                `json:"principal_kind,omitempty"`
	Email            string                `json:"email,omitempty"`
	DisplayName      string                `json:"display_name,omitempty"`
	OrganizationID   string                `json:"organization_id,omitempty"`
	OrganizationSlug string                `json:"organization_slug,omitempty"`
	OrganizationName string                `json:"organization_name,omitempty"`
	Organizations    []OrganizationSummary `json:"organizations,omitempty"`
	Scopes           []string              `json:"scopes,omitempty"`
	ExpiresAt        string                `json:"expires_at,omitempty"`
	Storage          string                `json:"storage,omitempty"`
	Message          string                `json:"message,omitempty"`
}

// LogoutOptions configures factile auth logout.
type LogoutOptions struct {
	Server string
}

// LogoutResult is the safe, secret-free output of factile auth logout.
type LogoutResult struct {
	Server          string `json:"server"`
	LoggedOut       bool   `json:"logged_out"`
	HadCredentials  bool   `json:"had_credentials"`
	ServerRevoked   bool   `json:"server_revoked"`
	EnvTokenPresent bool   `json:"env_token_present,omitempty"`
	Message         string `json:"message,omitempty"`
}

// Client manages OAuth 2.0 Device Flow authentication and token lifecycle for factile-cli.
type Client struct {
	HTTPClient      *http.Client
	Store           Store
	Now             func() time.Time
	Sleep           func(context.Context, time.Duration) error
	MinPollInterval time.Duration
}

// NewDefaultClient constructs a Client with the default TLS-verified HTTP client and user store.
func NewDefaultClient() (*Client, error) {
	httpClient, err := NewHTTPClient(30 * time.Second)
	if err != nil {
		return nil, err
	}
	store, err := DefaultStore()
	if err != nil {
		return nil, err
	}
	return &Client{
		HTTPClient:      httpClient,
		Store:           store,
		Now:             time.Now,
		Sleep:           sleepWithContext,
		MinPollInterval: 5 * time.Second,
	}, nil
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now().UTC()
	}
	return time.Now().UTC()
}

func (c *Client) sleep(ctx context.Context, d time.Duration) error {
	if c.Sleep != nil {
		return c.Sleep(ctx, d)
	}
	return sleepWithContext(ctx, d)
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// ResolveServer determines the target Factile server URL from explicit option,
// FACTILE_SERVER env var, stored default server, or DefaultServerURL.
func (c *Client) ResolveServer(explicit string) (string, error) {
	raw := strings.TrimSpace(explicit)
	if raw == "" {
		raw = strings.TrimSpace(os.Getenv("FACTILE_SERVER"))
	}
	if raw == "" && c.Store != nil {
		if saved, err := c.Store.DefaultServer(); err == nil && saved != "" {
			raw = saved
		}
	}
	if raw == "" {
		raw = DefaultServerURL
	}
	return ValidateServerURL(raw)
}

// Discover fetches /api/v1/auth/cli-config and verifies RFC 8414 Authorization Server Metadata.
func (c *Client) Discover(ctx context.Context, server string) (CLIConfig, error) {
	normalized, err := ValidateServerURL(server)
	if err != nil {
		return CLIConfig{}, err
	}
	configURL := normalized + "/api/v1/auth/cli-config"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, configURL, nil)
	if err != nil {
		return CLIConfig{}, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return CLIConfig{}, &Error{Code: "remote_source_unavailable", Message: fmt.Sprintf("Could not reach Factile server %s: %v", normalized, err)}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return CLIConfig{}, &Error{Code: "remote_source_unavailable", Message: "Failed to read CLI auth discovery response."}
	}
	if resp.StatusCode != http.StatusOK {
		return CLIConfig{}, parseAPIError(resp.StatusCode, body, fmt.Sprintf("CLI authentication discovery failed on %s (HTTP %d).", normalized, resp.StatusCode))
	}
	var cfg CLIConfig
	if err := json.Unmarshal(body, &cfg); err != nil {
		return CLIConfig{}, &Error{Code: "remote_source_unavailable", Message: "Invalid CLI auth configuration response from server."}
	}
	cfg.Server = normalized
	if cfg.Issuer, err = ValidateServerURL(cfg.Issuer); err != nil {
		return CLIConfig{}, &Error{Code: "remote_source_unavailable", Message: "Server advertised an invalid OAuth issuer URL."}
	}
	if cfg.Resource, err = ValidateEndpointURL(cfg.Resource); err != nil {
		return CLIConfig{}, &Error{Code: "remote_source_unavailable", Message: "Server advertised an invalid OAuth resource URL."}
	}
	if strings.TrimSpace(cfg.ClientID) == "" {
		return CLIConfig{}, &Error{Code: "remote_source_unavailable", Message: "Server did not advertise a public CLI client_id."}
	}

	metaURL := strings.TrimSpace(cfg.AuthorizationServerMetadataURL)
	if metaURL == "" {
		metaURL = cfg.Issuer + "/.well-known/oauth-authorization-server"
	}
	metaURL, err = ValidateEndpointURL(metaURL)
	if err != nil {
		return CLIConfig{}, err
	}
	if err := c.applyAuthorizationServerMetadata(ctx, metaURL, &cfg); err != nil {
		return CLIConfig{}, err
	}
	return cfg, nil
}

type oauthServerMetadata struct {
	Issuer                      string `json:"issuer"`
	DeviceAuthorizationEndpoint string `json:"device_authorization_endpoint"`
	TokenEndpoint               string `json:"token_endpoint"`
	RevocationEndpoint          string `json:"revocation_endpoint"`
}

func (c *Client) applyAuthorizationServerMetadata(ctx context.Context, metaURL string, cfg *CLIConfig) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, metaURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return &Error{Code: "remote_source_unavailable", Message: fmt.Sprintf("Could not reach OAuth authorization server %s: %v", cfg.Issuer, err)}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return &Error{Code: "remote_source_unavailable", Message: "Failed to read OAuth authorization server metadata."}
	}
	if resp.StatusCode != http.StatusOK {
		return &Error{Code: "remote_source_unavailable", Message: fmt.Sprintf("OAuth discovery at %s returned HTTP %d.", metaURL, resp.StatusCode)}
	}
	var meta oauthServerMetadata
	if err := json.Unmarshal(body, &meta); err != nil {
		return &Error{Code: "remote_source_unavailable", Message: "Malformed OAuth authorization server metadata."}
	}
	metaIssuer, err := ValidateServerURL(meta.Issuer)
	if err != nil || metaIssuer != cfg.Issuer {
		return &Error{Code: "remote_source_unavailable", Message: "OAuth discovery issuer mismatch."}
	}
	if meta.DeviceAuthorizationEndpoint != "" {
		cfg.DeviceAuthorizationEndpoint = meta.DeviceAuthorizationEndpoint
	}
	if meta.TokenEndpoint != "" {
		cfg.TokenEndpoint = meta.TokenEndpoint
	}
	if meta.RevocationEndpoint != "" {
		cfg.RevocationEndpoint = meta.RevocationEndpoint
	}
	if cfg.DeviceAuthorizationEndpoint, err = ValidateEndpointURL(cfg.DeviceAuthorizationEndpoint); err != nil {
		return &Error{Code: "remote_source_unavailable", Message: "Missing or insecure device_authorization_endpoint in OAuth metadata."}
	}
	if cfg.TokenEndpoint, err = ValidateEndpointURL(cfg.TokenEndpoint); err != nil {
		return &Error{Code: "remote_source_unavailable", Message: "Missing or insecure token_endpoint in OAuth metadata."}
	}
	if cfg.RevocationEndpoint != "" {
		if cfg.RevocationEndpoint, err = ValidateEndpointURL(cfg.RevocationEndpoint); err != nil {
			return &Error{Code: "remote_source_unavailable", Message: "Insecure revocation_endpoint in OAuth metadata."}
		}
	}
	return nil
}

// StartDeviceFlow initiates RFC 8628 device authorization.
func (c *Client) StartDeviceFlow(ctx context.Context, cfg CLIConfig) (DeviceAuthorization, error) {
	scopes := cfg.Scopes
	if len(scopes) == 0 {
		scopes = []string{"offline_access", "factile.read", "factile.publish", "senseid.self.read"}
	}
	form := url.Values{
		"client_id": {cfg.ClientID},
		"resource":  {cfg.Resource},
		"scope":     {strings.Join(scopes, " ")},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.DeviceAuthorizationEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return DeviceAuthorization{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return DeviceAuthorization{}, &Error{Code: "remote_source_unavailable", Message: fmt.Sprintf("Device authorization request failed: %v", err)}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return DeviceAuthorization{}, &Error{Code: "remote_source_unavailable", Message: "Failed to read device authorization response."}
	}
	if resp.StatusCode != http.StatusOK {
		return DeviceAuthorization{}, parseOAuthError(resp.StatusCode, body, "Device authorization failed.")
	}
	var auth DeviceAuthorization
	if err := json.Unmarshal(body, &auth); err != nil {
		return DeviceAuthorization{}, &Error{Code: "remote_source_unavailable", Message: "Malformed device authorization response."}
	}
	if auth.DeviceCode == "" || auth.UserCode == "" || auth.VerificationURI == "" {
		return DeviceAuthorization{}, &Error{Code: "remote_source_unavailable", Message: "Incomplete device authorization response from server."}
	}
	if auth.VerificationURI, err = ValidateEndpointURL(auth.VerificationURI); err != nil {
		return DeviceAuthorization{}, err
	}
	if auth.VerificationURIComplete != "" {
		if auth.VerificationURIComplete, err = ValidateEndpointURL(auth.VerificationURIComplete); err != nil {
			return DeviceAuthorization{}, err
		}
	}
	return auth, nil
}

type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token,omitempty"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
	Scope        string `json:"scope,omitempty"`
}

// PollDeviceToken polls the token endpoint respectfully until approved, denied, or expired.
func (c *Client) PollDeviceToken(ctx context.Context, cfg CLIConfig, auth DeviceAuthorization) (tokenResponse, error) {
	interval := time.Duration(auth.Interval) * time.Second
	if interval <= 0 {
		interval = 5 * time.Second
	}
	if c.MinPollInterval > 0 && interval < c.MinPollInterval {
		interval = c.MinPollInterval
	}
	expiresIn := auth.ExpiresIn
	if expiresIn <= 0 {
		expiresIn = 600
	}
	deadline := c.now().Add(time.Duration(expiresIn) * time.Second)

	for {
		if err := c.sleep(ctx, interval); err != nil {
			return tokenResponse{}, &Error{Code: "auth_cancelled", Message: "Login cancelled before approval."}
		}
		if c.now().After(deadline) {
			return tokenResponse{}, &Error{Code: "auth_expired", Message: "Device code expired before approval. Run 'factile auth login' again."}
		}

		form := url.Values{
			"grant_type":  {DeviceGrantType},
			"client_id":   {cfg.ClientID},
			"device_code": {auth.DeviceCode},
			"resource":    {cfg.Resource},
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.TokenEndpoint, strings.NewReader(form.Encode()))
		if err != nil {
			return tokenResponse{}, err
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Accept", "application/json")
		resp, err := c.HTTPClient.Do(req)
		if err != nil {
			return tokenResponse{}, &Error{Code: "remote_source_unavailable", Message: fmt.Sprintf("Token polling request failed: %v", err)}
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if readErr != nil {
			return tokenResponse{}, &Error{Code: "remote_source_unavailable", Message: "Failed to read token response."}
		}
		if resp.StatusCode == http.StatusOK {
			var tok tokenResponse
			if err := json.Unmarshal(body, &tok); err != nil || tok.AccessToken == "" {
				return tokenResponse{}, &Error{Code: "remote_source_unavailable", Message: "Malformed token response from server."}
			}
			return tok, nil
		}

		oauthErr := extractOAuthErrorCode(body)
		switch oauthErr {
		case "authorization_pending":
			continue
		case "slow_down":
			step := 5 * time.Second
			if c.MinPollInterval > 0 && c.MinPollInterval < step {
				step = c.MinPollInterval
			}
			interval += step
			continue
		case "access_denied":
			return tokenResponse{}, &Error{Code: "auth_denied", Message: "Device login request was denied."}
		case "expired_token":
			return tokenResponse{}, &Error{Code: "auth_expired", Message: "Device code expired before approval. Run 'factile auth login' again."}
		default:
			return tokenResponse{}, parseOAuthError(resp.StatusCode, body, "Device token exchange failed.")
		}
	}
}

// Login executes the full RFC 8628 Device Flow, resolves principal + org context, and saves credentials.
func (c *Client) Login(ctx context.Context, opts LoginOptions, onPrompt func(DeviceAuthorization)) (LoginResult, error) {
	server, err := c.ResolveServer(opts.Server)
	if err != nil {
		return LoginResult{}, err
	}
	cfg, err := c.Discover(ctx, server)
	if err != nil {
		return LoginResult{}, err
	}
	deviceAuth, err := c.StartDeviceFlow(ctx, cfg)
	if err != nil {
		return LoginResult{}, err
	}
	if onPrompt != nil {
		onPrompt(deviceAuth)
	}
	if ctx.Err() != nil {
		return LoginResult{}, &Error{Code: "auth_cancelled", Message: "Login cancelled before approval."}
	}
	tok, err := c.PollDeviceToken(ctx, cfg, deviceAuth)
	if err != nil {
		return LoginResult{}, err
	}
	saved := false
	defer func() {
		if !saved {
			c.revokeUnsavedGrant(ctx, cfg, tok)
		}
	}()

	principal, err := c.FetchPrincipal(ctx, server, tok.AccessToken, "")
	if err != nil {
		return LoginResult{}, err
	}
	var selectedOrg OrganizationSummary
	if opts.DeferOrganization {
		if _, err := principal.checkAccount(opts.ExpectedPrincipalID, opts.Org, ""); err != nil {
			return LoginResult{}, err
		}
		previous, exists, err := c.Store.Load(server)
		if err != nil {
			return LoginResult{}, err
		}
		if exists {
			if previous.PrincipalID != principal.PrincipalID {
				return LoginResult{}, &Error{Code: "account_mismatch", Message: "The signed-in account differs from the saved account."}
			}
			selectedOrg = OrganizationSummary{OrganizationID: previous.OrganizationID, Slug: previous.OrganizationSlug, Name: previous.OrganizationName}
		}
	} else {
		selectedOrg, err = selectOrganization(principal, opts.Org)
		if err != nil {
			return LoginResult{}, err
		}
	}

	expiresAt := time.Time{}
	if tok.ExpiresIn > 0 {
		expiresAt = c.now().Add(time.Duration(tok.ExpiresIn) * time.Second)
	}
	scopes := splitScopes(tok.Scope)
	if len(scopes) == 0 {
		scopes = append([]string(nil), cfg.Scopes...)
	}
	cred := StoredCredential{
		Server:             server,
		Issuer:             cfg.Issuer,
		Resource:           cfg.Resource,
		ClientID:           cfg.ClientID,
		TokenEndpoint:      cfg.TokenEndpoint,
		RevocationEndpoint: cfg.RevocationEndpoint,
		Scopes:             scopes,
		AccessToken:        tok.AccessToken,
		RefreshToken:       tok.RefreshToken,
		ExpiresAt:          expiresAt,
		PrincipalID:        principal.PrincipalID,
		PrincipalKind:      principal.Kind,
		Email:              principal.PrimaryEmail,
		DisplayName:        principal.DisplayName,
		OrganizationID:     selectedOrg.OrganizationID,
		OrganizationSlug:   selectedOrg.Slug,
		OrganizationName:   selectedOrg.Name,
		UpdatedAt:          c.now(),
		keepDefault:        opts.DeferOrganization,
	}
	if err := c.Store.Save(cred); err != nil {
		return LoginResult{}, err
	}
	saved = true

	return LoginResult{
		Server:           cred.Server,
		Issuer:           cred.Issuer,
		PrincipalID:      cred.PrincipalID,
		PrincipalKind:    cred.PrincipalKind,
		Email:            cred.Email,
		DisplayName:      cred.DisplayName,
		OrganizationID:   cred.OrganizationID,
		OrganizationSlug: cred.OrganizationSlug,
		OrganizationName: cred.OrganizationName,
		Organizations:    principal.Organizations,
		Scopes:           cred.Scopes,
		ExpiresAt:        formatOptionalTime(cred.ExpiresAt),
		Storage:          c.Store.Backend(),
	}, nil
}

// FetchPrincipal queries /api/v1/auth/principal with optional profile & org projection.
func (c *Client) FetchPrincipal(ctx context.Context, server, accessToken, orgID string) (PrincipalInfo, error) {
	normalized, err := ValidateServerURL(server)
	if err != nil {
		return PrincipalInfo{}, err
	}
	queries := []string{
		"include_profile=true&include_organizations=true",
		"include_organizations=true",
		"",
	}
	var lastErr error
	for _, query := range queries {
		endpoint := normalized + "/api/v1/auth/principal"
		if query != "" {
			endpoint += "?" + query
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return PrincipalInfo{}, err
		}
		req.Header.Set("Authorization", "Bearer "+accessToken)
		req.Header.Set("Accept", "application/json")
		if strings.TrimSpace(orgID) != "" {
			req.Header.Set("Factile-Organization-Id", strings.TrimSpace(orgID))
		}
		resp, err := c.HTTPClient.Do(req)
		if err != nil {
			return PrincipalInfo{}, &Error{Code: "remote_source_unavailable", Message: fmt.Sprintf("Could not reach Factile server %s: %v", normalized, err)}
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if readErr != nil {
			return PrincipalInfo{}, &Error{Code: "remote_source_unavailable", Message: "Failed to read principal response."}
		}
		if resp.StatusCode == http.StatusOK {
			var info PrincipalInfo
			if err := json.Unmarshal(body, &info); err != nil {
				return PrincipalInfo{}, &Error{Code: "remote_source_unavailable", Message: "Malformed principal response."}
			}
			return info, nil
		}
		lastErr = parseAPIError(resp.StatusCode, body, fmt.Sprintf("Principal lookup failed (HTTP %d).", resp.StatusCode))
		if resp.StatusCode == http.StatusForbidden && query != "" {
			// Token may lack senseid.self.read (for example, a SystemPrincipal FACTILE_TOKEN); retry without profile.
			continue
		}
		return PrincipalInfo{}, lastErr
	}
	return PrincipalInfo{}, lastErr
}

// EnsureToken returns a valid bearer token for the target server, using FACTILE_TOKEN
// when present or refreshing expired stored tokens automatically.
func (c *Client) EnsureToken(ctx context.Context, server string) (ActiveToken, error) {
	normalized, err := c.ResolveServer(server)
	if err != nil {
		return ActiveToken{}, err
	}
	if envToken := strings.TrimSpace(os.Getenv("FACTILE_TOKEN")); envToken != "" {
		return ActiveToken{
			Server:         normalized,
			AccessToken:    envToken,
			OrganizationID: strings.TrimSpace(os.Getenv("FACTILE_ORGANIZATION_ID")),
			Source:         "env",
		}, nil
	}
	cred, ok, err := c.Store.Load(normalized)
	if err != nil {
		return ActiveToken{}, err
	}
	if !ok || (cred.AccessToken == "" && cred.RefreshToken == "") {
		return ActiveToken{}, &Error{
			Code:    "auth_required",
			Message: fmt.Sprintf("Authentication required for %s. See 'factile auth login --help' for private sign-in options.", normalized),
		}
	}
	// Without a refresh token the existing session is still usable until expiry.
	deadline := c.now()
	if cred.RefreshToken != "" {
		deadline = deadline.Add(refreshSkewWindow)
	}
	needsRefresh := cred.AccessToken == "" || (!cred.ExpiresAt.IsZero() && !deadline.Before(cred.ExpiresAt))
	if needsRefresh {
		if cred.RefreshToken == "" {
			return ActiveToken{}, &Error{
				Code:    "auth_required",
				Message: fmt.Sprintf("Stored session for %s has expired. See 'factile auth login --help' for private sign-in options.", normalized),
			}
		}
		updated, refreshErr := c.refreshCredential(ctx, cred)
		if refreshErr != nil {
			return ActiveToken{}, refreshErr
		}
		return storedToken(normalized, updated, true), nil
	}
	return storedToken(normalized, cred, false), nil
}

func storedToken(server string, cred StoredCredential, refreshed bool) ActiveToken {
	return ActiveToken{
		Server:           server,
		AccessToken:      cred.AccessToken,
		PrincipalID:      cred.PrincipalID,
		OrganizationID:   cred.OrganizationID,
		OrganizationSlug: cred.OrganizationSlug,
		Source:           "stored",
		Refreshed:        refreshed,
	}
}

// ForceRefresh rotates the stored refresh token for server (e.g. after a 401 response).
func (c *Client) ForceRefresh(ctx context.Context, server string) (ActiveToken, error) {
	return c.ForceRefreshFor(ctx, server, nil)
}

// ForceRefreshFor only retries a bound operation with the credential that
// issued its rejected access token. A concurrent login requires a new operation.
func (c *Client) ForceRefreshFor(ctx context.Context, server string, expected *ActiveToken) (ActiveToken, error) {
	normalized, err := c.ResolveServer(server)
	if err != nil {
		return ActiveToken{}, err
	}
	if strings.TrimSpace(os.Getenv("FACTILE_TOKEN")) != "" {
		return ActiveToken{}, &Error{
			Code:    "auth_required",
			Message: "FACTILE_TOKEN was rejected by the server.",
		}
	}
	cred, ok, err := c.Store.Load(normalized)
	if err != nil {
		return ActiveToken{}, err
	}
	if expected != nil && (!ok || expected.Server != normalized || expected.AccessToken != cred.AccessToken || expected.PrincipalID != cred.PrincipalID) {
		return ActiveToken{}, &Error{Code: "permission_denied", Message: "The active Factile session changed. Check your account and retry the operation."}
	}
	if !ok || cred.RefreshToken == "" {
		return ActiveToken{}, &Error{
			Code:    "auth_required",
			Message: fmt.Sprintf("Session for %s expired or was revoked. See 'factile auth login --help' for private sign-in options.", normalized),
		}
	}
	updated, err := c.refreshCredential(ctx, cred)
	if err != nil {
		return ActiveToken{}, err
	}
	return storedToken(normalized, updated, true), nil
}

// OptionalToken returns an ActiveToken if logged in (or FACTILE_TOKEN is set),
// or (ActiveToken{}, false, nil) when unauthenticated so public sources work anonymously.
func (c *Client) OptionalToken(ctx context.Context, server string) (ActiveToken, bool, error) {
	normalized, err := c.ResolveServer(server)
	if err != nil {
		return ActiveToken{}, false, err
	}
	if envToken := strings.TrimSpace(os.Getenv("FACTILE_TOKEN")); envToken != "" {
		return ActiveToken{
			Server:         normalized,
			AccessToken:    envToken,
			OrganizationID: strings.TrimSpace(os.Getenv("FACTILE_ORGANIZATION_ID")),
			Source:         "env",
		}, true, nil
	}
	cred, ok, err := c.Store.Load(normalized)
	if err != nil {
		return ActiveToken{}, false, err
	}
	if !ok || (cred.AccessToken == "" && cred.RefreshToken == "") {
		return ActiveToken{}, false, nil
	}
	tok, err := c.EnsureToken(ctx, normalized)
	if err != nil {
		return ActiveToken{}, false, err
	}
	return tok, true, nil
}

func (c *Client) refreshCredential(ctx context.Context, cred StoredCredential) (StoredCredential, error) {
	if cred.TokenEndpoint == "" || cred.ClientID == "" || cred.Resource == "" {
		return StoredCredential{}, &Error{
			Code:    "auth_required",
			Message: "Stored session metadata is incomplete. See 'factile auth login --help' for private sign-in options.",
		}
	}
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {cred.ClientID},
		"refresh_token": {cred.RefreshToken},
		"resource":      {cred.Resource},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cred.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return StoredCredential{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return StoredCredential{}, &Error{Code: "remote_source_unavailable", Message: fmt.Sprintf("Token refresh failed: %v", err)}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return StoredCredential{}, &Error{Code: "remote_source_unavailable", Message: "Failed to read token refresh response."}
	}
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnauthorized {
			return StoredCredential{}, &Error{
				Code:    "auth_required",
				Message: fmt.Sprintf("Session for %s expired or was revoked. See 'factile auth login --help' for private sign-in options.", cred.Server),
			}
		}
		return StoredCredential{}, parseOAuthError(resp.StatusCode, body, "Token refresh failed.")
	}
	var tok tokenResponse
	if err := json.Unmarshal(body, &tok); err != nil || tok.AccessToken == "" {
		return StoredCredential{}, &Error{Code: "remote_source_unavailable", Message: "Malformed token refresh response."}
	}
	cred.AccessToken = tok.AccessToken
	if tok.RefreshToken != "" {
		cred.RefreshToken = tok.RefreshToken
	}
	if tok.ExpiresIn > 0 {
		cred.ExpiresAt = c.now().Add(time.Duration(tok.ExpiresIn) * time.Second)
	}
	if scopes := splitScopes(tok.Scope); len(scopes) > 0 {
		cred.Scopes = scopes
	}
	cred.UpdatedAt = c.now()
	cred.keepDefault = true
	if err := c.Store.Save(cred); err != nil {
		return StoredCredential{}, err
	}
	return cred, nil
}

// Status reports current authentication status without leaking any secret tokens.
func (c *Client) Status(ctx context.Context, opts StatusOptions) (StatusResult, error) {
	server, err := c.ResolveServer(opts.Server)
	if err != nil {
		return StatusResult{}, err
	}
	if envToken := strings.TrimSpace(os.Getenv("FACTILE_TOKEN")); envToken != "" {
		res := StatusResult{
			Authenticated:  true,
			State:          "authenticated",
			Source:         "env",
			Server:         server,
			OrganizationID: strings.TrimSpace(os.Getenv("FACTILE_ORGANIZATION_ID")),
			Storage:        "env",
		}
		if opts.Offline {
			return res, nil
		}
		principal, err := c.FetchPrincipal(ctx, server, envToken, res.OrganizationID)
		if err != nil {
			var authErr *Error
			if errors.As(err, &authErr) && authErr.Code == "auth_required" {
				res.Authenticated = false
				res.State = "revoked"
				res.Message = "FACTILE_TOKEN was rejected by the server."
				return res, nil
			}
			return failedStatus(res, err), nil
		}
		pin := res.OrganizationID
		if opts.Unscoped && pin == "" {
			// A provider default is not an explicit environment selection.
			principal.OrganizationID = ""
		}
		applyPrincipalToStatus(&res, principal)
		if pin != "" && principal.Kind == "human" && (res.OrganizationID != pin || res.OrganizationSlug == "") {
			return StatusResult{}, &Error{Code: "organization_unavailable", Message: "FACTILE_ORGANIZATION_ID does not match a current membership."}
		}
		return res, nil
	}

	cred, ok, err := c.Store.Load(server)
	if err != nil {
		return StatusResult{}, err
	}
	if ok && opts.Unscoped && strings.TrimSpace(cred.PrincipalID) == "" {
		return StatusResult{}, &Error{Code: "account_mismatch", Message: "The saved session has no account ID."}
	}
	if !ok || (cred.AccessToken == "" && cred.RefreshToken == "") {
		return StatusResult{
			Authenticated: false,
			State:         "logged_out",
			Server:        server,
			Storage:       c.Store.Backend(),
			Message:       "Not signed in. In Codex use 'factile auth login --agent --json'. See 'factile auth login --help' for other options.",
		}, nil
	}

	res := StatusResult{
		Authenticated:    true,
		State:            "authenticated",
		Source:           "stored",
		Server:           cred.Server,
		Issuer:           cred.Issuer,
		PrincipalID:      cred.PrincipalID,
		PrincipalKind:    cred.PrincipalKind,
		Email:            cred.Email,
		DisplayName:      cred.DisplayName,
		OrganizationID:   cred.OrganizationID,
		OrganizationSlug: cred.OrganizationSlug,
		OrganizationName: cred.OrganizationName,
		Scopes:           cred.Scopes,
		ExpiresAt:        formatOptionalTime(cred.ExpiresAt),
		Storage:          c.Store.Backend(),
	}
	if !cred.ExpiresAt.IsZero() && !c.now().Before(cred.ExpiresAt) && cred.RefreshToken == "" {
		res.Authenticated = false
		res.State = "expired"
		res.Message = "Stored access token has expired. See 'factile auth login --help' for private sign-in options."
		return res, nil
	}
	if opts.Offline {
		return res, nil
	}

	tok, err := c.EnsureToken(ctx, server)
	if err != nil {
		var authErr *Error
		if errors.As(err, &authErr) && authErr.Code == "auth_required" {
			res.Authenticated = false
			res.State = "revoked"
			res.Message = authErr.Message
			return res, nil
		}
		return failedStatus(res, err), nil
	}
	org := tok.OrganizationID
	if opts.Unscoped {
		org = ""
	}
	principal, err := c.FetchPrincipal(ctx, server, tok.AccessToken, org)
	if err != nil {
		var authErr *Error
		if errors.As(err, &authErr) && authErr.Code == "auth_required" && !tok.Refreshed {
			if refreshed, refreshErr := c.ForceRefreshFor(ctx, server, &tok); refreshErr == nil {
				tok = refreshed
				principal, err = c.FetchPrincipal(ctx, server, tok.AccessToken, org)
			} else {
				err = refreshErr
			}
		}
		if err != nil {
			if errors.As(err, &authErr) && authErr.Code == "auth_required" {
				res.Authenticated = false
				res.State = "revoked"
				res.Message = fmt.Sprintf("Session for %s expired or was revoked. See 'factile auth login --help' for private sign-in options.", server)
				return res, nil
			}
			return failedStatus(res, err), nil
		}
	}
	// Reload latest stored metadata in case refresh updated ExpiresAt.
	latest, loaded, err := c.Store.Load(server)
	if err != nil {
		return StatusResult{}, err
	}
	if !loaded || latest.AccessToken != tok.AccessToken || latest.PrincipalID != cred.PrincipalID ||
		(cred.PrincipalID != "" && cred.PrincipalID != principal.PrincipalID) {
		return StatusResult{}, &Error{Code: "account_mismatch", Message: "The active account changed during verification."}
	}
	res.ExpiresAt = formatOptionalTime(latest.ExpiresAt)
	res.Scopes = latest.Scopes
	applyPrincipalToStatus(&res, principal)
	return res, nil
}

func failedStatus(res StatusResult, err error) StatusResult {
	res.Authenticated = false
	res.State = "unreachable"
	res.Message = "Could not verify access with the Factile server."
	var failure *Error
	if errors.As(err, &failure) && failure.Code == "permission_denied" {
		res.State = "permission_denied"
		res.Message = "Permission to verify this account was denied."
	}
	return res
}

// Logout revokes the token server-side when possible and deletes local stored credentials.
func (c *Client) Logout(ctx context.Context, opts LogoutOptions) (LogoutResult, error) {
	server, err := c.ResolveServer(opts.Server)
	if err != nil {
		return LogoutResult{}, err
	}
	envPresent := strings.TrimSpace(os.Getenv("FACTILE_TOKEN")) != ""
	cred, ok, err := c.Store.Load(server)
	if err != nil {
		return LogoutResult{}, err
	}
	result := LogoutResult{
		Server:          server,
		LoggedOut:       true,
		HadCredentials:  ok,
		EnvTokenPresent: envPresent,
	}
	if ok {
		tokenToRevoke := cred.RefreshToken
		if tokenToRevoke == "" {
			tokenToRevoke = cred.AccessToken
		}
		if tokenToRevoke != "" && cred.RevocationEndpoint != "" && cred.ClientID != "" {
			if revokeErr := c.revokeToken(ctx, cred.RevocationEndpoint, cred.ClientID, tokenToRevoke); revokeErr == nil {
				result.ServerRevoked = true
			}
		}
		if _, err := c.Store.Delete(server); err != nil {
			return LogoutResult{}, err
		}
	}
	if envPresent {
		result.Message = "Stored credentials removed. Note: FACTILE_TOKEN is still set in your environment."
	} else if !ok {
		result.Message = "No stored credentials found for " + server + "."
	} else if result.ServerRevoked {
		result.Message = "Signed out of " + server + " and revoked the session server-side."
	} else {
		result.Message = "Removed local credentials for " + server + "."
	}
	return result, nil
}

// Discard only a newly issued grant. A failed save might still have written
// the credential, and a provider might have returned a token already in use.
func (c *Client) revokeUnsavedGrant(ctx context.Context, cfg CLIConfig, tok tokenResponse) {
	if cfg.RevocationEndpoint == "" {
		return
	}
	current, exists, err := c.Store.Load(cfg.Server)
	if err != nil {
		return
	}
	if exists {
		for _, saved := range []string{current.AccessToken, current.RefreshToken} {
			if saved != "" && (saved == tok.AccessToken || saved == tok.RefreshToken) {
				return
			}
		}
	}
	token := tok.RefreshToken
	if token == "" {
		token = tok.AccessToken
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	_ = c.revokeToken(ctx, cfg.RevocationEndpoint, cfg.ClientID, token)
}

func (c *Client) revokeToken(ctx context.Context, endpoint, clientID, token string) error {
	form := url.Values{
		"client_id": {clientID},
		"token":     {token},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	return fmt.Errorf("revocation returned HTTP %d", resp.StatusCode)
}

// With no slug or pin the caller resolves ambiguity from the returned memberships.
func (p PrincipalInfo) checkAccount(expectedID, slug, pin string) (OrganizationSummary, error) {
	if p.Kind != "human" || strings.TrimSpace(p.PrincipalID) == "" || (expectedID != "" && p.PrincipalID != expectedID) {
		return OrganizationSummary{}, &Error{Code: "account_mismatch", Message: "The intended human account could not be verified."}
	}
	var match OrganizationSummary
	unavailable := &Error{Code: "organization_unavailable", Message: "Could not verify active membership in the intended organization."}
	for _, org := range p.Organizations {
		if org.OrganizationID == "" || org.Slug == "" {
			return OrganizationSummary{}, unavailable
		}
		if (pin != "" && org.OrganizationID != pin) || (slug != "" && org.Slug != slug) {
			continue
		}
		if pin == "" && slug == "" && len(p.Organizations) > 1 {
			continue
		}
		if match.OrganizationID != "" {
			return OrganizationSummary{}, unavailable
		}
		match = org
	}
	if len(p.Organizations) == 0 || ((slug != "" || pin != "") && match.OrganizationID == "") {
		return OrganizationSummary{}, unavailable
	}
	return match, nil
}

// CheckAccount honors a pinned environment selection, but not a stored default.
func (s *StatusResult) CheckAccount(expectedID, slug string) error {
	p := PrincipalInfo{Kind: s.PrincipalKind, PrincipalID: s.PrincipalID, Organizations: s.Organizations}
	var pin string
	if s.Source == "env" {
		pin = s.OrganizationID
	}
	org, err := p.checkAccount(expectedID, slug, pin)
	if err != nil {
		return err
	}
	s.OrganizationID, s.OrganizationSlug, s.OrganizationName = org.OrganizationID, org.Slug, org.Name
	return nil
}

func selectOrganization(principal PrincipalInfo, requested string) (OrganizationSummary, error) {
	req := strings.TrimSpace(requested)
	if req != "" {
		for _, org := range principal.Organizations {
			if strings.EqualFold(org.Slug, req) || org.OrganizationID == req {
				return org, nil
			}
		}
		slugs := make([]string, 0, len(principal.Organizations))
		for _, org := range principal.Organizations {
			slugs = append(slugs, org.Slug)
		}
		if len(slugs) == 0 {
			return OrganizationSummary{}, &Error{
				Code:    "permission_denied",
				Message: fmt.Sprintf("Organization %q is not available for this account.", req),
			}
		}
		return OrganizationSummary{}, &Error{
			Code:    "permission_denied",
			Message: fmt.Sprintf("Organization %q is not among your active organizations (%s).", req, strings.Join(slugs, ", ")),
		}
	}
	if principal.OrganizationID != "" {
		for _, org := range principal.Organizations {
			if org.OrganizationID == principal.OrganizationID {
				return org, nil
			}
		}
		return OrganizationSummary{OrganizationID: principal.OrganizationID}, nil
	}
	for _, org := range principal.Organizations {
		if !org.IsPersonal {
			return org, nil
		}
	}
	if len(principal.Organizations) > 0 {
		return principal.Organizations[0], nil
	}
	return OrganizationSummary{}, nil
}

func applyPrincipalToStatus(res *StatusResult, principal PrincipalInfo) {
	res.PrincipalID = principal.PrincipalID
	res.PrincipalKind = principal.Kind
	res.Email = principal.PrimaryEmail
	res.DisplayName = principal.DisplayName
	if principal.OrganizationID != "" {
		res.OrganizationID = principal.OrganizationID
	}
	if len(principal.Organizations) > 0 {
		res.Organizations = principal.Organizations
		for _, org := range principal.Organizations {
			if org.OrganizationID == res.OrganizationID {
				res.OrganizationSlug = org.Slug
				res.OrganizationName = org.Name
				break
			}
		}
	}
}

func splitScopes(raw string) []string {
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return nil
	}
	seen := map[string]struct{}{}
	out := make([]string, 0, len(fields))
	for _, field := range fields {
		if _, ok := seen[field]; ok {
			continue
		}
		seen[field] = struct{}{}
		out = append(out, field)
	}
	sort.Strings(out)
	return out
}

func formatOptionalTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func extractOAuthErrorCode(body []byte) string {
	var parsed struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &parsed) == nil {
		return strings.TrimSpace(parsed.Error)
	}
	return ""
}

func parseOAuthError(status int, body []byte, fallback string) error {
	if status >= http.StatusInternalServerError || status == http.StatusTooManyRequests {
		return &Error{Code: "remote_source_unavailable", Message: "The authorization service is unavailable."}
	}
	var parsed struct {
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
	}
	if json.Unmarshal(body, &parsed) == nil && parsed.Error != "" {
		msg := parsed.ErrorDescription
		if msg == "" {
			msg = fmt.Sprintf("%s (%s)", fallback, parsed.Error)
		}
		code := "auth_failed"
		if status == http.StatusUnauthorized {
			code = "auth_required"
		}
		return &Error{Code: code, Message: msg, Details: map[string]any{"oauth_error": parsed.Error}}
	}
	return &Error{Code: "auth_failed", Message: fmt.Sprintf("%s (HTTP %d)", fallback, status)}
}

func parseAPIError(status int, body []byte, fallback string) error {
	var envelope struct {
		Error struct {
			Code    string         `json:"code"`
			Message string         `json:"message"`
			Details map[string]any `json:"details,omitempty"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &envelope) == nil && envelope.Error.Code != "" {
		msg := envelope.Error.Message
		if msg == "" {
			msg = fallback
		}
		return &Error{Code: envelope.Error.Code, Message: msg, Details: envelope.Error.Details}
	}
	code := "remote_source_unavailable"
	switch status {
	case http.StatusUnauthorized:
		code = "auth_required"
	case http.StatusForbidden:
		code = "permission_denied"
	case http.StatusNotFound:
		code = "source_not_found"
	case http.StatusTooManyRequests:
		code = "rate_limited"
	}
	return &Error{Code: code, Message: fallback}
}
