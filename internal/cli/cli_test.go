package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type call struct{ Method, Path, Body string }

// fakeServer answers like the Workstream API and records what it was asked.
type fakeServer struct {
	*httptest.Server
	calls []call
}

const runList = `[
 {"id":"20261220-100000-aaaaaa","title":"Waiting run","status":"waiting","steps":[
   {"id":"make","status":"succeeded"},{"id":"review","status":"waiting"}]},
 {"id":"20261220-110000-bbbbbb","title":"Busy run","status":"running","steps":[{"id":"make","status":"running"}]},
 {"id":"20261220-120000-aaaabb","title":"Done run","status":"succeeded","steps":[{"id":"make","status":"succeeded"}]}
]
`

func newFake(t *testing.T, routes map[string]string) *fakeServer {
	t.Helper()
	f := &fakeServer{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := new(bytes.Buffer)
		body.ReadFrom(r.Body)
		f.calls = append(f.calls, call{r.Method, r.URL.Path, strings.TrimSpace(body.String())})
		reply, ok := routes[r.Method+" "+r.URL.Path]
		if !ok {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		if strings.HasPrefix(reply, "400 ") {
			w.WriteHeader(http.StatusBadRequest)
			reply = strings.TrimPrefix(reply, "400 ")
		}
		w.Write([]byte(reply))
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeServer) run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := Run(args, &out, f.URL)
	return out.String(), err
}

func (f *fakeServer) posted() []call {
	var posts []call
	for _, c := range f.calls {
		if c.Method != http.MethodGet {
			posts = append(posts, c)
		}
	}
	return posts
}

func TestRunsNeedsYouListsWaitingRunsWithTheStep(t *testing.T) {
	f := newFake(t, map[string]string{"GET /api/runs": runList})
	out, err := f.run(t, "runs", "--needs-you")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "20261220-100000-aaaaaa") || !strings.Contains(out, "review") {
		t.Errorf("missing the waiting run and step: %q", out)
	}
	if strings.Contains(out, "bbbbbb") || strings.Contains(out, "aaaabb") {
		t.Errorf("listed a run that is not waiting: %q", out)
	}
}

func TestRunsListsEveryRunWithItsStatus(t *testing.T) {
	f := newFake(t, map[string]string{"GET /api/runs": runList})
	out, err := f.run(t, "runs")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Waiting run", "waiting", "Busy run", "running", "Done run", "succeeded"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %q", want, out)
		}
	}
}

func TestRunsJSONIsTheServersOwnJSON(t *testing.T) {
	f := newFake(t, map[string]string{"GET /api/runs": runList})
	out, err := f.run(t, "runs", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if out != runList {
		t.Errorf("got %q, want the server's body unchanged", out)
	}
	out, err = f.run(t, "runs", "--json", "--needs-you")
	if err != nil {
		t.Fatal(err)
	}
	var runs []struct{ ID string }
	if err := json.Unmarshal([]byte(out), &runs); err != nil {
		t.Fatalf("not JSON: %v: %q", err, out)
	}
	if len(runs) != 1 || runs[0].ID != "20261220-100000-aaaaaa" {
		t.Errorf("got %+v, want only the waiting run", runs)
	}
	if !strings.Contains(out, `"title":"Waiting run"`) {
		t.Errorf("the run was not passed through whole: %q", out)
	}
}

func TestStartPostsTheWorkflowRepoAndInputs(t *testing.T) {
	f := newFake(t, map[string]string{"POST /api/runs": `{"id":"new-run"}`})
	// Flags come after the positional argument, as the usage line writes them.
	out, err := f.run(t, "start", "src/t", "--repo", ".", "--harness", "pi", "--input", "a=b=c", "--input", "x=y")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out) != "new-run" {
		t.Errorf("printed %q, want the new run's id", out)
	}
	abs, _ := filepath.Abs(".")
	var got, want any
	json.Unmarshal([]byte(f.calls[0].Body), &got)
	json.Unmarshal([]byte(`{"source":"src","name":"t","repo":`+quote(abs)+`,"harness":"pi","inputs":{"a":"b=c","x":"y"}}`), &want)
	if !jsonEqual(got, want) {
		t.Errorf("posted %s", f.calls[0].Body)
	}
}

func TestStartWithoutOptionsSendsOnlyTheWorkflow(t *testing.T) {
	f := newFake(t, map[string]string{"POST /api/runs": `{"id":"new-run"}`})
	if _, err := f.run(t, "start", "src/t"); err != nil {
		t.Fatal(err)
	}
	if got := f.calls[0].Body; got != `{"source":"src","name":"t"}` {
		t.Errorf("posted %s", got)
	}
}

func TestStartRejectsBadArguments(t *testing.T) {
	f := newFake(t, nil)
	for _, args := range [][]string{
		{"start"},
		{"start", "no-slash"},
		{"start", "src/t", "--input", "novalue"},
		{"start", "src/t", "--nonsense"},
		{"start", "src/t", "extra"},
	} {
		_, err := f.run(t, args...)
		var u UsageError
		if !errors.As(err, &u) {
			t.Errorf("%v: got %v, want a usage error", args, err)
		}
	}
	if len(f.calls) != 0 {
		t.Errorf("the server was called: %v", f.calls)
	}
}

func TestMessagesAreSentToTheStep(t *testing.T) {
	f := newFake(t, map[string]string{
		"GET /api/runs":                                              runList,
		"GET /api/runs/20261220-100000-aaaaaa":                       runDetail,
		"POST /api/runs/20261220-100000-aaaaaa/steps/ask/answer":     `{}`,
		"POST /api/runs/20261220-100000-aaaaaa/steps/review/revise":  `{}`,
		"POST /api/runs/20261220-100000-aaaaaa/steps/review/approve": `{}`,
	})
	if _, err := f.run(t, "answer", "20261220-100000-aaaaaa", "ask", "hello there"); err != nil {
		t.Fatal(err)
	}
	// A message may arrive as several arguments, and may start with a dash.
	if _, err := f.run(t, "revise", "20261220-100000-aaaaaa", "review", "make", "it", "-shorter"); err != nil {
		t.Fatal(err)
	}
	// The page sends this when you approve without a note.
	if _, err := f.run(t, "approve", "20261220-100000-aaaaaa", "review"); err != nil {
		t.Fatal(err)
	}
	want := []call{
		{"POST", "/api/runs/20261220-100000-aaaaaa/steps/ask/answer", `{"text":"hello there"}`},
		{"POST", "/api/runs/20261220-100000-aaaaaa/steps/review/revise", `{"text":"make it -shorter"}`},
		{"POST", "/api/runs/20261220-100000-aaaaaa/steps/review/approve", `{"text":"","fields":{}}`},
	}
	got := f.posted()
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("call %d: got %v, want %v", i, got[i], want[i])
		}
	}
}

func TestApproveSendsTheNote(t *testing.T) {
	f := newFake(t, map[string]string{
		"GET /api/runs":                                              runList,
		"GET /api/runs/20261220-100000-aaaaaa":                       runDetail,
		"POST /api/runs/20261220-100000-aaaaaa/steps/review/approve": `{}`,
	})
	if _, err := f.run(t, "approve", "aaaaaa", "review", "looks", "good"); err != nil {
		t.Fatal(err)
	}
	if got := f.posted()[0].Body; got != `{"text":"looks good","fields":{}}` {
		t.Errorf("posted %s", got)
	}
}

// The server fills in a form's defaults, so approving here would agree to
// values nobody saw.
func TestAFormHandoffIsApprovedOnThePage(t *testing.T) {
	const id = "20261220-100000-aaaaaa"
	f := newFake(t, map[string]string{
		"GET /api/runs": runList,
		"GET /api/runs/" + id: `{"id":"` + id + `","title":"T","status":"waiting",
			"workflow":{"steps":[{"id":"review","type":"handoff","revise":"make","message":"Deliver it?","fields":[{"id":"how","label":"How","type":"string","default":"push"}]}]},
			"steps":{"review":{"status":"waiting","attempts":[]}}}`,
		"POST /api/runs/" + id + "/steps/review/approve": `{}`,
		"POST /api/runs/" + id + "/steps/review/revise":  `{}`,
	})
	want := "This handoff has a form. Approve it on the page: " + f.URL + "/runs/" + id
	if _, err := f.run(t, "approve", "aaaaaa", "review", "fine"); err == nil || err.Error() != want {
		t.Errorf("approve: got %v, want %q", err, want)
	}
	if got := f.posted(); len(got) != 0 {
		t.Errorf("something was sent: %v", got)
	}
	out, err := f.run(t, "show", "aaaaaa")
	if err != nil || !strings.Contains(out, "Deliver it?") || !strings.Contains(out, "    "+want+"\n") {
		t.Errorf("show: %v\n%s", err, out)
	}
	if _, err := f.run(t, "revise", "aaaaaa", "review", "shorter"); err != nil || len(f.posted()) != 1 {
		t.Errorf("revise should still work: %v, %v", err, f.posted())
	}
}

func TestReviseAndAnswerNeedAMessageAndDoNotCallTheServer(t *testing.T) {
	f := newFake(t, map[string]string{"GET /api/runs": runList})
	for _, args := range [][]string{
		{"revise", "aaaaaa", "review"},
		{"answer", "aaaaaa", "review"},
		{"answer", "aaaaaa", "review", "  "},
		{"approve", "aaaaaa"},
		{"cancel"},
	} {
		_, err := f.run(t, args...)
		var u UsageError
		if !errors.As(err, &u) {
			t.Errorf("%v: got %v, want a usage error", args, err)
		}
	}
	if len(f.calls) != 0 {
		t.Errorf("the server was called: %v", f.calls)
	}
}

func TestCancelPostsToTheRun(t *testing.T) {
	f := newFake(t, map[string]string{
		"GET /api/runs": runList,
		"POST /api/runs/20261220-110000-bbbbbb/cancel": `{}`,
	})
	if _, err := f.run(t, "cancel", "bbbbbb"); err != nil {
		t.Fatal(err)
	}
	if got := f.posted(); len(got) != 1 || got[0].Path != "/api/runs/20261220-110000-bbbbbb/cancel" {
		t.Errorf("got %v", got)
	}
}

const runDetail = `{
 "id":"20261220-100000-aaaaaa","title":"Waiting run","status":"waiting",
 "inputs":{"topic":"cats"},
 "workspace":{"path":"/work"},
 "workflow":{"name":"T","steps":[
   {"id":"make","type":"shell","name":"Make"},
   {"id":"ask","type":"agent","name":"Ask"},
   {"id":"review","type":"handoff","name":"Review","message":"Check the notes on {{inputs.topic}}\u001b]52;c;x\u0007 please"},
   {"id":"later","type":"shell","name":"Later"}]},
 "steps":{
   "make":{"status":"succeeded","attempts":[]},
   "ask":{"status":"waiting","question":"Which colour?\u001b[31m","attempts":[{}]},
   "review":{"status":"waiting","attempts":[]},
   "later":{"status":"pending","attempts":[]}}
}
`

func TestShowListsStepsAndWhatIsWaiting(t *testing.T) {
	f := newFake(t, map[string]string{
		"GET /api/runs":                        runList,
		"GET /api/runs/20261220-100000-aaaaaa": runDetail,
	})
	out, err := f.run(t, "show", "aaaaaa")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"make", "succeeded", "later", "pending",
		"Which colour?", "Check the notes on cats", "please",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	if strings.ContainsAny(out, "\x1b\x07") {
		t.Errorf("control characters reached the terminal: %q", out)
	}
}

func TestShowJSONIsTheServersOwnJSON(t *testing.T) {
	f := newFake(t, map[string]string{
		"GET /api/runs":                        runList,
		"GET /api/runs/20261220-100000-aaaaaa": runDetail,
	})
	out, err := f.run(t, "show", "--json", "aaaaaa")
	if err != nil {
		t.Fatal(err)
	}
	if out != runDetail {
		t.Errorf("got %q", out)
	}
}

func TestShowReportsAFailedStep(t *testing.T) {
	detail := `{"id":"r1","title":"T","status":"failed","workflow":{"steps":[{"id":"build","type":"shell","name":"Build"}]},
	 "steps":{"build":{"status":"failed","error":"exit status 2","attempts":[{}]}}}`
	f := newFake(t, map[string]string{
		"GET /api/runs":    `[{"id":"r1","title":"T","status":"failed","steps":[]}]`,
		"GET /api/runs/r1": detail,
	})
	out, err := f.run(t, "show", "r1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "failed") || !strings.Contains(out, "exit status 2") {
		t.Errorf("got %q", out)
	}
}

func TestRunsStripsControlCharactersButJSONDoesNot(t *testing.T) {
	list := `[{"id":"r1","title":"Evil\u001b]52;c;eA==\u0007 title","status":"running","steps":[]}]`
	f := newFake(t, map[string]string{"GET /api/runs": list})
	out, err := f.run(t, "runs")
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(out, "\x1b\x07") || !strings.Contains(out, "Evil") {
		t.Errorf("got %q", out)
	}
	out, _ = f.run(t, "runs", "--json")
	if out != list {
		t.Errorf("JSON was altered: %q", out)
	}
}

func TestRunIDMatchesAPrefixOrSuffix(t *testing.T) {
	f := newFake(t, map[string]string{"GET /api/runs": runList, "GET /api/runs/20261220-110000-bbbbbb": `{"id":"x"}`})
	for _, ref := range []string{"20261220-110", "bbbbbb", "20261220-110000-bbbbbb"} {
		if _, err := f.run(t, "show", "--json", ref); err != nil {
			t.Errorf("%s: %v", ref, err)
		}
	}
}

func TestRunIDErrors(t *testing.T) {
	f := newFake(t, map[string]string{"GET /api/runs": runList})
	_, err := f.run(t, "show", "20261220-1")
	if err == nil || !strings.Contains(err.Error(), "20261220-100000-aaaaaa") || !strings.Contains(err.Error(), "20261220-120000-aaaabb") {
		t.Errorf("an ambiguous id should list the matches: %v", err)
	}
	if err != nil && strings.Contains(err.Error(), "\n") {
		t.Errorf("errors are one line: %q", err)
	}
	_, err = f.run(t, "show", "zzz")
	if err == nil || !strings.Contains(err.Error(), "zzz") {
		t.Errorf("an unknown id should say so: %v", err)
	}
	var u UsageError
	if errors.As(err, &u) {
		t.Errorf("an unknown run is not a usage error")
	}
}

func TestServerErrorBecomesTheError(t *testing.T) {
	f := newFake(t, map[string]string{"POST /api/runs": `400 {"error":"Choose a repo to work in"}`})
	_, err := f.run(t, "start", "src/t")
	if err == nil || err.Error() != "Choose a repo to work in" {
		t.Errorf("got %v", err)
	}
}

func TestAServerErrorIsStrippedOfControlCharacters(t *testing.T) {
	f := newFake(t, map[string]string{"POST /api/runs": "400 {\"error\":\"bad\\u001b[2Jthing\"}"})
	_, err := f.run(t, "start", "src/t")
	if err == nil || err.Error() != "bad[2Jthing" {
		t.Errorf("got %q", err)
	}
}

func TestANonJSONReplyStillMakesAnError(t *testing.T) {
	f := newFake(t, nil) // every route answers 404 "not found" in plain text
	_, err := f.run(t, "runs")
	if err == nil || !strings.Contains(err.Error(), "404") || !strings.Contains(err.Error(), "not found") {
		t.Errorf("got %v", err)
	}
}

func TestNothingListening(t *testing.T) {
	f := newFake(t, nil)
	base := f.URL
	f.Close()
	var out bytes.Buffer
	err := Run([]string{"runs"}, &out, base)
	if err == nil || !strings.Contains(err.Error(), "Workstream is not running at "+base) {
		t.Errorf("got %v", err)
	}
}

func TestUnknownCommandIsUsage(t *testing.T) {
	var u UsageError
	if err := Run([]string{"frobnicate"}, os.Stderr, "http://127.0.0.1:1"); !errors.As(err, &u) {
		t.Errorf("got %v", err)
	}
}

func quote(s string) string { b, _ := json.Marshal(s); return string(b) }

func jsonEqual(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}
