package main

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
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

func TestLogViewPreservesColorsAndRejectsTerminalControls(t *testing.T) {
	m := logView{
		pages:  []logPage{{lines: []string{"\x1b[31mred text\x1b[0m \x1b[38;2;1;2;3mcolor\x1b[0m\x1b[2J\x1b]0;unsafe\a"}}},
		width:  12,
		height: 1,
	}
	got := m.View()
	if !strings.Contains(got, "\x1b[31m") || !strings.Contains(got, "\x1b[38;2;1;2;3m") || strings.Contains(got, "\x1b[2J") || strings.Contains(got, "unsafe") {
		t.Fatalf("lost colors or retained terminal controls: %q", got)
	}
	if gotText := ansi.Strip(got); gotText != "red text col" {
		t.Fatalf("unexpected visible output: %q", gotText)
	}
	m.left, m.width = 2, 5
	got = m.View()
	if !strings.Contains(got, "\x1b[31m") || ansi.Strip(got) != "d tex" {
		t.Fatalf("horizontal scrolling lost color or text: %q", got)
	}
	if !strings.HasSuffix(got, "\x1b[0m") {
		t.Fatalf("style can leak from the view: %q", got)
	}
}

func TestLogColorSequences(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{"basic colors and reset", "\x1b[31mred\x1b[0m plain \x1b[34mblue\x1b[m", "\x1b[31mred\x1b[0m plain \x1b[34mblue\x1b[m\x1b[0m"},
		{"256 colors", "\x1b[38;5;208;48;5;17mcolored\x1b[0m", "\x1b[38;5;208;48;5;17mcolored\x1b[0m\x1b[0m"},
		{"true color and attributes", "\x1b[1;38;2;10;20;30mRGB\x1b[22;39m!", "\x1b[1;38;2;10;20;30mRGB\x1b[22;39m!\x1b[0m"},
		{"colon parameters", "\x1b[38:2::10:20:30mRGB\x1b[0m", "\x1b[38:2::10:20:30mRGB\x1b[0m\x1b[0m"},
		{"unicode with color", "\x1b[32m✓ 界 👋\x1b[0m", "\x1b[32m✓ 界 👋\x1b[0m\x1b[0m"},
		{"filter other controls", "\x1b[31mred\x1b[2J\x1b[?25l\x1b]0;title\a\x1b[0m", "\x1b[31mred\x1b[0m\x1b[0m"},
		{"unfinished style", "normal\x1b[38;2;1", "normal"},
		{"unstyled output", "plain\ttext", "plain text"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := logView{pages: []logPage{{lines: []string{tc.input}}}, width: 80, height: 1}
			if got := m.View(); got != tc.want {
				t.Fatalf("rendered %q, want %q", got, tc.want)
			}
		})
	}
}

func TestLogColorScrollingAndMultiline(t *testing.T) {
	m := logView{pages: []logPage{{lines: []string{
		"\x1b[31malpha\x1b[0m",
		"\x1b[32mbravo\x1b[0m",
		"\x1b[34mcharlie\x1b[0m",
	}}}, top: 1, width: 4, height: 2}
	got := m.View()
	want := "\x1b[32mbrav\x1b[0m\n\x1b[34mchar\x1b[0m\x1b[0m"
	if got != want {
		t.Fatalf("vertical scroll rendered %q, want %q", got, want)
	}
	m.left = 1
	got = m.View()
	want = "\x1b[32mravo\x1b[0m\n\x1b[34mharl\x1b[0m\x1b[0m"
	if got != want {
		t.Fatalf("horizontal scroll rendered %q, want %q", got, want)
	}
}

func TestLogColorsFollowAppendedOutput(t *testing.T) {
	dir := t.TempDir()
	path, spec := filepath.Join(dir, "output.log"), filepath.Join(dir, "view.json")
	if err := os.WriteFile(path, []byte("\x1b[31merror\x1b[0m\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(spec, viewSpec{LogPath: path}); err != nil {
		t.Fatal(err)
	}
	m := logView{spec: spec, height: 2, width: 80, follow: true}
	updated, _ := m.Update(logTick(time.Now()))
	m = updated.(logView)
	if got := m.View(); got != "\x1b[31merror\x1b[0m\x1b[0m" {
		t.Fatalf("initial output: %q", got)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString("\x1b[32mok\x1b[0m\n")
	_ = f.Close()
	if err != nil {
		t.Fatal(err)
	}
	updated, _ = m.Update(logTick(time.Now()))
	m = updated.(logView)
	want := "\x1b[31merror\x1b[0m\n\x1b[32mok\x1b[0m\x1b[0m"
	if got := m.View(); got != want {
		t.Fatalf("appended output: %q, want %q", got, want)
	}
}

func TestLogViewTemporaryEnterAndClear(t *testing.T) {
	dir := t.TempDir()
	path, spec := filepath.Join(dir, "output.log"), filepath.Join(dir, "view.json")
	original := "first\nsecond\n"
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(spec, viewSpec{LogPath: path}); err != nil {
		t.Fatal(err)
	}
	m := logView{spec: spec, height: 3, width: 80, follow: true}
	tick := func() { updated, _ := m.Update(logTick(time.Now())); m = updated.(logView) }
	key := func(k tea.KeyType) { updated, _ := m.Update(tea.KeyMsg{Type: k}); m = updated.(logView) }
	tick()
	key(tea.KeyEnter)
	if got := m.View(); got != "first\nsecond\n" {
		t.Fatalf("enter: %q", got)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteString("third\n"); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	tick()
	if got := m.View(); got != "second\n\nthird" {
		t.Fatalf("output after enter: %q", got)
	}
	key(tea.KeyCtrlL)
	if got := strings.TrimSpace(m.View()); got != "" {
		t.Fatalf("clear: %q", got)
	}
	f, err = os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteString("fourth\n"); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	tick()
	if got := m.View(); !strings.HasSuffix(got, "fourth") || strings.Contains(got, "third") {
		t.Fatalf("output after clear: %q", got)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != original+"third\nfourth\n" {
		t.Fatalf("log file changed: %q %v", got, err)
	}
	// A new view of the same log has no temporary markers.
	fresh := logView{spec: spec, height: 10, width: 80, follow: true}
	updated, _ := fresh.Update(logTick(time.Now()))
	fresh = updated.(logView)
	if got := fresh.View(); got != "first\nsecond\nthird\nfourth" {
		t.Fatalf("reopened: %q", got)
	}
	key(tea.KeyCtrlK)
	if got := strings.TrimSpace(m.View()); got != "" {
		t.Fatalf("ctrl+k: %q", got)
	}
}

func TestLogViewEnterInPartialLine(t *testing.T) {
	dir := t.TempDir()
	path, spec := filepath.Join(dir, "output.log"), filepath.Join(dir, "view.json")
	if err := os.WriteFile(path, []byte("partial"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(spec, viewSpec{LogPath: path}); err != nil {
		t.Fatal(err)
	}
	m := logView{spec: spec, height: 5, width: 80, follow: true}
	updated, _ := m.Update(logTick(time.Now()))
	m = updated.(logView)
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(logView)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString("rest\n")
	_ = f.Close()
	if err != nil {
		t.Fatal(err)
	}
	updated, _ = m.Update(logTick(time.Now()))
	m = updated.(logView)
	if got := m.View(); got != "partial\nrest" {
		t.Fatalf("partial output: %q", got)
	}
}

func TestLogViewEmptyAndSwitchPreservesTemporarySpacing(t *testing.T) {
	dir := t.TempDir()
	first, second, spec := filepath.Join(dir, "first"), filepath.Join(dir, "second"), filepath.Join(dir, "view.json")
	if err := os.WriteFile(first, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(second, []byte("other\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(spec, viewSpec{LogPath: first}); err != nil {
		t.Fatal(err)
	}
	m := logView{spec: spec, height: 3, width: 80, follow: true}
	updated, _ := m.Update(logTick(time.Now()))
	m = updated.(logView)
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(logView)
	if err := os.WriteFile(first, []byte("new\n"), 0600); err != nil {
		t.Fatal(err)
	}
	updated, _ = m.Update(logTick(time.Now()))
	m = updated.(logView)
	if got := m.View(); got != "\nnew" {
		t.Fatalf("empty log and enter: %q", got)
	}
	if err := writeJSON(spec, viewSpec{LogPath: second}); err != nil {
		t.Fatal(err)
	}
	updated, _ = m.Update(logTick(time.Now()))
	m = updated.(logView)
	if got := m.View(); got != "other" {
		t.Fatalf("switch: %q", got)
	}
	if err := writeJSON(spec, viewSpec{LogPath: first}); err != nil {
		t.Fatal(err)
	}
	updated, _ = m.Update(logTick(time.Now()))
	m = updated.(logView)
	if got := m.View(); got != "\nnew" {
		t.Fatalf("switch back: %q", got)
	}
}

func TestLogViewClearPersistsAcrossProcessSwitches(t *testing.T) {
	dir := t.TempDir()
	first, second, spec := filepath.Join(dir, "first"), filepath.Join(dir, "second"), filepath.Join(dir, "view.json")
	for path, content := range map[string]string{first: "first\n", second: "second\n"} {
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := writeJSON(spec, viewSpec{LogPath: first}); err != nil {
		t.Fatal(err)
	}
	m := logView{spec: spec, height: 3, width: 80, follow: true}
	tick := func() { updated, _ := m.Update(logTick(time.Now())); m = updated.(logView) }
	switchTo := func(path string) {
		t.Helper()
		if err := writeJSON(spec, viewSpec{LogPath: path}); err != nil {
			t.Fatal(err)
		}
		tick()
	}
	tick()
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyCtrlL})
	m = updated.(logView)
	switchTo(second)
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(logView)
	switchTo(first)
	if got := strings.TrimSpace(m.View()); got != "" {
		t.Fatalf("clear lost on switching back: %q", got)
	}
	switchTo(second)
	if got := m.View(); got != "second\n" {
		t.Fatalf("spacing lost on switching back: %q", got)
	}
	// Closing and reopening the pane creates a fresh model.
	fresh := logView{spec: spec, height: 3, width: 80, follow: true}
	updated, _ = fresh.Update(logTick(time.Now()))
	if got := updated.(logView).View(); got != "second" {
		t.Fatalf("reopened pane retained spacing: %q", got)
	}
	// Truncation invalidates offsets saved for a process while it was hidden.
	if err := os.WriteFile(first, []byte("x\n"), 0600); err != nil {
		t.Fatal(err)
	}
	switchTo(first)
	if got := m.View(); got != "x" {
		t.Fatalf("truncated file retained stale clear offsets: %q", got)
	}
}

func TestLogViewTemporarySpacingWithPagedScroll(t *testing.T) {
	dir := t.TempDir()
	path, spec := filepath.Join(dir, "output.log"), filepath.Join(dir, "view.json")
	var data strings.Builder
	for i := 0; i < 300; i++ {
		fmt.Fprintf(&data, "line %03d\n", i)
	}
	if err := os.WriteFile(path, []byte(data.String()), 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(spec, viewSpec{LogPath: path}); err != nil {
		t.Fatal(err)
	}
	m := logView{spec: spec, height: 3, width: 80, follow: true}
	updated, _ := m.Update(logTick(time.Now()))
	m = updated.(logView)
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlL})
	m = updated.(logView)
	if got := strings.TrimSpace(m.View()); got != "" {
		t.Fatalf("clear: %q", got)
	}
	m.scroll(-3)
	if got := m.View(); !strings.Contains(got, "line 299") {
		t.Fatalf("scrollback: %q", got)
	}
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnd})
	m = updated.(logView)
	if got := strings.TrimSpace(m.View()); got != "" {
		t.Fatalf("end after clear: %q", got)
	}
}

func TestLogDecorationMatchesReference(t *testing.T) {
	// Compare the indexed implementation with a simple scan across many page
	// boundaries and marker positions, including empty and partial log lines.
	rng := rand.New(rand.NewSource(42))
	for iteration := 0; iteration < 500; iteration++ {
		start := int64(rng.Intn(5))
		p := logPage{start: start, end: start}
		for i := 0; i < 20; i++ {
			raw := strings.Repeat("x", rng.Intn(7)) + "\n"
			p.raw = append(p.raw, raw)
			p.lines = append(p.lines, strings.TrimSuffix(raw, "\n"))
			p.end += int64(len(raw))
		}
		spaces := []logSpace{}
		for offset := int64(0); offset <= p.end+5; offset++ {
			if rng.Intn(7) == 0 {
				spaces = append(spaces, logSpace{offset: offset, lines: 1 + rng.Intn(3)})
			}
		}
		if len(spaces) == 0 {
			continue
		}
		want := referenceDecoratedLines(p, spaces)
		got := (&logView{spaces: spaces}).decorate(p).lines
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("iteration %d: got %#v, want %#v (page %d:%d, spaces %#v)", iteration, got, want, p.start, p.end, spaces)
		}
	}
}

func referenceDecoratedLines(p logPage, spaces []logSpace) []string {
	var lines []string
	pos := p.start
	for _, raw := range p.raw {
		end, start := pos+int64(len(raw)), pos
		for _, space := range spaces {
			if space.offset <= pos || space.offset > end {
				continue
			}
			part := raw[start-pos : space.offset-pos]
			lines = append(lines, strings.TrimSuffix(strings.TrimSuffix(part, "\n"), "\r"))
			for i := 1; i < space.lines; i++ {
				lines = append(lines, "")
			}
			start = space.offset
		}
		if start < end {
			lines = append(lines, strings.TrimSuffix(strings.TrimSuffix(raw[start-pos:], "\n"), "\r"))
		} else {
			lines = append(lines, "")
		}
		pos = end
	}
	if p.start == 0 {
		for _, space := range spaces {
			if space.offset == 0 {
				lines = append(make([]string, space.lines), lines...)
			}
		}
	}
	return lines
}

func TestLogViewRepeatedClearDoesNotAccumulateBlankLines(t *testing.T) {
	dir := t.TempDir()
	path, spec := filepath.Join(dir, "output.log"), filepath.Join(dir, "view.json")
	if err := os.WriteFile(path, []byte("original\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(spec, viewSpec{LogPath: path}); err != nil {
		t.Fatal(err)
	}
	m := logView{spec: spec, height: 5, width: 80, follow: true}
	updated, _ := m.Update(logTick(time.Now()))
	m = updated.(logView)
	for i := 0; i < 100; i++ {
		updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlL})
		m = updated.(logView)
	}
	if len(m.spaces) != 1 || m.spaces[0].lines != 5 || m.lineCount() != 6 {
		t.Fatalf("repeated clear accumulated spacing: %#v, %d lines", m.spaces, m.lineCount())
	}
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = updated.(logView)
	if m.spaces[0].lines != 6 {
		t.Fatalf("enter lost after clearing: %#v", m.spaces)
	}
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyCtrlL})
	m = updated.(logView)
	if m.spaces[0].lines != 6 {
		t.Fatalf("clear discarded Enter spacing: %#v", m.spaces)
	}
}
