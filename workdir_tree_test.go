package main

import (
	"strings"
	"testing"
)

func TestWorkingDirectoryTreeStartsCollapsed(t *testing.T) {
	p := &Proc{Name: "service", Namespace: "default", WorkingDir: "/tmp/project"}
	cfg := &Config{Processes: map[string]*Proc{"service": p}, Order: []string{"service"}}
	m := model{cfg: cfg, expanded: map[string]bool{"ns:default": true, "proc:service": true}, wins: map[string]Window{"service": {PID: 42}}, table: Table{Procs: map[int]PS{42: {PID: 42, Args: "server"}, 43: {PID: 43, Args: "worker"}}, Kids: map[int][]int{42: {43}}}, width: 100}
	m.build()
	if len(m.rows) != 3 || m.rows[2].key != "workdir:service" || !strings.Contains(m.rows[2].text, "/tmp/project") || m.rows[2].proc != "service" || m.rows[2].leaf {
		t.Fatalf("unexpected collapsed tree: %+v", m.rows)
	}
	m.expanded["workdir:service"] = true
	m.expanded["pid:42"] = true
	m.build()
	if len(m.rows) != 5 || m.rows[3].key != "pid:42" || m.rows[4].key != "pid:43" || !strings.Contains(m.rows[4].text, "worker") {
		t.Fatalf("unexpected expanded tree: %+v", m.rows)
	}
}
