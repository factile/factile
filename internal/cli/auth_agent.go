package cli

import (
	"context"
	"crypto/rand"
	"html/template"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/factile/factile/pkg/cloudauth"
	"github.com/factile/factile/pkg/factile"
)

var startAuthBrowser = cloudauth.StartBrowser

const accountRecovery = "Could not verify the intended account. Check factile auth status in your private terminal. Only to replace a missing or incorrect saved identity, run factile auth login there with the intended --server and --org. This changes your defaults. Agents must not switch accounts."

// On displayless Linux xdg-open may use a text browser with no visible
// terminal. Keep only the user's other configured handlers, in order.
func privateBrowser() (string, bool) {
	if strings.TrimSpace(os.Getenv("FACTILE_NO_BROWSER")) != "" {
		return "", false
	}
	if runtime.GOOS != "linux" || os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != "" {
		return "", true
	}
	var handlers []string
	for _, handler := range strings.Split(os.Getenv("BROWSER"), ":") {
		fields := strings.Fields(handler)
		if len(fields) == 0 {
			continue
		}
		switch filepath.Base(fields[0]) {
		case "xdg-open", "sensible-browser", "www-browser", "links2", "elinks", "links", "lynx", "w3m":
			continue
		}
		handlers = append(handlers, handler)
	}
	return strings.Join(handlers, ":"), len(handlers) != 0
}

func agentSignIn(ctx context.Context, server, org, principal string) (cloudauth.StatusResult, error) {
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	var empty cloudauth.StatusResult
	client, err := newCloudAuthClient()
	if err != nil {
		return empty, agentSignInError(ctx, err)
	}
	server, err = client.ResolveServer(server)
	if err != nil {
		return empty, agentSignInError(ctx, err)
	}
	opts := cloudauth.StatusOptions{Server: server, Unscoped: true}
	status, err := client.Status(ctx, opts)
	if err != nil {
		return empty, agentSignInError(ctx, err)
	}
	if status.Server != server || (principal != "" && status.PrincipalID != "" && principal != status.PrincipalID) {
		return empty, factile.NewError("account_mismatch", accountRecovery)
	}
	switch status.State {
	case "logged_out", "expired", "revoked":
		if status.Source == "env" {
			return empty, factile.NewError("revoked", "The environment session was rejected. Device sign-in cannot replace it.")
		}
		browser, available := privateBrowser()
		if !available {
			return empty, privateUIUnavailable()
		}
		if principal == "" {
			principal = status.PrincipalID
		}
		loginCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		var shown bool
		result, err := client.Login(loginCtx, cloudauth.LoginOptions{
			Server: server, Org: org, ExpectedPrincipalID: principal, DeferOrganization: true,
		}, func(device cloudauth.DeviceAuthorization) {
			shown = showApproval(loginCtx, server, org, device.VerificationURIComplete, browser)
			if !shown {
				cancel()
			}
		})
		if loginCtx.Err() != nil && ctx.Err() == nil && !shown {
			return empty, privateUIUnavailable()
		}
		if err != nil {
			return empty, agentSignInError(ctx, err)
		}
		// Verify the saved session, including which account subsequent CLI calls will use.
		principal = result.PrincipalID
		status, err = client.Status(ctx, opts)
		if err != nil {
			return empty, agentSignInError(ctx, err)
		}
	}
	if ctx.Err() != nil || status.State != "authenticated" || !status.Authenticated || status.Server != server {
		return empty, agentSignInError(ctx, factile.NewError(status.State, ""))
	}
	if err := status.CheckAccount(principal, org); err != nil {
		return empty, agentSignInError(ctx, err)
	}
	return status, nil
}

func privateUIUnavailable() error {
	return factile.NewError("private_ui_unavailable", "No private approval page available. Continue local discovery. The user can run factile setup codex --sign-in-only in a private terminal on this host. Recheck CLI access without requesting login output.")
}

// Never forward provider errors, which can contain the login URL or token values.
func agentSignInError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return factile.NewError("auth_cancelled", "Sign-in cancelled.")
	}
	switch factile.ErrorCode(factile.NormalizeError(err)) {
	case "auth_denied":
		return factile.NewError("auth_denied", "Sign-in denied. Continue locally.")
	case "auth_expired", "expired":
		return factile.NewError("auth_expired", "Sign-in expired before access was verified.")
	case "revoked", "auth_required", "logged_out":
		return factile.NewError("revoked", "The CLI session was rejected or is no longer available.")
	case "account_mismatch":
		return factile.NewError("account_mismatch", accountRecovery)
	case "organization_unavailable", "permission_denied":
		return factile.NewError("organization_unavailable", "Could not verify access to the intended organization. Check current memberships and any FACTILE_ORGANIZATION_ID setting.")
	case "unreachable", "remote_source_unavailable", "cli_auth_unavailable", "authentication_unavailable", "rate_limited":
		return factile.NewError("unreachable", "The sign-in service is unavailable. Continue locally.")
	default:
		return factile.NewError("auth_failed", "Could not complete sign-in. Check the trusted CLI configuration privately.")
	}
}

var approvalPage = template.Must(template.New("approval").Parse(`<!doctype html>
<html lang="en"><meta charset="utf-8"><title>Sign in to Factile</title>
<main style="font:1.1rem/1.5 system-ui;max-width:34rem;margin:12vh auto;padding:1rem">
<h1>Sign in to Factile{{if .Org}} to continue with {{.Org}}{{end}}</h1>
<p>Approve only if you started this CLI request for <strong>{{.Server}}</strong>.</p>
<p><a href="{{.Link}}" rel="noreferrer">Review and approve CLI access</a></p>
<p>Keep this temporary link private. After approval, return to Codex. It will continue automatically.</p>
</main></html>`))

// Give the desktop opener only a one-use loopback address. The approval link
// stays out of process arguments, files, stdout, stderr and CLI traces.
func showApproval(ctx context.Context, server, org, link, browser string) bool {
	if link == "" {
		return false
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return false
	}
	defer listener.Close()
	host := listener.Addr().String()
	path := "/" + rand.Text()
	delivered := make(chan bool, 1)
	var used atomic.Bool
	ui := &http.Server{ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second, ErrorLog: log.New(io.Discard, "", 0)}
	ui.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != host || r.Method != "GET" || r.RequestURI != path || used.Swap(true) {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'")
		w.Header().Set("Referrer-Policy", "no-referrer")
		err := approvalPage.Execute(w, struct{ Server, Org, Link string }{server, org, link})
		delivered <- err == nil
	})
	go ui.Serve(listener)
	defer ui.Close()
	done, err := startAuthBrowser("http://"+host+path, browser)
	if err != nil {
		return false
	}
	timeout := time.After(15 * time.Second)
	for {
		select {
		case err := <-done:
			if err != nil {
				return false
			}
			done = nil
		case ok := <-delivered:
			// Allow the browser response to finish before closing the listener.
			return ui.Shutdown(ctx) == nil && ok
		case <-ctx.Done():
			return false
		case <-timeout:
			return false
		}
	}
}
