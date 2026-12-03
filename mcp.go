package main

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/charmbracelet/x/ansi"
)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}
type rpcConnection struct {
	mu       sync.Mutex
	out      io.Writer
	cancels  map[string]context.CancelFunc
	cancelMu sync.Mutex
}

func (c *rpcConnection) send(v any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	b, e := json.Marshal(v)
	if e == nil {
		_, _ = c.out.Write(append(b, '\n'))
	}
}
func (c *rpcConnection) response(id json.RawMessage, result any) {
	c.send(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}
func (c *rpcConnection) failure(id json.RawMessage, code int, message string) {
	c.send(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": message}})
}

func serveMCP(conn net.Conn) {
	defer conn.Close()
	c := &rpcConnection{out: conn, cancels: map[string]context.CancelFunc{}}
	defer func() {
		c.cancelMu.Lock()
		for _, cancel := range c.cancels {
			cancel()
		}
		c.cancelMu.Unlock()
	}()
	scan := bufio.NewScanner(conn)
	scan.Buffer(make([]byte, 4096), 8<<20)
	for scan.Scan() {
		var req rpcRequest
		if err := json.Unmarshal(scan.Bytes(), &req); err != nil {
			c.failure(nil, -32700, "invalid JSON")
			continue
		}
		if req.Method == "notifications/cancelled" {
			var p struct {
				RequestID json.RawMessage `json:"requestId"`
			}
			_ = json.Unmarshal(req.Params, &p)
			c.cancelMu.Lock()
			cancel := c.cancels[string(p.RequestID)]
			c.cancelMu.Unlock()
			if cancel != nil {
				cancel()
			}
			continue
		}
		if len(req.ID) == 0 {
			continue
		}
		if req.Method == "tools/call" {
			ctx, cancel := context.WithCancel(context.Background())
			key := string(req.ID)
			c.cancelMu.Lock()
			c.cancels[key] = cancel
			c.cancelMu.Unlock()
			go func(req rpcRequest) {
				defer func() { cancel(); c.cancelMu.Lock(); delete(c.cancels, key); c.cancelMu.Unlock() }()
				c.call(ctx, req)
			}(req)
			continue
		}
		switch req.Method {
		case "initialize":
			var p struct {
				ProtocolVersion string `json:"protocolVersion"`
			}
			_ = json.Unmarshal(req.Params, &p)
			v := p.ProtocolVersion
			if v != "2025-03-26" && v != "2025-06-18" && v != "2025-11-25" {
				v = "2025-06-18"
			}
			c.response(req.ID, map[string]any{"protocolVersion": v, "capabilities": map[string]any{"tools": map[string]any{}, "resources": map[string]any{}, "logging": map[string]any{}}, "serverInfo": map[string]string{"name": "pcx", "version": "1.0"}, "instructions": "Use pcx documentation at pcx://docs. Provide an absolute config path and optional working directory. Instance IDs select individual alternative runs. Follow logs sends notifications/message until completion or cancellation."})
		case "ping":
			c.response(req.ID, map[string]any{})
		case "tools/list":
			c.response(req.ID, map[string]any{"tools": mcpTools()})
		case "resources/list":
			c.response(req.ID, map[string]any{"resources": []any{map[string]any{"uri": "pcx://docs", "name": "pcx documentation", "description": "CLI, process instances and MCP usage", "mimeType": "text/markdown"}}})
		case "resources/read":
			var p struct {
				URI string `json:"uri"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if p.URI != "pcx://docs" {
				c.failure(req.ID, -32602, "unknown resource")
				break
			}
			c.response(req.ID, map[string]any{"contents": []any{map[string]any{"uri": p.URI, "mimeType": "text/markdown", "text": mcpDocumentation}}})
		case "logging/setLevel":
			c.response(req.ID, map[string]any{})
		default:
			c.failure(req.ID, -32601, "method not found")
		}
	}
}

//go:embed README.md
var mcpDocumentation string

func mcpTools() []any {
	common := map[string]any{"config": map[string]any{"type": "string", "description": "Absolute path to process config"}, "workdir": map[string]any{"type": "string", "description": "Optional working-directory override"}, "name": map[string]any{"type": "string", "description": "Config process name"}, "id": map[string]any{"type": "string", "description": "Alternative instance ID"}, "command": map[string]any{"type": "string", "description": "Edited shell command"}, "action": map[string]any{"type": "string", "enum": []string{"stop", "kill", "restart", "remove"}}, "lines": map[string]any{"type": "integer", "description": "Number of tail lines (default 200)"}, "session": map[string]any{"type": "string", "description": "Optional explicit pcx session ID (-n)"}, "mode": map[string]any{"type": "string", "enum": []string{"pane", "tab", "workspace"}}, "signal": map[string]any{"type": "string", "enum": []string{"term", "kill"}}}
	defs := []struct {
		name, desc       string
		fields, required []string
	}{
		{"pcx_sessions", "List all pcx sessions", nil, []string{}},
		{"pcx_status", "Show configured processes and their status", []string{"config", "workdir"}, []string{"config"}},
		{"pcx_start", "Start a configured process", []string{"config", "workdir", "name"}, []string{"config", "name"}},
		{"pcx_stop", "Stop a configured process", []string{"config", "workdir", "name", "signal"}, []string{"config", "name"}},
		{"pcx_restart", "Restart a configured process", []string{"config", "workdir", "name"}, []string{"config", "name"}},
		{"pcx_kill_session", "Kill managed processes and remove the session", []string{"config", "workdir"}, []string{"config"}},
		{"pcx_instances", "List alternative instances across workdirs for a process", []string{"config", "workdir", "name"}, []string{"config", "name"}},
		{"pcx_start_instance", "Start an edited command as a new alternative instance", []string{"config", "workdir", "name", "command"}, []string{"config", "name", "command"}},
		{"pcx_instance_action", "Stop, kill, restart or remove one alternative instance", []string{"config", "workdir", "id", "action"}, []string{"config", "id", "action"}},
		{"pcx_logs", "Read captured output for a config process or instance", []string{"config", "workdir", "name", "id", "lines"}, []string{"config"}},
		{"pcx_follow_logs", "Stream captured output in MCP log notifications until exit or cancellation", []string{"config", "workdir", "name", "id", "lines"}, []string{"config"}},
		{"pcx_open_output", "Open a captured process or instance in a multiplexer output view", []string{"config", "workdir", "name", "id", "mode"}, []string{"config"}},
	}
	out := make([]any, 0, len(defs))
	for _, d := range defs {
		props := map[string]any{}
		if len(d.fields) > 0 {
			props["session"] = common["session"]
		}
		for _, f := range d.fields {
			props[f] = common[f]
		}
		out = append(out, map[string]any{"name": d.name, "description": d.desc, "inputSchema": map[string]any{"type": "object", "properties": props, "required": d.required}})
	}
	return out
}

type mcpArgs struct {
	Config  string `json:"config"`
	WorkDir string `json:"workdir"`
	Name    string `json:"name"`
	ID      string `json:"id"`
	Command string `json:"command"`
	Action  string `json:"action"`
	Signal  string `json:"signal"`
	Session string `json:"session"`
	Mode    string `json:"mode"`
	Lines   int    `json:"lines"`
}

func mcpSession(a mcpArgs) (*Session, error) {
	if !filepath.IsAbs(a.Config) {
		return nil, fmt.Errorf("config must be an absolute path")
	}
	cfg, e := LoadWithWorkDir(a.Config, a.WorkDir)
	if e != nil {
		return nil, e
	}
	if a.Session != "" {
		cfg.Name, cfg.Derived = sanitize(a.Session), false
	}
	if path, err := sessionPath(cfg.Name); err == nil {
		var record processSession
		if readJSON(path, &record) == nil && record.Environment != nil {
			reloaded, err := loadWithEnvironment(a.Config, a.WorkDir, record.Environment)
			if err != nil {
				return nil, err
			}
			reloaded.Name, reloaded.Derived = cfg.Name, cfg.Derived
			cfg = reloaded
		}
	}
	s := NewSession(cfg)
	if shell := supportedShell([]string{os.Getenv("PCX_MCP_LAUNCH_SHELL")}); shell != "" {
		s.shell = shell
	}
	return s, nil
}
func (c *rpcConnection) call(ctx context.Context, req rpcRequest) {
	var p struct {
		Name      string  `json:"name"`
		Arguments mcpArgs `json:"arguments"`
	}
	if e := json.Unmarshal(req.Params, &p); e != nil {
		c.failure(req.ID, -32602, e.Error())
		return
	}
	result, err := c.execute(ctx, p.Name, p.Arguments)
	payload := map[string]any{"content": []any{map[string]any{"type": "text", "text": result}}}
	if err != nil {
		payload["isError"] = true
		payload["content"] = []any{map[string]any{"type": "text", "text": err.Error()}}
	}
	c.response(req.ID, payload)
}
func (c *rpcConnection) execute(ctx context.Context, tool string, a mcpArgs) (string, error) {
	encode := func(v any) (string, error) { b, e := json.Marshal(v); return string(b), e }
	if tool == "pcx_sessions" {
		infos, e := sessionInfos()
		if e != nil {
			return "", e
		}
		return encode(infos)
	}
	s, err := mcpSession(a)
	if err != nil {
		return "", err
	}
	defer func() {
		close(s.requests)
		if s.debugFile != nil {
			_ = s.debugFile.Close()
		}
	}()
	if a.Lines == 0 {
		a.Lines = 200
	}
	if a.Lines < 1 {
		return "", fmt.Errorf("lines must be positive")
	}
	switch tool {
	case "pcx_status":
		snapshot := s.Snapshot()
		for name, alts := range snapshot.Alternatives {
			for i := range alts {
				alts[i].Process.Environment = nil
			}
			snapshot.Alternatives[name] = alts
		}
		return encode(snapshot)
	case "pcx_start":
		if s.cfg.Processes[a.Name] == nil {
			return "", fmt.Errorf("unknown process %q", a.Name)
		}
		return s.Start(a.Name), nil
	case "pcx_stop":
		if s.cfg.Processes[a.Name] == nil {
			return "", fmt.Errorf("unknown process %q", a.Name)
		}
		sig := syscall.SIGTERM
		if a.Signal == "kill" {
			sig = syscall.SIGKILL
		}
		return s.Stop(a.Name, sig), nil
	case "pcx_restart":
		if s.cfg.Processes[a.Name] == nil {
			return "", fmt.Errorf("unknown process %q", a.Name)
		}
		return s.Restart(a.Name), nil
	case "pcx_kill_session":
		return "session removed", s.Kill()
	case "pcx_instances":
		alts, e := s.Alternatives(a.Name)
		if e != nil {
			return "", e
		}
		for i := range alts {
			alts[i].Process.Environment = nil
		}
		return encode(alts)
	case "pcx_start_instance":
		alt, e := s.StartAlternative(a.Name, a.Command)
		if e != nil {
			return "", e
		}
		alt.Process.Environment = nil
		return encode(alt)
	case "pcx_instance_action":
		alt, e := s.AlternativeAction(a.ID, a.Action)
		if e != nil {
			return "", e
		}
		alt.Process.Environment = nil
		return encode(alt)
	case "pcx_open_output":
		name := a.Name
		if a.ID != "" {
			name = "@" + a.ID
		}
		if name == "" {
			return "", fmt.Errorf("name or id is required")
		}
		mode := a.Mode
		if mode == "" {
			mode = OpenWorkspace
		}
		cmd, e := s.Open(name, mode)
		if e != nil {
			return "", e
		}
		if cmd != nil {
			return "output workspace opened; attach through a terminal to view it", nil
		}
		return "output opened", nil
	case "pcx_logs", "pcx_follow_logs":
		var w Window
		if a.ID != "" {
			type res struct {
				w   Window
				err error
			}
			r, e := sessionCall(s, func() res { _, alt, e := s.findAlternative(a.ID); return res{alt.Window, e} })
			if e != nil {
				return "", e
			}
			if r.err != nil {
				return "", r.err
			}
			w = r.w
		} else {
			type res struct {
				w  Window
				ok bool
			}
			r, e := sessionCall(s, func() res { w, ok := s.ownWindows()[a.Name]; return res{w, ok} })
			if e != nil {
				return "", e
			}
			if !r.ok {
				return "", fmt.Errorf("no captured output for %q", a.Name)
			}
			w = r.w
		}
		if tool == "pcx_logs" {
			data, _, e := readTail(w.LogPath, a.Lines)
			return ansi.Strip(strings.ReplaceAll(string(data), "\r\n", "\n")), e
		}
		return c.follow(ctx, w, a.ID, a.Name, a.Lines)
	default:
		return "", fmt.Errorf("unknown tool %q", tool)
	}
}
func (c *rpcConnection) follow(ctx context.Context, w Window, id, name string, lines int) (string, error) {
	data, offset, err := readTail(w.LogPath, lines)
	if err != nil {
		return "", err
	}
	emit := func(b []byte) {
		if len(b) > 0 {
			c.send(map[string]any{"jsonrpc": "2.0", "method": "notifications/message", "params": map[string]any{"level": "info", "logger": "pcx.logs", "data": map[string]any{"id": id, "name": name, "text": ansi.Strip(strings.ReplaceAll(string(b), "\r\n", "\n"))}}})
		}
	}
	emit(data)
	f, err := os.Open(w.LogPath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if _, err = f.Seek(offset, io.SeekStart); err != nil {
		return "", err
	}
	buf := make([]byte, 32768)
	for {
		n, e := f.Read(buf)
		if n > 0 {
			emit(buf[:n])
		}
		if e != nil && e != io.EOF {
			return "", e
		}
		if e == io.EOF {
			if windowState(w).Dead {
				return "process exited", nil
			}
			select {
			case <-ctx.Done():
				return "log stream cancelled", nil
			case <-time.After(200 * time.Millisecond):
			}
		}
	}
}
