package main

import (
	"strings"
	"testing"
)

func TestUsageDocumentsLAN(t *testing.T) {
	for _, want := range []string{"[--lan]", "local network", "network you trust"} {
		if !strings.Contains(usage, want) {
			t.Errorf("usage does not mention %q", want)
		}
	}
}
