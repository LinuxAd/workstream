package server

import (
	_ "embed"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/LinuxAd/workstream/internal/config"
	"github.com/LinuxAd/workstream/internal/engine"
	"github.com/LinuxAd/workstream/internal/workflow"
	"github.com/LinuxAd/workstream/internal/workspace"
)

// improveYAML is the one workflow built into the app: it changes Workstream itself.
//
//go:embed improve.yaml
var improveYAML []byte

// improveID has no source, unlike the id of every workflow in the library.
const improveID = "improve"

const modulePath = "github.com/LinuxAd/workstream"

// ownRepo finds the user's checkout of Workstream, which must be on main: runs
// branch from what is checked out, and land on main.
func (s *Server) ownRepo() (string, error) {
	repos, err := s.listRepos()
	if err != nil {
		return "", err
	}
	for _, r := range repos {
		// In a linked worktree .git is a file. Changes land in the main checkout.
		if st, err := os.Stat(filepath.Join(r.Path, ".git")); err != nil || !st.IsDir() {
			continue
		}
		mod, err := os.ReadFile(filepath.Join(r.Path, "go.mod"))
		if err != nil || !slices.Contains(strings.Split(string(mod), "\n"), "module "+modulePath) {
			continue
		}
		if branch, err := workspace.Git(r.Path, "symbolic-ref", "--short", "HEAD"); err != nil || branch != "main" {
			return "", fmt.Errorf("%s is not on main. Switch it to main first", r.Path)
		}
		return r.Path, nil
	}
	return "", fmt.Errorf("Workstream's own code was not found. Clone https://%s into %s", modulePath, config.Expand(s.Config.Get().ProjectsDir))
}

// improveWorkflow gives the built-in workflow and the agent it names.
func improveWorkflow() (*workflow.Workflow, engine.AgentChoice, error) {
	w, issues := workflow.Parse(improveYAML)
	if len(issues) > 0 {
		return nil, engine.AgentChoice{}, fmt.Errorf("The built-in workflow has a problem: %s", issues[0])
	}
	usual := w.Settings(w.Step("change"))
	return w, engine.AgentChoice{Harness: usual.Harness, Model: usual.Model}, nil
}

// improvable tells the page which agent is the default, and which checkout
// would change or why none can.
func (s *Server) improvable(*http.Request) (any, error) {
	_, usual, err := improveWorkflow()
	if err != nil {
		return nil, err
	}
	out := map[string]string{"harness": usual.Harness, "model": usual.Model}
	if repo, err := s.ownRepo(); err != nil {
		out["problem"] = err.Error()
	} else {
		out["repo"] = repo
	}
	return out, nil
}

// improve starts a run that changes Workstream itself, stopping once for approval of the diff.
func (s *Server) improve(r *http.Request) (any, error) {
	in, err := body[struct {
		Request string `json:"request"`
		Harness string `json:"harness"` // blank takes the workflow's
		Model   string `json:"model"`   // blank takes the workflow's, or a different harness's own default
	}](r)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.Request) == "" {
		return nil, errors.New("Describe what should change")
	}
	repo, err := s.ownRepo()
	if err != nil {
		return nil, err
	}
	w, usual, err := improveWorkflow()
	if err != nil {
		return nil, err
	}
	agent := engine.AgentChoice{Harness: strings.TrimSpace(in.Harness), Model: strings.TrimSpace(in.Model)}
	if agent.Harness == "" {
		agent.Harness = usual.Harness
	}
	if agent.Model == "" && agent.Harness == usual.Harness {
		agent.Model = usual.Model
	}
	// Checked before a worktree is made, which would otherwise be left behind.
	if _, err := s.Harness(agent.Harness); err != nil {
		return nil, err
	}
	if _, model := s.ResolveAgent(agent.Harness, agent.Model); model == engine.LadderModel && len(s.Config.Get().Ladder) == 0 {
		return nil, errors.New("The model ladder is empty. Add models to it in Settings")
	}
	var launchAgent *engine.AgentChoice
	if agent != usual {
		launchAgent = &agent
	}
	inputs := map[string]string{"request": in.Request}
	id, title := engine.NewID(), defaultTitle(w, inputs)
	ws, err := s.worktree(repo, id, title)
	if err != nil {
		return nil, err
	}
	if err := s.Engine.StartWithMode(id, title, improveID, w, inputs, ws, launchAgent, false, s.Config.Get().RunBudgetUSD); err != nil {
		return nil, s.undoLaunch(id, ws, err)
	}
	return map[string]string{"id": id}, nil
}
