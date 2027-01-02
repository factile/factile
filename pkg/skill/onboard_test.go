package skill

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func TestOnboardingUpgradeAndEditProtection(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, ".agents", "skills", "factile-onboard")
	old := fstest.MapFS{
		"SKILL.md":                 {Data: []byte("old skill")},
		"references/connection.md": {Data: []byte("old reference")},
	}
	if _, err := installOnboarding(home, root, old, false); err != nil {
		t.Fatal(err)
	}
	current, err := fs.Sub(onboardAssets, "assets/factile-onboard")
	if err != nil {
		t.Fatal(err)
	}
	check, err := installOnboarding(home, root, current, true)
	if err != nil || len(check) == 0 || check[0].Action != "outdated" {
		t.Fatal("expected a read-only skill upgrade check")
	}
	reference := filepath.Join(root, "references", "connection.md")
	if err := os.WriteFile(reference, []byte("edited"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := installOnboarding(home, root, current, false); err == nil {
		t.Fatal("accepted edited reference")
	}
	for name, want := range map[string]string{"SKILL.md": "old skill", "references/connection.md": "edited"} {
		if data, err := os.ReadFile(filepath.Join(root, name)); err != nil || string(data) != want {
			t.Fatalf("conflict caused partial changes to %s", name)
		}
	}
	if err := os.WriteFile(reference, old["references/connection.md"].Data, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := installOnboarding(home, root, current, false); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(reference); err != nil {
		t.Fatal(err)
	}
	if _, err := installOnboarding(home, root, current, false); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"SKILL.md", "references/connection.md", "agents/openai.yaml"} {
		want, err := fs.ReadFile(current, name)
		if err != nil {
			t.Fatal(err)
		}
		if data, err := os.ReadFile(filepath.Join(root, name)); err != nil || !bytes.Equal(data, want) {
			t.Fatalf("failed upgrade or repair of %s", name)
		}
	}
}

func TestOnboardingPreservesConflicts(t *testing.T) {
	for _, name := range []string{".agents", ".agents/skills", ".agents/skills/factile-onboard", "references", "agents/openai.yaml", ".factile-onboard.json", "SKILL.md"} {
		t.Run(name, func(t *testing.T) {
			home, outside := t.TempDir(), t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			root := filepath.Join(home, ".agents", "skills", "factile-onboard")
			path := filepath.Join(root, name)
			if strings.HasPrefix(name, ".agents") {
				path = filepath.Join(home, name)
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if name == "SKILL.md" || name == ".factile-onboard.json" {
				if err := os.WriteFile(path, []byte("user file"), 0o644); err != nil {
					t.Fatal(err)
				}
			} else if err := os.Symlink(outside, path); err != nil {
				t.Skip(err)
			}
			if _, _, err := InstallOnboarding(); err == nil {
				t.Fatal("accepted unmanaged or symlinked path")
			}
			if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
				t.Fatal("changed symlink target")
			}
			if name == "SKILL.md" || name == ".factile-onboard.json" {
				if data, err := os.ReadFile(path); err != nil || string(data) != "user file" {
					t.Fatal("changed unrecognized user file")
				}
			}
		})
	}
}
