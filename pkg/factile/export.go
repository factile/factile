package factile

import (
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/factile/factile/pkg/vfs"
)

// The prepared reader records the descriptor (including its pin) and a
// sha256sum inventory after comparing the export with the Git archive.
// Recompute the inventory from the mount, never opening paths from the proof.
func exportStatus(ws vfs.WorkspaceContext, source vfs.Mount) vfs.LocalCheckoutStatus {
	unknown := vfs.LocalCheckoutStatus{Export: "unverified", Reason: "Export proof unavailable. Compare the bundle with the declared revision."}
	name := strings.TrimSuffix(filepath.Base(source.RegistryPath), ".mount.toml")
	dir := filepath.Join(ws.StateDir, "bin")
	pin, err := os.ReadFile(filepath.Join(dir, "pin.sha256"))
	rel, relErr := filepath.Rel(ws.WorkspaceDir, source.RegistryPath)
	if err != nil || relErr != nil || !strings.HasSuffix(string(pin), "  "+filepath.ToSlash(rel)+"\n") {
		return unknown
	}
	descriptor, err := os.ReadFile(source.RegistryPath)
	if err != nil {
		return unknown
	}
	match := false
	if string(pin) != fmt.Sprintf("%x  %s\n", sha256.Sum256(descriptor), filepath.ToSlash(rel)) {
		return vfs.LocalCheckoutStatus{Export: "changed", PinMatches: &match, Reason: "Export descriptor changed. Check the declared pin and source."}
	}
	proof, err := os.ReadFile(filepath.Join(dir, name+".sha256"))
	if err != nil || len(proof) == 0 {
		return unknown
	}
	changed := vfs.LocalCheckoutStatus{Export: "changed", PinMatches: &match, Reason: "Export differs from the verified inventory. Check missing, added and changed files."}
	var files []string
	err = fs.WalkDir(os.DirFS(source.SourcePath), ".", func(path string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			if !entry.Type().IsRegular() || strings.ContainsAny(path, "\n\\") {
				return fs.ErrInvalid
			}
			files = append(files, path)
		}
		return err
	})
	if err == fs.ErrInvalid {
		return changed
	}
	if err != nil {
		return unknown
	}
	slices.Sort(files)
	var actual strings.Builder
	for _, path := range files {
		file, err := os.Open(filepath.Join(source.SourcePath, path))
		if err != nil {
			return unknown
		}
		hash := sha256.New()
		_, err = io.Copy(hash, file)
		file.Close()
		if err != nil {
			return unknown
		}
		fmt.Fprintf(&actual, "%x  ./%s\n", hash.Sum(nil), path)
	}
	match = actual.String() == string(proof)
	if !match {
		return changed
	}
	return vfs.LocalCheckoutStatus{Export: "verified", PinMatches: &match}
}
