package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRunningCheck(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "pid"), []byte("42\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	table := Table{Procs: map[int]PS{42: {PID: 42, Args: "actual server"}}}
	p := &Proc{Command: "wrapper", WorkingDir: dir, Environment: []string{"PID_FILE=pid"}, RunningCheck: `cat "$PID_FILE"`}
	s := NewSession(&Config{Processes: map[string]*Proc{"web": p}})
	wins := map[string]Window{}
	s.external(table, wins)
	if w := wins["web"]; w.PID != 42 || !w.External {
		t.Fatalf("check did not identify external process: %+v", w)
	}
	for _, check := range []string{"printf 1", "printf 99", "printf '42 43'", "printf 42; exit 1"} {
		p.RunningCheck = check
		if pid := checkedPID(p, table); pid != 0 {
			t.Errorf("check %q returned invalid pid %d", check, pid)
		}
	}
}
