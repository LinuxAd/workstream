package server

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestTerminalLaunchersDoNotOverwriteEachOther(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "work folder's name")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	values := []string{"one's spaced argument", "$HOME; second"}
	paths := make([]string, 0, len(values))
	for _, value := range values {
		path, err := terminalScript(home, dir, []string{"/usr/bin/printf", "%s", value})
		if err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o700 {
			t.Fatalf("launcher mode: %v", info.Mode())
		}
		paths = append(paths, path)
	}
	if paths[0] == paths[1] {
		t.Fatal("launchers share a file")
	}
	for i, path := range paths {
		out, err := exec.Command("/bin/bash", path).CombinedOutput()
		if err != nil || string(out) != values[i] {
			t.Fatalf("launcher %d: %q, %v", i, out, err)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("launcher not removed: %v", err)
		}
	}
}
