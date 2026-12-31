// Package server exposes Workstream over HTTP to its own frontend.
package server

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/LinuxAd/workstream/internal/config"
	"github.com/LinuxAd/workstream/internal/engine"
	"github.com/LinuxAd/workstream/internal/harness"
	"github.com/LinuxAd/workstream/internal/library"
	"github.com/LinuxAd/workstream/internal/telemetry"
	"github.com/LinuxAd/workstream/internal/workflow"
	"github.com/LinuxAd/workstream/internal/workspace"
)

type Server struct {
	Config      *config.Store
	Library     *library.Library
	Engine      *engine.Engine
	Hub         *Hub
	Dist        fs.FS
	Port        int
	LANHosts    []string
	LANPassword string
	// MetricsToken lets a device on the network read /metrics, and nothing else.
	MetricsToken  string
	Telemetry     *telemetry.Store
	settingsMu    sync.Mutex
	compareKeepMu sync.Mutex
	claudeUsageMu sync.Mutex
	claudeUsage   *harness.ClaudeUsageStore
	schedulesMu   sync.Mutex
	launchingMu   sync.Mutex // held while due schedules launch
	scheduleClock func() time.Time
}

// Hub passes engine updates to connected browsers.
type Hub struct {
	mu   sync.Mutex
	subs map[chan []byte]bool
}

func NewHub() *Hub { return &Hub{subs: map[chan []byte]bool{}} }

func (h *Hub) Publish(u engine.Update) {
	b, err := json.Marshal(u)
	if err != nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.subs {
		select {
		case c <- b:
		default:
			// Too slow to keep up. The browser reconnects and reloads.
			delete(h.subs, c)
			close(c)
		}
	}
}

func (h *Hub) subscribe() (chan []byte, func()) {
	c := make(chan []byte, 2048)
	h.mu.Lock()
	h.subs[c] = true
	h.mu.Unlock()
	return c, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.subs[c] {
			delete(h.subs, c)
			close(c)
		}
	}
}

type handler func(r *http.Request) (any, error)

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	api := func(pattern string, h handler) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			r.Body = http.MaxBytesReader(w, r.Body, 4<<20)
			v, err := h(r)
			w.Header().Set("Content-Type", "application/json")
			if err != nil {
				code := http.StatusBadRequest
				if errors.Is(err, engine.ErrNotFound) || errors.Is(err, library.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
					code = http.StatusNotFound
				}
				w.WriteHeader(code)
				v = map[string]string{"error": err.Error()}
			} else if v == nil {
				v = struct{}{}
			}
			json.NewEncoder(w).Encode(v)
		})
	}

	api("GET /api/runs", func(*http.Request) (any, error) { return s.Engine.List(), nil })
	api("GET /api/scores", s.scores)
	api("GET /api/compare", s.comparisons)
	api("POST /api/compare", s.compare)
	api("GET /api/compare/{group}", s.comparison)
	api("POST /api/compare/{group}/winner", s.setWinner)
	api("POST /api/compare/{group}/keep", s.keepComparison)
	api("POST /api/runs", s.startRun)
	api("GET /api/schedules", s.listSchedules)
	api("POST /api/schedules", s.createSchedule)
	api("DELETE /api/schedules/{id}", s.deleteSchedule)
	api("GET /api/runs/{run}", func(r *http.Request) (any, error) { return s.Engine.Get(r.PathValue("run")) })
	api("DELETE /api/runs/{run}", func(r *http.Request) (any, error) { return nil, s.Engine.Delete(r.PathValue("run")) })
	api("POST /api/runs/{run}/cancel", func(r *http.Request) (any, error) { return nil, s.Engine.Cancel(r.PathValue("run")) })
	api("POST /api/runs/{run}/yolo", func(r *http.Request) (any, error) { return nil, s.Engine.EnableYolo(r.PathValue("run")) })
	api("POST /api/runs/{run}/pin", func(r *http.Request) (any, error) {
		in, err := body[struct {
			Pinned bool `json:"pinned"`
		}](r)
		if err != nil {
			return nil, err
		}
		return nil, s.Engine.SetPinned(r.PathValue("run"), in.Pinned)
	})
	api("POST /api/runs/{run}/budget", func(r *http.Request) (any, error) {
		in, err := body[struct {
			BudgetUSD float64 `json:"budget_usd"`
		}](r)
		if err != nil {
			return nil, err
		}
		return nil, s.Engine.SetBudget(r.PathValue("run"), in.BudgetUSD)
	})
	api("POST /api/runs/{run}/suggestions", func(r *http.Request) (any, error) { return nil, s.Engine.Review(r.PathValue("run")) })
	api("POST /api/runs/{run}/suggestions/{id}/apply", func(r *http.Request) (any, error) {
		return nil, s.Engine.ApplySuggestion(r.PathValue("run"), r.PathValue("id"))
	})
	api("POST /api/runs/{run}/suggestions/{id}/dismiss", func(r *http.Request) (any, error) {
		return nil, s.Engine.DismissSuggestion(r.PathValue("run"), r.PathValue("id"))
	})
	api("POST /api/runs/{run}/steps/{step}/{action}", s.stepAction)
	api("GET /api/runs/{run}/steps/{step}/attempts/{n}/events", func(r *http.Request) (any, error) {
		n, err := strconv.Atoi(r.PathValue("n"))
		if err != nil {
			return nil, engine.ErrNotFound
		}
		return s.Engine.Events(r.PathValue("run"), r.PathValue("step"), n)
	})
	api("GET /api/runs/{run}/steps/{step}/attempts/{n}/processes", func(r *http.Request) (any, error) {
		n, err := strconv.Atoi(r.PathValue("n"))
		if err != nil {
			return nil, engine.ErrNotFound
		}
		return s.Engine.Processes(r.PathValue("run"), r.PathValue("step"), n)
	})
	api("GET /api/runs/{run}/changes", s.inWorkspace(func(w workspace.Workspace, _ *http.Request) (any, error) { return w.Changes() }))
	api("GET /api/runs/{run}/files", s.inWorkspace(func(w workspace.Workspace, _ *http.Request) (any, error) { return w.Files() }))
	api("GET /api/runs/{run}/file", s.inWorkspace(readFile))
	api("PUT /api/runs/{run}/file", s.inWorkspace(writeFile))
	api("POST /api/runs/{run}/open", s.inWorkspace(s.open))

	api("GET /api/workflows", func(*http.Request) (any, error) { return s.Library.List(), nil })
	api("GET /api/workflows/{source}/{name}", func(r *http.Request) (any, error) {
		return s.Library.Get(r.PathValue("source"), r.PathValue("name"))
	})
	api("PUT /api/workflows/{source}/{name}", func(r *http.Request) (any, error) {
		in, err := body[struct {
			YAML   string `json:"yaml"`
			Create bool   `json:"create"`
		}](r)
		if err != nil {
			return nil, err
		}
		err = s.Library.Save(r.PathValue("source"), r.PathValue("name"), in.YAML, in.Create)
		if err == nil {
			key := "workflow/edit"
			if in.Create {
				key = "workflow/create"
			}
			s.Telemetry.Count(key)
		}
		return nil, err
	})
	api("DELETE /api/workflows/{source}/{name}", func(r *http.Request) (any, error) {
		return nil, s.Library.Delete(r.PathValue("source"), r.PathValue("name"))
	})
	api("POST /api/validate", func(r *http.Request) (any, error) {
		in, err := body[struct {
			YAML string `json:"yaml"`
		}](r)
		if err != nil {
			return nil, err
		}
		return check(in.YAML), nil
	})
	api("POST /api/draft", s.draft)
	api("GET /api/authoring", func(*http.Request) (any, error) { return workflow.Authoring, nil })

	api("GET /api/sources", func(*http.Request) (any, error) { return s.Library.Sources(), nil })
	api("POST /api/sources", func(r *http.Request) (any, error) {
		in, err := body[config.Source](r)
		if err != nil {
			return nil, err
		}
		return nil, s.Library.Add(in)
	})
	api("DELETE /api/sources/{source}", func(r *http.Request) (any, error) { return nil, s.Library.Remove(r.PathValue("source")) })
	api("POST /api/sources/{source}/sync", func(r *http.Request) (any, error) { return nil, s.Library.Sync(r.PathValue("source")) })
	api("POST /api/sources/{source}/publish", func(r *http.Request) (any, error) {
		in, err := body[struct {
			Message string `json:"message"`
		}](r)
		if err != nil {
			return nil, err
		}
		return nil, s.Library.Publish(r.PathValue("source"), in.Message)
	})
	api("POST /api/sources/{source}/push", func(r *http.Request) (any, error) { return nil, s.Library.Push(r.PathValue("source")) })

	api("GET /api/settings", s.settings)
	api("PUT /api/settings", s.saveSettings)
	api("GET /api/claude/usage", s.getClaudeUsage)
	api("POST /api/claude/usage", s.checkClaudeUsage)
	api("GET /api/telemetry", func(*http.Request) (any, error) { return s.Telemetry.Snapshot(), nil })
	api("DELETE /api/telemetry", func(*http.Request) (any, error) { return nil, s.Telemetry.Clear() })
	api("POST /api/telemetry/missing", func(r *http.Request) (any, error) {
		in, err := body[struct {
			Choice string `json:"choice"`
		}](r)
		if err != nil {
			return nil, err
		}
		return nil, s.Telemetry.Missing(in.Choice)
	})
	api("GET /api/repos", func(*http.Request) (any, error) { return s.listRepos() })
	api("GET /api/improve", s.improvable)
	api("POST /api/improve", s.improve)
	mux.HandleFunc("GET /api/events", s.events)
	mux.HandleFunc("GET /metrics", s.metrics)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) { http.Error(w, "not found", http.StatusNotFound) })
	mux.HandleFunc("/", s.static)
	return s.guard(mux)
}

// guard keeps web pages from other sites away from a server that can run
// commands. The Host check defeats DNS rebinding, the Origin check defeats
// cross-site requests.
func (s *Server) guard(next http.Handler) http.Handler {
	hosts := map[string]bool{}
	for _, h := range []string{"localhost", "127.0.0.1", "[::1]"} {
		hosts[fmt.Sprintf("%s:%d", h, s.Port)] = true
	}
	for _, h := range s.LANHosts {
		hosts[net.JoinHostPort(h, strconv.Itoa(s.Port))] = true
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !hosts[r.Host] {
			http.Error(w, "unknown host", http.StatusForbidden)
			return
		}
		if o := r.Header.Get("Origin"); o != "" {
			if u, err := url.Parse(o); err != nil || u.Scheme != "http" || !hosts[u.Host] {
				http.Error(w, "cross-origin requests are not allowed", http.StatusForbidden)
				return
			}
		}
		if s.LANPassword != "" {
			remote, _, err := net.SplitHostPort(r.RemoteAddr)
			if (err != nil || !net.ParseIP(remote).IsLoopback()) && !s.metricsReader(r) {
				user, password, ok := r.BasicAuth()
				if !ok || user != "workstream" || subtle.ConstantTimeCompare([]byte(password), []byte(s.LANPassword)) != 1 {
					w.Header().Set("WWW-Authenticate", `Basic realm="Workstream"`)
					http.Error(w, "authentication required", http.StatusUnauthorized)
					return
				}
			}
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		next.ServeHTTP(w, r)
	})
}

// metricsReader reports whether a request may read the metrics without the
// network password, which would also let its holder run commands.
func (s *Server) metricsReader(r *http.Request) bool {
	return s.MetricsToken != "" && r.Method == http.MethodGet && r.URL.Path == "/metrics" &&
		subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+s.MetricsToken)) == 1
}

func (s *Server) static(w http.ResponseWriter, r *http.Request) {
	p := strings.TrimPrefix(r.URL.Path, "/")
	if st, err := fs.Stat(s.Dist, p); p != "" && err == nil && !st.IsDir() {
		if strings.HasPrefix(p, "assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		http.ServeFileFS(w, r, s.Dist, p)
		return
	}
	b, err := fs.ReadFile(s.Dist, "index.html")
	if err != nil {
		http.Error(w, "The frontend has not been built. Run: make build", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Write(b)
}

func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	c, done := s.Hub.subscribe()
	defer done()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	rc := http.NewResponseController(w)
	fmt.Fprint(w, ": connected\n\n")
	rc.Flush()
	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case b, ok := <-c:
			if !ok {
				return
			}
			fmt.Fprintf(w, "data: %s\n\n", b)
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
		}
		if rc.Flush() != nil {
			return
		}
	}
}

func body[T any](r *http.Request) (T, error) {
	var v T
	if err := json.NewDecoder(r.Body).Decode(&v); err != nil {
		return v, fmt.Errorf("could not read the request: %w", err)
	}
	return v, nil
}

var notSlug = regexp.MustCompile(`[^a-z0-9]+`)

func slug(s string, limit int) string {
	s = strings.Trim(notSlug.ReplaceAllString(strings.ToLower(s), "-"), "-")
	if len(s) > limit {
		s = strings.Trim(s[:limit], "-")
	}
	return s
}

// scores returns how agent attempts turned out. days limits their age; 0 or
// none means all of them.
func (s *Server) scores(r *http.Request) (any, error) {
	var since time.Time
	if v := r.URL.Query().Get("days"); v != "" {
		days, err := strconv.Atoi(v)
		if err != nil || days < 0 {
			return nil, errors.New("days must be a whole number")
		}
		if days > 0 {
			since = time.Now().AddDate(0, 0, -days)
		}
	}
	return s.Engine.Scores(since)
}

type runRequest struct {
	Source      string              `json:"source"`
	Name        string              `json:"name"`
	Title       string              `json:"title"`
	Inputs      map[string]string   `json:"inputs"`
	Project     string              `json:"project"` // new: folder name
	Repo        string              `json:"repo"`    // repo: path
	InPlace     bool                `json:"in_place"`
	Harness     string              `json:"harness"` // for steps that do not name one
	Model       string              `json:"model"`   // for steps that do not name one
	LaunchAgent *engine.AgentChoice `json:"launch_agent"`
	Yolo        bool                `json:"yolo"`
	BudgetUSD   *float64            `json:"budget_usd"` // nil takes the Settings default
}

type preparedRun struct {
	workflowID  string
	wf          *workflow.Workflow
	inputs      map[string]string
	title       string
	launchAgent *engine.AgentChoice
	budget      float64
	project     string
	repo        string
	inPlace     bool
	yolo        bool
}

func (s *Server) startRun(r *http.Request) (any, error) {
	in, err := body[runRequest](r)
	if err != nil {
		return nil, err
	}
	p, err := s.prepareRun(in)
	if err != nil {
		return nil, err
	}
	id, err := s.launch(p)
	if err != nil {
		return nil, err
	}
	return map[string]string{"id": id}, nil
}

func (s *Server) prepareRun(in runRequest) (*preparedRun, error) {
	d, err := s.Library.Get(in.Source, in.Name)
	if err != nil {
		return nil, err
	}
	if len(d.Issues) > 0 {
		return nil, fmt.Errorf("This workflow has a problem: %s", d.Issues[0])
	}
	inputs, err := workflow.CheckValues(d.Workflow.Inputs, in.Inputs)
	if err != nil {
		return nil, err
	}
	budget := s.Config.Get().RunBudgetUSD
	if in.BudgetUSD != nil {
		budget = *in.BudgetUSD
	}
	if budget < 0 {
		return nil, errors.New("The spending cap cannot be negative")
	}
	model := strings.TrimSpace(in.Model)
	if name := strings.TrimSpace(in.Harness); name != "" {
		if _, err := s.Harness(name); err != nil {
			return nil, err
		}
		usual, _ := s.ResolveAgent(d.Workflow.Defaults.Harness, "")
		if name != usual && model == "" {
			d.Workflow.Defaults.Model = ""
		}
		d.Workflow.Defaults.Harness = name // this run's copy only
	}
	if model != "" {
		d.Workflow.Defaults.Model = model // this run's copy only
	}
	var launchAgent *engine.AgentChoice
	if in.LaunchAgent != nil {
		choice := engine.AgentChoice{
			Harness: strings.TrimSpace(in.LaunchAgent.Harness),
			Model:   strings.TrimSpace(in.LaunchAgent.Model),
		}
		if choice.Harness != "" || choice.Model != "" {
			if choice.Harness == "" {
				choice.Harness, _ = s.ResolveAgent(d.Workflow.Defaults.Harness, "")
			}
			if _, err := s.Harness(choice.Harness); err != nil {
				return nil, err
			}
			launchAgent = &choice
		}
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = defaultTitle(d.Workflow, inputs)
	}

	// Checked before a workspace is made, which would otherwise be left behind.
	if _, err := workflow.LoadContext(d.Workflow.Context); err != nil {
		return nil, err
	}
	if d.Workflow.Scaffold != "" {
		d.Workflow.Scaffold = resolveScaffold(&d)
	}

	switch d.Workflow.Workspace {
	case workflow.WorkspaceNew:
		if slug(in.Project, maxProjectName) == "" {
			return nil, errors.New("Name the project")
		}
	case workflow.WorkspaceRepo:
		if strings.TrimSpace(in.Repo) == "" {
			return nil, errors.New("Choose a repo to work in")
		}
	}

	return &preparedRun{
		workflowID:  d.ID,
		wf:          d.Workflow,
		inputs:      inputs,
		title:       title,
		launchAgent: launchAgent,
		budget:      budget,
		project:     in.Project,
		repo:        in.Repo,
		inPlace:     in.InPlace,
		yolo:        in.Yolo,
	}, nil
}

func resolveScaffold(d *library.Detail) string {
	if d.Workflow.Scaffold == "" {
		return ""
	}
	if workflow.IsFactoryPath(d.Workflow.Scaffold) {
		return config.Expand(d.Workflow.Scaffold)
	}
	sourceDir := filepath.Dir(filepath.Dir(d.Path))
	return filepath.Join(sourceDir, filepath.FromSlash(d.Workflow.Scaffold))
}

func (s *Server) launch(p *preparedRun) (string, error) {
	id := engine.NewID()
	var ws workspace.Workspace
	var err error
	switch p.wf.Workspace {
	case workflow.WorkspaceNew:
		ws, err = workspace.New("new", s.projectPath(slug(p.project, maxProjectName)))
	case workflow.WorkspaceRepo:
		if p.inPlace {
			ws, err = workspace.InPlace(config.Expand(p.repo))
		} else {
			ws, err = s.worktree(config.Expand(p.repo), id, p.title)
		}
	default:
		ws, err = workspace.New("scratch", filepath.Join(s.Config.Home, "runs", id, "workspace"))
	}
	if err != nil {
		return "", s.undoLaunch(id, ws, err)
	}
	if err := s.Engine.StartWithMode(id, p.title, p.workflowID, p.wf, p.inputs, ws, p.launchAgent, p.yolo, p.budget); err != nil {
		return "", s.undoLaunch(id, ws, err)
	}
	return id, nil
}

// undoLaunch removes what was made for a run that failed to start, and returns
// err with any trouble doing so. The engine refuses a run only before any of
// its steps can start.
func (s *Server) undoLaunch(id string, ws workspace.Workspace, err error) error {
	undo := errors.Join(ws.Discard(), os.RemoveAll(filepath.Join(s.Config.Home, "runs", id)))
	if undo == nil {
		return err
	}
	return errors.Join(err, fmt.Errorf("Could not remove what was made for the run: %w", undo))
}

const maxProjectName = 80

func (s *Server) projectPath(name string) string {
	return filepath.Join(config.Expand(s.Config.Get().ProjectsDir), name)
}

// worktree gives a run its own checkout and branch of repo.
func (s *Server) worktree(repo, id, title string, from ...string) (workspace.Workspace, error) {
	return workspace.Worktree(repo, filepath.Join(s.Config.Home, "worktrees", id),
		"workstream/"+strings.Trim(slug(title, 40)+"-"+id[len(id)-6:], "-"), from...)
}

// StartChild starts a child workflow run triggered by a foreach step.
func (s *Server) StartChild(parent engine.Run, parentStep, workflowRef, title string, rawInputs map[string]string) (string, error) {
	d, err := s.resolveWorkflow(parent.WorkflowID, workflowRef)
	if err != nil {
		return "", err
	}
	if len(d.Issues) > 0 {
		return "", fmt.Errorf("Workflow %q has a problem: %s", d.ID, d.Issues[0])
	}
	inputs, err := workflow.CheckValues(d.Workflow.Inputs, rawInputs)
	if err != nil {
		return "", err
	}
	parentHarness, _ := s.ResolveAgent(parent.Workflow.Defaults.Harness, "")
	childHarness := d.Workflow.Defaults.Harness
	if parent.Workflow.Defaults.Harness != "" && childHarness == "" {
		d.Workflow.Defaults.Harness = parent.Workflow.Defaults.Harness
	}
	if (childHarness == "" || childHarness == parentHarness) && parent.Workflow.Defaults.Model != "" && d.Workflow.Defaults.Model == "" {
		d.Workflow.Defaults.Model = parent.Workflow.Defaults.Model
	}
	title = strings.TrimSpace(title)
	if title == "" {
		title = defaultTitle(d.Workflow, inputs)
	}
	id := engine.NewID()
	var ws workspace.Workspace
	// Checked before a workspace is made, which would otherwise be left behind.
	if _, err := workflow.LoadContext(d.Workflow.Context); err != nil {
		return "", err
	}
	if d.Workflow.Scaffold != "" {
		d.Workflow.Scaffold = resolveScaffold(&d)
	}
	switch d.Workflow.Workspace {
	case workflow.WorkspaceNew:
		name := slug(title, maxProjectName)
		if name == "" {
			name = id
		}
		ws, err = workspace.New("new", s.projectPath(name))
	case workflow.WorkspaceRepo:
		repo := parent.Workspace.Repo
		if repo == "" && parent.Workspace.Type == workflow.WorkspaceRepo {
			repo = parent.Workspace.Path
		}
		if repo == "" {
			return "", fmt.Errorf("Workflow %q needs a repo workspace, but the parent run does not have one", d.ID)
		}
		ws, err = s.worktree(repo, id, title)
	default:
		ws, err = workspace.New("scratch", filepath.Join(s.Config.Home, "runs", id, "workspace"))
	}
	if err != nil {
		return "", s.undoLaunch(id, ws, err)
	}
	if err := s.Engine.StartChild(parent.ID, parentStep, id, title, d.ID, d.Workflow, inputs, ws, parent.LaunchAgent); err != nil {
		return "", s.undoLaunch(id, ws, err)
	}
	return id, nil
}

func (s *Server) resolveWorkflow(parentWorkflowID, ref string) (library.Detail, error) {
	if source, name, ok := strings.Cut(ref, "/"); ok {
		return s.Library.Get(source, name)
	}
	if parentSource, _, ok := strings.Cut(parentWorkflowID, "/"); ok {
		if d, err := s.Library.Get(parentSource, ref); err == nil {
			return d, nil
		}
	}
	var match *library.Entry
	list := s.Library.List()
	for i := range list {
		e := list[i]
		if strings.HasSuffix(e.ID, "/"+ref) {
			if match != nil {
				return library.Detail{}, fmt.Errorf("More than one workflow is called %q. Use source/name instead", ref)
			}
			match = &e
		}
	}
	if match == nil {
		return library.Detail{}, fmt.Errorf("There is no workflow called %q", ref)
	}
	source, name, _ := strings.Cut(match.ID, "/")
	return s.Library.Get(source, name)
}

// defaultTitle uses the first written input, which usually says what the run is for.
func defaultTitle(w *workflow.Workflow, inputs map[string]string) string {
	for _, f := range w.Inputs {
		if v := strings.TrimSpace(inputs[f.ID]); v != "" && (f.Type == "text" || f.Type == "string") {
			v, _, _ = strings.Cut(v, "\n")
			if r := []rune(v); len(r) > 80 {
				v = strings.TrimSpace(string(r[:79])) + "…"
			}
			return v
		}
	}
	return w.Name
}

func (s *Server) stepAction(r *http.Request) (any, error) {
	in, err := body[struct {
		Text    string            `json:"text"`
		Fields  map[string]string `json:"fields"`
		Keep    bool              `json:"keep"`
		Harness *string           `json:"harness"`
		Model   *string           `json:"model"`
		All     bool              `json:"all"`
	}](r)
	if err != nil {
		return nil, err
	}
	run, step, action := r.PathValue("run"), r.PathValue("step"), r.PathValue("action")
	switch action {
	case "approve":
		err = s.Engine.Approve(run, step, in.Text, in.Fields)
	case "revise":
		err = s.Engine.Revise(run, step, in.Text)
	case "answer":
		err = s.Engine.Answer(run, step, in.Text)
	case "rerun":
		if in.Harness != nil || in.Model != nil || in.All {
			if !in.Keep {
				return nil, errors.New("Harness and model choices require continuing the agent")
			}
			err = s.Engine.Continue(run, step, in.Text, engine.ContinueOptions{Harness: in.Harness, Model: in.Model, All: in.All})
		} else {
			err = s.Engine.Rerun(run, step, in.Keep, in.Text)
		}
	case "accept":
		return nil, s.Engine.Accept(run, step)
	default:
		return nil, engine.ErrNotFound
	}
	if err == nil {
		s.Telemetry.Count("action/" + action)
	}
	return nil, err
}

func (s *Server) inWorkspace(fn func(workspace.Workspace, *http.Request) (any, error)) handler {
	return func(r *http.Request) (any, error) {
		w, err := s.Engine.Workspace(r.PathValue("run"))
		if err != nil {
			return nil, err
		}
		if _, err := os.Stat(w.Path); err != nil {
			return nil, fmt.Errorf("The workspace %s no longer exists", w.Path)
		}
		return fn(w, r)
	}
}

func readFile(w workspace.Workspace, r *http.Request) (any, error) {
	b, err := w.ReadFile(r.URL.Query().Get("path"))
	if err != nil {
		return nil, err
	}
	if strings.ContainsRune(string(b[:min(len(b), 8000)]), 0) {
		return map[string]any{"binary": true, "content": ""}, nil
	}
	return map[string]any{"content": string(b)}, nil
}

func writeFile(w workspace.Workspace, r *http.Request) (any, error) {
	in, err := body[struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}](r)
	if err != nil {
		return nil, err
	}
	return nil, w.WriteFile(in.Path, []byte(in.Content))
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

var sessionPattern = regexp.MustCompile(`^[A-Za-z0-9-]+$`)

func (s *Server) open(w workspace.Workspace, r *http.Request) (any, error) {
	in, err := body[struct {
		Target  string `json:"target"`
		Step    string `json:"step"`
		Attempt int    `json:"attempt"`
	}](r)
	if err != nil {
		return nil, err
	}
	switch in.Target {
	case "folder":
		return nil, run(exec.Command(opener(), w.Path))
	case "editor":
		return nil, run(exec.Command(s.Config.Get().Editor, w.Path))
	case "terminal":
		tab := "shell"
		var argv []string
		if in.Step != "" {
			h, session, err := s.Engine.Session(r.PathValue("run"), in.Step, in.Attempt)
			if err != nil {
				return nil, err
			}
			if !sessionPattern.MatchString(session) {
				return nil, errors.New("bad session id")
			}
			if argv = s.harnessRegistry(s.Config.Get()).TakeOver(h, session); argv == nil {
				return nil, fmt.Errorf("%s sessions cannot be taken over", h)
			}
			raw, err := s.Engine.Get(r.PathValue("run"))
			if err != nil {
				return nil, err
			}
			var run engine.Run
			if err := json.Unmarshal(raw, &run); err != nil {
				return nil, err
			}
			tab = "Take over · " + run.Workflow.Step(in.Step).Name
		}
		if s.Config.Get().Terminal != config.TerminalHerdr {
			return nil, s.openTerminal(w.Path, argv)
		}
		title, runID := "", r.PathValue("run")
		for _, sum := range s.Engine.List() {
			if sum.ID == runID {
				title = sum.Title
				break
			}
		}
		return nil, openHerdr(w.Path, title, runID, tab, argv)
	}
	return nil, errors.New("unknown target")
}

func opener() string {
	if runtime.GOOS == "darwin" {
		return "open"
	}
	return "xdg-open"
}

type checked struct {
	Workflow *workflow.Workflow `json:"workflow"`
	Issues   []workflow.Issue   `json:"issues"`
}

func check(src string) checked {
	w, issues := workflow.Parse([]byte(src))
	if issues == nil {
		issues = []workflow.Issue{}
	}
	return checked{w, issues}
}

// LibraryWorkflow gives a run's workflow as it is now in the library, or why it
// cannot be changed there.
func (s *Server) LibraryWorkflow(id string) (path, yaml string, err error) {
	source, name, ok := strings.Cut(id, "/")
	if !ok {
		return "", "", errors.New("This run's workflow is built into Workstream, so there is nothing in your library to improve")
	}
	d, err := s.Library.Get(source, name)
	if errors.Is(err, library.ErrNotFound) {
		return "", "", errors.New("This run's workflow is no longer in your library")
	} else if err != nil {
		return "", "", err
	}
	if len(d.Issues) > 0 {
		return "", "", fmt.Errorf("The workflow has a problem to fix first: %s", d.Issues[0])
	}
	return d.Path, d.YAML, nil
}

// draft has an agent write a workflow, or change an existing one.
func (s *Server) draft(r *http.Request) (any, error) {
	in, err := body[struct {
		Request string `json:"request"`
		Current string `json:"current"`
		Harness string `json:"harness"`
		Model   string `json:"model"`
	}](r)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.Request) == "" {
		return nil, errors.New("Describe what the workflow should do")
	}
	kind, outcome := "new", "failed"
	if in.Current != "" {
		kind = "revise"
	}
	defer func() { s.Telemetry.Count("draft/" + kind + "/" + outcome) }()
	name, model := s.ResolveAgent(strings.TrimSpace(in.Harness), strings.TrimSpace(in.Model))
	if model == engine.LadderModel {
		// Drafting is one short request, so it uses the cheapest rung.
		ladder := s.Config.Get().Ladder
		if len(ladder) == 0 {
			return nil, errors.New("The model ladder is empty. Add models to it in Settings")
		}
		name, model = ladder[0].Harness, ladder[0].Model
	}
	h, err := s.Harness(name)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "workstream-draft")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)

	task := "Write a workflow for this request:\n\n" + in.Request
	if in.Current != "" {
		task = "Here is an existing workflow:\n\n```yaml\n" + in.Current + "\n```\n\nChange it as follows, leaving everything else alone, comments included:\n\n" + in.Request
	}
	req := harness.Request{
		Dir: dir, Permissions: "read", Model: model,
		Prompt: "You write workflows for Workstream, an app that runs coding agents, shell commands and human handoffs as a graph of steps. This is the complete guide to the format:\n\n" +
			workflow.Authoring + "\n\n---\n\n" + task +
			"\n\nWrite prompts with enough detail for an agent that knows nothing else. Do not read or write any files. Reply with the complete YAML in one ```yaml block and nothing else.",
	}
	for try := 0; ; try++ {
		res, err := h.Run(r.Context(), req, func(harness.Event) {})
		if err != nil {
			return nil, err
		}
		src := fenced(res.Output)
		c := check(src)
		if len(c.Issues) == 0 || try == 1 {
			outcome = "succeeded"
			if len(c.Issues) != 0 {
				outcome = "invalid"
			}
			return map[string]any{"yaml": src, "issues": c.Issues}, nil
		}
		var list strings.Builder
		for _, i := range c.Issues {
			list.WriteString("- " + i.String() + "\n")
		}
		fix := "The workflow has these problems:\n\n" + list.String() + "\nReply with the corrected YAML in one ```yaml block and nothing else."
		if h.Resumes() && res.SessionID != "" {
			req.SessionID, req.Prompt = res.SessionID, fix
		} else {
			req.Prompt += "\n\nYou replied:\n\n" + res.Output + "\n\n" + fix
		}
	}
}

// fenced returns the outermost fenced block, or the whole text without one.
// Prompts inside a workflow may contain fences of their own, so it runs to
// the last unindented fence.
func fenced(s string) string {
	lines := strings.Split(s, "\n")
	first, last := -1, -1
	for i, l := range lines {
		if strings.HasPrefix(l, "```") {
			if first < 0 {
				first = i
			} else {
				last = i
			}
		}
	}
	if first < 0 || last < 0 {
		return strings.TrimSpace(s) + "\n"
	}
	return strings.Join(lines[first+1:last], "\n") + "\n"
}

// withModel supplies the user's default model to requests that do not name one.
type withModel struct {
	harness.Harness
	model string
}

func (h withModel) Run(ctx context.Context, req harness.Request, emit func(harness.Event)) (harness.Result, error) {
	if req.Model == "" {
		req.Model = h.model
	}
	return h.Harness.Run(ctx, req, emit)
}

// ResolveAgent reports the effective harness and Settings model without
// starting the harness. Other harnesses do not inherit the default's model.
func (s *Server) ResolveAgent(name, model string) (string, string) {
	c := s.Config.Get()
	if name == "" {
		name = c.DefaultHarness
	}
	if name == "" {
		name = "claude"
	}
	if model == "" && name == c.DefaultHarness {
		model = c.DefaultModel
	}
	return name, model
}

// IsFree reports whether an agent, as ResolveAgent names it, runs a free model.
// Only plugins declaring supports_free (such as built-in Pi) are known to.
func (s *Server) IsFree(name, model string) bool {
	c := s.Config.Get()
	p, ok := s.harnessRegistry(c).Get(name)
	return ok && p.SupportsFree && (p.Kind == "pi" || (p.Kind == "command" && p.Name == "pi")) && harness.Pi{Models: c.PiModels}.Free(model)
}

// Harness finds a harness by name. An empty name means the default. The
// default model belongs to the default harness, as others may not know it.
func (s *Server) Harness(name string) (harness.Harness, error) {
	c := s.Config.Get()
	if name == "" {
		name = c.DefaultHarness
	}
	h, err := s.findHarness(c, name)
	if err == nil && name == c.DefaultHarness {
		h = withModel{h, c.DefaultModel}
	}
	return h, err
}

func (s *Server) harnessRegistry(c config.Config) *harness.Registry {
	var home string
	if s.Config != nil {
		home = s.Config.Home
	}
	reg, err := harness.Load(home)
	if err != nil {
		reg = harness.Builtins()
	}
	commands := make(map[string][]string, len(c.Harnesses))
	for name, h := range c.Harnesses {
		commands[name] = h.Command
	}
	return reg.WithCommands(commands)
}

func (s *Server) findHarness(c config.Config, name string) (harness.Harness, error) {
	reg := s.harnessRegistry(c)
	p, ok := reg.Get(name)
	if !ok {
		return nil, fmt.Errorf("There is no harness called %q. Add it in Settings", name)
	}
	return reg.Resolve(p, harness.ResolveOptions{
		Find:        find,
		ClaudeHooks: c.ClaudeHooks,
		OnRateLimit: s.recordClaudeUsage,
		PiModels:    c.PiModels,
		FreeModels:  c.FreeModels,
	})
}

func findClaude() (string, error) {
	return find("claude", "Claude Code is not installed, or is not on the PATH")
}

// find looks for a program on the PATH, then where installers usually put it.
func find(name, missing string) (string, error) {
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	home, _ := os.UserHomeDir()
	p := filepath.Join(home, ".local", "bin", name)
	if _, err := os.Stat(p); err == nil {
		return p, nil
	}
	return "", errors.New(missing)
}

func (s *Server) claudeUsageStore() *harness.ClaudeUsageStore {
	s.claudeUsageMu.Lock()
	defer s.claudeUsageMu.Unlock()
	if s.claudeUsage == nil {
		s.claudeUsage = harness.OpenClaudeUsage(s.Config.Home)
	}
	return s.claudeUsage
}

func (s *Server) recordClaudeUsage(u harness.ClaudeUsage) {
	s.claudeUsageStore().Record(u)
}

func (s *Server) getClaudeUsage(*http.Request) (any, error) {
	_, err := findClaude()
	return map[string]any{
		"installed": err == nil,
		"usage":     s.claudeUsageStore().Get(),
	}, nil
}

// checkClaudeUsage asks Claude Code for a one-word reply, as it reports its
// limits only alongside one.
func (s *Server) checkClaudeUsage(r *http.Request) (any, error) {
	bin, err := findClaude()
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "workstream-usage")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	reported := false
	c := harness.Claude{Bin: bin, OnRateLimit: func(u harness.ClaudeUsage) {
		reported = true
		s.recordClaudeUsage(u)
	}}
	_, err = c.Run(ctx, harness.Request{Dir: dir, Permissions: "read", Model: "haiku", Prompt: "Reply with just: ok"}, func(harness.Event) {})
	// At the limit the request fails, but still says when the limit resets.
	if reported {
		return s.getClaudeUsage(r)
	}
	if err != nil {
		return nil, err
	}
	return nil, errors.New("Claude Code did not report its limits. It only does so when signed in with a subscription")
}

func (s *Server) settings(*http.Request) (any, error) {
	c := s.Config.Get()
	reg := s.harnessRegistry(c)
	plugins := reg.Plugins()
	found := map[string]bool{}
	for _, p := range plugins {
		bin := p.Executable()
		if bin == "" {
			found[p.Name] = false
			continue
		}
		if p.Source == "config" {
			_, err := exec.LookPath(bin)
			found[p.Name] = err == nil
		} else {
			_, err := find(bin, p.Missing)
			found[p.Name] = err == nil
		}
	}
	_, err := findHerdr()
	return map[string]any{
		"config":        c,
		"home":          s.Config.Home,
		"found":         found,
		"plugins":       plugins,
		"herdr":         err == nil,
		"projects_path": config.Expand(c.ProjectsDir),
	}, nil
}

func (s *Server) saveSettings(r *http.Request) (any, error) {
	in, err := body[config.Config](r)
	if err != nil {
		return nil, err
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	err = s.Config.Update(func(c *config.Config) error {
		in.Sources = c.Sources // changed only through /api/sources
		// Changed only in config.yaml.
		in.LANPassword, in.MetricsToken = c.LANPassword, c.MetricsToken
		*c = in
		return nil
	})
	if err == nil {
		s.Telemetry.SetEnabled(in.Telemetry)
	}
	return nil, err
}

type repo struct {
	Name string `json:"name"`
	Path string `json:"path"`
	used time.Time
}

// listRepos lists the git repositories directly inside the projects folder, most
// recently used first.
func (s *Server) listRepos() ([]repo, error) {
	dir := config.Expand(s.Config.Get().ProjectsDir)
	out := []repo{}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	} else if err != nil {
		return nil, err
	}
	for _, e := range entries {
		p := filepath.Join(dir, e.Name())
		if st, err := os.Stat(filepath.Join(p, ".git")); err == nil {
			used := st.ModTime()
			if ix, err := os.Stat(filepath.Join(p, ".git", "index")); err == nil {
				used = ix.ModTime()
			}
			out = append(out, repo{e.Name(), p, used})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].used.After(out[j].used) })
	return out, nil
}
