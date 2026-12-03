package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWorkDirOverrideAndSessionIsolation(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	path := filepath.Join(root, "process-compose.yml")
	if err := os.WriteFile(path, []byte("processes:\n  web:\n    command: echo hi\n    working_dir: /old/path\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	firstDir := filepath.Join(root, "first")
	secondDir := filepath.Join(root, "second")
	for _, dir := range []string{firstDir, secondDir} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	first, err := LoadWithWorkDir(path, firstDir)
	if err != nil {
		t.Fatal(err)
	}
	second, err := LoadWithWorkDir(path, secondDir)
	if err != nil {
		t.Fatal(err)
	}
	if got := first.Processes["web"].WorkingDir; got != firstDir {
		t.Fatalf("working directory = %q", got)
	}
	if first.Name == second.Name {
		t.Fatal("worktrees share a session")
	}
	if err := saveSession(processSession{Name: first.Name, Config: first.Path, WorkDir: first.WorkDir, Derived: true, Runs: map[string]Window{}, Queue: []string{"web"}}); err != nil {
		t.Fatal(err)
	}
	if err := NewSession(second).Adopt(); err != nil {
		t.Fatal(err)
	}
	if NewSession(second).Exists() {
		t.Fatal("adopted a different worktree's session")
	}
	if _, err := LoadWithWorkDir(path, filepath.Join(root, "missing")); err == nil {
		t.Fatal("missing working directory accepted")
	}
}

func TestWorkDirExternalDetectionUsesCommandLine(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg := &Config{WorkDir: t.TempDir(), Processes: map[string]*Proc{"worker": {Command: "worker --serve"}}}
	table := Table{Procs: map[int]PS{42: {PID: 42, Args: "worker --serve"}, 43: {PID: 43, Args: "other"}}}
	wins := map[string]Window{}
	(&Session{cfg: cfg}).external(table, wins)
	if w := wins["worker"]; w.PID != 42 || !w.External {
		t.Fatalf("matched window = %+v, want external PID 42", w)
	}
}
