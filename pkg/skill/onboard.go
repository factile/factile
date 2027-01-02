package skill

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/factile/factile/pkg/factile"
)

//go:embed assets/factile-onboard
var onboardAssets embed.FS

// InstallOnboarding installs only the user-wide onboarding skill. Codex
// discovers this directory independently of CODEX_HOME and repo integrations.
func InstallOnboarding() (string, []FileChange, error) {
	return onboarding(false)
}

// CheckOnboarding uses the same file and ownership checks without writing.
func CheckOnboarding() (string, []FileChange, error) {
	return onboarding(true)
}

func onboarding(check bool) (string, []FileChange, error) {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return "", nil, factile.NewError(factile.ErrInvalidPath, "Codex setup requires an absolute home directory.")
	}
	root := filepath.Join(home, ".agents", "skills", "factile-onboard")
	assets, err := fs.Sub(onboardAssets, "assets/factile-onboard")
	if err != nil {
		return "", nil, err
	}
	changes, err := installOnboarding(home, root, assets, check)
	return filepath.Join(root, "SKILL.md"), changes, err
}

// Check every destination before writing. The receipt is written last so a
// retry can accept both previous and current bytes after an interrupted upgrade.
func installOnboarding(home, root string, assets fs.FS, check bool) ([]FileChange, error) {
	receipt := filepath.Join(root, ".factile-onboard.json")
	conflict := func(path string) error {
		return factile.NewError(factile.ErrInvalidPath, "Codex setup needs manual review. Preserve or move aside the edited or unrecognized file at "+path+" before retrying.")
	}
	if err := validateManagedPath(home, receipt, "Codex setup"); err != nil {
		return nil, err
	}
	var previous map[string]string
	if data, err := os.ReadFile(receipt); err == nil {
		if json.Unmarshal(data, &previous) != nil || previous["SKILL.md"] == "" {
			return nil, conflict(receipt)
		}
		for _, digest := range previous {
			if hash, err := hex.DecodeString(digest); err != nil || len(hash) != sha256.Size {
				return nil, conflict(receipt)
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}

	digests := make(map[string]string)
	var plan []preparedRepoChange
	err := fs.WalkDir(assets, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := fs.ReadFile(assets, name)
		if err != nil {
			return err
		}
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := validateManagedPath(home, path, "Codex setup"); err != nil {
			return err
		}
		current, err := os.ReadFile(path)
		if err == nil {
			if !bytes.Equal(current, data) && previous[name] != fmt.Sprintf("%x", sha256.Sum256(current)) {
				return conflict(path)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		digests[name] = fmt.Sprintf("%x", sha256.Sum256(data))
		plan = append(plan, preparedRepoChange{path: path, data: data})
		return nil
	})
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(digests)
	if err != nil {
		return nil, err
	}
	plan = append(plan, preparedRepoChange{path: receipt, data: data})

	var changes []FileChange
	for _, file := range plan {
		if err := validateManagedPath(home, file.path, "Codex setup"); err != nil {
			return nil, err
		}
		if check {
			prepared, err := prepareRepoWrite(file.path, file.data, 0o644)
			if err != nil {
				return nil, err
			}
			action := prepared.action
			switch action {
			case "created":
				action = "missing"
			case "updated":
				action = "outdated"
			}
			changes = append(changes, FileChange{Path: file.path, Action: action})
			continue
		}
		change, err := writeFileIfChanged(file.path, file.data, 0o644)
		if err != nil {
			return nil, err
		}
		changes = append(changes, change)
	}
	if check {
		return changes, nil
	}
	for _, file := range plan {
		if err := validateManagedPath(home, file.path, "Codex setup"); err != nil {
			return nil, err
		}
		actual, err := os.ReadFile(file.path)
		if err != nil || !bytes.Equal(actual, file.data) {
			return nil, fmt.Errorf("Codex setup could not verify %s. Check the file and rerun factile setup codex.", file.path)
		}
	}
	return changes, nil
}
