package factile

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/factile/factile/pkg/gitsource"
)

func TestLocalPinEvidence(t *testing.T) {
	dir, w := referenceFixture(t, "workspace", "")
	git := func(args ...string) string {
		t.Helper()
		out, err := gitsource.NewRunner().Run(t.Context(), dir, args...)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	git("init")
	git("add", "docs")
	git("-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "-m", "fixture")
	parent := git("rev-parse", "HEAD")
	pin := strings.Repeat("a", 40)
	base := "exports/" + pin + "/docs/"
	descriptor := "source = \"../" + base + "\"\nrevision = \"" + pin + "\"\nwritable = false\n"
	manifest := "version = 2\n[bundle]\nname = \"contracts\"\n"
	file := "---\ntype: Guide\n---\nOriginal.\n"
	referenceFile(t, dir, "docs/contracts.mount.toml", descriptor)
	referenceFile(t, dir, base+"factile.toml", manifest)
	referenceFile(t, dir, base+"guide.md", file)
	assertExport := func(state string, warning bool) {
		t.Helper()
		result, err := w.Summary(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		check := result.Sources[0].LocalCheckout
		if check == nil || check.Export != state || check.ObservedRevision == parent || (result.Health[0].Status == "warning") != warning {
			t.Fatalf("export %s attributed to parent or incorrect warning: %+v %+v", state, check, result.Health)
		}
		if state == "unverified" && check.PinMatches != nil || state != "unverified" && (check.PinMatches == nil || *check.PinMatches != (state == "verified")) {
			t.Fatalf("%s pin: %+v", state, check)
		}
	}
	assertExport("unverified", true)
	referenceFile(t, dir, ".factile/bin/pin.sha256", fmt.Sprintf("%x  docs/contracts.mount.toml\n", sha256.Sum256([]byte(descriptor))))
	assertExport("unverified", true)
	inventory := fmt.Sprintf("%x  ./factile.toml\n%x  ./guide.md\n", sha256.Sum256([]byte(manifest)), sha256.Sum256([]byte(file)))
	referenceFile(t, dir, ".factile/bin/contracts.sha256", inventory)
	assertExport("verified", false)
	referenceFile(t, dir, base+"guide.md", strings.Replace(file, "Original", "Criginal", 1))
	assertExport("changed", true)
	if err := os.Remove(filepath.Join(dir, base, "guide.md")); err != nil {
		t.Fatal(err)
	}
	assertExport("changed", true)
	referenceFile(t, dir, "copy.md", file)
	if err := os.Symlink(filepath.Join(dir, "copy.md"), filepath.Join(dir, base, "guide.md")); err != nil {
		t.Fatal(err)
	}
	assertExport("changed", true)
	if err := os.Remove(filepath.Join(dir, base, "guide.md")); err != nil {
		t.Fatal(err)
	}
	referenceFile(t, dir, base+"guide.md", file)
	referenceFile(t, dir, base+"extra.md", file)
	assertExport("changed", true)
	if err := os.Remove(filepath.Join(dir, base, "extra.md")); err != nil {
		t.Fatal(err)
	}
	referenceFile(t, dir, "docs/contracts.mount.toml", strings.Replace(descriptor, "revision = \""+pin, "revision = \""+parent, 1))
	assertExport("changed", true)
	// Normal tracked bundles still report the owning checkout and real revision drift.
	git("add", "exports")
	git("-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "-m", "tracked")
	referenceFile(t, dir, base+"guide.md", "edit")
	status, err := w.Summary(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	check := status.Sources[0].LocalCheckout
	if check.ObservedRevision != git("rev-parse", "HEAD") || check.PinMatches == nil || *check.PinMatches || check.Dirty == nil || !*check.Dirty {
		t.Fatalf("tracked drift: %+v", check)
	}
}
