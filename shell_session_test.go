package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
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

func TestInteractiveShellLoadsRCForPrimaryAndAlternative(t *testing.T) {
	for _, tc := range []struct{ name, rcPath, rc, command string }{
		{"bash", ".bashrc", "case $- in *i*) ;; *) return;; esac\nexport PCX_RC_MARKER=loaded-bash\nexport PCX_RC_OVERRIDE=from-rc\npcx_rc_function() { printf 'marker=%s override=%s\\n' \"$PCX_RC_MARKER\" \"$PCX_RC_OVERRIDE\"; }\nalias pcx_rc_alias='pcx_rc_function'\n", "pcx_rc_alias"},
		{"zsh", ".zshrc", "export PCX_RC_MARKER=loaded-zsh\nexport PCX_RC_OVERRIDE=from-rc\npcx_rc_function() { printf 'marker=%s override=%s\\n' \"$PCX_RC_MARKER\" \"$PCX_RC_OVERRIDE\"; }\nalias pcx_rc_alias='pcx_rc_function'\n", "pcx_rc_alias"},
		{"fish", ".config/fish/config.fish", "set -gx PCX_RC_MARKER loaded-fish\nset -gx PCX_RC_OVERRIDE from-rc\nfunction pcx_rc_function\n printf 'marker=%s override=%s\\n' $PCX_RC_MARKER $PCX_RC_OVERRIDE\nend\nalias pcx_rc_alias pcx_rc_function\n", "pcx_rc_alias"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			shell, err := exec.LookPath(tc.name)
			if err != nil {
				t.Skip(tc.name + " unavailable")
			}
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("XDG_STATE_HOME", t.TempDir())
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
			t.Setenv("ZDOTDIR", home)
			rc := filepath.Join(home, tc.rcPath)
			if err := os.MkdirAll(filepath.Dir(rc), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(rc, []byte(tc.rc), 0600); err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			path := filepath.Join(dir, "compose.yaml")
			text := "processes:\n  worker:\n    command: " + tc.command + "\n    environment: ['PCX_RC_OVERRIDE=from-config']\n"
			if err := os.WriteFile(path, []byte(text), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := Load(path)
			if err != nil {
				t.Fatal(err)
			}
			s := NewSession(cfg)
			s.shell = shell
			t.Cleanup(func() { _ = s.Kill() })
			if msg := s.Start("worker"); !strings.Contains(msg, "started") {
				t.Fatal(msg)
			}
			check := func(get func() (string, error)) {
				t.Helper()
				deadline := time.Now().Add(5 * time.Second)
				var out string
				var e error
				for time.Now().Before(deadline) {
					out, e = get()
					if e == nil && strings.Contains(out, "marker=loaded-"+tc.name+" override=from-config") {
						return
					}
					time.Sleep(20 * time.Millisecond)
				}
				t.Fatalf("rc output: %q (%v)", out, e)
			}
			check(func() (string, error) { return s.Logs("worker", 50) })
			alt, err := s.StartAlternative("worker", tc.command)
			if err != nil {
				t.Fatal(err)
			}
			check(func() (string, error) { return s.AlternativeLogs(alt.ID, 50) })
		})
	}
}

func TestTUIShellIndicatorUsesSelectedInstance(t *testing.T) {
	s := shellTestSession(t, "")
	m := newModel(s.cfg, s)
	m.shell = "/bin/bash"
	m.build()
	if !strings.Contains(m.View(), "shell: /bin/bash") {
		t.Fatal("missing session shell indicator")
	}
	alt := Alternative{ID: "1234567890abcdef", Name: "worker", Shell: "/bin/zsh", Window: Window{PID: 42, ExitCode: -1}}
	m.alternatives = map[string][]Alternative{"worker": {alt}}
	m.expanded["proc:worker"] = true
	m.build()
	for i, r := range m.rows {
		if r.proc == "@"+alt.ID {
			m.cursor = i
			break
		}
	}
	if !strings.Contains(m.View(), "shell: /bin/zsh") {
		t.Fatalf("missing selected shell indicator: %s", m.View())
	}
}

func TestStopDuringShellRCPreventsCommandLaunch(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash unavailable")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	started := filepath.Join(home, "rc-started")
	ran := filepath.Join(home, "command-ran")
	rc := "touch " + shellQuote(started) + "\nsleep 10\n"
	if err := os.WriteFile(filepath.Join(home, ".bashrc"), []byte(rc), 0600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "compose.yaml")
	config := "processes:\n  worker:\n    command: 'touch " + ran + "'\n"
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	s := NewSession(cfg)
	s.shell = bash
	t.Cleanup(func() { _ = s.Kill() })
	if msg := s.Start("worker"); !strings.Contains(msg, "started") {
		t.Fatal(msg)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(started); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := os.Stat(started); err != nil {
		t.Fatal("rc did not begin")
	}
	if msg := s.Stop("worker", syscall.SIGTERM); !strings.Contains(msg, "sent") {
		t.Fatal(msg)
	}
	for time.Now().Before(deadline) {
		if w := s.Windows()["worker"]; w.Dead {
			if _, err := os.Stat(ran); !os.IsNotExist(err) {
				t.Fatal("command ran after stop during rc")
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("shell remained running after stop during rc")
}

func TestStopAfterRCAllowsGracefulShutdown(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash unavailable")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	if err := os.WriteFile(filepath.Join(home, ".bashrc"), []byte("alias printf=false\n"), 0600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	ready := filepath.Join(dir, "command-ready")
	finished := filepath.Join(dir, "graceful-finished")
	script := "#!/bin/bash\ntrap 'sleep 2; touch " + finished + "; exit 0' TERM\ntouch " + shellQuote(ready) + "\nwhile :; do sleep 1; done\n"
	if err := os.WriteFile(filepath.Join(dir, "server.sh"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "compose.yaml")
	if err := os.WriteFile(path, []byte("processes:\n  worker:\n    command: ./server.sh\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	s := NewSession(cfg)
	s.shell = bash
	t.Cleanup(func() { _ = s.Kill() })
	if msg := s.Start("worker"); !strings.Contains(msg, "started") {
		t.Fatal(msg)
	}
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := os.Stat(ready); err != nil {
		t.Fatal("command did not start")
	}
	if msg := s.Stop("worker", syscall.SIGTERM); !strings.Contains(msg, "sent") {
		t.Fatal(msg)
	}
	for time.Now().Before(deadline) {
		if _, err := os.Stat(finished); err == nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("graceful shutdown was interrupted")
}

func TestShellRCUsesInitiatingHomeBeforeConfigOverride(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash unavailable")
	}
	home, other := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	rc := "pcx_home_probe() { printf 'rc=original home=%s\\n' \"$HOME\"; }\n"
	if err := os.WriteFile(filepath.Join(home, ".bashrc"), []byte(rc), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, ".bashrc"), []byte("pcx_home_probe() { echo wrong-rc; }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "compose.yaml")
	config := "processes:\n  worker:\n    command: pcx_home_probe\n    environment: ['HOME=" + other + "']\n"
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	s := NewSession(cfg)
	s.shell = bash
	t.Cleanup(func() { _ = s.Kill() })
	if msg := s.Start("worker"); !strings.Contains(msg, "started") {
		t.Fatal(msg)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		out, _ := s.Logs("worker", 20)
		if strings.Contains(out, "rc=original home="+other) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	out, _ := s.Logs("worker", 20)
	t.Fatalf("unexpected rc or HOME: %q", out)
}

func TestConfigOverrideValueNotInCommandLineOrChildEnvironment(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("checks Linux process command line")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash unavailable")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	rcStarted := filepath.Join(home, "rc-started")
	rc := "touch " + shellQuote(rcStarted) + "\nsleep 1\n"
	if err := os.WriteFile(filepath.Join(home, ".bashrc"), []byte(rc), 0600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	envPath := filepath.Join(dir, "env")
	path := filepath.Join(dir, "compose.yaml")
	secret := "pcx-secret-not-for-command-line"
	config := "processes:\n  worker:\n    command: 'env > " + envPath + "; sleep 2'\n    environment: ['PCX_TEST_SECRET=" + secret + "']\n"
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	s := NewSession(cfg)
	s.shell = bash
	t.Cleanup(func() { _ = s.Kill() })
	if msg := s.Start("worker"); !strings.Contains(msg, "started") {
		t.Fatal(msg)
	}
	w := s.Windows()["worker"]
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(rcStarted); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	args, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", w.PID))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(args), secret) {
		t.Fatalf("secret in command line: %q", args)
	}
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(envPath)
		if err == nil && len(data) > 0 {
			if !strings.Contains(string(data), "PCX_TEST_SECRET="+secret) || strings.Contains(string(data), "PCX_INTERNAL_") {
				t.Fatalf("child environment %q", data)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("command did not write environment")
}
