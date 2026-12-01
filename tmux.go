package main

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// tmux executes view commands directly in the new pane, avoiding shell prompt
// timing and ensuring that closing the pane also closes the viewer.
func tmuxOutput(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "tmux", args...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("tmux %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

func tmuxCall(args ...string) error {
	_, err := tmuxOutput(args...)
	return err
}

func tmuxPaneExists(id string) bool {
	_, err := tmuxOutput("display-message", "-p", "-t", id, "#{pane_id}")
	return err == nil
}

func tmuxSplit(target, direction, cwd, command string) (string, error) {
	layout := "-h"
	if direction == "down" {
		layout = "-v"
	}
	return tmuxOutput("split-window", "-d", "-P", "-F", "#{pane_id}", layout, "-t", target, "-c", cwd, command)
}

func tmuxOpen(clientPane, mode, name, cwd, command string) (*exec.Cmd, string, error) {
	if clientPane != "" && mode == OpenTab {
		pane, err := tmuxOutput("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", clientPane, "-c", cwd, "-n", name+" output", command)
		if err != nil {
			return nil, "", err
		}
		if err := tmuxCall("select-window", "-t", pane); err != nil {
			_ = tmuxCall("kill-pane", "-t", pane)
			return nil, "", err
		}
		return nil, pane, nil
	}
	// A tmux session corresponds to a workspace. When outside tmux, create
	// one even for pane/tab requests and return an attach command to the CLI.
	created, err := tmuxOutput("new-session", "-d", "-P", "-F", "#{session_name}\t#{pane_id}", "-c", cwd, "-n", name+" output", command)
	if err != nil {
		return nil, "", err
	}
	parts := strings.SplitN(created, "\t", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return nil, "", fmt.Errorf("tmux returned invalid session and pane: %q", created)
	}
	if clientPane == "" {
		return exec.Command("tmux", "attach-session", "-t", parts[0]), parts[1], nil
	}
	if err := tmuxCall("switch-client", "-t", parts[0]); err != nil {
		_ = tmuxCall("kill-session", "-t", parts[0])
		return nil, "", err
	}
	return nil, parts[1], nil
}
