package cloudauth

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

const DefaultServerURL = "https://factile.com"

// ValidateServerURL normalizes a Factile server or OAuth endpoint URL and enforces
// HTTPS for all non-loopback hosts.
func ValidateServerURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", &Error{Code: "validation_failed", Message: "Server URL is required."}
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", &Error{Code: "validation_failed", Message: "Invalid server URL: " + err.Error()}
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "https" && scheme != "http" {
		return "", &Error{Code: "validation_failed", Message: "Server URL must use https:// (http:// is allowed only for loopback addresses)."}
	}
	if parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", &Error{Code: "validation_failed", Message: "Server URL must be an origin or base URL without credentials, query, or fragment."}
	}
	if scheme == "http" && !isLoopbackHost(parsed.Hostname()) {
		return "", &Error{Code: "validation_failed", Message: fmt.Sprintf("Refusing insecure HTTP for non-loopback server %q; use https://.", parsed.Host)}
	}
	parsed.Scheme = scheme
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	return parsed.String(), nil
}

// ValidateEndpointURL validates an OAuth or API endpoint URL and enforces HTTPS
// on all non-loopback hosts while preserving paths.
func ValidateEndpointURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", &Error{Code: "remote_source_unavailable", Message: "Endpoint URL is missing."}
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", &Error{Code: "remote_source_unavailable", Message: "Invalid endpoint URL: " + err.Error()}
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "https" && scheme != "http" {
		return "", &Error{Code: "remote_source_unavailable", Message: "Endpoint URL must use https://."}
	}
	if parsed.Host == "" || parsed.User != nil || parsed.Fragment != "" {
		return "", &Error{Code: "remote_source_unavailable", Message: "Invalid endpoint URL."}
	}
	if scheme == "http" && !isLoopbackHost(parsed.Hostname()) {
		return "", &Error{Code: "remote_source_unavailable", Message: fmt.Sprintf("Refusing insecure HTTP endpoint %q; HTTPS is required.", parsed.Host)}
	}
	parsed.Scheme = scheme
	return parsed.String(), nil
}

func isLoopbackHost(host string) bool {
	lower := strings.ToLower(strings.TrimSpace(host))
	if lower == "localhost" || strings.HasSuffix(lower, ".localhost") {
		return true
	}
	ip := net.ParseIP(lower)
	return ip != nil && ip.IsLoopback()
}

// NewHTTPClient builds an HTTP client with TLS 1.2+ verification enabled,
// automatic HTTP redirects disabled, and optional extra CA certificates loaded
// from FACTILE_CA_BUNDLE or SSL_CERT_FILE.
func NewHTTPClient(timeout time.Duration) (*http.Client, error) {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	tlsCfg, err := buildTLSConfig()
	if err != nil {
		return nil, err
	}
	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          16,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		TLSClientConfig:       tlsCfg,
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, _ []*http.Request) error {
			target := "unknown target"
			if req != nil && req.URL != nil {
				target = fmt.Sprintf("%s://%s%s", req.URL.Scheme, req.URL.Host, req.URL.Path)
			}
			return &Error{
				Code:    "remote_source_unavailable",
				Message: fmt.Sprintf("Refusing automatic HTTP redirect to %s.", target),
			}
		},
	}, nil
}

func buildTLSConfig() (*tls.Config, error) {
	caPath := strings.TrimSpace(os.Getenv("FACTILE_CA_BUNDLE"))
	if caPath == "" {
		caPath = strings.TrimSpace(os.Getenv("SSL_CERT_FILE"))
	}
	if caPath == "" {
		return &tls.Config{MinVersion: tls.VersionTLS12}, nil
	}
	pemBytes, err := os.ReadFile(caPath)
	if err != nil {
		return nil, &Error{Code: "validation_failed", Message: fmt.Sprintf("Read TLS CA bundle %s: %v", caPath, err)}
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if !pool.AppendCertsFromPEM(pemBytes) {
		return nil, &Error{Code: "validation_failed", Message: fmt.Sprintf("TLS CA bundle %s contains no valid PEM certificates.", caPath)}
	}
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		RootCAs:    pool,
	}, nil
}

// OpenBrowser opens an HTTPS (or loopback HTTP) verification URL in the user's browser.
func OpenBrowser(targetURL string) error {
	_, err := StartBrowser(targetURL, "")
	return err
}

// StartBrowser reports the opener's exit asynchronously. A browser can stay
// open past approval, or exit successfully before the page is requested.
func StartBrowser(targetURL, browser string) (<-chan error, error) {
	validated, err := ValidateEndpointURL(targetURL)
	if err != nil {
		return nil, err
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", validated)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", validated)
	default:
		cmd = exec.Command("xdg-open", validated)
		if browser != "" {
			cmd.Env = append(os.Environ(), "BROWSER="+browser)
		}
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	return done, nil
}
