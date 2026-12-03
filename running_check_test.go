package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExternalDetectionDoesNotRunLegacyCheck(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	marker := filepath.Join(dir, "probe-ran")
	config := filepath.Join(dir, "process-compose.yml")
	data := "processes:\n  web:\n    command: wrapper\n    running_check: touch " + marker + "; echo 42\n"
	if err := os.WriteFile(config, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(config)
	if err != nil {
		t.Fatal(err)
	}
	table := Table{Procs: map[int]PS{42: {PID: 42, Args: "actual server"}}}
	wins := map[string]Window{}
	NewSession(cfg).external(table, wins)
	if _, ok := wins["web"]; ok {
		t.Fatal("matched a different command line")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("legacy check was executed: %v", err)
	}
}
