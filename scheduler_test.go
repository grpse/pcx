package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func waitUntil(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("timed out waiting for scheduler")
}

func TestSchedulerFIFOAndCancel(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "compose.yaml")
	result := filepath.Join(dir, "order")
	config := fmt.Sprintf(`name: queue-test-%d
scheduling:
  max_parallel: 1
processes:
  first:
    command: "sleep 2; echo first >> %s"
  second:
    command: "echo second >> %s"
  third:
    command: "echo third >> %s"
`, time.Now().UnixNano(), result, result, result)
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	s := NewSession(cfg)
	defer s.Kill()
	for _, n := range cfg.names() {
		if msg := s.Start(n); !strings.Contains(msg, "queued") {
			t.Fatal(msg)
		}
	}
	if msg := s.Stop("second", syscall.SIGTERM); !strings.Contains(msg, "removed from queue") {
		t.Fatal(msg)
	}
	waitUntil(t, func() bool { b, _ := os.ReadFile(result); return strings.Contains(string(b), "third") })
	b, err := os.ReadFile(result)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "first\nthird\n" {
		t.Fatalf("order: %q", b)
	}
}

func TestMemorySchedulingPausesAndResumes(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "compose.yaml")
	result := filepath.Join(dir, "done")
	config := func(percent int) string {
		return fmt.Sprintf("name: memory-test-%d\nscheduling:\n  memory:\n    enabled: true\n    min_available_percent: %d\nprocesses:\n  job:\n    command: 'touch %s'\n", 123456789, percent, result)
	}
	if err := os.WriteFile(path, []byte(config(100)), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	s := NewSession(cfg)
	defer s.Kill()
	if msg := s.Start("job"); !strings.Contains(msg, "queued") {
		t.Fatal(msg)
	}
	time.Sleep(1500 * time.Millisecond)
	if _, err := os.Stat(result); !os.IsNotExist(err) {
		t.Fatalf("job ran while memory threshold was unmet: %v", err)
	}
	if w := s.Windows()["job"]; !w.Queued || w.Status() != "queued" {
		t.Fatalf("status: %+v", w)
	}
	if err := os.WriteFile(path, []byte(config(1)), 0600); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool { _, err := os.Stat(result); return err == nil })
}

func TestInvalidSchedulingConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "compose.yaml")
	if err := os.WriteFile(path, []byte("scheduling:\n  max_parallel: -1\nprocesses:\n  x:\n    command: echo x\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("expected invalid scheduling error")
	}
}

func TestAutomaticRestartsUseFIFOAndStop(t *testing.T) {
	dir := t.TempDir()
	path, result := filepath.Join(dir, "compose.yaml"), filepath.Join(dir, "order")
	config := fmt.Sprintf(`name: restart-queue-%d
scheduling:
  max_parallel: 1
processes:
  retry:
    command: "sleep 1; echo retry >> %s; exit 1"
    availability:
      restart: always
  waiting:
    command: "echo waiting >> %s"
`, time.Now().UnixNano(), result, result)
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	s := NewSession(cfg)
	defer s.Kill()
	for _, name := range cfg.names() {
		if msg := s.Start(name); !strings.Contains(msg, "queued") {
			t.Fatal(msg)
		}
	}
	waitUntil(t, func() bool { b, _ := os.ReadFile(result); return strings.Count(string(b), "retry\n") >= 2 })
	if msg := s.Stop("retry", syscall.SIGTERM); !strings.Contains(msg, "removed from queue") && !strings.Contains(msg, "sent") && !strings.Contains(msg, "not running") {
		t.Fatal(msg)
	}
	b, _ := os.ReadFile(result)
	if !strings.HasPrefix(string(b), "retry\nwaiting\nretry\n") {
		t.Fatalf("restart order: %q", b)
	}
	time.Sleep(2500 * time.Millisecond)
	after, _ := os.ReadFile(result)
	if strings.Count(string(after), "retry\n") > strings.Count(string(b), "retry\n")+1 {
		t.Fatalf("stopped process kept restarting: before %q, after %q", b, after)
	}
}

func TestAutomaticRestartOnFailureStopsAfterSuccess(t *testing.T) {
	dir := t.TempDir()
	path, marker := filepath.Join(dir, "compose.yaml"), filepath.Join(dir, "attempt")
	config := fmt.Sprintf(`name: failure-queue-%d
scheduling:
  max_parallel: 1
processes:
  retry:
    command: "if test -f %s; then echo success >> %s; else touch %s; exit 1; fi"
    availability:
      restart: on_failure
`, time.Now().UnixNano(), marker, marker, marker)
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	s := NewSession(cfg)
	defer s.Kill()
	s.Start("retry")
	waitUntil(t, func() bool { b, _ := os.ReadFile(marker); return strings.Contains(string(b), "success") })
	time.Sleep(2500 * time.Millisecond)
	b, _ := os.ReadFile(marker)
	if strings.Count(string(b), "success") != 1 {
		t.Fatalf("successful command restarted: %q", b)
	}
}

func TestAutomaticRestartWaitsForMemory(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "compose.yaml")
	result := filepath.Join(dir, "attempts")
	name := time.Now().UnixNano()
	config := func(percent int) string {
		return fmt.Sprintf(`name: memory-restart-%d
scheduling:
  max_parallel: 1
  memory:
    enabled: true
    min_available_percent: %d
processes:
  retry:
    command: "echo attempt >> %s; sleep 2; exit 1"
    availability:
      restart: on_failure
`, name, percent, result)
	}
	if err := os.WriteFile(path, []byte(config(1)), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	s := NewSession(cfg)
	defer s.Kill()
	s.Start("retry")
	waitUntil(t, func() bool { b, _ := os.ReadFile(result); return strings.Count(string(b), "attempt") == 1 })
	if err := os.WriteFile(path, []byte(config(100)), 0600); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool { return s.Windows()["retry"].Queued })
	time.Sleep(1500 * time.Millisecond)
	b, _ := os.ReadFile(result)
	if strings.Count(string(b), "attempt") != 1 {
		t.Fatalf("restart ignored memory threshold: %q", b)
	}
	if err := os.WriteFile(path, []byte(config(1)), 0600); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool { b, _ := os.ReadFile(result); return strings.Count(string(b), "attempt") >= 2 })
}

func TestStopAutomaticRestartAfterConfigAdoption(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "compose.yaml")
	result := filepath.Join(dir, "attempts")
	config := fmt.Sprintf(`scheduling:
  max_parallel: 1
processes:
  retry:
    command: "echo attempt >> %s; sleep 3; exit 1"
    availability:
      restart: always
`, result)
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	first := NewSession(cfg)
	defer first.Kill()
	first.Start("retry")
	waitUntil(t, func() bool { b, _ := os.ReadFile(result); return len(b) > 0 })
	if err := os.WriteFile(path, []byte(config+"\n# edited\n"), 0600); err != nil {
		t.Fatal(err)
	}
	updated, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	second := NewSession(updated)
	defer second.Kill()
	if msg := second.Stop("retry", syscall.SIGTERM); !strings.Contains(msg, "sent") {
		t.Fatal(msg)
	}
	time.Sleep(3500 * time.Millisecond)
	b, _ := os.ReadFile(result)
	if strings.Count(string(b), "attempt") != 1 {
		t.Fatalf("process restarted after stop: %q", b)
	}
}
