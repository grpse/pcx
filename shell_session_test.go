package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func shellTestSession(t *testing.T, scheduling string) *Session {
	t.Helper()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash unavailable")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("SHELL", "/bin/sh")
	dir := t.TempDir()
	path := filepath.Join(dir, "compose.yaml")
	text := scheduling + "processes:\n  worker:\n    command: '[[ ok == ok ]] && echo bash-shell-ok'\n"
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	s := NewSession(cfg)
	s.shell = bash
	t.Cleanup(func() { _ = s.Kill() })
	return s
}

func TestSessionShellSurvivesDifferentClientAndAlternativeRestart(t *testing.T) {
	s := shellTestSession(t, "")
	if _, err := s.Ensure(); err != nil {
		t.Fatal(err)
	}
	original := s.shell
	s.shell = "/bin/sh"
	if msg := s.Start("worker"); !strings.Contains(msg, "started") {
		t.Fatal(msg)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		w := s.Windows()["worker"]
		if w.Dead {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	out, err := s.Logs("worker", 20)
	if err != nil || !strings.Contains(out, "bash-shell-ok") {
		t.Fatalf("primary output %q: %v", out, err)
	}
	alt, err := s.StartAlternative("worker", "[[ ok == ok ]] && echo bash-alt-ok")
	if err != nil {
		t.Fatal(err)
	}
	if alt.Shell != original {
		t.Fatalf("alternative shell %q, want %q", alt.Shell, original)
	}
	for time.Now().Before(deadline) {
		if windowState(alt.Window).Dead {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	otherCfg := *s.cfg
	otherCfg.Name += "-other"
	otherCfg.Derived = false
	other := NewSession(&otherCfg)
	other.shell = "/bin/sh"
	t.Cleanup(func() { _ = other.Kill() })
	alt, err = other.AlternativeAction(alt.ID, "restart")
	if err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if windowState(alt.Window).Dead {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	out, err = other.AlternativeLogs(alt.ID, 20)
	if err != nil || !strings.Contains(out, "bash-alt-ok") {
		t.Fatalf("alternative output %q: %v", out, err)
	}
}

func TestScheduledLaunchUsesSessionShell(t *testing.T) {
	s := shellTestSession(t, "scheduling:\n  max_parallel: 1\n")
	if _, err := s.Ensure(); err != nil {
		t.Fatal(err)
	}
	s.shell = "/bin/sh"
	if msg := s.Start("worker"); !strings.Contains(msg, "queued") {
		t.Fatal(msg)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		w := s.Windows()["worker"]
		if !w.Queued && w.Dead && w.StatePath != "" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	out, err := s.Logs("worker", 20)
	if err != nil || !strings.Contains(out, "bash-shell-ok") {
		t.Fatalf("scheduled output %q: %v", out, err)
	}
}
