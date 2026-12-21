package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRexViews(t *testing.T) {
	dir := t.TempDir()
	stub := `#!/bin/sh
case "$1 $2 $3" in
 "split -b block:caller") test "$4 $5 $6" = "--split right --focus=false" || exit 2 ;;
 "split -b block:output") test "$4 $5 $6" = "--split below --focus=false" || exit 2 ;;
 "run -s block:caller") test "$4" = "--label" && test "$5" = "api output" || exit 2 ;;
 "new --window api output") echo '{"initial_windows":[{"block_ids":["block:new"]}]}'; exit ;;
 "block inspect block:output") exit 0 ;;
 "block close block:output") touch "$REX_TEST_CLOSED"; exit ;;
 *) exit 1 ;;
esac
echo '{"block_ids":["block:output"]}'
`
	if err := os.WriteFile(filepath.Join(dir, "rex"), []byte(stub), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("PCX_MULTIPLEXER", "")
	t.Setenv("HERDR_ENV", "")
	t.Setenv("TMUX", "")
	t.Setenv("REX_BLOCK", "block:caller")
	closed := filepath.Join(dir, "closed")
	t.Setenv("REX_TEST_CLOSED", closed)
	s := NewSession(&Config{Name: "rex-test", Dir: dir})
	if err := saveSession(processSession{Name: s.cfg.Name, Runs: map[string]Window{"api": {LogPath: filepath.Join(dir, "api.log")}}}); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{OpenPane, OpenTab, OpenWorkspace} {
		want := "block:output"
		if mode == OpenWorkspace {
			want = "block:new"
		}
		if cmd, err := s.Open("api", mode); err != nil || cmd != nil || s.lastOutput != want {
			t.Fatalf("%s: %v %v %q", mode, cmd, err, s.lastOutput)
		}
	}
	if id, err := s.splitCommand("block:output", "down", "echo test"); err != nil || !s.paneExists(id) {
		t.Fatalf("split: %q %v", id, err)
	}
	s.closePane("block:output")
	if _, err := os.Stat(closed); err != nil {
		t.Fatal(err)
	}
}
