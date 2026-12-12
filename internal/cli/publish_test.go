package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIPublishHelpAndDryRunJSON(t *testing.T) {
	t.Run("help", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := Run(context.Background(), []string{"publish", "--help"}, nil, &stdout, &stderr)
		if code != 0 || !strings.Contains(stdout.String(), "factile publish [bundle-dir] --to factile://<publisher>/<bundle>") {
			t.Fatalf("unexpected publish help: code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}
	})

	t.Run("dry-run in active workspace", func(t *testing.T) {
		wsDir := t.TempDir()
		bundleDir := filepath.Join(wsDir, "docs")
		if err := os.MkdirAll(filepath.Join(bundleDir, "guides"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(wsDir, "factile.toml"), []byte("version = 2\n\n[workspace]\nroot = \"docs\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(bundleDir, "factile.toml"), []byte("version = 2\n\n[bundle]\nname = \"docs\"\ntitle = \"Team Docs\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(bundleDir, "index.md"), []byte("---\nokf_version: \"0.3\"\ntitle: Team Docs\n---\n\n# Team Docs\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(bundleDir, "guides", "intro.md"), []byte("---\ntype: Guide\ntitle: Intro\n---\n\n# Intro\n\nHello.\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		var stdout, stderr bytes.Buffer
		code := Run(context.Background(), []string{
			"--workspace", wsDir,
			"publish", "--to", "factile://acme/team-docs", "--channel", "stable", "--visibility", "private", "--dry-run", "--json",
		}, nil, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("dry-run failed: code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
		}
		var payload map[string]any
		if err := json.Unmarshal(stdout.Bytes(), &payload); err != nil {
			t.Fatalf("invalid json stdout=%q err=%v", stdout.String(), err)
		}
		if payload["dry_run"] != true || payload["source_uri"] != "factile://acme/team-docs" || payload["channel"] != "stable" || payload["visibility"] != "private" {
			t.Fatalf("unexpected dry-run JSON: %#v", payload)
		}
	})

	t.Run("secret rejected with exit 3", func(t *testing.T) {
		bundleDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(bundleDir, "index.md"), []byte("---\nokf_version: \"0.3\"\ntitle: Bad\n---\n\n# Bad\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(bundleDir, "doc.md"), []byte("---\ntype: Guide\ntitle: Doc\n---\n\n# Doc\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(bundleDir, ".env"), []byte("SECRET=123\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		var stdout, stderr bytes.Buffer
		code := Run(context.Background(), []string{"publish", bundleDir, "--to", "factile://acme/bad", "--dry-run", "--json"}, nil, &stdout, &stderr)
		if code != 3 {
			t.Fatalf("expected exit 3 for secret_detected, got %d stderr=%s", code, stderr.String())
		}
		if !strings.Contains(stderr.String(), "secret_detected") {
			t.Fatalf("expected secret_detected in stderr, got %s", stderr.String())
		}
	})
}
