package main

import (
	"flag"
	"strings"
	"testing"
)

func TestStartFlags(t *testing.T) {
	for _, tt := range []struct {
		args        []string
		port        int
		noOpen, lan bool
	}{
		{nil, 4400, false, false},
		{[]string{"--lan", "--no-open", "--port", "4410"}, 4410, true, true},
	} {
		f := flag.NewFlagSet("workstream", flag.ContinueOnError)
		port, noOpen, lan := startFlags(f)
		if err := f.Parse(tt.args); err != nil {
			t.Fatal(err)
		}
		if *port != tt.port || *noOpen != tt.noOpen || *lan != tt.lan {
			t.Errorf("%v: got port=%d no-open=%t lan=%t", tt.args, *port, *noOpen, *lan)
		}
	}
}

func TestNetworkPassword(t *testing.T) {
	if got, err := networkPassword("fixed password"); err != nil || got != "fixed password" {
		t.Fatalf("configured password = %q, %v", got, err)
	}
	first, err := networkPassword("")
	if err != nil {
		t.Fatal(err)
	}
	second, err := networkPassword("")
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 32 || len(second) != 32 || first == second {
		t.Error("expected a fresh generated password each time")
	}
}

func TestUsageDocumentsLAN(t *testing.T) {
	for _, want := range []string{"[--lan]", "local network", "network you trust"} {
		if !strings.Contains(usage, want) {
			t.Errorf("usage does not mention %q", want)
		}
	}
}
