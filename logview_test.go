package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func TestLogViewPagingAndFollowing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "output.log")
	spec := filepath.Join(dir, "view.json")
	var b strings.Builder
	for i := 0; i < 1600; i++ {
		fmt.Fprintf(&b, "line %04d\n", i)
	}
	if err := os.WriteFile(path, []byte(b.String()), 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(spec, viewSpec{LogPath: path}); err != nil {
		t.Fatal(err)
	}
	m := logView{spec: spec, height: 10, width: 80, follow: true}
	updated, _ := m.Update(logTick(time.Now()))
	m = updated.(logView)
	if !strings.Contains(m.View(), "line 1599") {
		t.Fatalf("tail: %s", m.View())
	}
	for i := 0; i < 1450; i++ {
		m.scroll(-1)
		if len(m.pages) > 5 {
			t.Fatalf("cached %d pages", len(m.pages))
		}
	}
	if !strings.HasPrefix(m.View(), "line 0140") {
		t.Fatalf("scroll up: %s", m.View())
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("new output\n")
	f.Close()
	updated, _ = m.Update(logTick(time.Now()))
	m = updated.(logView)
	if !strings.HasPrefix(m.View(), "line 0140") {
		t.Fatalf("viewport moved on append: %s", m.View())
	}
	for i := 0; i < 1500; i++ {
		m.scroll(1)
	}
	if !m.follow || !strings.Contains(m.View(), "new output") {
		t.Fatalf("did not return to tail: %s", m.View())
	}
}

func TestPreviousLogPageBoundaries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log")
	content := strings.Repeat("line\n", 130) + "partial"
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	p, err := previousLogPage(f, int64(len(content)))
	if err != nil {
		t.Fatal(err)
	}
	if len(p.lines) != logPageLines || p.lines[len(p.lines)-1] != "partial" {
		t.Fatalf("unexpected page: %#v", p)
	}
	prev, err := previousLogPage(f, p.start)
	if err != nil || len(prev.lines) != 3 || prev.start != 0 || prev.end != p.start {
		t.Fatalf("previous page: %#v %v", prev, err)
	}
}

func TestLogViewNavigationAndTerminalControls(t *testing.T) {
	path := filepath.Join(t.TempDir(), "output.log")
	if err := os.WriteFile(path, []byte("first line\n\x1b[2J\x1b[Hlong output line\nlast line\n"), 0600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	m := logView{path: path, height: 2, width: 6}
	info, _ := f.Stat()
	m.reset(f, info.Size())
	f.Close()
	if got := m.View(); got != "long o\nlast l" {
		t.Fatalf("unsafe or unexpected output: %q", got)
	}
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRight})
	m = updated.(logView)
	if got := m.View(); got != "ong ou\nast li" {
		t.Fatalf("horizontal scroll: %q", got)
	}
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyHome})
	m = updated.(logView)
	if got := m.View(); got != "first \nlong o" {
		t.Fatalf("home: %q", got)
	}
}
