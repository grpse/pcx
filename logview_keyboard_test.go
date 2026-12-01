package main

import (
	"context"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

type keyboardProbe struct{ keys []tea.KeyType }

func (m keyboardProbe) Init() tea.Cmd { return nil }
func (m keyboardProbe) View() string  { return "" }
func (m keyboardProbe) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := viewKittyKey(msg); ok {
		m.keys = append(m.keys, key.Type)
	}
	if key, ok := msg.(tea.KeyMsg); ok && key.String() == "q" {
		return m, tea.Quit
	}
	return m, nil
}

func TestViewKittyKeyThroughBubbleTeaInput(t *testing.T) {
	// Super+k, caps-lock+super+k, Ctrl+L/K/C, then combinations and releases
	// that must not trigger an action. Use the real Bubble Tea decoder because
	// its unrecognized CSI message is deliberately not exported.
	input := "\x1b[107;9u\x1b[107;73u\x1b[108;5u\x1b[107;5u\x1b[99;5u" +
		"\x1b[107;13u\x1b[107;9:3u\x1b[2Jq"
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	p := tea.NewProgram(keyboardProbe{}, tea.WithInput(strings.NewReader(input)), tea.WithoutRenderer(), tea.WithContext(ctx), tea.WithoutSignalHandler())
	model, err := p.Run()
	if err != nil {
		t.Fatal(err)
	}
	want := []tea.KeyType{tea.KeyCtrlL, tea.KeyCtrlL, tea.KeyCtrlL, tea.KeyCtrlK, tea.KeyCtrlC}
	if got := model.(keyboardProbe).keys; !reflect.DeepEqual(got, want) {
		t.Fatalf("decoded shortcuts %v, want %v", got, want)
	}
}

func TestViewTerminalOutputScopesKeyboardMode(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "terminal-output")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	out := viewTerminalOutput{f}
	for _, part := range []string{ansi.SetAltScreenSaveCursorMode, "normal", ansi.ResetAltScreenSaveCursorMode} {
		if n, err := out.WriteString(part); err != nil || n != len(part) {
			t.Fatalf("write %q: %d, %v", part, n, err)
		}
	}
	got, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	want := ansi.SetAltScreenSaveCursorMode + "\x1b[>1u" + "normal" + "\x1b[<u" + ansi.ResetAltScreenSaveCursorMode
	if string(got) != want {
		t.Fatalf("terminal output %q, want %q", got, want)
	}
}
