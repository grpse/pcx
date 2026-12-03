package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func alternativeSessions(t *testing.T) (*Session, *Session) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	load := func(dir, desc string) *Session {
		path := filepath.Join(dir, "process-compose.yml")
		text := "processes:\n  service:\n    command: '  echo config-only; sleep 200  '\n    description: " + desc + "\n    environment: ['PCX_TEST_ENV=pcx-secret-value']\n"
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadWithWorkDir(path, dir)
		if err != nil {
			t.Fatal(err)
		}
		return NewSession(cfg)
	}
	first, second := load(t.TempDir(), "one"), load(t.TempDir(), "two")
	t.Cleanup(func() { _ = first.Kill(); _ = second.Kill() })
	return first, second
}
func TestAlternativeLifecycleAcrossWorkdirs(t *testing.T) {
	first, second := alternativeSessions(t)
	alt, err := first.StartAlternative("service", "printf 'alternate-output\\n'; exec sleep 200")
	if err != nil {
		t.Fatal(err)
	}
	if alt.ID == "" || alt.Window.PID <= 1 || alt.Session != first.cfg.Name {
		t.Fatalf("started: %+v", alt)
	}
	list, err := second.Alternatives("service")
	if err != nil || len(list) != 1 || list[0].ID != alt.ID || list[0].WorkDir != first.cfg.WorkDir {
		t.Fatalf("instances: %+v err=%v", list, err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		out, e := second.AlternativeLogs(alt.ID, 20)
		if e == nil && strings.Contains(out, "alternate-output") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("logs %q: %v", out, e)
		}
		time.Sleep(20 * time.Millisecond)
	}
	restarted, err := second.AlternativeAction(alt.ID, "restart")
	if err != nil {
		t.Fatal(err)
	}
	if restarted.Window.PID <= 1 || restarted.Window.PID == alt.Window.PID || restarted.Session != first.cfg.Name {
		t.Fatalf("restart: %+v", restarted)
	}
	record, err := first.record()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := record.Runs[alt.ID]; !ok {
		t.Fatal("restarted instance moved from owner")
	}
	if _, err := second.AlternativeAction(alt.ID, "stop"); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		list, _ = second.Alternatives("service")
		if len(list) == 1 && list[0].Window.Dead {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("instance did not stop")
}
func TestAlternativeEditor(t *testing.T) {
	first, _ := alternativeSessions(t)
	empty := newModel(first.cfg, first)
	emptyModel, _ := empty.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	if emptyModel.(model).cursor < 0 {
		t.Fatal("cursor moved before rows exist")
	}
	m := newModel(first.cfg, first)
	m.build()
	m.cursor = 1
	next, _ := m.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	m = next.(model)
	if m.editing == nil || string(m.editing.text) != first.cfg.Processes["service"].Command {
		t.Fatalf("editor: %+v", m.editing)
	}
	next, _ = m.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(" --port 3001")})
	m = next.(model)
	if !strings.HasSuffix(string(m.editing.text), " --port 3001") {
		t.Fatalf("edited: %q", string(m.editing.text))
	}
	next, _ = m.key(tea.KeyMsg{Type: tea.KeySpace})
	m = next.(model)
	if !strings.HasSuffix(string(m.editing.text), " ") {
		t.Fatal("space key did not insert a space")
	}
	next, _ = m.key(tea.KeyMsg{Type: tea.KeyEsc})
	if next.(model).editing != nil {
		t.Fatal("escape did not dismiss editor")
	}
}
func TestMCPDiscoveryAndLogStream(t *testing.T) {
	first, _ := alternativeSessions(t)
	alt, err := first.StartAlternative("service", "printf 'mcp-first-line\\n'; exec sleep 200")
	if err != nil {
		t.Fatal(err)
	}
	server, client := net.Pipe()
	go serveMCP(server)
	defer client.Close()
	_ = client.SetDeadline(time.Now().Add(10 * time.Second))
	reader := bufio.NewReader(client)
	send := func(v any) {
		t.Helper()
		b, e := json.Marshal(v)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = client.Write(append(b, '\n')); e != nil {
			t.Fatal(e)
		}
	}
	recv := func() map[string]any {
		t.Helper()
		line, e := reader.ReadBytes('\n')
		if e != nil {
			t.Fatal(e)
		}
		var v map[string]any
		if e = json.Unmarshal(line, &v); e != nil {
			t.Fatal(e)
		}
		return v
	}
	send(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{"protocolVersion": "2025-06-18"}})
	if _, ok := recv()["result"]; !ok {
		t.Fatal("initialize failed")
	}
	send(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "resources/list"})
	b, _ := json.Marshal(recv())
	if !strings.Contains(string(b), "pcx://docs") {
		t.Fatalf("resources: %s", b)
	}
	send(map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/list"})
	b, _ = json.Marshal(recv())
	if !strings.Contains(string(b), "pcx_follow_logs") {
		t.Fatalf("tools: %s", b)
	}
	send(map[string]any{"jsonrpc": "2.0", "id": 4, "method": "tools/call", "params": map[string]any{"name": "pcx_follow_logs", "arguments": map[string]any{"config": first.cfg.Path, "workdir": first.cfg.WorkDir, "id": alt.ID}}})
	received := false
	for !received {
		msg := recv()
		b, _ = json.Marshal(msg)
		if strings.Contains(string(b), "mcp-first-line") {
			received = true
		}
		if _, ok := msg["error"]; ok {
			t.Fatalf("stream error: %s", b)
		}
	}
	send(map[string]any{"jsonrpc": "2.0", "method": "notifications/cancelled", "params": map[string]any{"requestId": 4}})
	response := recv()
	if fmt.Sprint(response["id"]) != "4" {
		t.Fatalf("cancellation response: %+v", response)
	}
}

func TestMCPHTTPAndSharedLifecycle(t *testing.T) {
	first, _ := alternativeSessions(t)
	alt, err := first.StartAlternative("service", "printf 'http-stream-output\\n'; exec sleep 200")
	if err != nil {
		t.Fatal(err)
	}
	unregister, err := registerMCPClient(first.cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer unregister()
	endpoint, err := ensureMCPServer()
	if err != nil {
		t.Fatal(err)
	}
	same, err := ensureMCPServer()
	if err != nil || endpoint != same {
		t.Fatalf("server not shared: %q %q %v", endpoint, same, err)
	}
	client := &http.Client{Timeout: 8 * time.Second}
	post := func(body map[string]any, sid string) *http.Response {
		t.Helper()
		data, _ := json.Marshal(body)
		req, e := http.NewRequest("POST", endpoint, bytes.NewReader(data))
		if e != nil {
			t.Fatal(e)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if sid != "" {
			req.Header.Set("Mcp-Session-Id", sid)
		}
		res, e := client.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		if res.StatusCode != 200 && res.StatusCode != 202 {
			raw, _ := io.ReadAll(res.Body)
			res.Body.Close()
			t.Fatalf("http %d: %s", res.StatusCode, raw)
		}
		return res
	}
	init := post(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{"protocolVersion": "2025-06-18"}}, "")
	sid := init.Header.Get("Mcp-Session-Id")
	data, _ := io.ReadAll(init.Body)
	init.Body.Close()
	if sid == "" || !bytes.Contains(data, []byte("serverInfo")) {
		t.Fatalf("initialize: session %q, %s", sid, data)
	}
	sessions := post(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": map[string]any{"name": "pcx_sessions", "arguments": map[string]any{}}}, sid)
	data, _ = io.ReadAll(sessions.Body)
	sessions.Body.Close()
	if !bytes.Contains(data, []byte(first.cfg.Path)) || !bytes.Contains(data, []byte(first.cfg.WorkDir)) || !bytes.Contains(data, []byte("PCX_TEST_ENV")) || bytes.Contains(data, []byte("pcx-secret-value")) {
		t.Fatalf("sessions: %s", data)
	}
	stream := post(map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": map[string]any{"name": "pcx_follow_logs", "arguments": map[string]any{"config": first.cfg.Path, "workdir": first.cfg.WorkDir, "id": alt.ID}}}, sid)
	reader := bufio.NewReader(stream.Body)
	for {
		line, e := reader.ReadString('\n')
		if e != nil {
			t.Fatal(e)
		}
		if strings.Contains(line, "http-stream-output") {
			break
		}
	}
	cancel := post(map[string]any{"jsonrpc": "2.0", "method": "notifications/cancelled", "params": map[string]any{"requestId": 3}}, sid)
	cancel.Body.Close()
	data, err = io.ReadAll(reader)
	stream.Body.Close()
	if err != nil || !bytes.Contains(data, []byte("cancelled")) {
		t.Fatalf("stream cancellation: %s %v", data, err)
	}
	bad, _ := http.NewRequest("POST", endpoint, strings.NewReader(`{}`))
	bad.Header.Set("Origin", "https://untrusted.example")
	res, err := client.Do(bad)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin request: %d", res.StatusCode)
	}
	removed := post(map[string]any{"jsonrpc": "2.0", "id": 4, "method": "tools/call", "params": map[string]any{"name": "pcx_instance_action", "arguments": map[string]any{"config": first.cfg.Path, "id": alt.ID, "action": "remove"}}}, sid)
	data, err = io.ReadAll(removed.Body)
	removed.Body.Close()
	if err != nil || bytes.Contains(data, []byte("isError")) {
		t.Fatalf("MCP remove: %s %v", data, err)
	}
	remaining, err := first.Alternatives("service")
	if err != nil || len(remaining) != 0 {
		t.Fatalf("MCP remove left instances: %+v %v", remaining, err)
	}
	_ = first.Kill()
	unregister()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if _, err = os.Stat(mustEndpointPath(t)); os.IsNotExist(err) {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("MCP server did not stop after last owner")
}
func mustEndpointPath(t *testing.T) string {
	t.Helper()
	path, err := mcpEndpointPath()
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func TestPrimaryStopDoesNotAffectAlternativeAcrossSessions(t *testing.T) {
	first, second := alternativeSessions(t)
	// Use the exact same command for both runs, including its runtime arguments.
	command := "exec sleep 217"
	first.cfg.Processes["service"].Command = command
	second.cfg.Processes["service"].Command = command
	alt, err := first.StartAlternative("service", command)
	if err != nil {
		t.Fatal(err)
	}
	if msg := second.Start("service"); !strings.Contains(msg, "started") {
		t.Fatalf("start primary: %s", msg)
	}
	main := second.Windows()["service"]
	if main.PID == alt.Window.PID {
		t.Fatalf("primary matched alternative PID %d", main.PID)
	}
	if msg := second.Stop("service", syscall.SIGTERM); !strings.Contains(msg, "sent") {
		t.Fatalf("stop primary: %s", msg)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if windowState(main).Dead {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !windowState(main).Dead {
		t.Fatal("primary did not stop")
	}
	if windowState(alt.Window).Dead {
		t.Fatal("primary stop stopped alternative")
	}
	// Looking for the primary from another session must not adopt the alternative.
	if msg := second.Stop("service", syscall.SIGTERM); !strings.Contains(msg, "not running") {
		t.Fatalf("alternative mistaken for main: %s", msg)
	}
	if windowState(alt.Window).Dead {
		t.Fatal("second primary stop stopped alternative")
	}
}

func TestRemoveAlternativeKeepsOtherRunsAndLogs(t *testing.T) {
	first, second := alternativeSessions(t)
	firstAlt, err := first.StartAlternative("service", "printf 'retained-log\\n'; exec sleep 200")
	if err != nil {
		t.Fatal(err)
	}
	other, err := first.StartAlternative("service", "exec sleep 201")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = second.AlternativeAction(firstAlt.ID, "remove"); err != nil {
		t.Fatal(err)
	}
	if !windowState(firstAlt.Window).Dead {
		t.Fatal("removed alternative still running")
	}
	if windowState(other.Window).Dead {
		t.Fatal("removed a different alternative")
	}
	list, err := second.Alternatives("service")
	if err != nil || len(list) != 1 || list[0].ID != other.ID {
		t.Fatalf("remaining: %+v %v", list, err)
	}
	if _, err = os.Stat(firstAlt.Window.LogPath); err != nil {
		t.Fatalf("captured log not retained: %v", err)
	}
	if _, err = second.AlternativeAction(other.ID, "remove"); err != nil {
		t.Fatal(err)
	}
	list, err = second.Alternatives("service")
	if err != nil || len(list) != 0 {
		t.Fatalf("remaining: %+v %v", list, err)
	}
}

func TestAlternativeTreeShowsStatsAndChildren(t *testing.T) {
	first, _ := alternativeSessions(t)
	m := newModel(first.cfg, first)
	alt := Alternative{ID: "1234567890abcdef", Name: "service", Command: "worker --port 3001", WorkDir: "/tmp/worktree", Window: Window{PID: 42, ExitCode: -1}}
	m.alternatives = map[string][]Alternative{"service": {alt}}
	m.wins = map[string]Window{"@" + alt.ID: alt.Window}
	m.table = Table{Procs: map[int]PS{42: {PID: 42, CPU: 1, RSS: 1024, Args: "worker"}, 43: {PID: 43, PPID: 42, CPU: 2, RSS: 2048, Args: "worker-child"}}, Kids: map[int][]int{42: {43}}}
	m.expanded["proc:service"] = true
	m.expanded["instance:"+alt.ID] = true
	m.expanded["pid:42"] = true
	m.build()
	var text string
	for _, r := range m.rows {
		text += r.text + "\n"
	}
	for _, want := range []string{"3.0%", "3.0M", "worker-child", "worker --port 3001"} {
		if !strings.Contains(text, want) {
			t.Errorf("tree missing %q: %s", want, text)
		}
	}
}

func TestAlternativeCommandTreeUsesInstancePID(t *testing.T) {
	first, second := alternativeSessions(t)
	alt, err := first.StartAlternative("service", "exec sleep 216")
	if err != nil {
		t.Fatal(err)
	}
	type result struct{ commands []string }
	got, err := sessionCall(second, func() result { return result{second.executedCommands("@" + alt.ID)} })
	if err != nil {
		t.Fatal(err)
	}
	if len(got.commands) == 0 {
		t.Fatal("alternative command tree is empty")
	}
}
