package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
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

func TestManagedCommandDetectedAcrossWorkdirs(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	firstDir, secondDir := t.TempDir(), t.TempDir()
	command := "echo from-first-worktree; exec sleep 300 # pcx-cross-workdir-test"
	load := func(dir, description string) *Config {
		path := filepath.Join(dir, "process-compose.yml")
		content := "processes:\n  worker:\n    command: '  " + command + "  '\n    description: " + description + "\n"
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadWithWorkDir(path, dir)
		if err != nil {
			t.Fatal(err)
		}
		return cfg
	}
	first := NewSession(load(firstDir, "first"))
	second := NewSession(load(secondDir, "second"))
	t.Cleanup(func() { _ = first.Kill(); _ = second.Kill() })
	if msg := first.Start("worker"); !strings.Contains(msg, "started") {
		t.Fatal(msg)
	}
	owned := first.Windows()["worker"]
	if owned.External || owned.StatePath == "" || owned.Dead {
		t.Fatalf("owner lost managed process: %+v", owned)
	}
	lock, err := commandLockPath(command)
	if err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(lock); err != nil || strings.TrimSpace(string(data)) != strconv.Itoa(owned.PID) {
		t.Fatalf("lock = %q, error %v, want PID %d", data, err, owned.PID)
	}
	found := second.Windows()["worker"]
	if !found.External || found.PID != owned.PID || found.LockPath != lock {
		t.Fatalf("second workdir did not detect managed process: %+v, want PID %d", found, owned.PID)
	}
	m := model{wins: map[string]Window{"worker": found}, rows: []row{{proc: "worker"}}}
	next, _ := m.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'o'}})
	if next.(model).asking == nil {
		t.Fatalf("output menu unavailable: %s", next.(model).status)
	}
	// The runner can publish its PID before it copies the first output.
	waitUntil(t, func() bool {
		data, err := os.ReadFile(owned.LogPath)
		return err == nil && strings.Contains(string(data), "from-first-worktree")
	})
	output, err := second.Logs("worker", 10)
	if err != nil || !strings.Contains(output, "from-first-worktree") {
		t.Fatalf("cross-workdir logs = %q, error %v", output, err)
	}
	_, path, err := second.viewCommand("worker")
	if err != nil {
		t.Fatal(err)
	}
	var view viewSpec
	if err := readJSON(path, &view); err != nil || view.LogPath != owned.LogPath {
		t.Fatalf("cross-workdir view = %+v, error %v, want %s", view, err, owned.LogPath)
	}
	if msg := second.Start("worker"); !strings.Contains(msg, "already running") {
		t.Fatalf("duplicate start: %s", msg)
	}
	first.Stop("worker", syscall.SIGTERM)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(lock); os.IsNotExist(err) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("command lock remains after process exits")
}
