package main

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type mcpEndpoint struct {
	URL string `json:"url"`
	PID int    `json:"pid"`
}
type mcpClient struct {
	PID     int    `json:"pid"`
	Name    string `json:"name"`
	Config  string `json:"config"`
	WorkDir string `json:"work_dir"`
}

func mcpEndpointPath() (string, error) {
	d, e := processStateDir()
	if e != nil {
		return "", e
	}
	return filepath.Join(d, "mcp-endpoint.json"), nil
}
func registerMCPClient(cfg *Config) (func(), error) {
	d, e := processStateDir()
	if e != nil {
		return nil, e
	}
	d = filepath.Join(d, "clients")
	if e = os.MkdirAll(d, 0700); e != nil {
		return nil, e
	}
	wd := cfg.WorkDir
	if wd == "" {
		wd, _ = os.Getwd()
	}
	wd, _ = filepath.Abs(wd)
	path := filepath.Join(d, strconv.Itoa(os.Getpid())+".json")
	if e = writeJSON(path, mcpClient{os.Getpid(), cfg.Name, cfg.Path, wd}); e != nil {
		return nil, e
	}
	return func() { _ = os.Remove(path) }, nil
}
func mcpClients() []mcpClient {
	d, e := processStateDir()
	if e != nil {
		return nil
	}
	paths, _ := filepath.Glob(filepath.Join(d, "clients", "*.json"))
	var out []mcpClient
	for _, path := range paths {
		var c mcpClient
		if readJSON(path, &c) != nil || c.PID <= 1 || syscall.Kill(c.PID, 0) != nil {
			_ = os.Remove(path)
			continue
		}
		out = append(out, c)
	}
	return out
}
func mcpHasOwners() bool {
	if len(mcpClients()) > 0 {
		return true
	}
	records, e := processSessions()
	if e != nil {
		return true
	}
	for _, r := range records {
		for _, w := range r.Runs {
			w = windowState(w)
			if !w.Dead && w.PID > 1 {
				return true
			}
		}
		if len(r.Queue) > 0 {
			return true
		}
	}
	return false
}
func ensureMCPServer() (string, error) {
	path, e := mcpEndpointPath()
	if e != nil {
		return "", e
	}
	f, e := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return "", e
	}
	defer f.Close()
	if e = syscall.Flock(int(f.Fd()), syscall.LOCK_EX); e != nil {
		return "", e
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	probe := func() (string, bool) {
		var ep mcpEndpoint
		if readJSON(path, &ep) != nil || !strings.HasPrefix(ep.URL, "http://127.0.0.1:") {
			return "", false
		}
		client := http.Client{Timeout: 200 * time.Millisecond}
		r, e := client.Get(strings.TrimSuffix(ep.URL, "/mcp") + "/health")
		if e != nil {
			return "", false
		}
		r.Body.Close()
		return ep.URL, r.StatusCode == http.StatusOK
	}
	if u, ok := probe(); ok {
		return u, nil
	}
	_ = os.Remove(path)
	exe, e := os.Executable()
	if e != nil {
		return "", e
	}
	cmd := exec.Command(exe, "__pcx_mcp", path)
	cmd.Env = mergedEnvironment(os.Environ(), []string{"PCX_MCP_LAUNCH_SHELL=" + executionShell()})
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if e = cmd.Start(); e != nil {
		return "", e
	}
	_ = cmd.Process.Release()
	for i := 0; i < 100; i++ {
		if u, ok := probe(); ok {
			return u, nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return "", fmt.Errorf("MCP server failed to start")
}

type httpMCPSession struct{ active map[string]net.Conn }
type httpMCP struct {
	mu       sync.Mutex
	sessions map[string]*httpMCPSession
}

func runMCPServer(path string) int {
	listener, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		return 1
	}
	defer listener.Close()
	endpoint := mcpEndpoint{URL: "http://" + listener.Addr().String() + "/mcp", PID: os.Getpid()}
	if e = writeJSON(path, endpoint); e != nil {
		return 1
	}
	defer func() {
		var current mcpEndpoint
		if readJSON(path, &current) == nil && current.PID == os.Getpid() {
			_ = os.Remove(path)
		}
	}()
	h := &httpMCP{sessions: map[string]*httpMCPSession{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		if !mcpOriginAllowed(r) {
			http.Error(w, "forbidden", 403)
			return
		}
		w.WriteHeader(200)
	})
	mux.Handle("/mcp", h)
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		time.Sleep(5 * time.Second)
		for {
			if !mcpHasOwners() {
				_ = server.Close()
				return
			}
			time.Sleep(time.Second)
		}
	}()
	e = server.Serve(listener)
	if e != nil && e != http.ErrServerClosed {
		return 1
	}
	return 0
}
func mcpOriginAllowed(r *http.Request) bool {
	host := r.Host
	if h, _, e := net.SplitHostPort(host); e == nil {
		host = h
	}
	if host != "127.0.0.1" && host != "localhost" {
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, e := url.Parse(origin)
	return e == nil && u.Scheme == "http" && u.Host == r.Host
}
func (h *httpMCP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !mcpOriginAllowed(r) {
		http.Error(w, "forbidden origin", http.StatusForbidden)
		return
	}
	if r.Method == http.MethodGet {
		w.Header().Set("Allow", "POST, DELETE")
		http.Error(w, "GET stream not supported", http.StatusMethodNotAllowed)
		return
	}
	sid := r.Header.Get("Mcp-Session-Id")
	if r.Method == http.MethodDelete {
		h.mu.Lock()
		session := h.sessions[sid]
		delete(h.sessions, sid)
		var active []net.Conn
		if session != nil {
			for _, conn := range session.active {
				active = append(active, conn)
			}
		}
		h.mu.Unlock()
		if session == nil {
			http.Error(w, "unknown session", 404)
			return
		}
		for _, c := range active {
			_ = c.Close()
		}
		w.WriteHeader(204)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	body, e := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	if e != nil {
		http.Error(w, "bad request", 400)
		return
	}
	var req rpcRequest
	if json.Unmarshal(body, &req) != nil || req.Method == "" {
		http.Error(w, "invalid JSON-RPC request", 400)
		return
	}
	h.mu.Lock()
	session := h.sessions[sid]
	if req.Method == "initialize" {
		var b [24]byte
		if _, e = rand.Read(b[:]); e != nil {
			h.mu.Unlock()
			http.Error(w, "random unavailable", 500)
			return
		}
		sid = hex.EncodeToString(b[:])
		session = &httpMCPSession{active: map[string]net.Conn{}}
		h.sessions[sid] = session
		w.Header().Set("Mcp-Session-Id", sid)
	} else if session == nil {
		h.mu.Unlock()
		http.Error(w, "unknown MCP session", 404)
		return
	}
	if req.Method == "notifications/cancelled" {
		var p struct {
			RequestID json.RawMessage `json:"requestId"`
		}
		_ = json.Unmarshal(req.Params, &p)
		conn := session.active[string(p.RequestID)]
		h.mu.Unlock()
		if conn != nil {
			_, _ = conn.Write(append(body, '\n'))
		}
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if len(req.ID) == 0 {
		h.mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
		return
	}
	client, server := net.Pipe()
	session.active[string(req.ID)] = client
	h.mu.Unlock()
	defer func() { h.mu.Lock(); delete(session.active, string(req.ID)); h.mu.Unlock(); _ = client.Close() }()
	go serveMCP(server)
	go func() { <-r.Context().Done(); _ = client.Close() }()
	if _, e = client.Write(append(body, '\n')); e != nil {
		http.Error(w, "MCP connection failed", 500)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(200)
	flush, ok := w.(http.Flusher)
	if ok {
		flush.Flush()
	}
	scanner := bufio.NewScanner(client)
	scanner.Buffer(make([]byte, 4096), 8<<20)
	for scanner.Scan() {
		line := bytes.Clone(scanner.Bytes())
		if _, e = fmt.Fprintf(w, "event: message\ndata: %s\n\n", line); e != nil {
			return
		}
		if ok {
			flush.Flush()
		}
		var msg struct {
			ID json.RawMessage `json:"id"`
		}
		if json.Unmarshal(line, &msg) == nil && bytes.Equal(msg.ID, req.ID) {
			return
		}
	}
}
