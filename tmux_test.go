package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTmuxViews(t *testing.T) {
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	stub := `#!/bin/sh
printf '%s\n' "$*" >> "$TMUX_TEST_CALLS"
case "$1" in
  split-window|new-window|display-message) printf '%%7\n' ;;
  new-session) printf 'session1\t%%8\n' ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte(stub), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("TMUX_TEST_CALLS", calls)
	pane, err := tmuxSplit("%1", "right", "/tmp/test dir", "echo hello")
	if err != nil || pane != "%7" {
		t.Fatalf("split: %q %v", pane, err)
	}
	if !tmuxPaneExists(pane) {
		t.Fatal("pane not found")
	}
	cmd, pane, err := tmuxOpen("%1", OpenTab, "api", "/tmp", "echo hello")
	if err != nil || cmd != nil || pane != "%7" {
		t.Fatalf("tab: %v %q %v", cmd, pane, err)
	}
	cmd, pane, err = tmuxOpen("%1", OpenWorkspace, "api", "/tmp", "echo hello")
	if err != nil || cmd != nil || pane != "%8" {
		t.Fatalf("workspace: %v %q %v", cmd, pane, err)
	}
	cmd, pane, err = tmuxOpen("", OpenPane, "api", "/tmp", "echo hello")
	if err != nil || cmd == nil || pane != "%8" || strings.Join(cmd.Args[1:], " ") != "attach-session -t session1" {
		t.Fatalf("attach: %v %q %v", cmd, pane, err)
	}
	body, err := os.ReadFile(calls)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"split-window -d -P -F #{pane_id} -h -t %1", "select-window -t %7", "switch-client -t session1"} {
		if !strings.Contains(string(body), want) {
			t.Errorf("missing %q in %s", want, body)
		}
	}
}
