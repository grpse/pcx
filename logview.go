package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

const logPageLines = 128

type logPage struct {
	start, end int64
	lines      []string
}

// readLogPage reads complete logical lines beginning at a known line boundary.
func readLogPage(f *os.File, start, end int64) (logPage, error) {
	p := logPage{start: start, end: start}
	r := bufio.NewReader(io.NewSectionReader(f, start, end-start))
	for len(p.lines) < logPageLines {
		line, err := r.ReadString('\n')
		if len(line) > 0 {
			p.end += int64(len(line))
			p.lines = append(p.lines, strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r"))
		}
		if err != nil {
			if err == io.EOF {
				return p, nil
			}
			return p, err
		}
	}
	return p, nil
}

// previousLogPage finds the preceding page by scanning backward in bounded chunks.
func previousLogPage(f *os.File, end int64) (logPage, error) {
	start := end
	count := 0
	buf := make([]byte, 8192)
	for start > 0 {
		n := int64(len(buf))
		if n > start {
			n = start
		}
		start -= n
		chunk := buf[:n]
		if _, err := f.ReadAt(chunk, start); err != nil {
			return logPage{}, err
		}
		for i := len(chunk) - 1; i >= 0; i-- {
			pos := start + int64(i)
			if chunk[i] == '\n' && pos != end-1 {
				count++
				if count == logPageLines {
					return readLogPage(f, pos+1, end)
				}
			}
		}
	}
	return readLogPage(f, 0, end)
}

type logTick time.Time

func nextLogTick() tea.Cmd {
	return tea.Tick(100*time.Millisecond, func(t time.Time) tea.Msg { return logTick(t) })
}

type logView struct {
	spec, path         string
	pages              []logPage
	top, width, height int
	left               int
	size               int64
	follow             bool
	err                error
}

func (m logView) Init() tea.Cmd { return nextLogTick() }
func (m *logView) lineCount() int {
	n := 0
	for _, p := range m.pages {
		n += len(p.lines)
	}
	return n
}
func (m *logView) reset(f *os.File, size int64) {
	m.pages = nil
	m.top = 0
	m.size = size
	if size > 0 {
		p, err := previousLogPage(f, size)
		m.err = err
		if err == nil {
			m.pages = []logPage{p}
		}
	}
	m.bottom(f)
}
func (m *logView) bottom(f *os.File) {
	h := m.height
	if h < 1 {
		h = 1
	}
	for m.lineCount() < h && len(m.pages) > 0 && m.pages[0].start > 0 {
		p, err := previousLogPage(f, m.pages[0].start)
		if err != nil {
			m.err = err
			break
		}
		m.pages = append([]logPage{p}, m.pages...)
	}
	m.top = m.lineCount() - h
	if m.top < 0 {
		m.top = 0
	}
	m.follow = true
	m.evict()
}
func (m *logView) evict() {
	// Keep the visible pages and at most two pages on either side.
	if len(m.pages) == 0 {
		return
	}
	first, last, offset := -1, -1, 0
	h := m.height
	if h < 1 {
		h = 1
	}
	for i, p := range m.pages {
		if offset+len(p.lines) > m.top && offset < m.top+h {
			if first < 0 {
				first = i
			}
			last = i
		}
		offset += len(p.lines)
	}
	if first < 0 {
		return
	}
	drop := first - 2
	if drop < 0 {
		drop = 0
	}
	for i := 0; i < drop; i++ {
		m.top -= len(m.pages[i].lines)
	}
	end := last + 3
	if end > len(m.pages) {
		end = len(m.pages)
	}
	m.pages = append([]logPage(nil), m.pages[drop:end]...)
}
func (m *logView) scroll(delta int) {
	f, err := os.Open(m.path)
	if err != nil {
		m.err = err
		return
	}
	defer f.Close()
	if delta < 0 {
		for m.top+delta < 0 && len(m.pages) > 0 && m.pages[0].start > 0 {
			p, e := previousLogPage(f, m.pages[0].start)
			if e != nil {
				m.err = e
				break
			}
			m.pages = append([]logPage{p}, m.pages...)
			m.top += len(p.lines)
		}
	} else {
		h := m.height
		if h < 1 {
			h = 1
		}
		for m.top+delta+h > m.lineCount() && len(m.pages) > 0 && m.pages[len(m.pages)-1].end < m.size {
			p, e := readLogPage(f, m.pages[len(m.pages)-1].end, m.size)
			if e != nil || len(p.lines) == 0 {
				m.err = e
				break
			}
			m.pages = append(m.pages, p)
		}
	}
	m.top += delta
	if m.top < 0 {
		m.top = 0
	}
	max := m.lineCount() - m.height
	if max < 0 {
		max = 0
	}
	if m.top > max {
		m.top = max
	}
	m.follow = len(m.pages) == 0 || (m.pages[len(m.pages)-1].end == m.size && m.top == max)
	m.evict()
}
func (m logView) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		if m.follow {
			if f, e := os.Open(m.path); e == nil {
				m.bottom(f)
				f.Close()
			}
		} else {
			m.scroll(0)
		}
	case tea.KeyMsg:
		switch msg.String() {
		case "up", "k":
			m.scroll(-1)
		case "down", "j":
			m.scroll(1)
		case "left", "h":
			if m.left > 0 {
				m.left--
			}
		case "right", "l":
			m.left++
		case "home", "g":
			if f, e := os.Open(m.path); e == nil {
				p, err := readLogPage(f, 0, m.size)
				f.Close()
				if err != nil {
					m.err = err
				} else {
					m.pages = []logPage{p}
					m.top, m.left, m.follow = 0, 0, false
					m.scroll(0)
				}
			}
		case "pgup":
			m.scroll(-m.height)
		case "pgdown":
			m.scroll(m.height)
		case "end", "G":
			if f, e := os.Open(m.path); e == nil {
				m.reset(f, m.size)
				f.Close()
			}
		case "ctrl+c", "q":
			return m, tea.Quit
		}
	case logTick:
		var spec viewSpec
		if readJSON(m.spec, &spec) != nil {
			return m, tea.Quit
		}
		changed := spec.LogPath != m.path
		if changed {
			m.path = spec.LogPath
			m.pages = nil
			m.left = 0
			m.size = 0
			m.follow = true
			m.err = nil
		}
		f, e := os.Open(m.path)
		if e != nil {
			m.err = e
		} else {
			info, e := f.Stat()
			if e != nil {
				m.err = e
			} else if changed || info.Size() < m.size || (m.follow && info.Size() != m.size) {
				m.err = nil
				m.reset(f, info.Size())
			} else if info.Size() != m.size {
				// Refresh the last page if it included a partial line at the old EOF.
				old := m.size
				m.size = info.Size()
				if len(m.pages) > 0 && m.pages[len(m.pages)-1].end == old {
					i := len(m.pages) - 1
					p, e := readLogPage(f, m.pages[i].start, m.size)
					if e == nil {
						m.pages[i] = p
					} else {
						m.err = e
					}
				}
			}
			f.Close()
		}
		return m, nextLogTick()
	}
	return m, nil
}
func (m logView) View() string {
	if m.err != nil {
		return m.err.Error()
	}
	if len(m.pages) == 0 {
		return "No output yet. Waiting for output…"
	}
	var b strings.Builder
	line := 0
	shown := 0
	for _, p := range m.pages {
		for _, s := range p.lines {
			if line >= m.top && shown < m.height {
				if shown > 0 {
					b.WriteByte('\n')
				}
				// Output may contain cursor movement and other terminal controls. Treat
				// the log as text so those controls cannot overwrite the view.
				s = strings.Map(func(r rune) rune {
					if r == '\t' {
						return ' '
					}
					if r < 32 || r == 127 {
						return -1
					}
					return r
				}, ansi.Strip(s))
				if m.width > 0 {
					s = ansi.Cut(s, m.left, m.left+m.width)
				}
				b.WriteString(s)
				shown++
			}
			line++
		}
	}
	return b.String()
}
func runView(path string) int {
	defer os.Remove(path)
	_, err := tea.NewProgram(logView{spec: path, follow: true}, tea.WithAltScreen()).Run()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}
