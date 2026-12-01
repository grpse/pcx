package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

const logPageLines = 128

type logPage struct {
	start, end int64
	lines      []string
	raw        []string
}

type logSpace struct {
	offset int64
	lines  int
}

type logDisplayState struct {
	spaces []logSpace
	size   int64
}

// readLogPage reads complete logical lines beginning at a known line boundary.
func readLogPage(f *os.File, start, end int64) (logPage, error) {
	p := logPage{start: start, end: start}
	r := bufio.NewReader(io.NewSectionReader(f, start, end-start))
	for len(p.lines) < logPageLines {
		line, err := r.ReadString('\n')
		if len(line) > 0 {
			p.end += int64(len(line))
			p.raw = append(p.raw, line)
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
	spaces             []logSpace
	displayStates      map[string]logDisplayState
}

// Insert viewer-only line breaks at the file offsets where keys were pressed.
// The captured bytes remain unchanged, and the markers live only in this view.
func (m *logView) decorate(p logPage) logPage {
	if len(m.spaces) == 0 {
		return p
	}
	// Markers are added in file-offset order. Ignore markers outside this
	// page rather than scanning the entire history for each displayed line.
	first := sort.Search(len(m.spaces), func(i int) bool { return m.spaces[i].offset >= p.start })
	last := sort.Search(len(m.spaces), func(i int) bool { return m.spaces[i].offset > p.end })
	if first == last {
		return p
	}
	spaces := m.spaces[first:last]
	var lines []string
	pos := p.start
	spaceIndex := 0
	for _, raw := range p.raw {
		end := pos + int64(len(raw))
		start := pos
		for spaceIndex < len(spaces) && spaces[spaceIndex].offset <= pos {
			spaceIndex++
		}
		for spaceIndex < len(spaces) && spaces[spaceIndex].offset <= end {
			space := spaces[spaceIndex]
			part := raw[start-pos : space.offset-pos]
			part = strings.TrimSuffix(strings.TrimSuffix(part, "\n"), "\r")
			lines = append(lines, part)
			for i := 0; i < space.lines-1; i++ {
				lines = append(lines, "")
			}
			start = space.offset
			spaceIndex++
		}
		if start < end {
			part := raw[start-pos:]
			lines = append(lines, strings.TrimSuffix(strings.TrimSuffix(part, "\n"), "\r"))
		} else if start == end {
			// The last inserted break has an empty line after it.
			lines = append(lines, "")
		}
		pos = end
	}
	// A key press on an empty file has no log line to attach to.
	if p.start == 0 {
		for _, space := range spaces {
			if space.offset == 0 {
				lines = append(make([]string, space.lines), lines...)
			}
		}
	}
	p.lines = lines
	return p
}

func (m *logView) page(f *os.File, start, end int64) (logPage, error) {
	p, err := readLogPage(f, start, end)
	return m.decorate(p), err
}
func (m *logView) previousPage(f *os.File, end int64) (logPage, error) {
	p, err := previousLogPage(f, end)
	return m.decorate(p), err
}

func (m *logView) addSpace(lines int, clear bool) {
	if m.path == "" {
		return
	}
	f, err := os.Open(m.path)
	if err != nil {
		m.err = err
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		m.err = err
		return
	}
	if info.Size() < m.size {
		m.spaces = nil
	}
	if n := len(m.spaces); n > 0 && m.spaces[n-1].offset == info.Size() {
		if clear {
			// Clearing an already blank screen does not add unbounded empty
			// scrollback; existing Enter presses still count toward the clear.
			if m.spaces[n-1].lines < lines {
				m.spaces[n-1].lines = lines
			}
		} else {
			m.spaces[n-1].lines += lines
		}
	} else {
		m.spaces = append(m.spaces, logSpace{offset: info.Size(), lines: lines})
	}
	m.reset(f, info.Size())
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
		p, err := m.previousPage(f, size)
		m.err = err
		if err == nil {
			m.pages = []logPage{p}
		}
	} else if len(m.spaces) > 0 {
		m.pages = []logPage{m.decorate(logPage{})}
	}
	m.bottom(f)
}
func (m *logView) bottom(f *os.File) {
	h := m.height
	if h < 1 {
		h = 1
	}
	for m.lineCount() < h && len(m.pages) > 0 && m.pages[0].start > 0 {
		p, err := m.previousPage(f, m.pages[0].start)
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
			p, e := m.previousPage(f, m.pages[0].start)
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
			p, e := m.page(f, m.pages[len(m.pages)-1].end, m.size)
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

// Bubble Tea v1 exposes unsupported CSI sequences as an unexported byte-slice
// message. Decode only its Kitty keyboard messages for shortcuts used here.
// This can be removed when the viewer uses a version with public key modifiers.
func viewKittyKey(msg tea.Msg) (tea.KeyMsg, bool) {
	v := reflect.ValueOf(msg)
	if !v.IsValid() || v.Type().PkgPath() != "github.com/charmbracelet/bubbletea" ||
		v.Type().Name() != "unknownCSISequenceMsg" || v.Kind() != reflect.Slice {
		return tea.KeyMsg{}, false
	}
	seq := string(v.Bytes())
	if !strings.HasPrefix(seq, "\x1b[") || !strings.HasSuffix(seq, "u") {
		return tea.KeyMsg{}, false
	}
	parts := strings.Split(seq[2:len(seq)-1], ";")
	if len(parts) != 2 {
		return tea.KeyMsg{}, false
	}
	key, err := strconv.Atoi(parts[0])
	if err != nil {
		return tea.KeyMsg{}, false
	}
	modifierParts := strings.Split(parts[1], ":")
	if len(modifierParts) > 2 || (len(modifierParts) == 2 && modifierParts[1] != "1" && modifierParts[1] != "2") {
		return tea.KeyMsg{}, false
	}
	modifier, err := strconv.Atoi(modifierParts[0])
	if err != nil || modifier < 1 {
		return tea.KeyMsg{}, false
	}
	// Ignore Num Lock and Caps Lock; reject unrelated modifier combinations.
	mods := (modifier - 1) &^ (64 | 128)
	switch {
	case key == 'k' && mods == 8: // Super is Command on macOS.
		return tea.KeyMsg{Type: tea.KeyCtrlL}, true
	case key == 'k' && mods == 4:
		return tea.KeyMsg{Type: tea.KeyCtrlK}, true
	case key == 'l' && mods == 4:
		return tea.KeyMsg{Type: tea.KeyCtrlL}, true
	case key == 'c' && mods == 4:
		return tea.KeyMsg{Type: tea.KeyCtrlC}, true
	}
	return tea.KeyMsg{}, false
}

func (m logView) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := viewKittyKey(msg); ok {
		msg = key
	}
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
		case "enter":
			m.addSpace(1, false)
		case "ctrl+l", "ctrl+k":
			lines := m.height
			if lines < 1 {
				lines = 1
			}
			m.addSpace(lines, true)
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
				p, err := m.page(f, 0, m.size)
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
			if m.displayStates == nil {
				m.displayStates = make(map[string]logDisplayState)
			}
			if m.path != "" {
				m.displayStates[m.path] = logDisplayState{spaces: m.spaces, size: m.size}
			}
			state := m.displayStates[spec.LogPath]
			m.path = spec.LogPath
			m.pages = nil
			m.left = 0
			m.size = state.size
			m.follow = true
			m.err = nil
			m.spaces = state.spaces
		}
		f, e := os.Open(m.path)
		if e != nil {
			m.err = e
		} else {
			info, e := f.Stat()
			if e != nil {
				m.err = e
			} else if changed || info.Size() < m.size || (m.follow && info.Size() != m.size) {
				if info.Size() < m.size {
					m.spaces = nil
				}
				m.err = nil
				m.reset(f, info.Size())
			} else if info.Size() != m.size {
				// Refresh the last page if it included a partial line at the old EOF.
				old := m.size
				m.size = info.Size()
				if len(m.pages) > 0 && m.pages[len(m.pages)-1].end == old {
					i := len(m.pages) - 1
					p, e := m.page(f, m.pages[i].start, m.size)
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

// Keep SGR styling while discarding cursor movement, terminal control strings,
// and other commands that could corrupt the view.
func cleanLogLine(s string) (string, bool) {
	var out strings.Builder
	var state byte
	styled := false
	for len(s) > 0 {
		seq, _, n, next := ansi.DecodeSequence(s, state, nil)
		if n == 0 {
			break
		}
		state = next
		s = s[n:]
		if strings.HasPrefix(seq, "\x1b[") && strings.HasSuffix(seq, "m") && state == ansi.NormalState {
			valid := true
			for _, c := range seq[2 : len(seq)-1] {
				if (c < '0' || c > '9') && c != ';' && c != ':' {
					valid = false
					break
				}
			}
			if valid {
				out.WriteString(seq)
				styled = true
			}
		} else if seq == "\t" {
			out.WriteByte(' ')
		} else if state == ansi.NormalState && len(seq) > 0 && (seq[0] >= 0x20 && seq[0] < 0x7f || seq[0] >= 0xc0) {
			out.WriteString(seq)
		}
	}
	return out.String(), styled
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
	styled := false
	for _, p := range m.pages {
		for _, s := range p.lines {
			if line >= m.top && shown < m.height {
				if shown > 0 {
					b.WriteByte('\n')
				}
				var hasStyle bool
				s, hasStyle = cleanLogLine(s)
				styled = styled || hasStyle
				if m.width > 0 {
					s = ansi.Cut(s, m.left, m.left+m.width)
				}
				b.WriteString(s)
				shown++
			}
			line++
		}
	}
	if styled {
		b.WriteString("\x1b[0m")
	}
	return b.String()
}

// Keep Kitty keyboard mode scoped to the alternate screen. Embedding the file
// preserves its descriptor for Bubble Tea's terminal size and raw-mode checks.
type viewTerminalOutput struct{ *os.File }

func (out viewTerminalOutput) Write(p []byte) (int, error) {
	if string(p) == ansi.SetAltScreenSaveCursorMode || string(p) == ansi.ResetAltScreenSaveCursorMode {
		return out.WriteString(string(p))
	}
	return out.File.Write(p)
}

func (out viewTerminalOutput) WriteString(s string) (int, error) {
	originalLen := len(s)
	switch s {
	case ansi.SetAltScreenSaveCursorMode:
		s += "\x1b[>1u"
	case ansi.ResetAltScreenSaveCursorMode:
		s = "\x1b[<u" + s
	}
	if _, err := out.File.WriteString(s); err != nil {
		return 0, err
	}
	return originalLen, nil
}

func runView(path string) int {
	defer os.Remove(path)
	_, err := tea.NewProgram(logView{spec: path, follow: true}, tea.WithAltScreen(), tea.WithOutput(viewTerminalOutput{os.Stdout})).Run()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}
