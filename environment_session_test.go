package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSessionEnvironmentPreservedAcrossMCPAndRestart(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	originalPath := "/pcx-shell-path:" + os.Getenv("PATH")
	t.Setenv("PATH", originalPath)
	t.Setenv("PCX_CAPTURE_TEST", "from-shell")
	t.Setenv("PCX_OVERRIDE_TEST", "from-shell")
	t.Setenv("PCX_EXPAND_TEST", "shell-expanded")
	t.Setenv("TMUX_PANE", "from-shell-pane")
	dir := t.TempDir()
	probe := filepath.Join(dir, "probe.sh")
	script := "#!/bin/sh\nprintf 'capture=%s\\noverride=%s\\nexpanded=%s\\npath=%s\\npane=%s\\n' \"$PCX_CAPTURE_TEST\" \"$PCX_OVERRIDE_TEST\" \"$PCX_CONFIG_EXPANDED\" \"$PATH\" \"$TMUX_PANE\"\n"
	if err := os.WriteFile(probe, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "compose.yaml")
	config := "processes:\n  worker:\n    command: ./probe.sh\n    environment: ['PCX_OVERRIDE_TEST=from-config', 'PCX_CONFIG_EXPANDED=${PCX_EXPAND_TEST}']\n"
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	s := NewSession(cfg)
	t.Cleanup(func() { _ = s.Kill() })
	if _, err = s.Ensure(); err != nil {
		t.Fatal(err)
	}
	statePath, err := sessionPath(cfg.Name)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(statePath)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("private session state: %v %v", info, err)
	}
	t.Setenv("PCX_CAPTURE_TEST", "from-another-client")
	t.Setenv("PCX_EXPAND_TEST", "wrong-expansion")
	t.Setenv("PATH", "/usr/bin:/bin")
	t.Setenv("TMUX_PANE", "wrong-pane")
	if msg := s.Start("worker"); !strings.Contains(msg, "started") {
		t.Fatal(msg)
	}
	check := func(get func() (string, error)) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		var out string
		var err error
		for time.Now().Before(deadline) {
			out, err = get()
			if err == nil && strings.Contains(out, "pane=from-shell-pane") {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		for _, want := range []string{"capture=from-shell", "override=from-config", "expanded=shell-expanded", "path=" + originalPath, "pane=from-shell-pane"} {
			if !strings.Contains(out, want) {
				t.Errorf("missing %q from %q (err %v)", want, out, err)
			}
		}
	}
	check(func() (string, error) { return s.Logs("worker", 50) })
	// The daemon's environment is now different; it must re-expand the config using the session snapshot.
	remote, err := mcpSession(mcpArgs{Config: path})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		close(remote.requests)
		if remote.debugFile != nil {
			remote.debugFile.Close()
		}
	}()
	alt, err := remote.StartAlternative("worker", "./probe.sh")
	if err != nil {
		t.Fatal(err)
	}
	check(func() (string, error) { return remote.AlternativeLogs(alt.ID, 50) })
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if windowState(alt.Window).Dead {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	alt, err = remote.AlternativeAction(alt.ID, "restart")
	if err != nil {
		t.Fatal(err)
	}
	check(func() (string, error) { return remote.AlternativeLogs(alt.ID, 50) })
}

func TestScheduledConfigUsesSessionEnvironment(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("PCX_QUEUE_TEST", "from-initiating-shell")
	dir := t.TempDir()
	marker := filepath.Join(dir, "out")
	path := filepath.Join(dir, "compose.yaml")
	config := fmt.Sprintf("scheduling:\n  max_parallel: 1\nprocesses:\n  worker:\n    command: 'printf %%s ${PCX_QUEUE_TEST} > %s'\n", marker)
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	s := NewSession(cfg)
	t.Cleanup(func() { _ = s.Kill() })
	if _, err = s.Ensure(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PCX_QUEUE_TEST", "from-other-client")
	if msg := s.Start("worker"); !strings.Contains(msg, "queued") {
		t.Fatal(msg)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		b, _ := os.ReadFile(marker)
		if len(b) > 0 {
			if string(b) != "from-initiating-shell" {
				t.Fatalf("scheduled expansion %q", b)
			}
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatal("scheduled command did not produce output")
}
