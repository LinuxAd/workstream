package server

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/LinuxAd/workstream/internal/config"
	"github.com/LinuxAd/workstream/internal/engine"
	"github.com/LinuxAd/workstream/internal/workflow"
	"github.com/LinuxAd/workstream/internal/workspace"
)

// compareYAML is the built-in workflow behind the Compare page.
//
//go:embed compare.yaml
var compareYAML []byte

// compareID has no source, like improveID.
const compareID = "compare"

const minContenders, maxContenders = 2, 6

// compare runs one task once for each contender, each in its own worktree of
// the same commit.
func (s *Server) compare(r *http.Request) (any, error) {
	in, err := body[struct {
		Task       string               `json:"task"`
		Repo       string               `json:"repo"`
		Check      string               `json:"check"`
		Contenders []engine.AgentChoice `json:"contenders"`
		BudgetUSD  *float64             `json:"budget_usd"` // for each run; nil takes the Settings default
	}](r)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.Task) == "" {
		return nil, errors.New("Describe the task")
	}
	if strings.TrimSpace(in.Repo) == "" {
		return nil, errors.New("Choose a repo to work in")
	}
	budget := s.Config.Get().RunBudgetUSD
	if in.BudgetUSD != nil {
		budget = *in.BudgetUSD
	}
	if budget < 0 {
		return nil, errors.New("The spending cap cannot be negative")
	}
	if n := len(in.Contenders); n < minContenders || n > maxContenders {
		return nil, fmt.Errorf("Compare between %d and %d contenders", minContenders, maxContenders)
	}
	var seen []engine.AgentChoice
	for i := range in.Contenders {
		c := &in.Contenders[i]
		c.Harness, c.Model = s.ResolveAgent(strings.TrimSpace(c.Harness), strings.TrimSpace(c.Model))
		if _, err := s.Harness(c.Harness); err != nil {
			return nil, err
		}
		same := *c
		if c.Model == engine.LadderModel {
			if len(s.Config.Get().Ladder) == 0 {
				return nil, errors.New("The model ladder is empty. Add models to it in Settings")
			}
			same.Harness = "" // the ladder names its own
		}
		if slices.Contains(seen, same) {
			return nil, errors.New("Each contender must be different")
		}
		seen = append(seen, same)
	}

	w, issues := workflow.Parse(compareYAML)
	if len(issues) > 0 {
		return nil, fmt.Errorf("The built-in workflow has a problem: %s", issues[0])
	}
	inputs := map[string]string{"task": in.Task, "check": strings.TrimSpace(in.Check)}
	repo := config.Expand(strings.TrimSpace(in.Repo))
	commit, err := workspace.Git(repo, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return nil, fmt.Errorf("%s is not a git repository with a commit", repo)
	}

	// Every worktree is made before any run starts, so a failure leaves nothing behind.
	group := engine.NewID()
	ids, titles := make([]string, len(in.Contenders)), make([]string, len(in.Contenders))
	var made []workspace.Workspace
	for i, c := range in.Contenders {
		ids[i] = engine.NewID()
		name := c.Model
		if name == "" {
			name = c.Harness
		}
		titles[i] = fmt.Sprintf("%s (%s)", defaultTitle(w, inputs), name)
		ws, err := s.worktree(repo, ids[i], titles[i], commit)
		if err != nil {
			for j, ws := range made {
				err = s.undoLaunch(ids[j], ws, err)
			}
			return nil, err
		}
		made = append(made, ws)
	}
	for i := range in.Contenders {
		if err := s.Engine.StartInGroup(group, ids[i], titles[i], compareID, w, inputs, made[i], &in.Contenders[i], budget); err != nil {
			// Any contenders already started carry on.
			for j := i; j < len(made); j++ {
				err = s.undoLaunch(ids[j], made[j], err)
			}
			return nil, err
		}
	}
	return map[string]string{"id": group}, nil
}

type comparisonSummary struct {
	ID        string `json:"id"`
	Task      string `json:"task"`
	Repo      string `json:"repo"`
	CreatedAt string `json:"created_at"`
	Winner    string `json:"winner,omitempty"` // the winning run's model, or else harness
}

// comparisonRuns returns the runs of each comparison, oldest first, by group,
// and the groups newest first.
func (s *Server) comparisonRuns() (groups []string, runs map[string][]engine.Run, err error) {
	runs = map[string][]engine.Run{}
	for _, sum := range s.Engine.List() {
		if sum.Group == "" {
			continue
		}
		b, err := s.Engine.Get(sum.ID)
		if errors.Is(err, engine.ErrNotFound) {
			continue // deleted since it was listed
		}
		if err != nil {
			return nil, nil, err
		}
		var run engine.Run
		if err := json.Unmarshal(b, &run); err != nil {
			return nil, nil, err
		}
		if runs[run.Group] == nil {
			groups = append(groups, run.Group)
		}
		runs[run.Group] = append([]engine.Run{run}, runs[run.Group]...)
	}
	return groups, runs, nil
}

func (s *Server) comparisons(*http.Request) (any, error) {
	groups, runs, err := s.comparisonRuns()
	if err != nil {
		return nil, err
	}
	out := []comparisonSummary{}
	for _, g := range groups {
		first := runs[g][0]
		sum := comparisonSummary{ID: g, Task: first.Inputs["task"], Repo: first.Workspace.Repo, CreatedAt: first.CreatedAt.Format("2006-01-02T15:04:05Z07:00")}
		for _, r := range runs[g] {
			if r.Winner && r.LaunchAgent != nil {
				sum.Winner = r.LaunchAgent.Model
				if sum.Winner == "" {
					sum.Winner = r.LaunchAgent.Harness
				}
			}
		}
		out = append(out, sum)
	}
	return out, nil
}

type contender struct {
	Run        string        `json:"run"`
	Harness    string        `json:"harness"`
	Model      string        `json:"model,omitempty"` // as requested
	Models     []string      `json:"models,omitempty"`
	Status     engine.Status `json:"status"`
	Passed     *bool         `json:"passed"` // nil when there was no check, or it has not run
	CostUSD    float64       `json:"cost_usd"`
	Tokens     int           `json:"tokens"`
	Turns      int           `json:"turns"`
	Seconds    float64       `json:"seconds"` // of finished attempts at the task
	Files      *int          `json:"files"`   // nil if the changes could not be read
	Added      int           `json:"added"`
	Deleted    int           `json:"deleted"`
	Error      string        `json:"error,omitempty"`
	Winner     bool          `json:"winner"`
	KeptCommit string        `json:"kept_commit,omitempty"`
}

func contend(r engine.Run) contender {
	c := contender{Run: r.ID, Status: r.Status, Winner: r.Winner, KeptCommit: r.KeptCommit}
	if r.LaunchAgent != nil {
		c.Harness, c.Model = r.LaunchAgent.Harness, r.LaunchAgent.Model
	}
	for _, def := range r.Workflow.Steps {
		st := r.Steps[def.ID]
		if st.Status == engine.Failed && c.Error == "" {
			c.Error = st.Error
		}
		for _, a := range st.Attempts {
			c.CostUSD += a.CostUSD
			c.Turns += a.Turns
			c.Tokens += a.InputTokens + a.OutputTokens + a.CacheReadTokens + a.CacheCreationTokens
			if def.ID != "attempt" {
				continue
			}
			if a.FinishedAt != nil {
				c.Seconds += a.FinishedAt.Sub(a.StartedAt).Seconds()
			}
			for _, m := range a.Models {
				if !slices.Contains(c.Models, m) {
					c.Models = append(c.Models, m)
				}
			}
		}
	}
	// The attempt, not the step, says how the command went: a failed step can be
	// accepted as it is.
	if check := r.Steps["check"]; check != nil && (check.Status == engine.Succeeded || check.Status == engine.Failed) && len(check.Attempts) > 0 {
		passed := check.Attempts[len(check.Attempts)-1].Status == engine.Succeeded
		c.Passed = &passed
	}
	changes, err := r.Workspace.Changes()
	if err != nil {
		log.Printf("could not read the changes of run %s: %v", r.ID, err)
		return c
	}
	files := len(changes)
	c.Files = &files
	for _, ch := range changes {
		c.Added += ch.Added
		c.Deleted += ch.Deleted
	}
	return c
}

func (s *Server) comparison(r *http.Request) (any, error) {
	_, groups, err := s.comparisonRuns()
	if err != nil {
		return nil, err
	}
	runs := groups[r.PathValue("group")]
	if len(runs) == 0 {
		return nil, engine.ErrNotFound
	}
	contenders := make([]contender, len(runs))
	for i, run := range runs {
		contenders[i] = contend(run)
	}
	first := runs[0]
	return map[string]any{
		"id": first.Group, "task": first.Inputs["task"], "check": first.Inputs["check"],
		"repo": first.Workspace.Repo, "contenders": contenders,
	}, nil
}

func (s *Server) setWinner(r *http.Request) (any, error) {
	in, err := body[struct {
		Run string `json:"run"`
	}](r)
	if err != nil {
		return nil, err
	}
	return nil, s.Engine.SetWinner(r.PathValue("group"), in.Run)
}

func (s *Server) keepComparison(r *http.Request) (any, error) {
	// A keep request owns the destination index until it commits or rolls back.
	s.compareKeepMu.Lock()
	defer s.compareKeepMu.Unlock()

	in, err := body[struct {
		Run string `json:"run"`
	}](r)
	if err != nil {
		return nil, err
	}
	group := r.PathValue("group")
	_, groups, err := s.comparisonRuns()
	if err != nil {
		return nil, err
	}
	runs := groups[group]
	if len(runs) == 0 {
		return nil, engine.ErrNotFound
	}
	var target *engine.Run
	for i := range runs {
		if runs[i].ID == in.Run {
			target = &runs[i]
			break
		}
	}
	switch {
	case target == nil:
		return nil, errors.New("That run is not part of this comparison")
	case target.Status == engine.Pending || target.Status == engine.Running || target.Status == engine.Waiting:
		return nil, errors.New("Wait for the run to finish before keeping it")
	case target.KeptCommit != "":
		return nil, errors.New("This run has already been kept")
	case target.Workspace.Repo == "" || target.Workspace.Base == "":
		return nil, errors.New("This run has no repository changes to keep")
	}
	repo := target.Workspace.Repo
	if status, err := workspace.Git(repo, "status", "--porcelain", "--untracked-files=all", "--ignore-submodules=none"); err != nil {
		return nil, err
	} else if status != "" {
		return nil, errors.New("Commit or stash uncommitted changes in the repo before keeping a result")
	}
	tree, err := workspace.Snapshot(target.Workspace.Path)
	if err != nil {
		return nil, err
	}
	if tree == target.Workspace.Base {
		return nil, errors.New("This run has no changes to keep")
	}
	patchFile, err := os.CreateTemp("", "workstream-keep-*.patch")
	if err != nil {
		return nil, err
	}
	patchPath := patchFile.Name()
	patchFile.Close()
	defer os.Remove(patchPath)

	if _, err := workspace.Git(target.Workspace.Path, "diff", "--output="+patchPath, "--binary", "--full-index", "--no-ext-diff", "--no-textconv", "--no-color", "--src-prefix=a/", "--dst-prefix=b/", target.Workspace.Base, tree); err != nil {
		return nil, err
	}
	if _, err := workspace.Git(repo, "apply", "--check", "--index", patchPath); err != nil {
		return nil, fmt.Errorf("The changes do not apply cleanly to the repo: %w", err)
	}
	undo, err := newKeepUndo(target.Workspace, tree)
	if err != nil {
		return nil, err
	}
	if _, err := workspace.Git(repo, "apply", "--index", patchPath); err != nil {
		return nil, err
	}
	msg := strings.TrimSpace(target.Inputs["task"])
	if msg == "" {
		msg = target.Title
	}
	if _, err := workspace.Git(repo, "commit", "-q", "-m", msg); err != nil {
		return nil, undo.run(err)
	}
	commit, err := workspace.Git(repo, "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	branch, _ := workspace.Git(repo, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err := s.Engine.SetKeptCommit(group, target.ID, commit); err != nil {
		return nil, err
	}
	out := map[string]string{"commit": commit}
	if branch != "" {
		out["branch"] = branch
	}
	return out, nil
}

// keepUndo puts a clean checkout back as it was before a patch was applied,
// whatever a commit hook has done to the patched files since.
type keepUndo struct {
	repo           string
	added, changed []string // paths the patch touches; changed ones are in HEAD
	dirs           []string // folders the patch will create, deepest first
}

// newKeepUndo must be called before the changes from ws.Base to tree are applied.
func newKeepUndo(ws workspace.Workspace, tree string) (keepUndo, error) {
	u := keepUndo{repo: ws.Repo}
	out, err := workspace.Git(ws.Path, "diff", "--name-status", "--no-renames", "-z", ws.Base, tree)
	if err != nil {
		return u, err
	}
	parts := strings.Split(out, "\x00")
	for i := 0; i+1 < len(parts); i += 2 {
		path := parts[i+1]
		if parts[i] != "A" {
			u.changed = append(u.changed, path)
			continue
		}
		u.added = append(u.added, path)
		for dir := filepath.Dir(path); dir != "." && !slices.Contains(u.dirs, dir); dir = filepath.Dir(dir) {
			if st, err := os.Lstat(filepath.Join(u.repo, dir)); err != nil || !st.IsDir() {
				u.dirs = append(u.dirs, dir)
			}
		}
	}
	slices.SortFunc(u.dirs, func(a, b string) int { return len(b) - len(a) })
	return u, nil
}

// run returns commitErr, adding anything that is still not as it was.
func (u keepUndo) run(commitErr error) error {
	if err := u.restore(); err != nil {
		return errors.Join(commitErr, fmt.Errorf("Could not undo the applied changes: %w", err))
	}
	status, err := workspace.Git(u.repo, "status", "--porcelain", "-z", "--no-renames", "--untracked-files=all", "--ignore-submodules=none")
	if err != nil {
		return errors.Join(commitErr, err)
	}
	if status == "" {
		return commitErr
	}
	var left []string
	for entry := range strings.SplitSeq(strings.TrimSuffix(status, "\x00"), "\x00") {
		left = append(left, strconv.Quote(entry[len("XY "):]))
	}
	slices.Sort(left)
	return errors.Join(commitErr, fmt.Errorf("The kept changes were undone, but other files changed during the commit and were left alone: %s", strings.Join(left, ", ")))
}

func (u keepUndo) restore() error {
	if err := u.gitPaths(slices.Concat(u.added, u.changed), "reset", "-q"); err != nil {
		return err
	}
	var problems error
	for _, path := range u.added {
		if err := os.Remove(filepath.Join(u.repo, path)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			problems = errors.Join(problems, err)
		}
	}
	for _, dir := range u.dirs {
		os.Remove(filepath.Join(u.repo, dir)) // fails if a hook left something in it
	}
	if len(u.changed) == 0 {
		return problems
	}
	return errors.Join(problems, u.gitPaths(u.changed, "restore", "--source=HEAD", "--staged", "--worktree"))
}

// gitPaths runs git on exactly these paths, however many or oddly named.
func (u keepUndo) gitPaths(paths []string, args ...string) error {
	f, err := os.CreateTemp("", "workstream-keep-*.paths")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(":(top,literal)" + strings.Join(paths, "\x00:(top,literal)"))
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	_, err = workspace.Git(u.repo, append(args, "--pathspec-from-file="+f.Name(), "--pathspec-file-nul")...)
	return err
}
