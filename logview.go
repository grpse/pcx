package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"
)

// followView delegates output and scrollback to the terminal instead of
// loading log pages into the TUI. Repointing the spec replaces the tail in
// the same pane; closing the pane or removing the spec stops it.
func followView(ctx context.Context, specPath string, out io.Writer, interval time.Duration) error {
	var tail *exec.Cmd
	stop := func() {
		if tail != nil {
			_ = tail.Process.Kill()
			_ = tail.Wait()
			tail = nil
		}
	}
	defer stop()

	var current string
	var generation string
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		var spec viewSpec
		if err := readJSON(specPath, &spec); err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		var nextGeneration string
		if spec.LogPath != "" {
			// Older logs may not have a generation marker yet.
			_ = readJSON(spec.LogPath+".generation", &nextGeneration)
		}
		if spec.LogPath != current || nextGeneration != generation {
			stop()
			if current != "" {
				// Keep terminal scrollback while showing the selected process on a
				// clean screen. A newly opened pane starts with fresh scrollback.
				fmt.Fprint(out, "\033[2J\033[H")
			}
			current = spec.LogPath
			generation = nextGeneration
			if current != "" {
				tail = exec.Command("tail", "-n", "100", "-f", current)
				tail.Stdout, tail.Stderr = out, out
				if err := tail.Start(); err != nil {
					tail = nil
					return err
				}
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func runView(path string) int {
	defer os.Remove(path)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	if err := followView(ctx, path, os.Stdout, 100*time.Millisecond); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}
