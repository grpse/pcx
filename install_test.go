package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Reinstalling must replace the executable's inode, not change its contents in
// place: macOS caches the previous executable's code signature by file identity.
func TestInstallReplacesExecutableAtomically(t *testing.T) {
	root := t.TempDir()
	script, err := os.ReadFile("install.sh")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "install.sh"), script, 0700); err != nil {
		t.Fatal(err)
	}
	fakeBin := filepath.Join(root, "tools")
	binDir := filepath.Join(root, "installed")
	if err := os.Mkdir(fakeBin, 0700); err != nil {
		t.Fatal(err)
	}
	fakeGo := "#!/bin/sh\n[ \"$1\" = build ] && [ \"$2\" = -o ] || exit 1\nprintf '%s' \"$TEST_PCX_BINARY\" > \"$3\"\n"
	if err := os.WriteFile(filepath.Join(fakeBin, "go"), []byte(fakeGo), 0700); err != nil {
		t.Fatal(err)
	}
	install := func(binary string) {
		t.Helper()
		cmd := exec.Command("bash", filepath.Join(root, "install.sh"))
		cmd.Env = append(os.Environ(), "PATH="+fakeBin+string(os.PathListSeparator)+os.Getenv("PATH"), "BINDIR="+binDir, "TEST_PCX_BINARY="+binary)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("install failed: %v\n%s", err, out)
		}
	}
	install("old executable")
	path := filepath.Join(binDir, "pcx")
	old, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	before, err := old.Stat()
	if err != nil {
		t.Fatal(err)
	}
	install("new executable")
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(before, after) {
		t.Fatal("installation overwrote the old executable in place")
	}
	oldData := make([]byte, len("old executable"))
	if n, err := old.Read(oldData); err != nil || n != len(oldData) || string(oldData) != "old executable" {
		t.Fatalf("old open executable changed: %q, %v", oldData, err)
	}
	newData, err := os.ReadFile(path)
	if err != nil || string(newData) != "new executable" || after.Mode().Perm() != 0755 {
		t.Fatalf("new executable: %q, mode %v, error %v", newData, after.Mode().Perm(), err)
	}
	entries, err := os.ReadDir(binDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".pcx-install.") {
			t.Fatalf("temporary installation file remains: %s", entry.Name())
		}
	}
}
