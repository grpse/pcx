package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/charmbracelet/x/term"
)

func rexOutput(args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var stderr strings.Builder
	cmd := exec.CommandContext(ctx, "rex", args...)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("rex %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

func rexCreate(cwd, command string, args ...string) (string, error) {
	args = append(args, "--json", "--cwd", cwd, "--shell=none", "--", "/bin/sh", "-c", command)
	out, err := rexOutput(args...)
	if err != nil {
		return "", err
	}
	type window struct {
		BlockIDs []string `json:"block_ids"`
	}
	var result struct {
		window
		InitialWindows []window `json:"initial_windows"`
	}
	if err := json.Unmarshal(out, &result); err != nil {
		return "", fmt.Errorf("rex %s: %w", args[0], err)
	}
	if len(result.InitialWindows) > 0 {
		result.window = result.InitialWindows[0]
	}
	if len(result.BlockIDs) == 0 || result.BlockIDs[0] == "" {
		return "", fmt.Errorf("rex %s returned no block ID", args[0])
	}
	return result.BlockIDs[0], nil
}

// Rex can acknowledge block close before its client updates the PTY. Keep
// pcx in the foreground for the resize so SIGWINCH doesn't race Bash's
// wait for pcx. A headless or rearranged layout may never change width.
func rexExpansionWaiter(fd uintptr) func() {
	width, _, err := term.GetSize(fd)
	return func() {
		if err != nil || width <= 0 {
			return
		}
		deadline := time.Now().Add(250 * time.Millisecond)
		for time.Now().Before(deadline) {
			current, _, err := term.GetSize(fd)
			if err != nil || current > width {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
}
