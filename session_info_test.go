package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

func TestSessionInfoIncludesGitAndEnvironmentNames(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is unavailable")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	root := t.TempDir()
	cmd := exec.Command("git", "init", "-b", "pcx-info-test", root)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, output)
	}
	path := filepath.Join(root, "process-compose.yml")
	if err := os.WriteFile(path, []byte("processes:\n  web:\n    command: sleep 200\n    environment: ['PORT=1234', 'PRIVATE=secret']\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadWithWorkDir(path, root)
	if err != nil {
		t.Fatal(err)
	}
	sess := NewSession(cfg)
	if _, err = sess.Ensure(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sess.Kill() })
	infos, err := sessionInfos()
	if err != nil || len(infos) != 1 {
		t.Fatalf("infos: %+v, %v", infos, err)
	}
	info := infos[0]
	if info.Name != cfg.Name || info.Config != path || info.WorkDir != root || info.Branch != "pcx-info-test" || info.Worktree != filepath.Base(root) || info.WorktreePath != root {
		t.Fatalf("metadata: %+v", info)
	}
	if !slices.Equal(info.EnvironmentVariables["web"], []string{"PORT", "PRIVATE"}) {
		t.Fatalf("environment names: %+v", info.EnvironmentVariables)
	}
}
