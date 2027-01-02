package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/LinuxAd/workstream/internal/harness"
	"github.com/LinuxAd/workstream/internal/workflow"
	"github.com/LinuxAd/workstream/internal/workspace"
)

const menuFlow = `name: Menu
# Keep this comment.
context: [CONTEXT]
steps:
  - {id: write, type: agent, harness: chef, model: m1, prompt: Write a menu with a pudding}
  - {id: check, type: agent, harness: chef, model: m1, prompt: Fail a menu without a pudding}
  - {id: approve, type: handoff, message: Read it, revise: write}
`

const wish = "Never plan a pudding. The oven is broken today."

// reviewed is a fixture whose workflow and context file are on disk, with a
// harness that hands reviews to reply and does every other step itself.
type reviewed struct {
	*fixture
	workflow, notes string
	reviews         chan harness.Request
}

func isReview(req harness.Request) bool {
	return strings.Contains(req.Prompt, "You improve workflows") || strings.Contains(req.Prompt, "Your reply has these problems")
}

func newReviewed(t *testing.T, src string, reply func(ctx context.Context, n int) (string, error)) *reviewed {
	t.Helper()
	v := &reviewed{reviews: make(chan harness.Request, 20)}
	n := 0
	v.fixture = newFixture(t, func(ctx context.Context, _ int, req harness.Request) (string, error) {
		if !isReview(req) {
			return "done", nil
		}
		n++ // reviews of one run never overlap
		v.reviews <- req
		return reply(ctx, n)
	})
	dir := t.TempDir()
	v.workflow, v.notes = filepath.Join(dir, "menu.yaml"), filepath.Join(dir, "notes.md")
	v.write(v.notes, "Likes soup.\n")
	v.write(v.workflow, strings.ReplaceAll(src, "CONTEXT", v.notes))
	v.openReviewed()
	t.Cleanup(func() { v.e.Close() })
	return v
}

func (v *reviewed) openReviewed() {
	v.open()
	v.e.opt.Workflow = func(string) (string, string, error) {
		b, err := os.ReadFile(v.workflow)
		return v.workflow, string(b), err
	}
}

func (v *reviewed) write(path, text string) {
	v.t.Helper()
	v.must(os.WriteFile(path, []byte(text), 0o640))
}

func (v *reviewed) read(path string) string {
	v.t.Helper()
	b, err := os.ReadFile(path)
	v.must(err)
	return string(b)
}

func (v *reviewed) begin(yolo bool, budget float64) {
	v.t.Helper()
	w, issues := workflow.Parse([]byte(v.read(v.workflow)))
	if len(issues) > 0 {
		v.t.Fatal(issues)
	}
	v.must(v.e.StartWithMode("r", "T", "s/menu", w, nil, workspace.Workspace{Path: v.ws}, nil, yolo, budget))
}

// finish starts the run, asks for one change and approves the result.
func (v *reviewed) finish() {
	v.t.Helper()
	v.begin(false, 0)
	v.wait(Waiting)
	v.must(v.e.Revise("r", "approve", wish))
	v.wait(Waiting)
	v.must(v.e.Approve("r", "approve", "", nil))
	v.wait(Succeeded)
}

func (v *reviewed) review(want Status) *Review {
	v.t.Helper()
	for end := time.Now().Add(8 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if r := v.run(); r.Review != nil && r.Review.Status == want {
			return r.Review
		}
	}
	v.t.Fatalf("review never became %s: %+v", want, v.run().Review)
	return nil
}

func reply(suggestions ...Suggestion) string {
	b, _ := json.Marshal(map[string]any{"suggestions": suggestions})
	return "Here you are:\n```json\n" + string(b) + "\n```"
}

func suggestion(edits ...Edit) Suggestion {
	return Suggestion{Title: "No puddings", Reason: "It is a lasting preference.", Quote: "Never plan a pudding.", Edits: edits}
}

func (v *reviewed) both() Suggestion {
	return suggestion(
		Edit{v.workflow, "Write a menu with a pudding", "Write a menu"},
		Edit{v.workflow, "Fail a menu without a pudding", "Fail a menu with a pudding"},
		Edit{v.notes, "Likes soup.", "Likes soup. Eats no pudding."})
}

func TestReviewSuggestsAndApplies(t *testing.T) {
	var v *reviewed
	v = newReviewed(t, menuFlow, func(context.Context, int) (string, error) {
		return reply(v.both(), suggestion(Edit{v.notes, "soup", "stew"})), nil
	})
	link := filepath.Join(t.TempDir(), "linked.md")
	v.must(os.Rename(v.notes, link))
	v.must(os.Symlink(link, v.notes))
	v.finish()
	rev := v.review(Succeeded)
	req := <-v.reviews
	for _, want := range []string{wish, `<request step="Write">`, "# Keep this comment.", "Likes soup."} {
		if !strings.Contains(req.Prompt, want) {
			t.Errorf("prompt lacks %q", want)
		}
	}
	if req.Permissions != "read" || req.Dir == v.ws || req.SessionID != "" || req.Model != "m1" || rev.Harness != "chef" {
		t.Errorf("request = %+v, review = %+v", req, rev)
	}
	if len(rev.Suggestions) != 2 || len(rev.Suggestions[0].Changes) != 2 || !strings.Contains(rev.Suggestions[0].Changes[1].Diff, "+Likes soup. Eats no pudding.") {
		t.Fatalf("suggestions = %+v", rev.Suggestions)
	}
	if rev.CostUSD != 1 || cost(v.fixture, "r") != 5 || v.e.List()[0].Suggestions != 2 {
		t.Errorf("review cost %v, summary = %+v", rev.CostUSD, v.e.List()[0])
	}

	v.must(v.e.ApplySuggestion("r", rev.Suggestions[0].ID))
	want := strings.NewReplacer("CONTEXT", v.notes, "Write a menu with a pudding", "Write a menu", "without a pudding", "with a pudding").Replace(menuFlow)
	if got := v.read(v.workflow); got != want {
		t.Errorf("workflow = %s", got)
	}
	if got := v.read(link); got != "Likes soup. Eats no pudding.\n" {
		t.Errorf("notes = %q", got)
	}
	if st, err := os.Lstat(v.notes); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Error("the symlink was replaced")
	}
	if st, err := os.Stat(link); err != nil || st.Mode().Perm() != 0o640 {
		t.Errorf("mode = %v", st.Mode())
	}
	if err := v.e.ApplySuggestion("r", rev.Suggestions[0].ID); err == nil {
		t.Error("applied twice")
	}
	v.must(v.e.DismissSuggestion("r", rev.Suggestions[1].ID))
	after := v.run().Review.Suggestions
	if after[0].State != "applied" || after[1].State != "dismissed" || v.e.List()[0].Suggestions != 0 || v.read(link) != "Likes soup. Eats no pudding.\n" {
		t.Errorf("after = %+v", after)
	}

	// Asking again keeps what was decided, and tells the agent about it.
	v.must(v.e.Review("r"))
	v.review(Succeeded)
	if req := <-v.reviews; !strings.Contains(req.Prompt, `<decided state="applied">No puddings`) || !strings.Contains(req.Prompt, `<decided state="dismissed">`) {
		t.Error("the agent was not told what was decided")
	}
}

func TestSuggestionsThatNoLongerFitWriteNothing(t *testing.T) {
	var v *reviewed
	v = newReviewed(t, menuFlow, func(context.Context, int) (string, error) { return reply(v.both()), nil })
	v.finish()
	id := v.review(Succeeded).Suggestions[0].ID
	before := v.read(v.workflow)
	refuse := func(want string) {
		t.Helper()
		notes, flow := v.read(v.notes), v.read(v.workflow)
		if err := v.e.ApplySuggestion("r", id); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("error = %v, want %q", err, want)
		}
		if v.read(v.notes) != notes || v.read(v.workflow) != flow || v.run().Review.Suggestions[0].State != "" {
			t.Error("something was changed")
		}
	}
	v.write(v.notes, "Likes stew.\n")
	refuse("the text to replace is not in " + v.notes)
	v.write(v.notes, "Likes soup. Likes soup.\n")
	refuse("more than once")
	v.write(v.notes, "Likes soup.\n")

	v.must(os.Chmod(v.notes, 0o440))
	refuse("Nothing was changed")
	v.must(os.Chmod(v.notes, 0o640))

	// The files allowed are worked out again, whatever is stored with the run.
	v.e.mu.Lock()
	other := filepath.Join(t.TempDir(), "other.md")
	v.e.runs["r"].Review.Suggestions[0].Edits = []Edit{{other, "a", "b"}}
	v.e.mu.Unlock()
	v.write(other, "a")
	refuse("is not one of the files that may be edited")
	v.e.mu.Lock()
	v.e.runs["r"].Review.Suggestions[0].Edits = []Edit{{v.workflow, "id: write", "id: check"}, {v.notes, "soup", "stew"}}
	v.e.mu.Unlock()
	refuse("the workflow would have a problem")
	if v.read(v.workflow) != before || v.read(other) != "a" {
		t.Error("a file was changed")
	}
}

func TestReviewAsksOnceMoreAboutProblems(t *testing.T) {
	good := suggestion(Edit{"NOTES", "soup", "stew"})
	misquoted := good
	misquoted.Quote = "Plan more puddings"
	bad := map[string]string{
		"no JSON":        "Nothing to say",
		"wrong shape":    `{"suggestions": "none"}`,
		"other file":     reply(suggestion(Edit{"/etc/hosts", "a", "b"})),
		"missing text":   reply(suggestion(Edit{"NOTES", "tea", "coffee"})),
		"repeated text":  reply(suggestion(Edit{"NOTES", "s", "z"}, Edit{"NOTES", "o", "z"})),
		"overlap":        reply(suggestion(Edit{"NOTES", "Likes soup", "x"}, Edit{"NOTES", "soup", "y"})),
		"no edits":       reply(suggestion()),
		"broken flow":    reply(suggestion(Edit{"FLOW", "id: write", "id: check"})),
		"invented quote": reply(misquoted),
	}
	for name, first := range bad {
		t.Run(name, func(t *testing.T) {
			for _, fixed := range []bool{true, false} {
				var v *reviewed
				fill := func(s string) string { return strings.NewReplacer("NOTES", v.notes, "FLOW", v.workflow).Replace(s) }
				v = newReviewed(t, menuFlow, func(_ context.Context, n int) (string, error) {
					if n == 1 || !fixed {
						return fill(first), nil
					}
					return fill(reply(good)), nil
				})
				v.finish()
				if fixed {
					if got := v.review(Succeeded).Suggestions; len(got) != 1 {
						t.Fatalf("suggestions = %+v", got)
					}
				} else if rev := v.review(Failed); !strings.Contains(rev.Error, "could not be used") || rev.CostUSD != 2 {
					t.Fatalf("review = %+v", rev)
				}
				<-v.reviews
				if again := <-v.reviews; again.SessionID == "" || !strings.Contains(again.Prompt, "problems") || again.Earlier.CostUSD != 1 {
					t.Errorf("second request = %+v", again)
				}
				if len(v.reviews) != 0 {
					t.Error("asked a third time")
				}
				if r := v.run(); r.Status != Succeeded {
					t.Errorf("run = %s", r.Status)
				}
			}
		})
	}
}

func TestReviewDropsWhatIsStillWrong(t *testing.T) {
	var v *reviewed
	v = newReviewed(t, menuFlow, func(context.Context, int) (string, error) {
		return reply(v.both(), suggestion(Edit{v.notes, "tea", "coffee"})), nil
	})
	v.finish()
	if got := v.review(Succeeded).Suggestions; len(got) != 1 || len(got[0].Edits) != 3 {
		t.Errorf("suggestions = %+v", got)
	}
}

func TestReviewStartsOnlyForNewRequests(t *testing.T) {
	none := func(context.Context, int) (string, error) { return reply(), nil }
	t.Run("no requests", func(t *testing.T) {
		v := newReviewed(t, menuFlow, none)
		v.begin(false, 0)
		v.wait(Waiting)
		v.must(v.e.Approve("r", "approve", "Lovely", nil))
		if r := v.wait(Succeeded); r.Review != nil {
			t.Errorf("review = %+v", r.Review)
		}
		if err := v.e.Review("r"); err == nil || !strings.Contains(err.Error(), "Nobody asked") {
			t.Errorf("error = %v", err)
		}
	})
	t.Run("reopened", func(t *testing.T) {
		v := newReviewed(t, menuFlow, none)
		v.finish()
		if rev := v.review(Succeeded); rev.Requests != 1 || len(rev.Suggestions) != 0 {
			t.Errorf("review = %+v", rev)
		}
		v.must(v.e.Rerun("r", "check", false, ""))
		v.wait(Waiting)
		if err := v.e.Review("r"); err == nil {
			t.Error("reviewed an unfinished run")
		}
		v.must(v.e.Approve("r", "approve", "", nil))
		v.wait(Succeeded)
		if len(v.reviews) != 1 {
			t.Fatalf("%d reviews with nothing new", len(v.reviews))
		}
		v.must(v.e.Rerun("r", "check", true, "Be brief"))
		v.wait(Waiting)
		v.must(v.e.Approve("r", "approve", "", nil))
		v.wait(Succeeded)
		<-v.reviews
		if req := <-v.reviews; !strings.Contains(req.Prompt, "Be brief") || !strings.Contains(req.Prompt, wish) {
			t.Error("the second review lacks a request")
		}
	})
	t.Run("cap reached", func(t *testing.T) {
		v := newReviewed(t, menuFlow, none)
		v.begin(false, 4)
		v.wait(Waiting)
		v.must(v.e.Revise("r", "approve", wish))
		v.wait(Waiting)
		v.must(v.e.Approve("r", "approve", "", nil))
		if r := v.wait(Succeeded); r.Review != nil {
			t.Errorf("review = %+v", r.Review)
		}
		if err := v.e.Review("r"); err == nil || !strings.Contains(err.Error(), "spending cap") {
			t.Errorf("error = %v", err)
		}
		v.must(v.e.SetBudget("r", 5))
		v.must(v.e.Review("r"))
		v.review(Succeeded)
	})
	t.Run("workflow gone", func(t *testing.T) {
		v := newReviewed(t, menuFlow, none)
		v.e.opt.Workflow = func(string) (string, string, error) { return "", "", errors.New("It is gone") }
		v.finish()
		if v.run().Review != nil {
			t.Error("reviewed without a workflow")
		}
		if err := v.e.Review("r"); err == nil || err.Error() != "It is gone" {
			t.Errorf("error = %v", err)
		}
	})
}

// The run page reads the suggestions as a list, so null breaks it.
func TestReviewThatFindsNothingHasAnEmptyList(t *testing.T) {
	v := newReviewed(t, menuFlow, func(context.Context, int) (string, error) { return reply(), nil })
	v.finish()
	if v.review(Succeeded).Suggestions == nil {
		t.Error("suggestions are null")
	}
	v.e.Close()
	// Runs were once saved with null.
	path := filepath.Join(v.dir, "r", "run.json")
	v.write(path, strings.Replace(v.read(path), `"suggestions": []`, `"suggestions": null`, 1))
	if !strings.Contains(v.read(path), `"suggestions": null`) {
		t.Fatal("the saved run has no null to read")
	}
	v.openReviewed()
	if v.run().Review.Suggestions == nil {
		t.Error("suggestions are null after a restart")
	}
}

func TestReviewFailureAndRestart(t *testing.T) {
	v := newReviewed(t, menuFlow, func(ctx context.Context, n int) (string, error) {
		switch n {
		case 1:
			return "", errors.New("lost the connection")
		case 2:
			<-ctx.Done()
			return "", context.Cause(ctx)
		}
		return reply(), nil
	})
	v.finish()
	if rev := v.review(Failed); rev.Error != "Lost the connection" || v.run().Status != Succeeded {
		t.Errorf("review = %+v", rev)
	}
	<-v.reviews
	v.must(v.e.Review("r"))
	<-v.reviews
	if err := v.e.Review("r"); err == nil {
		t.Error("two reviews at once")
	}
	saved := v.read(filepath.Join(v.dir, "r", "run.json")) // as a crash would leave it
	v.e.Close()
	if !strings.Contains(v.read(filepath.Join(v.dir, "r", "run.json")), reviewInterrupted) {
		t.Error("closing did not record the interruption")
	}
	v.write(filepath.Join(v.dir, "r", "run.json"), saved)
	v.openReviewed()
	if rev := v.run().Review; rev.Status != Failed || rev.Error != reviewInterrupted {
		t.Errorf("review after a crash = %+v", rev)
	}
	v.must(v.e.Review("r"))
	v.review(Succeeded)
}

func TestDeletingARunStopsItsReview(t *testing.T) {
	stopped := make(chan struct{})
	v := newReviewed(t, menuFlow, func(ctx context.Context, _ int) (string, error) {
		<-ctx.Done()
		close(stopped)
		return "", context.Cause(ctx)
	})
	v.finish()
	<-v.reviews
	v.must(v.e.Delete("r"))
	<-stopped
	v.e.Close()
	if _, err := os.Stat(filepath.Join(v.dir, "r")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the run came back: %v", err)
	}
}

func TestRequestsLeaveOutYoloAndChecks(t *testing.T) {
	asked := false
	f := capped(t, 0, true, `
steps:
  - {id: write, type: agent, prompt: Write}
  - {id: test, type: shell, run: 'test -e ok || { touch ok; exit 1; }', on_fail: {retry: write}}
  - {id: approve, type: handoff, message: Read it, revise: write}
`, func(_ context.Context, _ int, req harness.Request) (string, error) {
		if !strings.Contains(req.Prompt, "independently deciding") {
			return "done", nil
		}
		if !asked {
			asked = true
			return `{"action":"revise","comment":"Make it longer"}`, nil
		}
		return `{"action":"approve","comment":"Fine"}`, nil
	})
	r := f.wait(Succeeded)
	var reasons []string
	for _, a := range r.Steps["write"].Attempts {
		reasons = append(reasons, a.Reason)
	}
	if !slices.Contains(reasons, ReasonCheck) || !slices.Contains(reasons, ReasonFeedback) {
		t.Fatalf("reasons = %v", reasons)
	}
	if got, latest := r.requests(); len(got) != 0 || latest != nil {
		t.Errorf("requests = %+v", got)
	}
}

func TestRequestsAreCountedOnce(t *testing.T) {
	f := capped(t, 1, false, `
steps:
  - {id: write, type: agent, prompt: Write}
  - {id: approve, type: handoff, message: Read it, revise: write}
`, echo)
	f.wait(Waiting)
	f.must(f.e.Revise("r", "approve", "Shorter"))
	f.wait(Failed) // the cap stops it before the agent is told
	r := f.run()
	if asked, latest := r.requests(); len(asked) != 1 || latest != nil {
		t.Errorf("requests = %+v, latest = %+v", asked, latest)
	}
	f.must(f.e.SetBudget("r", 10))
	f.must(f.e.Rerun("r", "write", true, "And in blue"))
	f.wait(Waiting)
	f.must(f.e.Approve("r", "approve", "", nil))
	r = f.wait(Succeeded)
	asked, latest := r.requests()
	if len(asked) != 2 || asked[0].Text != "Shorter" || asked[1].Text != "And in blue" || latest == nil || latest.Output != "output 2" {
		t.Errorf("requests = %+v, latest = %+v", asked, latest)
	}
}

// A run in which several agents were given different files.
func TestReviewAgentAndItsFiles(t *testing.T) {
	at := time.Now()
	attempt := func(harness, model, reason, message string, files ...string) Attempt {
		at = at.Add(time.Second)
		a := Attempt{Harness: harness, Model: model, Reason: reason, Message: message, Output: "done", StartedAt: at, Context: &ContextManifest{}}
		for _, f := range files {
			a.Context.Sources = append(a.Context.Sources, makeContextSource("reference", f, "text"))
		}
		return a
	}
	w := parse(t, `
context: [/c/all.md]
steps:
  - {id: a, type: agent, prompt: A}
  - {id: b, type: agent, prompt: B, context: [/c/b.md, /c/secret.md], do_not_load: [/c/secret.md]}
  - {id: c, type: agent, prompt: C}
  - {id: ok, type: handoff, message: Read it, revise: a}
`)
	secret := attempt("pi", "m1", ReasonStart, "", "/c/b.md", "/c/secret.md")
	secret.Context.DoNotLoad = []string{"/c/secret.md"}
	unsent := attempt("pi", "m1", ReasonStart, "", "/c/unsent.md")
	unsent.Output = ""
	r := &Run{Workflow: w, Context: []workflow.ContextFile{{Path: "/c/all.md"}}, Steps: map[string]*Step{
		"a": {Attempts: []Attempt{
			attempt("claude", "opus", ReasonStart, "", "/c/all.md"),
			attempt("claude", "opus", ReasonFeedback, "Shorter"),
			attempt("pi", "m1", ReasonFeedback, "In blue", "/c/a.md"),
		}},
		"b":  {Attempts: []Attempt{secret, unsent}},
		"c":  {Attempts: []Attempt{attempt("pi", "m2", ReasonStart, "", "/c/m2.md"), attempt("claude", "haiku", ReasonStart, "", "/c/c.md")}},
		"ok": {Attempts: []Attempt{{Reason: "revised", Message: "Shorter", StartedAt: at}}},
	}}
	asked, latest := r.requests()
	if len(asked) != 2 || latest != &r.Steps["a"].Attempts[2] {
		t.Fatalf("requests = %+v, latest = %+v", asked, latest)
	}
	for _, tc := range []struct {
		harness, model string
		want           []string
	}{
		{"pi", "m1", []string{"/c/a.md", "/c/b.md"}},
		{"pi", "m2", []string{"/c/m2.md"}},
		{"claude", "opus", []string{"/c/all.md", "/c/c.md"}},
		{"codex", "", nil},
	} {
		if got := r.contextSeenBy(tc.harness, tc.model); !slices.Equal(got, tc.want) {
			t.Errorf("%s %s saw %v, want %v", tc.harness, tc.model, got, tc.want)
		}
	}
	// Attempts from before the context record are judged by the workflow.
	for _, s := range r.Steps {
		for i := range s.Attempts {
			s.Attempts[i].Context = nil
		}
	}
	if got := r.contextSeenBy("pi", "m1"); !slices.Equal(got, []string{"/c/all.md", "/c/b.md"}) {
		t.Errorf("old attempts saw %v", got)
	}
}
