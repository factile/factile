package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/factile/factile/pkg/bootstrap"
	"github.com/factile/factile/pkg/factile"
	"github.com/factile/factile/pkg/remotesource"
	"github.com/factile/factile/pkg/skill"
	"github.com/factile/factile/pkg/vfs"
)

const projectSetupUsage = `factile [--workspace <root>] project setup <organization/project> --input <file|-> [--apply <approval>] --json

Preview first. After explicit approval repeat the same request with --apply
and the returned approval value. Without --workspace only Cloud is involved.
With --workspace preview the exact root and files, then connect that root
after verifying the saved project. No login, publishing or access changes.

Use factile catalog --org <slug> --json to identify projects and knowledge.
Select by stable ID, or explicitly create with an audience. Empty group_ids
shares project metadata with the organization. Examples of --input JSON:
  {"project_id":"project_123"}
  {"create":{"title":"Forecast","description":"Delivery planning","group_ids":[]}}
  {"project_id":"project_123","add":[{"knowledge_base_id":"kb_1","relation":"uses","policy":"follow","required":true}]}

Creation also accepts add. Use maintains only for confirmed responsibility.
Use pin to freeze all current links at the revisions shown in the preview.
Only a direct human owner or administrator with factile.read and factile.publish
can save changes. A member can select a visible project. Access to each source
is checked separately. Retry the same approved input after an interruption.
If the reviewed state changes, inspect it and get a new decision.`

func runProjectSetup(ctx context.Context, args []string, global globals, stdin io.Reader, stdout io.Writer) (int, error) {
	if hasHelp(args) {
		return showUsage(stdout, projectSetupUsage)
	}
	if !global.structuredOutput() || (len(args) != 5 && len(args) != 7) || args[1] != "setup" || args[3] != "--input" {
		return usage(global, stdout, projectSetupUsage)
	}
	apply := ""
	if len(args) == 7 {
		if args[5] != "--apply" || args[6] == "" {
			return usage(global, stdout, projectSetupUsage)
		}
		apply = args[6]
	}
	data, err := readContent(args[4], stdin)
	if err != nil {
		return 0, err
	}
	var request remotesource.ProjectSetupRequest
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if len(data) > 1<<20 || dec.Decode(&request) != nil || dec.Decode(new(any)) != io.EOF {
		return 0, factile.NewError(factile.ErrValidationFailed, "Expected one project setup request. See factile project setup --help.")
	}
	local, err := setupCheckout(global.Workspace)
	if err != nil {
		return 0, err
	}
	auth, err := newCloudAuthClient()
	if err != nil {
		return 0, err
	}
	client := remotesource.Client{Auth: auth}
	session, plan, err := client.SetupProject(ctx, args[2], request, local, apply)
	if err != nil {
		if remote, ok := err.(*remotesource.Error); ok && plan.URL != "" {
			details := make(map[string]any)
			maps.Copy(details, remote.Details)
			details["project_url"] = plan.URL
			return 0, &factile.AppError{Code: remote.Code, Message: remote.Message, Details: details}
		}
		return 0, err
	}
	if local == nil || plan.Verified == nil {
		return writeResult(stdout, global, plan)
	}
	// Recheck the local preview after network calls and before any checkout write.
	current, err := setupCheckout(local.Root)
	if err == nil && !reflect.DeepEqual(local, current) {
		err = factile.NewError(factile.ErrRevisionMismatch, "The checkout changed. Review a new local preview.")
	}
	var connected remotesource.ProjectDetail
	var agent string
	if err == nil {
		connected, agent, err = connectVerifiedProject(ctx, local.Root, session, *plan.Verified)
	}
	if err != nil {
		return 0, &factile.AppError{Code: factile.ErrorCode(factile.NormalizeError(err)),
			Message: "Project verified. Checkout connection incomplete. Inspect local changes and retry by stable ID. " + err.Error(),
			Details: map[string]any{"status": plan.Status, "verified": plan.Verified, "root": local.Root, "project_url": plan.URL}}
	}
	return writeResult(stdout, global, struct {
		remotesource.ProjectSetup
		Connected remotesource.ProjectDetail `json:"connected"`
		Agent     string                     `json:"agent"`
	}{plan, connected, agent})
}

func setupCheckout(root string) (*remotesource.SetupCheckout, error) {
	if root == "" {
		return nil, nil
	}
	dir, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	binding, err := vfs.LoadProject(dir)
	if err != nil {
		return nil, err
	}
	local := &remotesource.SetupCheckout{Root: dir, Binding: binding, Files: []string{}, Mounts: []string{}}
	if binding == nil {
		local.Files = append(local.Files, vfs.ProjectFilename)
	}
	h := sha256.New()
	ws, err := vfs.ResolveWorkspace(vfs.ResolveWorkspaceOptions{Workspace: dir})
	if _, statErr := os.Lstat(vfs.ManifestPath(dir)); os.IsNotExist(statErr) {
		plan, err := bootstrap.Prepare(bootstrap.Options{Workspace: dir, Agent: bootstrap.AgentNone})
		if err != nil {
			return nil, err
		}
		ws = vfs.WorkspaceContext{WorkspaceDir: dir, RootBundleDir: filepath.Join(dir, plan.RootBundlePath), StateDir: filepath.Join(dir, vfs.StateDirname)}
		local.Files = append(local.Files, vfs.ManifestFilename)
		if plan.WritesBundleMetadata() {
			local.Files = append(local.Files, filepath.Join(plan.RootBundlePath, vfs.ManifestFilename))
		}
		if manifest, err := os.ReadFile(vfs.ManifestPath(ws.RootBundleDir)); err == nil {
			local.BundleRevision = fmt.Sprintf("sha256:%x", sha256.Sum256(manifest))
		} else if !os.IsNotExist(err) {
			return nil, err
		}
		for _, name := range []string{"index.md", "overview.md"} {
			path := filepath.Join(plan.RootBundlePath, name)
			if _, err := os.Lstat(filepath.Join(dir, path)); os.IsNotExist(err) {
				local.Files = append(local.Files, path)
			} else if err != nil {
				return nil, err
			}
		}
		ignore, err := os.ReadFile(filepath.Join(dir, ".gitignore"))
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		local.IgnoreRevision = fmt.Sprintf("sha256:%x", sha256.Sum256(ignore))
		if !slices.ContainsFunc(strings.Split(string(ignore), "\n"), func(line string) bool {
			return strings.TrimSpace(line) == "/.factile/"
		}) {
			local.Files = append(local.Files, ".gitignore")
		}
	} else if err != nil {
		return nil, err
	}
	local.Bundle = ws.RootBundleDir
	if _, err := os.Stat(ws.RootBundleDir); err == nil {
		mounts, err := vfs.LoadWorkspaceMounts(ws)
		if err != nil {
			return nil, err
		}
		for _, m := range mounts {
			if m.MountPath == "/" {
				continue
			}
			if err := json.NewEncoder(h).Encode(m); err != nil {
				return nil, err
			}
			local.Mounts = append(local.Mounts, m.MountPath)
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if canInstallReader(dir) {
		if _, err := skill.PrepareRepoInstallAt(dir, skill.InstallOptions{Mode: skill.ModeReader, Scope: "repo"}); err != nil {
			return nil, err
		}
		local.Files = append(local.Files, ".agents/skills/factile/SKILL.md", "AGENTS.md", ".codex/config.toml")
	}
	local.MountRevision = fmt.Sprintf("sha256:%x", h.Sum(nil))
	return local, nil
}
