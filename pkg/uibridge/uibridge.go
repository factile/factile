package uibridge

import (
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/factile/factile/pkg/factile"
)

const APIPrefix = "/api/local/v1"

type Options struct {
	Port        int
	DevAssets   string
	Curator     bool
	IdleTimeout time.Duration
}

type Result struct {
	URL       string `json:"url"`
	API       string `json:"api"`
	Mode      string `json:"mode"`
	DevAssets string `json:"dev_assets,omitempty"`
}

type Server struct {
	result      Result
	listener    net.Listener
	server      *http.Server
	idleTimeout time.Duration
}

type readerWorkspace interface {
	Links(ctx context.Context, path, section string) (factile.ReferenceLinks, error)
	List(ctx context.Context, path string, opts factile.ListOptions) (factile.ListResult, error)
	Stat(ctx context.Context, path string, opts factile.StatOptions) (factile.StatResult, error)
	Read(ctx context.Context, path string, opts factile.ReadOptions) (factile.ConceptResult, error)
	Search(ctx context.Context, path string, query string, opts factile.SearchOptions) (factile.SearchResults, error)
	Context(ctx context.Context, path string, query string, opts factile.ContextOptions) (factile.ContextPack, error)
	Graph(ctx context.Context, path string, opts factile.GraphOptions) (factile.GraphResult, error)
	Validate(ctx context.Context, path string, opts factile.ValidateOptions) (factile.ValidationResult, error)
	Summary(ctx context.Context) (factile.SummaryResult, error)
	ListViews(ctx context.Context) (factile.ViewListResult, error)
	InspectView(ctx context.Context, id string) (factile.ViewResult, error)
}

type curatorWorkspace interface {
	Review(ctx context.Context, path string, opts factile.ReviewOptions) (factile.ConceptResult, error)
	ValidateDraft(ctx context.Context, path string, input factile.DraftValidationInput) (factile.ValidationResult, error)
	readerWorkspace
	Create(ctx context.Context, path string, input factile.CreateConceptInput) (factile.ConceptResult, error)
	Write(ctx context.Context, path string, input factile.WriteConceptInput) (factile.ConceptResult, error)
	Patch(ctx context.Context, path string, input factile.PatchConceptInput) (factile.ConceptResult, error)
	Rename(ctx context.Context, oldPath string, newPath string, opts factile.RenameOptions) (factile.RenameResult, error)
	Deprecate(ctx context.Context, path string, opts factile.DeprecateOptions) (factile.ConceptResult, error)
}

func Start(ws factile.Workspace, opts Options) (*Server, error) {
	summary, err := ws.Summary(context.Background())
	if err != nil {
		return nil, factile.NormalizeError(err)
	}
	listener, err := listenLoopback(opts.Port)
	if err != nil {
		return nil, err
	}

	baseURL := "http://" + listener.Addr().String()
	result := Result{
		URL:       baseURL + "/",
		API:       baseURL + APIPrefix,
		Mode:      mode(opts),
		DevAssets: opts.DevAssets,
	}
	httpServer := &http.Server{
		Handler: newHandler(ws, opts, detectTaskTracker(summary.Workspace.WorkspaceDir)),
	}
	return &Server{result: result, listener: listener, server: httpServer, idleTimeout: opts.IdleTimeout}, nil
}

func (s *Server) Result() Result {
	return s.result
}

func (s *Server) Serve(ctx context.Context) error {
	// Readers launched by a desktop handler have no terminal to close them.
	if s.idleTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		defer cancel()
		timer := time.AfterFunc(s.idleTimeout, cancel)
		defer timer.Stop()
		handler := s.server.Handler
		s.server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			timer.Reset(s.idleTimeout)
			handler.ServeHTTP(w, r)
		})
	}
	errc := make(chan error, 1)
	go func() {
		errc <- s.server.Serve(s.listener)
	}()

	select {
	case err := <-errc:
		if err == http.ErrServerClosed {
			return nil
		}
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := s.server.Shutdown(shutdownCtx); err != nil {
			return err
		}
		if err := <-errc; err != nil && err != http.ErrServerClosed {
			return err
		}
		return nil
	}
}

func NewHandler(ws curatorWorkspace, opts Options) http.Handler {
	return newHandler(ws, opts, nil)
}

func newHandler(ws curatorWorkspace, opts Options, tasks *taskTracker) http.Handler {
	mux := http.NewServeMux()
	drafts, supportsDrafts := ws.(draftWorkspace)
	mux.HandleFunc(APIPrefix+"/health", healthHandler(opts))
	materials, supportsMaterials := ws.(materialWorkspace)
	mux.HandleFunc(APIPrefix+"/capabilities", capabilitiesHandler(opts, opts.Curator && supportsDrafts, supportsMaterials, tasks))
	mux.HandleFunc(APIPrefix+"/source", sourceHandler(ws, opts))
	mux.HandleFunc(APIPrefix+"/views", viewsHandler(ws))
	mux.HandleFunc(APIPrefix+"/view", viewHandler(ws))
	mux.HandleFunc(APIPrefix+"/reader/list", listHandler(ws))
	mux.HandleFunc(APIPrefix+"/reader/stat", statHandler(ws))
	mux.HandleFunc(APIPrefix+"/reader/read", readHandler(ws))
	mux.HandleFunc(APIPrefix+"/reader/material-file", materialFileHandler(materials))
	mux.HandleFunc(APIPrefix+"/reader/links", func(w http.ResponseWriter, r *http.Request) {
		if !requireGet(w, r) {
			return
		}
		if selectorFromQuery(r).has() {
			writeUnsupportedSource(w)
			return
		}
		result, err := ws.Links(r.Context(), r.URL.Query().Get("path"), r.URL.Query().Get("section"))
		if err != nil {
			writeError(w, errorStatus(err), err)
			return
		}
		writeJSON(w, result)
	})
	mux.HandleFunc(APIPrefix+"/reader/search", searchHandler(ws))
	mux.HandleFunc(APIPrefix+"/reader/context", contextHandler(ws))
	mux.HandleFunc(APIPrefix+"/reader/graph", graphHandler(ws))
	mux.HandleFunc(APIPrefix+"/reader/validate", validateHandler(ws))
	mux.HandleFunc(APIPrefix+"/tasks/list", tasks.list)
	mux.HandleFunc(APIPrefix+"/tasks/show", tasks.show)
	mux.HandleFunc(APIPrefix+"/tasks/epic", tasks.epic)
	if opts.Curator && supportsDrafts {
		mux.HandleFunc(APIPrefix+"/writer/draft", draftHandler(drafts))
	} else {
		mux.HandleFunc(APIPrefix+"/writer/draft", unsupportedOperationHandler("draft"))
	}

	if opts.Curator {
		mux.HandleFunc(APIPrefix+"/writer/create", createHandler(ws))
		mux.HandleFunc(APIPrefix+"/writer/write", writeHandler(ws))
		mux.HandleFunc(APIPrefix+"/writer/update", writeHandler(ws))
		mux.HandleFunc(APIPrefix+"/writer/patch", patchHandler(ws))
		mux.HandleFunc(APIPrefix+"/writer/review", reviewHandler(ws))
		mux.HandleFunc(APIPrefix+"/writer/rename", renameHandler(ws))
		mux.HandleFunc(APIPrefix+"/writer/deprecate", deprecateHandler(ws))
		mux.HandleFunc(APIPrefix+"/writer/validate", writerValidateHandler(ws))
	} else {
		for _, path := range []string{
			"/writer/create",
			"/writer/write",
			"/writer/update",
			"/writer/patch",
			"/writer/review",
			"/writer/rename",
			"/writer/deprecate",
			"/writer/validate",
		} {
			mux.HandleFunc(APIPrefix+path, unsupportedOperationHandler(strings.TrimPrefix(path, "/writer/")))
		}
	}
	for _, path := range []string{
		"/writer/delete",
		"/writer/mount",
		"/writer/unmount",
		"/writer/view-set",
		"/writer/view-delete",
	} {
		mux.HandleFunc(APIPrefix+path, unsupportedOperationHandler(strings.TrimPrefix(path, "/writer/")))
	}

	var devProxy http.Handler
	if strings.TrimSpace(opts.DevAssets) != "" {
		if target, err := url.Parse(opts.DevAssets); err == nil && target.Scheme != "" && target.Host != "" {
			devProxy = httputil.NewSingleHostReverseProxy(target)
		}
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, APIPrefix+"/") {
			mux.ServeHTTP(w, r)
			return
		}
		if devProxy != nil {
			devProxy.ServeHTTP(w, r)
			return
		}
		serveEmbeddedApp(w, r)
	})
}

func listenLoopback(port int) (net.Listener, error) {
	if port < 0 || port > 65535 {
		return nil, factile.NewError(factile.ErrInvalidPath, "Invalid UI port: "+strconv.Itoa(port))
	}
	return net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
}

func healthHandler(opts Options) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !requireGet(w, r) {
			return
		}
		writeJSON(w, map[string]any{
			"status":    "ok",
			"mode":      mode(opts),
			"read_only": !opts.Curator,
		})
	}
}

func capabilitiesHandler(opts Options, drafts, materials bool, tasks *taskTracker) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !requireGet(w, r) {
			return
		}
		result := map[string]any{
			"transport": "local_http",
			"mode":      mode(opts),
			"reader": map[string]bool{
				"list":            true,
				"stat":            true,
				"read":            true,
				"search":          true,
				"context":         true,
				"graph":           true,
				"validate":        true,
				"views":           true,
				"source_metadata": true,
				"material_file":   materials,
			},
			"writer": map[string]bool{
				"create":         opts.Curator,
				"write":          opts.Curator,
				"patch":          opts.Curator,
				"review":         opts.Curator,
				"validate_draft": opts.Curator,
				"drafts":         drafts,
				"rename":         opts.Curator,
				"delete":         false,
				"deprecate":      opts.Curator,
				"mount":          false,
				"unmount":        false,
				"view_set":       false,
				"view_delete":    false,
			},
		}
		if tasks != nil {
			result["tasks"] = tasks.identity
		}
		writeJSON(w, result)
	}
}

const defaultWorkspaceTitle = "Local Factile workspace"

var displayAcronyms = map[string]string{
	"ai":    "AI",
	"api":   "API",
	"aws":   "AWS",
	"bff":   "BFF",
	"cd":    "CD",
	"ci":    "CI",
	"cli":   "CLI",
	"css":   "CSS",
	"db":    "DB",
	"dns":   "DNS",
	"gcp":   "GCP",
	"html":  "HTML",
	"http":  "HTTP",
	"https": "HTTPS",
	"id":    "ID",
	"ids":   "IDs",
	"js":    "JS",
	"jwt":   "JWT",
	"llm":   "LLM",
	"mcp":   "MCP",
	"ml":    "ML",
	"oidc":  "OIDC",
	"okf":   "OKF",
	"rbac":  "RBAC",
	"rpc":   "RPC",
	"sdk":   "SDK",
	"sql":   "SQL",
	"ssh":   "SSH",
	"sso":   "SSO",
	"tls":   "TLS",
	"ts":    "TS",
	"ui":    "UI",
	"uri":   "URI",
	"url":   "URL",
	"ux":    "UX",
}

var genericWorkspaceDirNames = map[string]bool{
	"doc":       true,
	"docs":      true,
	"kb":        true,
	"knowledge": true,
	"wiki":      true,
}

func localWorkspaceDisplayName(workspaceDir string) (string, string) {
	trimmed := strings.TrimSpace(workspaceDir)
	if trimmed == "" {
		return "", ""
	}
	clean := filepath.Clean(trimmed)
	rawName := meaningfulDirBase(clean)
	if rawName == "" {
		return "", ""
	}
	if !isGitRepoDir(clean) && genericWorkspaceDirNames[strings.ToLower(rawName)] {
		if repoRoot := findNearestGitRoot(filepath.Dir(clean)); repoRoot != "" {
			if base := meaningfulDirBase(repoRoot); base != "" {
				rawName = base
			}
		}
	}
	title := humanizeRepoName(rawName)
	if title == "" {
		return "", ""
	}
	return title, rawName
}

func meaningfulDirBase(dir string) string {
	if dir == "" || dir == "." || dir == ".." {
		return ""
	}
	base := filepath.Base(dir)
	if base == "" || base == "." || base == ".." || base == string(filepath.Separator) || base == "/" {
		return ""
	}
	return base
}

func isGitRepoDir(dir string) bool {
	gitPath := filepath.Join(dir, ".git")
	info, err := os.Stat(gitPath)
	if err != nil {
		return false
	}
	if info.IsDir() {
		headInfo, headErr := os.Stat(filepath.Join(gitPath, "HEAD"))
		return headErr == nil && !headInfo.IsDir()
	}
	data, err := os.ReadFile(gitPath)
	if err != nil {
		return false
	}
	return strings.HasPrefix(strings.TrimSpace(string(data)), "gitdir:")
}

func findNearestGitRoot(startDir string) string {
	dir := startDir
	for {
		if isGitRepoDir(dir) {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

func humanizeRepoName(raw string) string {
	tokens := strings.FieldsFunc(raw, func(r rune) bool {
		return r == '-' || r == '_' || unicode.IsSpace(r)
	})
	if len(tokens) == 0 {
		return ""
	}
	words := make([]string, 0, len(tokens))
	for _, token := range tokens {
		if word := humanizeWord(token); word != "" {
			words = append(words, word)
		}
	}
	return strings.Join(words, " ")
}

func humanizeWord(word string) string {
	hasUpper, hasLower := false, false
	for _, r := range word {
		if unicode.IsUpper(r) {
			hasUpper = true
		} else if unicode.IsLower(r) {
			hasLower = true
		}
	}
	if hasUpper && hasLower {
		return word
	}
	lower := strings.ToLower(word)
	if acronym, ok := displayAcronyms[lower]; ok {
		return acronym
	}
	runes := []rune(lower)
	if len(runes) == 0 {
		return ""
	}
	runes[0] = unicode.ToUpper(runes[0])
	return string(runes)
}

func sourceHandler(ws readerWorkspace, opts Options) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !requireGet(w, r) {
			return
		}
		if selectorFromQuery(r).has() {
			writeUnsupportedSource(w)
			return
		}
		summary, err := ws.Summary(r.Context())
		if err != nil {
			writeError(w, errorStatus(err), err)
			return
		}
		title, rawName := localWorkspaceDisplayName(summary.Workspace.WorkspaceDir)
		if title == "" {
			title = defaultWorkspaceTitle
		}
		metadata := map[string]any{"workspace": summary.Workspace, "sources": summary.Sources}
		if rawName != "" {
			metadata["repository"] = rawName
		}
		source := map[string]any{
			"title":       title,
			"description": summary.Workspace.WorkspaceDir,
			"writable":    opts.Curator,
			"metadata":    metadata,
		}
		for _, root := range summary.Sources {
			if root.MountPath != "/" || root.BundleMetadata == nil {
				continue
			}
			source["bundle_metadata"] = root.BundleMetadata
			if root.Title != "" {
				source["title"] = root.Title
			}
			if root.Description != "" {
				source["description"] = root.Description
			} else {
				delete(source, "description")
			}
			if root.BundleMetadata.License != "" {
				source["license"] = root.BundleMetadata.License
				source["license_origin"] = root.BundleMetadata.Origin
			}
		}
		writeJSON(w, map[string]any{"source": source})
	}
}

func viewsHandler(ws readerWorkspace) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !requireGet(w, r) {
			return
		}
		if selectorFromQuery(r).has() {
			writeUnsupportedSource(w)
			return
		}
		result, err := ws.ListViews(r.Context())
		if err != nil {
			writeError(w, errorStatus(err), err)
			return
		}
		if result.Views == nil {
			result.Views = []factile.View{}
		}
		writeJSON(w, result)
	}
}

func viewHandler(ws readerWorkspace) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !requireGet(w, r) {
			return
		}
		if selectorFromQuery(r).has() {
			writeUnsupportedSource(w)
			return
		}
		id := r.URL.Query().Get("id")
		if strings.TrimSpace(id) == "" {
			writeError(w, http.StatusBadRequest, factile.NewError(factile.ErrInvalidPath, "id is required"))
			return
		}
		result, err := ws.InspectView(r.Context(), id)
		if err != nil {
			writeError(w, errorStatus(err), err)
			return
		}
		writeJSON(w, result)
	}
}

func listHandler(ws readerWorkspace) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !requireGet(w, r) {
			return
		}
		selector := selectorFromQuery(r)
		if selector.has() {
			writeUnsupportedSource(w)
			return
		}
		brief, err := boolQuery(r, "brief")
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		path := r.URL.Query().Get("path")
		if path == "" {
			path = "/"
		}
		result, err := ws.List(r.Context(), path, factile.ListOptions{Brief: brief, View: r.URL.Query().Get("view")})
		if err != nil {
			writeError(w, errorStatus(err), err)
			return
		}
		writeJSON(w, result)
	}
}

func statHandler(ws readerWorkspace) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !requireGet(w, r) {
			return
		}
		if selectorFromQuery(r).has() {
			writeUnsupportedSource(w)
			return
		}
		path := r.URL.Query().Get("path")
		if path == "" {
			path = "/"
		}
		result, err := ws.Stat(r.Context(), path, factile.StatOptions{})
		if err != nil {
			writeError(w, errorStatus(err), err)
			return
		}
		writeJSON(w, result)
	}
}

func readHandler(ws readerWorkspace) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !requireGet(w, r) {
			return
		}
		if selectorFromQuery(r).has() {
			writeUnsupportedSource(w)
			return
		}
		path := r.URL.Query().Get("path")
		if strings.TrimSpace(path) == "" {
			writeError(w, http.StatusBadRequest, factile.NewError(factile.ErrInvalidPath, "path is required"))
			return
		}
		includeReview := r.URL.Query().Get("include_review")
		if includeReview != "" && includeReview != "true" && includeReview != "false" {
			writeError(w, http.StatusBadRequest, factile.NewError(factile.ErrInvalidPath, "include_review must be a boolean"))
			return
		}
		result, err := ws.Read(r.Context(), path, factile.ReadOptions{IncludeReview: includeReview == "true", EvaluatedAt: r.URL.Query().Get("evaluated_at")})
		if err != nil {
			writeError(w, errorStatus(err), err)
			return
		}
		writeJSON(w, struct {
			factile.ConceptResult
			MaterialSource *factile.MaterialSource `json:"material_source,omitempty"`
		}{result, result.Concept.MaterialSource()})
	}
}

type materialWorkspace interface {
	FetchRecordFile(context.Context, factile.MaterialFileInput) ([]byte, error)
}

func materialFileHandler(ws materialWorkspace) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !requirePost(w, r) {
			return
		}
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil || (host != "127.0.0.1" && host != "localhost") || r.Header.Get("Origin") != "http://"+r.Host {
			writeError(w, http.StatusForbidden, factile.NewError(factile.ErrPermissionDenied, "Use the local reader."))
			return
		}
		if ws == nil {
			unsupportedOperationHandler("material-file")(w, r)
			return
		}
		var input factile.MaterialFileInput
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
		decoder.DisallowUnknownFields()
		if r.URL.RawQuery != "" || r.Header.Get("Content-Type") != "application/json" ||
			decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF {
			writeError(w, http.StatusBadRequest, factile.NewError(factile.ErrValidationFailed, "Invalid file selection."))
			return
		}
		data, err := ws.FetchRecordFile(r.Context(), input)
		if err != nil {
			status := http.StatusNotFound
			switch factile.ErrorCode(factile.NormalizeError(err)) {
			case factile.ErrAuthRequired, factile.ErrPermissionDenied, factile.ErrEntitlementDenied:
				status = http.StatusForbidden
			}
			writeError(w, status, factile.NewError("material_unavailable", "Original unavailable."))
			return
		}
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", "attachment")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		_, _ = w.Write(data)
	}
}

func searchHandler(ws readerWorkspace) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !requirePost(w, r) {
			return
		}
		var input searchInput
		if !decodeBody(w, r, &input) {
			return
		}
		if input.sourceSelector.has() {
			writeUnsupportedSource(w)
			return
		}
		if strings.TrimSpace(input.Path) == "" || strings.TrimSpace(input.Query) == "" {
			writeError(w, http.StatusBadRequest, factile.NewError(factile.ErrInvalidPath, "path and query are required"))
			return
		}
		result, err := ws.Search(r.Context(), input.Path, input.Query, factile.SearchOptions{View: input.View, IncludeReview: input.IncludeReview, EvaluatedAt: input.EvaluatedAt, Status: input.Status, ReviewTier: input.ReviewTier, Stale: input.Stale, ChangedSinceReview: input.ChangedSinceReview})
		if err != nil {
			writeError(w, errorStatus(err), err)
			return
		}
		writeJSON(w, result)
	}
}

func contextHandler(ws readerWorkspace) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !requirePost(w, r) {
			return
		}
		var input contextInput
		if !decodeBody(w, r, &input) {
			return
		}
		if input.sourceSelector.has() {
			writeUnsupportedSource(w)
			return
		}
		if strings.TrimSpace(input.Path) == "" || strings.TrimSpace(input.Query) == "" {
			writeError(w, http.StatusBadRequest, factile.NewError(factile.ErrInvalidPath, "path and query are required"))
			return
		}
		maxTokens := input.MaxTokens
		if maxTokens == 0 {
			maxTokens = 4000
		}
		depth := input.Depth
		if depth == 0 && !input.DepthSet {
			depth = 1
		}
		result, err := ws.Context(r.Context(), input.Path, input.Query, factile.ContextOptions{
			MaxTokens:   maxTokens,
			EvaluatedAt: input.EvaluatedAt, CurrentOnly: input.CurrentOnly,
			Depth: depth,
			View:  input.View,
		})
		if err != nil {
			writeError(w, errorStatus(err), err)
			return
		}
		writeJSON(w, result)
	}
}

func graphHandler(ws readerWorkspace) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !requireGet(w, r) {
			return
		}
		if selectorFromQuery(r).has() {
			writeUnsupportedSource(w)
			return
		}
		path := r.URL.Query().Get("path")
		if strings.TrimSpace(path) == "" {
			writeError(w, http.StatusBadRequest, factile.NewError(factile.ErrInvalidPath, "path is required"))
			return
		}
		depth, err := intQuery(r, "depth", 1)
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		result, err := ws.Graph(r.Context(), path, factile.GraphOptions{Depth: depth, View: r.URL.Query().Get("view")})
		if err != nil {
			writeError(w, errorStatus(err), err)
			return
		}
		writeJSON(w, result)
	}
}

func validateHandler(ws readerWorkspace) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !requireGet(w, r) {
			return
		}
		if selectorFromQuery(r).has() {
			writeUnsupportedSource(w)
			return
		}
		path := r.URL.Query().Get("path")
		if strings.TrimSpace(path) == "" {
			writeError(w, http.StatusBadRequest, factile.NewError(factile.ErrInvalidPath, "path is required"))
			return
		}
		result, err := ws.Validate(r.Context(), path, factile.ValidateOptions{View: r.URL.Query().Get("view")})
		if err != nil {
			writeError(w, errorStatus(err), err)
			return
		}
		writeJSON(w, result)
	}
}

func createHandler(ws curatorWorkspace) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !requirePost(w, r) {
			return
		}
		var input createInput
		if !decodeBody(w, r, &input) {
			return
		}
		if input.sourceSelector.has() {
			writeUnsupportedSource(w)
			return
		}
		if strings.TrimSpace(input.Path) == "" || strings.TrimSpace(input.Type) == "" || strings.TrimSpace(input.Title) == "" {
			writeError(w, http.StatusBadRequest, factile.NewError(factile.ErrValidationFailed, "path, type, and title are required"))
			return
		}
		result, err := ws.Create(r.Context(), input.Path, factile.CreateConceptInput{
			Type:        input.Type,
			Title:       input.Title,
			Description: input.Description,
			Tags:        input.Tags,
			Resource:    input.Resource,
			Markdown:    input.Markdown,
		})
		if err != nil {
			writeError(w, errorStatus(err), err)
			return
		}
		writeJSON(w, result)
	}
}

func writeHandler(ws curatorWorkspace) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !requirePost(w, r) {
			return
		}
		var input writeInput
		if !decodeBody(w, r, &input) {
			return
		}
		if input.sourceSelector.has() {
			writeUnsupportedSource(w)
			return
		}
		if strings.TrimSpace(input.Path) == "" {
			writeError(w, http.StatusBadRequest, factile.NewError(factile.ErrInvalidPath, "path is required"))
			return
		}
		result, err := ws.Write(r.Context(), input.Path, factile.WriteConceptInput{
			ExpectedRevision: input.ExpectedRevision,
			Markdown:         input.Markdown,
		})
		if err != nil {
			writeError(w, errorStatus(err), err)
			return
		}
		writeJSON(w, result)
	}
}

func reviewHandler(ws curatorWorkspace) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !requirePost(w, r) {
			return
		}
		var input struct {
			Path             string `json:"path"`
			ExpectedRevision string `json:"expected_revision"`
		}
		if !decodeBody(w, r, &input) {
			return
		}
		if strings.TrimSpace(input.Path) == "" {
			writeError(w, http.StatusBadRequest, factile.NewError(factile.ErrInvalidPath, "path is required"))
			return
		}
		result, err := ws.Review(r.Context(), input.Path, factile.ReviewOptions{ExpectedRevision: input.ExpectedRevision})
		if err != nil {
			writeError(w, errorStatus(err), err)
			return
		}
		writeJSON(w, result)
	}
}

func patchHandler(ws curatorWorkspace) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !requirePost(w, r) {
			return
		}
		var input patchInput
		if !decodeBody(w, r, &input) {
			return
		}
		if input.sourceSelector.has() {
			writeUnsupportedSource(w)
			return
		}
		if strings.TrimSpace(input.Path) == "" {
			writeError(w, http.StatusBadRequest, factile.NewError(factile.ErrInvalidPath, "path is required"))
			return
		}
		result, err := ws.Patch(r.Context(), input.Path, input.PatchConceptInput)
		if err != nil {
			writeError(w, errorStatus(err), err)
			return
		}
		if input.Brief {
			writeJSON(w, result.Receipt)
			return
		}
		writeJSON(w, result)
	}
}

func renameHandler(ws curatorWorkspace) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !requirePost(w, r) {
			return
		}
		var input renameInput
		if !decodeBody(w, r, &input) {
			return
		}
		if input.sourceSelector.has() {
			writeUnsupportedSource(w)
			return
		}
		if strings.TrimSpace(input.OldPath) == "" || strings.TrimSpace(input.NewPath) == "" {
			writeError(w, http.StatusBadRequest, factile.NewError(factile.ErrInvalidPath, "old_path and new_path are required"))
			return
		}
		result, err := ws.Rename(r.Context(), input.OldPath, input.NewPath, factile.RenameOptions{ExpectedRevision: input.ExpectedRevision})
		if err != nil {
			writeError(w, errorStatus(err), err)
			return
		}
		writeJSON(w, result)
	}
}

func deprecateHandler(ws curatorWorkspace) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !requirePost(w, r) {
			return
		}
		var input deprecateInput
		if !decodeBody(w, r, &input) {
			return
		}
		if input.sourceSelector.has() {
			writeUnsupportedSource(w)
			return
		}
		if strings.TrimSpace(input.Path) == "" {
			writeError(w, http.StatusBadRequest, factile.NewError(factile.ErrInvalidPath, "path is required"))
			return
		}
		result, err := ws.Deprecate(r.Context(), input.Path, factile.DeprecateOptions{
			ExpectedRevision: input.ExpectedRevision,
			Reason:           input.Reason,
		})
		if err != nil {
			writeError(w, errorStatus(err), err)
			return
		}
		writeJSON(w, result)
	}
}

func writerValidateHandler(ws curatorWorkspace) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !requirePost(w, r) {
			return
		}
		var input writerValidateInput
		if !decodeBody(w, r, &input) {
			return
		}
		if input.sourceSelector.has() {
			writeUnsupportedSource(w)
			return
		}
		if strings.TrimSpace(input.Path) == "" {
			writeError(w, http.StatusBadRequest, factile.NewError(factile.ErrInvalidPath, "path is required"))
			return
		}
		var result factile.ValidationResult
		var err error
		if input.Draft != nil {
			result, err = ws.ValidateDraft(r.Context(), input.Path, *input.Draft)
		} else {
			result, err = ws.Validate(r.Context(), input.Path, factile.ValidateOptions{View: input.View})
		}
		if err != nil {
			writeError(w, errorStatus(err), err)
			return
		}
		writeJSON(w, result)
	}
}

func unsupportedOperationHandler(operation string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotImplemented, &factile.AppError{
			Code:    "unsupported_operation",
			Message: "Unsupported Factile operation: " + operation,
			Details: map[string]any{
				"operation": operation,
			},
		})
	}
}

func requireGet(w http.ResponseWriter, r *http.Request) bool {
	if r.Method == http.MethodGet {
		return true
	}
	writeError(w, http.StatusMethodNotAllowed, factile.NewError(factile.ErrUnsupportedCommand, "Unsupported method: "+r.Method))
	return false
}

func requirePost(w http.ResponseWriter, r *http.Request) bool {
	if r.Method == http.MethodPost {
		return true
	}
	writeError(w, http.StatusMethodNotAllowed, factile.NewError(factile.ErrUnsupportedCommand, "Unsupported method: "+r.Method))
	return false
}

type sourceSelector struct {
	SourceURI string `json:"source_uri,omitempty"`
	Ref       string `json:"ref,omitempty"`
	Revision  string `json:"revision,omitempty"`
}

func (s sourceSelector) has() bool {
	return s.SourceURI != "" || s.Ref != "" || s.Revision != ""
}

type searchInput struct {
	IncludeReview      bool   `json:"include_review,omitempty"`
	EvaluatedAt        string `json:"evaluated_at,omitempty"`
	Status             string `json:"status,omitempty"`
	ReviewTier         string `json:"review_tier,omitempty"`
	Stale              *bool  `json:"stale,omitempty"`
	ChangedSinceReview *bool  `json:"changed_since_review,omitempty"`
	sourceSelector
	Path  string `json:"path"`
	Query string `json:"query"`
	View  string `json:"view,omitempty"`
}

type contextInput struct {
	EvaluatedAt string `json:"evaluated_at,omitempty"`
	CurrentOnly bool   `json:"current_only,omitempty"`
	sourceSelector
	Path      string `json:"path"`
	Query     string `json:"query"`
	MaxTokens int    `json:"max_tokens,omitempty"`
	Depth     int    `json:"depth,omitempty"`
	DepthSet  bool   `json:"-"`
	View      string `json:"view,omitempty"`
}

type createInput struct {
	sourceSelector
	Path        string   `json:"path"`
	Type        string   `json:"type"`
	Title       string   `json:"title"`
	Description string   `json:"description,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	Resource    string   `json:"resource,omitempty"`
	Markdown    string   `json:"markdown"`
}

type writeInput struct {
	sourceSelector
	Path             string `json:"path"`
	ExpectedRevision string `json:"expected_revision"`
	Markdown         string `json:"markdown"`
}

type patchInput struct {
	sourceSelector
	Path string `json:"path"`
	factile.PatchConceptInput
}

type deprecateInput struct {
	sourceSelector
	Path             string `json:"path"`
	ExpectedRevision string `json:"expected_revision"`
	Reason           string `json:"reason"`
}

type renameInput struct {
	sourceSelector
	OldPath          string `json:"old_path"`
	NewPath          string `json:"new_path"`
	ExpectedRevision string `json:"expected_revision"`
}

type writerValidateInput struct {
	sourceSelector
	Path  string                        `json:"path"`
	View  string                        `json:"view,omitempty"`
	Draft *factile.DraftValidationInput `json:"draft,omitempty"`
}

func (i *contextInput) UnmarshalJSON(data []byte) error {
	type alias contextInput
	var raw struct {
		alias
		Depth *int `json:"depth,omitempty"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*i = contextInput(raw.alias)
	if raw.Depth != nil {
		i.Depth = *raw.Depth
		i.DepthSet = true
	}
	return nil
}

func selectorFromQuery(r *http.Request) sourceSelector {
	query := r.URL.Query()
	return sourceSelector{
		SourceURI: query.Get("source_uri"),
		Ref:       query.Get("ref"),
		Revision:  query.Get("revision"),
	}
}

func decodeBody(w http.ResponseWriter, r *http.Request, value any) bool {
	decoder := json.NewDecoder(r.Body)
	decoder.UseNumber()
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		writeError(w, http.StatusBadRequest, factile.NewError(factile.ErrValidationFailed, "Invalid JSON body: "+err.Error()))
		return false
	}
	return true
}

func boolQuery(r *http.Request, name string) (bool, error) {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return false, nil
	}
	value, err := strconv.ParseBool(raw)
	if err != nil {
		return false, factile.NewError(factile.ErrInvalidPath, "Invalid boolean query parameter: "+name)
	}
	return value, nil
}

func intQuery(r *http.Request, name string, fallback int) (int, error) {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return 0, factile.NewError(factile.ErrInvalidPath, "Invalid integer query parameter: "+name)
	}
	return value, nil
}

func writeUnsupportedSource(w http.ResponseWriter) {
	writeError(w, http.StatusBadRequest, factile.NewError(factile.ErrUnsupportedSource, "Local UI bridge reads the active workspace only"))
}

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, err error) {
	normalized := factile.NormalizeError(err)
	app, ok := normalized.(*factile.AppError)
	if !ok {
		app = factile.NewError("general_failure", normalized.Error())
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": app})
}

func errorStatus(err error) int {
	switch factile.ErrorCode(factile.NormalizeError(err)) {
	case factile.ErrInvalidPath, factile.ErrInvalidPatch:
		return http.StatusBadRequest
	case factile.ErrNoActiveWorkspace, factile.ErrInvalidWorkspace, factile.ErrInvalidBundle, factile.ErrSourceNotFound,
		factile.ErrConceptNotFound, factile.ErrMountNotFound, factile.ErrPathIsNotConcept, factile.ErrPathIsNotBundle:
		return http.StatusNotFound
	case factile.ErrConceptAlreadyExist, factile.ErrRevisionMismatch:
		return http.StatusConflict
	case factile.ErrRevisionRequired:
		return http.StatusBadRequest
	case factile.ErrAuthRequired:
		return http.StatusUnauthorized
	case factile.ErrSourceReadOnly, factile.ErrPermissionDenied, factile.ErrEntitlementDenied:
		return http.StatusForbidden
	case factile.ErrUnsupportedSource, factile.ErrUnsupportedCommand:
		return http.StatusBadRequest
	case factile.ErrValidationFailed, factile.ErrOKFParse, factile.ErrSectionNotFound, factile.ErrSectionAmbiguous, factile.ErrTextNotFound, factile.ErrTextAmbiguous:
		return http.StatusUnprocessableEntity
	case factile.ErrLockTimeout:
		return http.StatusLocked
	default:
		return http.StatusInternalServerError
	}
}

func serveEmbeddedApp(w http.ResponseWriter, r *http.Request) {
	staticFS, err := fs.Sub(embeddedStatic, "static")
	if err != nil {
		http.Error(w, "Factile UI assets are unavailable", http.StatusInternalServerError)
		return
	}

	assetPath := cleanAssetPath(r.URL.Path)
	if !embeddedAssetExists(staticFS, assetPath) {
		if strings.HasPrefix(assetPath, "assets/") {
			http.NotFound(w, r)
			return
		}
		assetPath = "index.html"
	}
	if assetPath == "index.html" {
		serveEmbeddedIndex(w, staticFS)
		return
	}
	if strings.HasPrefix(assetPath, "assets/") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	}

	next := new(http.Request)
	*next = *r
	nextURL := *r.URL
	nextURL.Path = "/" + assetPath
	next.URL = &nextURL
	http.FileServer(http.FS(staticFS)).ServeHTTP(w, next)
}

func serveEmbeddedIndex(w http.ResponseWriter, staticFS fs.FS) {
	data, err := fs.ReadFile(staticFS, "index.html")
	if err != nil {
		http.Error(w, "Factile UI index is unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

func cleanAssetPath(rawPath string) string {
	cleaned := path.Clean("/" + rawPath)
	if cleaned == "/" || cleaned == "." {
		return "index.html"
	}
	return strings.TrimPrefix(cleaned, "/")
}

func embeddedAssetExists(staticFS fs.FS, name string) bool {
	file, err := staticFS.Open(name)
	if err != nil {
		return false
	}
	defer file.Close()
	info, err := file.Stat()
	return err == nil && !info.IsDir()
}

func mode(opts Options) string {
	if opts.Curator {
		return "curator"
	}
	return "reader"
}

func OpenBrowser(rawURL string) error {
	var command string
	var args []string
	switch runtime.GOOS {
	case "darwin":
		command = "open"
		args = []string{rawURL}
	case "windows":
		command = "rundll32"
		args = []string{"url.dll,FileProtocolHandler", rawURL}
	default:
		command = "xdg-open"
		args = []string{rawURL}
	}
	return exec.Command(command, args...).Start()
}
