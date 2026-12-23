package workflow

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseContract(t *testing.T) {
	src := `# 02_script - turn research into a script

One job: write the script from the research output.

## Inputs
- Working (this run): ` + "`../01_research/output/research.md`" + `
- Reference (every run): ` + "`../../_shared/voice.md`" + ` and ` + "`references/structure.md`" + `
* Docs: ` + "`https://example.com/spec`" + `, ` + "`#section`" + `, ` + "`{placeholder}`" + `
- Duplicate: ` + "`references/structure.md`" + `

Do NOT load: other stages' references, earlier runs, the whole ` + "`_shared/`" + ` folder.

## Process
1. Draft using ` + "`ignored_in_process.md`" + `.
- Bullet outside inputs: ` + "`also_ignored.md`" + `

## Outputs
- ` + "`script_draft.md`" + `
`
	c := ParseContract("stages/02_script/CONTEXT.md", src)
	if c.Path != "stages/02_script/CONTEXT.md" {
		t.Fatalf("path = %q", c.Path)
	}
	if c.Text != src {
		t.Fatalf("text mismatch")
	}
	wantInputs := []string{
		"../01_research/output/research.md",
		"../../_shared/voice.md",
		"references/structure.md",
	}
	if !reflect.DeepEqual(c.Inputs, wantInputs) {
		t.Errorf("Inputs = %v, want %v", c.Inputs, wantInputs)
	}
	wantDoNotLoad := []string{
		"other stages' references",
		"earlier runs",
		"the whole `_shared/` folder",
	}
	if !reflect.DeepEqual(c.DoNotLoad, wantDoNotLoad) {
		t.Errorf("DoNotLoad = %v, want %v", c.DoNotLoad, wantDoNotLoad)
	}
}

func TestParseContractCaseInsensitiveDoNotLoadAndDedup(t *testing.T) {
	src := `do not load: a.md, b.md
DO NOT LOAD: b.md, c.md.`
	c := ParseContract("CONTEXT.md", src)
	want := []string{"a.md", "b.md", "c.md"}
	if !reflect.DeepEqual(c.DoNotLoad, want) {
		t.Errorf("DoNotLoad = %v, want %v", c.DoNotLoad, want)
	}
}

func TestResolveContractInput(t *testing.T) {
	cases := []struct {
		contract string
		input    string
		want     string
		ok       bool
	}{
		{"stages/02_script/CONTEXT.md", "../01_research/output/research.md", "stages/01_research/output/research.md", true},
		{"stages/02_script/CONTEXT.md", "../../_shared/voice.md", "_shared/voice.md", true},
		{"stages/02_script/CONTEXT.md", "references/structure.md", "stages/02_script/references/structure.md", true},
		{"CONTEXT.md", "notes.md", "notes.md", true},
		{"stages/02_script/CONTEXT.md", "../../../etc/passwd", "", false},
		{"stages/02_script/CONTEXT.md", "/etc/passwd", "", false},
		{"stages/02_script/CONTEXT.md", "~/secret.md", "", false},
		{"stages/02_script/CONTEXT.md", "../../.git/config", "", false},
		{"stages/02_script/CONTEXT.md", "https://example.com/a.md", "", false},
		{"stages/02_script/CONTEXT.md", "#anchor", "", false},
		{"stages/02_script/CONTEXT.md", "{topic}.md", "", false},
		{"stages/02_script/CONTEXT.md", "", "", false},
	}
	for _, tc := range cases {
		got, ok := ResolveContractInput(tc.contract, tc.input)
		if ok != tc.ok || got != tc.want {
			t.Errorf("ResolveContractInput(%q, %q) = (%q, %v), want (%q, %v)", tc.contract, tc.input, got, ok, tc.want, tc.ok)
		}
	}
}

func TestParseCheckFile(t *testing.T) {
	cases := []struct {
		name       string
		text       string
		wantPass   bool
		wantReason string
		wantErr    string
	}{
		{"pass", "pass\n", true, "", ""},
		{"pass uppercase and blank lines", "\n  \nPASS\nadditional notes\n", true, "", ""},
		{"fail bare", "fail\n", false, "", ""},
		{"fail with reason", "\n  Fail: fix intro  \nmore detail", false, "fix intro", ""},
		{"empty", "\n  \t \n", false, "", "empty"},
		{"malformed", "looks good to me\n", false, "", "malformed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pass, reason, err := ParseCheckFile(tc.text)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want substring %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if pass != tc.wantPass || reason != tc.wantReason {
				t.Errorf("got (%v, %q), want (%v, %q)", pass, reason, tc.wantPass, tc.wantReason)
			}
		})
	}
}
