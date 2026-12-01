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

// The fixture is larger than the viewer's page cache, with colors and varied
// lines representative of typical development-server output.
func benchmarkLogView(b *testing.B) (string, string) {
	b.Helper()
	dir := b.TempDir()
	path, spec := filepath.Join(dir, "output.log"), filepath.Join(dir, "view.json")
	f, err := os.Create(path)
	if err != nil {
		b.Fatal(err)
	}
	line := "\x1b[32mINFO\x1b[0m request completed method=GET status=200 elapsed=12ms path=/api/items\n"
	for i := 0; i < 100000; i++ {
		if _, err := f.WriteString(line); err != nil {
			b.Fatal(err)
		}
	}
	if err := f.Close(); err != nil {
		b.Fatal(err)
	}
	if err := writeJSON(spec, viewSpec{LogPath: path}); err != nil {
		b.Fatal(err)
	}
	return path, spec
}

func BenchmarkLogViewRender(b *testing.B) {
	_, spec := benchmarkLogView(b)
	m := logView{spec: spec, height: 40, width: 120, follow: true}
	updated, _ := m.Update(logTick(time.Now()))
	m = updated.(logView)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = m.View()
	}
}

func BenchmarkLogViewOpen(b *testing.B) {
	_, spec := benchmarkLogView(b)
	msg := logTick(time.Now())
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		m := logView{spec: spec, height: 40, width: 120, follow: true}
		_, _ = m.Update(msg)
	}
}

func BenchmarkLogViewSwitch(b *testing.B) {
	path, first := benchmarkLogView(b)
	secondPath := filepath.Join(filepath.Dir(path), "other.log")
	if err := os.WriteFile(secondPath, []byte(strings.Repeat("other log line\n", 200)), 0600); err != nil {
		b.Fatal(err)
	}
	second := filepath.Join(filepath.Dir(path), "other.json")
	if err := writeJSON(second, viewSpec{LogPath: secondPath}); err != nil {
		b.Fatal(err)
	}
	m := logView{spec: first, height: 40, width: 120, follow: true}
	updated, _ := m.Update(logTick(time.Now()))
	m = updated.(logView)
	m.addSpace(1, false)
	msg := logTick(time.Now())
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if i%2 == 0 {
			m.spec = second
		} else {
			m.spec = first
		}
		updated, _ = m.Update(msg)
		m = updated.(logView)
	}
}

func BenchmarkLogViewClear(b *testing.B) {
	_, spec := benchmarkLogView(b)
	m := logView{spec: spec, height: 40, width: 120, follow: true}
	updated, _ := m.Update(logTick(time.Now()))
	base := updated.(logView)
	key := tea.KeyMsg{Type: tea.KeyCtrlL}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		m := base
		_, _ = m.Update(key)
	}
}

func BenchmarkLogViewEnter(b *testing.B) {
	_, spec := benchmarkLogView(b)
	m := logView{spec: spec, height: 40, width: 120, follow: true}
	updated, _ := m.Update(logTick(time.Now()))
	base := updated.(logView)
	key := tea.KeyMsg{Type: tea.KeyEnter}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		m := base
		_, _ = m.Update(key)
	}
}

func BenchmarkLogViewRepeatedClear(b *testing.B) {
	_, spec := benchmarkLogView(b)
	m := logView{spec: spec, height: 40, width: 120, follow: true}
	updated, _ := m.Update(logTick(time.Now()))
	m = updated.(logView)
	key := tea.KeyMsg{Type: tea.KeyCtrlL}
	updated, _ = m.Update(key)
	m = updated.(logView)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		updated, _ = m.Update(key)
		m = updated.(logView)
	}
}

func BenchmarkLogViewDecorateMarkers(b *testing.B) {
	line := "sample log output with colors\n"
	for _, count := range []int{0, 100, 10000} {
		b.Run(fmt.Sprintf("markers_%d", count), func(b *testing.B) {
			p := logPage{start: 1000000}
			for i := 0; i < logPageLines; i++ {
				p.raw = append(p.raw, line)
				p.lines = append(p.lines, strings.TrimSuffix(line, "\n"))
			}
			p.end = p.start + int64(logPageLines*len(line))
			m := logView{}
			for i := 0; i < count; i++ {
				m.spaces = append(m.spaces, logSpace{offset: int64(i * 100), lines: 1})
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				_ = m.decorate(p)
			}
		})
	}
}

func BenchmarkLogViewDecorateDenseMarkers(b *testing.B) {
	line := "sample log output with colors\n"
	p := logPage{start: 0}
	for i := 0; i < logPageLines; i++ {
		p.raw = append(p.raw, line)
		p.lines = append(p.lines, strings.TrimSuffix(line, "\n"))
	}
	p.end = int64(logPageLines * len(line))
	m := logView{}
	for i := 1; i <= 1000; i++ {
		m.spaces = append(m.spaces, logSpace{offset: int64(i * 3), lines: 1})
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = m.decorate(p)
	}
}
