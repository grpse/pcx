package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestBashIntegration(t *testing.T) {
	dir := t.TempDir()
	// Simulate a terminal resize reaching the waiting interactive shell.
	stub := `#!/bin/sh
kill -WINCH "$PPID"
[ "$#" = 2 ] && [ "$1" = "two words" ] && [ "$2" = '*' ] || exit 1
exit 23
`
	if err := os.WriteFile(filepath.Join(dir, "pcx"), []byte(stub), 0755); err != nil {
		t.Fatal(err)
	}
	script := bashIntegration + `
set -eu
PATH=$1:$PATH
function ble/builtin/trap/.handler { resized=yes; }
function trap { exit 10; }
builtin trap 'ble/builtin/trap/.handler' WINCH
before=$(builtin trap -p WINCH)
REX_BLOCK=block:caller
BLE_ATTACHED=1
check_resize() {
  resized=no
  code=0
  pcx 'two words' '*' || code=$?
  [[ $code == 23 && $resized == "$1" ]]
}
check_resize no
[[ $(builtin trap -p WINCH) == "$before" ]]
REX_BLOCK='' check_resize yes
BLE_ATTACHED='' check_resize yes
builtin trap 'resized=yes' WINCH
check_resize yes
`
	cmd := exec.Command("bash", "--noprofile", "--norc", "-c", script, "bash", dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

func TestBashLoadsLazyNVMBeforeLaunchingPCX(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"pcx":  "node",
		"node": "echo selected",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	script := bashIntegration + `
set -eu
tools=$1
PATH=/usr/bin:/bin
_lazy_load_nvm() {
    unset -f node _lazy_load_nvm
    export PATH="$tools:$PATH"
}
node() { _lazy_load_nvm; node "$@"; }
pcx -f ../env-vars/process-compose.yaml -w .
pcx up api
`
	cmd := exec.Command("bash", "--noprofile", "--norc", "-c", script, "bash", dir)
	if out, err := cmd.CombinedOutput(); err != nil || string(out) != "selected\nselected\n" {
		t.Fatalf("lazy nvm launch: %v: %s", err, out)
	}
}
