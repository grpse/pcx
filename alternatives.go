package main

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/charmbracelet/x/ansi"
)

// Alternative is an individually managed run of an edited config command.
// Group is the unexpanded, trimmed command key shared across worktrees.
type Alternative struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Group   string `json:"group"`
	Command string `json:"command"`
	Shell   string `json:"shell,omitempty"`
	Session string `json:"session"`
	WorkDir string `json:"work_dir"`
	Process Proc   `json:"process"`
	Window  Window `json:"window"`
}

func (s *Session) Alternatives(name string) ([]Alternative, error) {
	type result struct {
		values []Alternative
		err    error
	}
	r, err := sessionCall(s, func() result { a, e := s.alternatives(name); return result{a, e} })
	if err != nil {
		return nil, err
	}
	return r.values, r.err
}

func (s *Session) alternatives(name string) ([]Alternative, error) {
	p := s.cfg.Processes[name]
	if p == nil {
		return nil, fmt.Errorf("unknown process %q", name)
	}
	records, err := processSessions()
	if err != nil {
		return nil, err
	}
	return alternativesFromRecords(p.commandIdentity(), records), nil
}

func alternativesFromRecords(group string, records []processSession) []Alternative {
	var out []Alternative
	for _, record := range records {
		for id, alt := range record.Alternatives {
			if alt.Group != group {
				continue
			}
			alt.Session = record.Name
			if alt.Shell == "" {
				alt.Shell = record.Shell
			}
			alt.Window = windowState(record.Runs[id])
			out = append(out, alt)
		}
	}
	sortAlternatives(out)
	return out
}

func sortAlternatives(alts []Alternative) {
	slices.SortFunc(alts, func(a, b Alternative) int { return strings.Compare(a.ID, b.ID) })
}

func (s *Session) StartAlternative(name, command string) (Alternative, error) {
	type result struct {
		alt Alternative
		err error
	}
	r, err := sessionCall(s, func() result { a, e := s.startAlternative(name, command); return result{a, e} })
	if err != nil {
		return Alternative{}, err
	}
	return r.alt, r.err
}

func (s *Session) startAlternative(name, command string) (Alternative, error) {
	p := s.cfg.Processes[name]
	if p == nil {
		return Alternative{}, fmt.Errorf("unknown process %q", name)
	}
	if strings.TrimSpace(command) == "" {
		return Alternative{}, fmt.Errorf("command is empty")
	}
	if _, err := s.ensure(); err != nil {
		return Alternative{}, err
	}
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return Alternative{}, err
	}
	id := hex.EncodeToString(b[:])
	proc := *p
	proc.Command = command
	proc.alternative = true
	alt := Alternative{ID: id, Name: name, Group: p.commandIdentity(), Command: command, Session: s.cfg.Name, WorkDir: proc.WorkingDir, Process: proc}
	record, err := s.record()
	if err != nil {
		return Alternative{}, err
	}
	proc.Command = expandWithEnvironment(command, s.cfg.Vars, record.Environment)
	alt.Process = proc
	alt.Shell = record.Shell
	proc.launchShell = alt.Shell
	if record.Alternatives == nil {
		record.Alternatives = map[string]Alternative{}
	}
	record.Alternatives[id] = alt
	if err := saveSession(record); err != nil {
		return Alternative{}, err
	}
	if err := s.launch(Window{Name: id}, &proc); err != nil {
		record, _ = s.record()
		delete(record.Alternatives, id)
		delete(record.Runs, id)
		_ = saveSession(record)
		return Alternative{}, err
	}
	record, err = s.record()
	if err != nil {
		return Alternative{}, err
	}
	alt.Window = windowState(record.Runs[id])
	return alt, nil
}

func (s *Session) findAlternative(id string) (processSession, Alternative, error) {
	records, err := processSessions()
	if err != nil {
		return processSession{}, Alternative{}, err
	}
	for _, record := range records {
		if alt, ok := record.Alternatives[id]; ok {
			alt.Session = record.Name
			alt.Window = windowState(record.Runs[id])
			return record, alt, nil
		}
	}
	return processSession{}, Alternative{}, fmt.Errorf("unknown instance %q", id)
}

func (s *Session) AlternativeAction(id, action string) (Alternative, error) {
	type result struct {
		alt Alternative
		err error
	}
	r, err := sessionCall(s, func() result { a, e := s.alternativeAction(id, action); return result{a, e} })
	if err != nil {
		return Alternative{}, err
	}
	return r.alt, r.err
}
func (s *Session) alternativeAction(id, action string) (Alternative, error) {
	record, alt, err := s.findAlternative(id)
	if err != nil {
		return alt, err
	}
	w := alt.Window
	if action != "stop" && action != "kill" && action != "restart" && action != "remove" {
		return alt, fmt.Errorf("unknown action %q", action)
	}
	if !w.Dead && w.PID > 1 {
		sig := syscall.SIGTERM
		if action == "kill" {
			sig = syscall.SIGKILL
		}
		signalManaged(w, sig)
	}
	if action != "restart" && action != "remove" {
		return alt, nil
	}
	if !w.Dead {
		for i := 0; i < 100; i++ {
			if windowState(w).Dead {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if !windowState(w).Dead {
			signalTree(w.PID, syscall.SIGKILL)
			for i := 0; i < 100; i++ {
				if windowState(w).Dead {
					break
				}
				time.Sleep(20 * time.Millisecond)
			}
		}
		if !windowState(w).Dead {
			return alt, fmt.Errorf("instance %s did not stop", id)
		}
	}
	if action == "remove" {
		delete(record.Alternatives, id)
		delete(record.Runs, id)
		if err := saveSession(record); err != nil {
			return alt, err
		}
		alt.Window = windowState(w)
		return alt, nil
	}
	proc := alt.Process
	proc.alternative = true
	proc.launchShell = alt.Shell
	// The launch remains owned by the original session even when requested elsewhere.
	owner := *s
	cfg := *s.cfg
	cfg.Name = record.Name
	owner.cfg = &cfg
	if err := owner.launch(Window{Name: id}, &proc); err != nil {
		return alt, err
	}
	record, err = owner.record()
	if err != nil {
		return alt, err
	}
	alt.Window = windowState(record.Runs[id])
	return alt, nil
}

func (s *Session) AlternativeLogs(id string, lines int) (string, error) {
	type result struct {
		output string
		err    error
	}
	r, err := sessionCall(s, func() result {
		_, alt, e := s.findAlternative(id)
		if e != nil {
			return result{"", e}
		}
		if lines <= 0 {
			return result{"", fmt.Errorf("line count must be positive")}
		}
		out, _, e := readTail(alt.Window.LogPath, lines)
		return result{ansi.Strip(strings.ReplaceAll(string(out), "\r\n", "\n")), e}
	})
	if err != nil {
		return "", err
	}
	return r.output, r.err
}

// FollowAlternative writes the existing tail and newly appended output until the run exits.
func (s *Session) FollowAlternative(id string, lines int, out io.Writer) error {
	type result struct {
		alt Alternative
		err error
	}
	r, err := sessionCall(s, func() result { _, a, e := s.findAlternative(id); return result{a, e} })
	if err != nil {
		return err
	}
	if r.err != nil {
		return r.err
	}
	return followWindow(r.alt.Window, lines, out)
}

// FollowLogs follows the captured output of a configured process.
func (s *Session) FollowLogs(name string, lines int, out io.Writer) error {
	type result struct {
		window Window
		ok     bool
	}
	r, err := sessionCall(s, func() result { w, ok := s.ownWindows()[name]; return result{w, ok} })
	if err != nil {
		return err
	}
	if !r.ok {
		return fmt.Errorf("%s: no captured output — not started by pcx", name)
	}
	return followWindow(r.window, lines, out)
}

func followWindow(w Window, lines int, out io.Writer) error {
	if lines <= 0 {
		return fmt.Errorf("line count must be positive")
	}
	data, offset, err := readTail(w.LogPath, lines)
	if err != nil {
		return err
	}
	if _, err = io.WriteString(out, ansi.Strip(strings.ReplaceAll(string(data), "\r\n", "\n"))); err != nil {
		return err
	}
	f, err := os.Open(w.LogPath)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err = f.Seek(offset, io.SeekStart); err != nil {
		return err
	}
	buf := make([]byte, 32*1024)
	for {
		n, e := f.Read(buf)
		if n > 0 {
			if _, err = io.WriteString(out, ansi.Strip(strings.ReplaceAll(string(buf[:n]), "\r\n", "\n"))); err != nil {
				return err
			}
		}
		if e != nil && e != io.EOF {
			return e
		}
		if e == io.EOF {
			if windowState(w).Dead {
				return nil
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
}
