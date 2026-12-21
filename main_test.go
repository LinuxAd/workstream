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

func TestUsageDocumentsLAN(t *testing.T) {
	for _, want := range []string{"[--lan]", "local network", "network you trust"} {
		if !strings.Contains(usage, want) {
			t.Errorf("usage does not mention %q", want)
		}
	}
}
