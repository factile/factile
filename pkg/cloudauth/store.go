package cloudauth

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/factile/factile/internal/atomicfile"
)

const keychainServiceName = "factile-cli"

// StoredCredential holds user-scoped OAuth credentials for one Factile server.
// Secrets stay strictly in user-scoped storage and are never printed to output.
type StoredCredential struct {
	Server             string    `json:"server"`
	Issuer             string    `json:"issuer"`
	Resource           string    `json:"resource"`
	ClientID           string    `json:"client_id"`
	TokenEndpoint      string    `json:"token_endpoint"`
	RevocationEndpoint string    `json:"revocation_endpoint,omitempty"`
	Scopes             []string  `json:"scopes,omitempty"`
	AccessToken        string    `json:"access_token,omitempty"`
	RefreshToken       string    `json:"refresh_token,omitempty"`
	ExpiresAt          time.Time `json:"expires_at,omitempty"`
	PrincipalID        string    `json:"principal_id,omitempty"`
	PrincipalKind      string    `json:"principal_kind,omitempty"`
	Email              string    `json:"email,omitempty"`
	DisplayName        string    `json:"display_name,omitempty"`
	OrganizationID     string    `json:"organization_id,omitempty"`
	OrganizationSlug   string    `json:"organization_slug,omitempty"`
	OrganizationName   string    `json:"organization_name,omitempty"`
	UpdatedAt          time.Time `json:"updated_at,omitempty"`

	// This write policy is never serialized. Only explicit login switches servers.
	keepDefault bool
}

// Store persists user-scoped CLI credentials outside any Factile workspace.
type Store interface {
	Backend() string
	DefaultServer() (string, error)
	Load(server string) (StoredCredential, bool, error)
	Save(cred StoredCredential) error
	Delete(server string) (bool, error)
}

type credentialsFile struct {
	Version       int                         `json:"version"`
	DefaultServer string                      `json:"default_server,omitempty"`
	Credentials   map[string]StoredCredential `json:"credentials"`
}

type configMetaFile struct {
	Version       int    `json:"version"`
	DefaultServer string `json:"default_server,omitempty"`
}

// DefaultConfigDir resolves the user-scoped Factile CLI config directory.
func DefaultConfigDir() (string, error) {
	if explicit := strings.TrimSpace(os.Getenv("FACTILE_CONFIG_DIR")); explicit != "" {
		return explicit, nil
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "factile"), nil
	}
	if runtime.GOOS == "windows" {
		base, err := os.UserConfigDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(base, "factile"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "factile"), nil
}

// DefaultStore returns an OS-keychain-backed store when available, falling back
// transparently to a 0600 XDG credentials file.
func DefaultStore() (Store, error) {
	dir, err := DefaultConfigDir()
	if err != nil {
		return nil, err
	}
	fileStore := NewFileStore(dir)
	mode := strings.ToLower(strings.TrimSpace(os.Getenv("FACTILE_CREDENTIAL_STORE")))
	if mode == "file" || strings.TrimSpace(os.Getenv("FACTILE_CONFIG_DIR")) != "" {
		return fileStore, nil
	}
	if keychain := detectKeychainBackend(); keychain != nil {
		return &KeychainStore{
			configDir: dir,
			backend:   keychain,
			fallback:  fileStore,
		}, nil
	}
	return fileStore, nil
}

// FileStore persists credentials in a 0600 file inside a 0700 user config directory.
type FileStore struct {
	dir string
}

func NewFileStore(dir string) *FileStore {
	return &FileStore{dir: dir}
}

func (s *FileStore) Backend() string {
	return "file"
}

func (s *FileStore) path() string {
	return filepath.Join(s.dir, "credentials.json")
}

func (s *FileStore) DefaultServer() (string, error) {
	data, err := s.readFile()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(data.DefaultServer), nil
}

func (s *FileStore) Load(server string) (StoredCredential, bool, error) {
	normalized, err := ValidateServerURL(server)
	if err != nil {
		return StoredCredential{}, false, err
	}
	data, err := s.readFile()
	if err != nil {
		return StoredCredential{}, false, err
	}
	cred, ok := data.Credentials[normalized]
	return cred, ok, nil
}

func (s *FileStore) Save(cred StoredCredential) error {
	normalized, err := ValidateServerURL(cred.Server)
	if err != nil {
		return err
	}
	cred.Server = normalized
	data, err := s.readFile()
	if err != nil {
		return err
	}
	if data.Credentials == nil {
		data.Credentials = map[string]StoredCredential{}
	}
	data.Version = 1
	if !cred.keepDefault || data.DefaultServer == "" {
		data.DefaultServer = normalized
	}
	data.Credentials[normalized] = cred
	return s.writeFile(data)
}

func (s *FileStore) Delete(server string) (bool, error) {
	normalized, err := ValidateServerURL(server)
	if err != nil {
		return false, err
	}
	data, err := s.readFile()
	if err != nil {
		return false, err
	}
	_, existed := data.Credentials[normalized]
	if !existed {
		return false, nil
	}
	delete(data.Credentials, normalized)
	if data.DefaultServer == normalized {
		data.DefaultServer = ""
		for remaining := range data.Credentials {
			if data.DefaultServer == "" || remaining < data.DefaultServer {
				data.DefaultServer = remaining
			}
		}
	}
	if len(data.Credentials) == 0 {
		if err := os.Remove(s.path()); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
		return true, nil
	}
	if err := s.writeFile(data); err != nil {
		return false, err
	}
	return true, nil
}

func (s *FileStore) readFile() (credentialsFile, error) {
	target := s.path()
	info, err := os.Lstat(target)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return credentialsFile{Version: 1, Credentials: map[string]StoredCredential{}}, nil
		}
		return credentialsFile{}, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return credentialsFile{}, &Error{Code: "validation_failed", Message: "Refusing to read credentials through a symbolic link."}
	}
	raw, err := os.ReadFile(target)
	if err != nil {
		return credentialsFile{}, err
	}
	var parsed credentialsFile
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return credentialsFile{}, &Error{Code: "validation_failed", Message: "Stored credentials file is malformed."}
	}
	if parsed.Credentials == nil {
		parsed.Credentials = map[string]StoredCredential{}
	}
	return parsed, nil
}

func (s *FileStore) writeFile(data credentialsFile) error {
	if err := ensurePrivateDir(s.dir); err != nil {
		return err
	}
	target := s.path()
	if info, err := os.Lstat(target); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return &Error{Code: "validation_failed", Message: "Refusing to write credentials through a symbolic link."}
	}
	encoded, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	return atomicfile.Write(target, encoded, 0o600)
}

func ensurePrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(dir, 0o700)
	}
	return nil
}

type keychainBackend interface {
	Get(account string) (string, bool, error)
	Set(account, secret string) error
	Delete(account string) (bool, error)
}

// KeychainStore stores secrets in the OS keychain and falls back to FileStore
// if the OS keychain is unavailable at runtime.
type KeychainStore struct {
	configDir string
	backend   keychainBackend
	fallback  *FileStore
}

func (k *KeychainStore) Backend() string {
	return "keychain"
}

func (k *KeychainStore) metaPath() string {
	return filepath.Join(k.configDir, "auth.json")
}

func (k *KeychainStore) DefaultServer() (string, error) {
	if raw, err := os.ReadFile(k.metaPath()); err == nil {
		var meta configMetaFile
		if json.Unmarshal(raw, &meta) == nil && strings.TrimSpace(meta.DefaultServer) != "" {
			return strings.TrimSpace(meta.DefaultServer), nil
		}
	}
	return k.fallback.DefaultServer()
}

func (k *KeychainStore) Load(server string) (StoredCredential, bool, error) {
	normalized, err := ValidateServerURL(server)
	if err != nil {
		return StoredCredential{}, false, err
	}
	raw, ok, err := k.backend.Get(normalized)
	if err == nil && ok {
		var cred StoredCredential
		if unmarshalErr := json.Unmarshal([]byte(raw), &cred); unmarshalErr == nil {
			return cred, true, nil
		}
	}
	return k.fallback.Load(normalized)
}

func (k *KeychainStore) Save(cred StoredCredential) error {
	normalized, err := ValidateServerURL(cred.Server)
	if err != nil {
		return err
	}
	cred.Server = normalized
	defaultServer := normalized
	if cred.keepDefault {
		previous, err := k.DefaultServer()
		if err != nil {
			return err
		}
		if previous != "" {
			defaultServer = previous
		}
	}
	encoded, err := json.Marshal(cred)
	if err != nil {
		return err
	}
	if err := k.backend.Set(normalized, string(encoded)); err == nil {
		// Remove any stale plaintext fallback copy for this server.
		_, _ = k.fallback.Delete(normalized)
		if err := ensurePrivateDir(k.configDir); err == nil {
			meta, _ := json.MarshalIndent(configMetaFile{Version: 1, DefaultServer: defaultServer}, "", "  ")
			_ = atomicfile.Write(k.metaPath(), append(meta, '\n'), 0o600)
		}
		return nil
	}
	return k.fallback.Save(cred)
}

func (k *KeychainStore) Delete(server string) (bool, error) {
	normalized, err := ValidateServerURL(server)
	if err != nil {
		return false, err
	}
	deletedKeychain, _ := k.backend.Delete(normalized)
	deletedFile, fileErr := k.fallback.Delete(normalized)
	if raw, err := os.ReadFile(k.metaPath()); err == nil {
		var meta configMetaFile
		if json.Unmarshal(raw, &meta) == nil && meta.DefaultServer == normalized {
			_ = os.Remove(k.metaPath())
		}
	}
	return deletedKeychain || deletedFile, fileErr
}

func detectKeychainBackend() keychainBackend {
	switch runtime.GOOS {
	case "darwin":
		if path, err := exec.LookPath("security"); err == nil && path != "" {
			return darwinKeychain{binary: path}
		}
	case "linux":
		if strings.TrimSpace(os.Getenv("DBUS_SESSION_BUS_ADDRESS")) == "" {
			return nil
		}
		if path, err := exec.LookPath("secret-tool"); err == nil && path != "" {
			return linuxSecretTool{binary: path}
		}
	}
	return nil
}

type darwinKeychain struct {
	binary string
}

func (d darwinKeychain) Get(account string) (string, bool, error) {
	cmd := exec.Command(d.binary, "find-generic-password", "-s", keychainServiceName, "-a", account, "-w")
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 44 {
			return "", false, nil
		}
		return "", false, err
	}
	raw := strings.TrimRight(string(out), "\r\n")
	if decoded, ok := decodeDarwinKeychainHex(raw); ok {
		return decoded, true, nil
	}
	return raw, true, nil
}

func (d darwinKeychain) Set(account, secret string) error {
	// Pass the hex-encoded secret via stdin using -i and -X to avoid exposing
	// tokens in process argv or hitting interactive quote-parsing issues.
	line, err := formatDarwinKeychainSetCommand(account, secret)
	if err != nil {
		return err
	}
	cmd := exec.Command(d.binary, "-i")
	cmd.Stdin = strings.NewReader(line)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("macOS keychain store failed: %w", err)
	}
	if errMsg := darwinKeychainInteractiveError(stdout.String(), stderr.String()); errMsg != "" {
		return fmt.Errorf("macOS keychain store failed: %s", errMsg)
	}
	return nil
}

func formatDarwinKeychainSetCommand(account, secret string) (string, error) {
	if strings.ContainsAny(account, "\r\n\x00\"") {
		return "", &Error{Code: "validation_failed", Message: "Invalid keychain account identifier."}
	}
	hexSecret := hex.EncodeToString([]byte(secret))
	return fmt.Sprintf("add-generic-password -U -s %q -a %q -X %s\n", keychainServiceName, account, hexSecret), nil
}

func darwinKeychainInteractiveError(stdout, stderr string) string {
	if msg := strings.TrimSpace(stderr); msg != "" {
		return msg
	}
	for _, line := range strings.Split(stdout, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || trimmed == "security>" {
			continue
		}
		lower := strings.ToLower(trimmed)
		if strings.Contains(lower, "security:") || strings.Contains(lower, "seckeychain") || strings.Contains(lower, "error") {
			return trimmed
		}
	}
	return ""
}

func decodeDarwinKeychainHex(raw string) (string, bool) {
	if raw == "" || strings.HasPrefix(raw, "{") || len(raw)%2 != 0 {
		return "", false
	}
	decoded, err := hex.DecodeString(raw)
	if err != nil || !json.Valid(decoded) {
		return "", false
	}
	return string(decoded), true
}

func (d darwinKeychain) Delete(account string) (bool, error) {
	cmd := exec.Command(d.binary, "delete-generic-password", "-s", keychainServiceName, "-a", account)
	if err := cmd.Run(); err != nil {
		return false, nil
	}
	return true, nil
}

type linuxSecretTool struct {
	binary string
}

func (l linuxSecretTool) Get(account string) (string, bool, error) {
	cmd := exec.Command(l.binary, "lookup", "service", keychainServiceName, "account", account)
	out, err := cmd.Output()
	if err != nil {
		return "", false, nil
	}
	trimmed := strings.TrimRight(string(out), "\r\n")
	if trimmed == "" {
		return "", false, nil
	}
	return trimmed, true, nil
}

func (l linuxSecretTool) Set(account, secret string) error {
	cmd := exec.Command(l.binary, "store", "--label", "Factile CLI ("+account+")", "service", keychainServiceName, "account", account)
	cmd.Stdin = bytes.NewBufferString(secret)
	return cmd.Run()
}

func (l linuxSecretTool) Delete(account string) (bool, error) {
	if _, ok, _ := l.Get(account); !ok {
		return false, nil
	}
	cmd := exec.Command(l.binary, "clear", "service", keychainServiceName, "account", account)
	if err := cmd.Run(); err != nil {
		return false, err
	}
	return true, nil
}
