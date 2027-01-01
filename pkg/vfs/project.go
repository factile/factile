package vfs

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	"github.com/BurntSushi/toml"
	"github.com/factile/factile/internal/atomicfile"
)

const ProjectFilename = "factile.project.toml"

// ProjectReference is portable identity only. Server and credentials come from the user.
type ProjectReference struct {
	Name string `json:"name" toml:"name"`
	ID   string `json:"id" toml:"id"`
}

var projectName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,98}[a-z0-9])?/[a-z0-9]([a-z0-9-]{0,98}[a-z0-9])?$`)
var projectID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

func ValidProjectName(name string) bool { return projectName.MatchString(name) }
func (r ProjectReference) Valid() bool {
	return ValidProjectName(r.Name) && projectID.MatchString(r.ID)
}

func LoadProject(dir string) (*ProjectReference, error) {
	filename := filepath.Join(dir, ProjectFilename)
	info, err := os.Lstat(filename)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 4096 {
		return nil, layoutError(ErrInvalidWorkspace, "factile.project.toml must be a small regular file.", nil)
	}
	var cfg struct {
		Project ProjectReference `toml:"project"`
	}
	meta, err := toml.DecodeFile(filename, &cfg)
	if err != nil || len(meta.Undecoded()) != 0 || !cfg.Project.Valid() {
		return nil, layoutError(ErrInvalidWorkspace, "Invalid factile.project.toml. Expected only [project] with name and id.", nil)
	}
	return &cfg.Project, nil
}

// BindProject never replaces a different, malformed or symlinked reference.
func BindProject(ws WorkspaceContext, ref ProjectReference) error {
	if !ref.Valid() {
		return layoutError(ErrInvalidWorkspace, "Invalid project identity.", nil)
	}
	body := fmt.Sprintf("[project]\nname = %q\nid = %q\n", ref.Name, ref.ID)
	created, err := atomicfile.Create(filepath.Join(ws.WorkspaceDir, ProjectFilename), []byte(body), 0644)
	if err != nil || created {
		return err
	}
	existing, err := LoadProject(ws.WorkspaceDir)
	if err != nil {
		return err
	}
	if existing == nil || *existing != ref {
		return layoutError(ErrInvalidWorkspace, "Workspace is already connected to a different project. Check factile.project.toml.", nil)
	}
	return nil
}
