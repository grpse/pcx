package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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

func TestWorkDirExternalDetection(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("process cwd inspection unsupported")
	}
	if runtime.GOOS == "darwin" {
		if _, err := exec.LookPath("lsof"); err != nil {
			t.Skip("lsof not available")
		}
	}
	firstDir, secondDir := t.TempDir(), t.TempDir()
	start := func(dir string) *exec.Cmd {
		cmd := exec.Command("sleep", "60")
		cmd.Dir = dir
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
		return cmd
	}
	nested := filepath.Join(secondDir, "package")
	if err := os.Mkdir(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	first, second := start(firstDir), start(nested)
	table := Table{Procs: map[int]PS{
		first.Process.Pid:  {PID: first.Process.Pid, Args: "sleep 60"},
		second.Process.Pid: {PID: second.Process.Pid, Args: "sleep 60"},
	}}
	cfg := &Config{WorkDir: secondDir, Processes: map[string]*Proc{"worker": {Command: "sleep 60"}}}
	wins := map[string]Window{}
	(&Session{cfg: cfg}).external(table, wins)
	if wins["worker"].PID != second.Process.Pid {
		t.Fatalf("matched PID %d, want %d", wins["worker"].PID, second.Process.Pid)
	}
	sibling := secondDir + "-sibling"
	if err := os.Mkdir(sibling, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(sibling) })
	third := start(sibling)
	table.Procs = map[int]PS{third.Process.Pid: {PID: third.Process.Pid, Args: "sleep 60"}}
	wins = map[string]Window{}
	(&Session{cfg: cfg}).external(table, wins)
	if _, ok := wins["worker"]; ok {
		t.Fatal("matched a sibling sharing the worktree prefix")
	}
	cfg.WorkDir = t.TempDir()
	wins = map[string]Window{}
	(&Session{cfg: cfg}).external(table, wins)
	if _, ok := wins["worker"]; ok {
		t.Fatalf("matched another worktree: %+v", wins["worker"])
	}
}
