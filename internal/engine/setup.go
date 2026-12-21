package engine

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/LinuxAd/workstream/internal/workflow"
	"github.com/LinuxAd/workstream/internal/workspace"
)

// setupFile is a script a repo can commit to prepare its new worktrees, which
// start without ignored files such as dependencies and .env.
const setupFile = ".worktree-setup"

// setupStep cannot clash with a workflow's own step: those start with a letter.
const setupStep = "_worktree_setup"

// withSetup returns w with a first step that runs the worktree's setup script,
// or w itself if there is no worktree or no script. A script that is there but
// cannot run is left for the step to report.
func withSetup(w *workflow.Workflow, ws workspace.Workspace) *workflow.Workflow {
	if ws.Repo == "" {
		return w
	}
	if _, err := os.Lstat(filepath.Join(ws.Path, setupFile)); errors.Is(err, fs.ErrNotExist) {
		return w
	}
	c := *w
	c.Steps = append([]workflow.Step{{
		ID: setupStep, Name: "Set up the worktree", Type: workflow.TypeShell, Needs: []string{}, Run: "./" + setupFile,
	}}, slices.Clone(w.Steps)...)
	for i := range c.Steps[1:] {
		if s := &c.Steps[i+1]; len(s.Needs) == 0 {
			s.Needs = []string{setupStep}
		}
	}
	return &c
}
