package main

import (
	"context"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type sessionInfo struct {
	Name                 string              `json:"name"`
	Config               string              `json:"config"`
	WorkDir              string              `json:"work_dir"`
	Branch               string              `json:"git_branch,omitempty"`
	Worktree             string              `json:"worktree_name,omitempty"`
	WorktreePath         string              `json:"worktree_path,omitempty"`
	EnvironmentVariables map[string][]string `json:"environment_variables"`
	ClientPIDs           []int               `json:"client_pids,omitempty"`
	Running              int                 `json:"running"`
}

func sessionInfos() ([]sessionInfo, error) {
	records, err := processSessions()
	if err != nil {
		return nil, err
	}
	byName := map[string]*sessionInfo{}
	get := func(name, config, workdir string) *sessionInfo {
		info := byName[name]
		if info == nil {
			info = &sessionInfo{Name: name, Config: config, WorkDir: workdir, EnvironmentVariables: map[string][]string{}}
			byName[name] = info
		}
		if info.WorkDir == "" && workdir != "" {
			info.WorkDir = workdir
		}
		return info
	}
	for _, record := range records {
		dir := record.WorkDir
		if dir == "" {
			dir = record.CurrentDir
		}
		info := get(record.Name, record.Config, dir)
		for _, w := range record.Runs {
			w = windowState(w)
			if !w.Dead && w.PID > 1 {
				info.Running++
			}
		}
	}
	for _, client := range mcpClients() {
		info := get(client.Name, client.Config, client.WorkDir)
		info.ClientPIDs = append(info.ClientPIDs, client.PID)
	}
	out := make([]sessionInfo, 0, len(byName))
	for _, info := range byName {
		if info.WorkDir == "" {
			info.WorkDir = filepath.Dir(info.Config)
		}
		if abs, e := filepath.Abs(info.WorkDir); e == nil {
			info.WorkDir = abs
		}
		if cfg, e := Load(info.Config); e == nil {
			for name, p := range cfg.Processes {
				vars := []string{}
				for _, entry := range p.Environment {
					key, _, ok := strings.Cut(entry, "=")
					if ok && key != "" {
						vars = append(vars, key)
					}
				}
				slices.Sort(vars)
				info.EnvironmentVariables[name] = slices.Compact(vars)
			}
		}
		git := func(args ...string) string {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "git", append([]string{"-C", info.WorkDir}, args...)...)
			b, e := cmd.Output()
			if e != nil {
				return ""
			}
			return strings.TrimSpace(string(b))
		}
		info.Branch = git("branch", "--show-current")
		info.WorktreePath = git("rev-parse", "--show-toplevel")
		if info.WorktreePath != "" {
			info.Worktree = filepath.Base(info.WorktreePath)
		}
		slices.Sort(info.ClientPIDs)
		out = append(out, *info)
	}
	slices.SortFunc(out, func(a, b sessionInfo) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}
