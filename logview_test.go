package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFollowViewSwitchesAndStops(t *testing.T) {
	dir := t.TempDir()
	first, second := filepath.Join(dir, "first.log"), filepath.Join(dir, "second.log")
	for path, content := range map[string]string{first: "first output\n", second: "second output\n"} {
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	spec := filepath.Join(dir, "view.json")
	if err := writeJSON(spec, viewSpec{LogPath: first}); err != nil {
		t.Fatal(err)
	}
	out, err := os.Create(filepath.Join(dir, "rendered"))
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- followView(ctx, spec, out, 10*time.Millisecond) }()
	waitFor := func(want string) string {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			data, _ := os.ReadFile(out.Name())
			if strings.Contains(string(data), want) {
				return string(data)
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("tail did not show %q", want)
		return ""
	}
	waitFor("first output")
	if err := writeJSON(spec, viewSpec{LogPath: second}); err != nil {
		t.Fatal(err)
	}
	if got := waitFor("second output"); !strings.Contains(got, "\033[2J\033[H") {
		t.Fatalf("switch did not clear the current screen: %q", got)
	}
	f, err := os.OpenFile(second, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString("new output\n")
	_ = f.Close()
	if err != nil {
		t.Fatal(err)
	}
	waitFor("new output")
	// Refill the file beyond its previous size before the tail's polling
	// interval. The new generation must make it read from the new start.
	if err := os.WriteFile(second, []byte("fresh run begins here "+strings.Repeat("x", 100)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(second+".generation", "run-2"); err != nil {
		t.Fatal(err)
	}
	waitFor("fresh run begins here")
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("tail did not stop")
	}
}
