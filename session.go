package main

import (
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type Session struct {
	cfg         *Config
	shell       string   // shell of the pcx client that initialized this session
	environment []string // exported environment inherited from the invoking shell
	peekPane    string   // the output pane beside the TUI
	cmdPane     string   // M's command-list pane below it
	debugPane   string   // D's internal diagnostics pane below the TUI
	debugFile   *os.File
	clientPane  string
	requests    chan managerRequest
	backend     herdrBackend
	views       herdrBackend
	tmuxViews   bool
	peekFile    string
	lastOutput  string
}

type managerRequest struct {
	name string
	run  func()
	done chan error
}

func NewSession(c *Config) *Session {
	debugPath := filepath.Join(os.TempDir(), fmt.Sprintf("pcx-debug-%s-%d.log", sanitize(c.Name), os.Getpid()))
	_ = os.Remove(debugPath)
	debugFile, _ := os.OpenFile(debugPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	// The buffer lets producers enqueue while a command is running. The single
	// consumer below remains the only execution context for manager work.
	s := &Session{
		cfg:         c,
		shell:       executionShell(),
		environment: captureEnvironment(),
		requests:    make(chan managerRequest, 256),
		debugFile:   debugFile,
		clientPane:  os.Getenv("HERDR_PANE_ID"),
		backend:     newHerdrBackend(),
		views:       newHerdrBackend(),
	}
	if os.Getenv("HERDR_ENV") == "1" {
		s.views = currentHerdrBackend()
	}
	// Prefer the enclosing multiplexer unless explicitly overridden.
	multiplexer := os.Getenv("PCX_MULTIPLEXER")
	s.tmuxViews = multiplexer == "tmux" || (multiplexer == "" && os.Getenv("HERDR_ENV") != "1" && os.Getenv("TMUX") != "")
	if s.tmuxViews {
		s.clientPane = os.Getenv("TMUX_PANE")
	}
	s.debugf("manager created shell=%s client_pane=%s", s.shell, s.clientPane)
	go s.manage()
	return s
}

// manage is the only goroutine that communicates with Herdr and the process
// table for this session. Callers submit work and wait for its result, so a
// second command can never enter halfway through the first one's transaction.
func (s *Session) manage() {
	for req := range s.requests {
		var err error
		started := time.Now()
		s.debugf("start %s queued=%d", req.name, len(s.requests))
		func() {
			defer func() {
				if v := recover(); v != nil {
					err = fmt.Errorf("process manager recovered from panic: %v", v)
				}
			}()
			lock, lockErr := s.backend.lock()
			if lockErr != nil {
				err = lockErr
				return
			}
			defer unlockManager(lock)
			req.run()
		}()
		s.debugf("done  %s duration=%s error=%v", req.name, time.Since(started).Round(time.Millisecond), err)
		req.done <- err
	}
}

func sessionCall[T any](s *Session, fn func() T) (result T, err error) {
	done := make(chan error, 1)
	name := managerCaller()
	s.debugf("queue %s queued=%d", name, len(s.requests))
	s.requests <- managerRequest{
		name: name,
		run:  func() { result = fn() },
		done: done,
	}
	err = <-done
	s.debugf("result %s %s", name, debugResult(result))
	return
}

func managerCaller() string {
	pc, _, _, ok := runtime.Caller(2)
	if !ok {
		return "unknown"
	}
	name := runtime.FuncForPC(pc).Name()
	if at := strings.LastIndex(name, "."); at >= 0 {
		name = name[at+1:]
	}
	return name
}

func debugResult(v any) string {
	switch value := v.(type) {
	case Snapshot:
		return fmt.Sprintf("windows=%d processes=%d peeking=%t", len(value.Windows), len(value.Table.Procs), value.Peeking)
	case map[string]Window:
		return fmt.Sprintf("windows=%d", len(value))
	}
	text := fmt.Sprintf("%v", v)
	if len(text) > 500 {
		text = text[:499] + "…"
	}
	return text
}

func (s *Session) debugf(format string, args ...any) {
	if s.debugFile == nil {
		return
	}
	line := fmt.Sprintf(format, args...)
	_, _ = fmt.Fprintf(s.debugFile, "%s %s\n", time.Now().Format("15:04:05.000"), line)
}

func (s *Session) debugPath() string {
	if s.debugFile == nil {
		return ""
	}
	return s.debugFile.Name()
}

type Window struct {
	LockPath  string // PID lock authorizing global management
	LogPath   string
	StatePath string
	Name      string
	PID       int
	RunnerPID int
	Dead      bool
	ExitCode  int    // -1 when unknown
	Signal    string // signal name that killed the process ("term"), empty when none
	External  bool   // running outside our session; no captured output
	Queued    bool   // waiting for a scheduling slot
}

type Snapshot struct {
	Windows      map[string]Window
	Table        Table
	Peeking      bool
	Shell        string
	Alternatives map[string][]Alternative
}

func (s *Session) Snapshot() Snapshot {
	v, err := sessionCall(s, s.snapshot)
	if err != nil {
		return Snapshot{Windows: map[string]Window{}, Table: Table{Procs: map[int]PS{}, Kids: map[int][]int{}}}
	}
	return v
}

func (s *Session) snapshot() Snapshot {
	table := psTable()
	wins := s.windowsWith(table)
	alternatives := map[string][]Alternative{}
	records, _ := processSessions()
	shell := s.launchShell()
	for _, record := range records {
		if record.Name == s.cfg.Name && record.Shell != "" {
			shell = record.Shell
			break
		}
	}
	byGroup := map[string][]Alternative{}
	for _, name := range s.cfg.names() {
		group := s.cfg.Processes[name].commandIdentity()
		alts, exists := byGroup[group]
		if !exists {
			alts = alternativesFromRecords(group, records)
			byGroup[group] = alts
		}
		alternatives[name] = alts
		for _, alt := range alts {
			wins["@"+alt.ID] = alt.Window
		}
	}
	return Snapshot{
		Windows:      wins,
		Alternatives: alternatives,
		Table:        table,
		Peeking:      s.peeking(),
		Shell:        shell,
	}
}

// Status is the one-word state shown by both the CLI and the TUI.
func (w Window) Status() string {
	switch {
	case w.Queued:
		return "queued"
	case w.LockPath != "":
		return "running"
	case w.External:
		return "external"
	case !w.Dead:
		return "running"
	case w.Signal != "":
		return "signal(" + w.Signal + ")"
	case w.ExitCode >= 0:
		return fmt.Sprintf("exited(%d)", w.ExitCode)
	default:
		return "exited"
	}
}

func (s *Session) Windows() map[string]Window {
	wins, err := sessionCall(s, func() map[string]Window { return s.windowsWith(psTable()) })
	if err != nil {
		return map[string]Window{}
	}
	return wins
}

// WindowsWith takes the ps sweep from the caller, so a refresh that already has
// one does not run a second.
func (s *Session) WindowsWith(t Table) map[string]Window {
	wins, err := sessionCall(s, func() map[string]Window { return s.windowsWith(t) })
	if err != nil {
		return map[string]Window{}
	}
	return wins
}

// external fills in processes that are already running some other way — by
// hand, by another tool, by another pcx — so the same process is managed from
// anywhere instead of pcx starting a second copy of it.
//
// Lock-backed matches also include children of other commands or pcx windows.
// The lock contents identify the actual process to display and stop.
func (s *Session) external(t Table, wins map[string]Window) {
	locks := pidLocks(t)
	ours := map[int]bool{}
	// our own process and the shell chain above it: their command lines quote
	// the config's commands back at us
	for pid := os.Getpid(); pid > 1; pid = t.Procs[pid].PPID {
		if ours[pid] {
			break
		}
		ours[pid] = true
	}
	for _, w := range wins {
		for _, pid := range append([]int{w.PID}, descendants(t, w.PID)...) {
			ours[pid] = true
		}
	}
	// Alternative runs belong to their own entries even when their command or
	// a child command exactly matches a configured primary process.
	alternatives := map[int]bool{}
	if records, err := processSessions(); err == nil {
		for _, record := range records {
			for id := range record.Alternatives {
				w, ok := record.Runs[id]
				if !ok {
					continue
				}
				w = windowState(w)
				if w.Dead || w.PID <= 1 {
					continue
				}
				for _, pid := range append([]int{w.PID}, descendants(t, w.PID)...) {
					alternatives[pid], ours[pid] = true, true
				}
			}
		}
	}
	for _, name := range s.cfg.names() {
		cmd := strings.TrimSpace(s.cfg.Processes[name].Command)
		if cmd == "" {
			continue
		}
		// Keep the owning session's captured logs and normal signal handling.
		if w, ok := wins[name]; ok && !w.Dead && w.StatePath != "" {
			continue
		}
		if pid, path := commandLock(s.cfg.Processes[name].commandIdentity(), t); pid > 1 && !alternatives[pid] {
			wins[name] = Window{Name: name, PID: pid, External: true, LockPath: path}
			continue
		}
		locked := 0
		for pid := range locks {
			if !alternatives[pid] && commandMatches(t.Procs[pid].Args, cmd) && (locked == 0 || pid < locked) {
				locked = pid
			}
		}
		if locked != 0 {
			wins[name] = Window{Name: name, PID: locked, External: true, LockPath: locks[locked]}
			continue
		}
		if w, ok := wins[name]; ok && !w.Dead {
			continue
		}
		match := map[int]bool{}
		for pid, p := range t.Procs {
			if !ours[pid] && commandMatches(p.Args, cmd) {
				match[pid] = true
			}
		}
		// keep the root of a matching tree: `sh -c cmd` and its child both match
		best := 0
		for pid := range match {
			if match[t.Procs[pid].PPID] {
				continue
			}
			if best == 0 || pid < best {
				best = pid
			}
		}
		if best != 0 {
			wins[name] = Window{Name: name, PID: best, External: true}
		}
	}
}

// commandMatches accepts the exact program arguments or an exact shell -c
// payload, never an arbitrary suffix or a portion of a compound command.
func commandMatches(args, command string) bool {
	if args == command {
		return true
	}
	for _, shell := range []string{"sh", "bash", "zsh", "dash", "ksh"} {
		for _, prefix := range []string{shell, "/bin/" + shell, "/usr/bin/" + shell} {
			if args == prefix+" -c "+command {
				return true
			}
		}
	}
	return false
}

// commandLock identifies a process by the hash of the configured command.
// The lock contains the actual PID, which must still be present in the process table.
func (p *Proc) commandIdentity() string {
	if p.rawCommand != "" {
		return strings.TrimSpace(p.rawCommand)
	}
	return strings.TrimSpace(p.Command)
}

func commandLockPath(command string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".pcx", "pids", hash([]byte(strings.TrimSpace(command)))+".lock"), nil
}

func commandLock(command string, t Table) (int, string) {
	path, err := commandLockPath(command)
	if err != nil {
		return 0, ""
	}
	pid := lockPID(path, t)
	if pid == 0 {
		return 0, ""
	}
	return pid, path
}

func lockPID(path string, t Table) int {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 1 {
		return 0
	}
	if _, alive := t.Procs[pid]; !alive {
		return 0
	}
	return pid
}

func pidLocks(t Table) map[int]string {
	locks := map[int]string{}
	home, err := os.UserHomeDir()
	if err != nil {
		return locks
	}
	dir := filepath.Join(home, ".pcx", "pids")
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".lock") {
			continue
		}
		if n, err := strconv.Atoi(strings.TrimSuffix(entry.Name(), ".lock")); err != nil || n <= 1 {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		if pid := lockPID(path, t); pid != 0 {
			locks[pid] = path
		}
	}
	return locks
}

func (s *Session) launchShell() string {
	if s.shell != "" {
		return s.shell
	}
	return executionShell()
}

// shellCmd applies the restart policy without a supervisor: the loop lives
// inside the detached runner, so it keeps working when nothing is attached.
func shellCmd(p *Proc, shell, path, readyPath string, overrides []shellOverride) string {
	return asCurrentUser(shellCommandReady(p, shell, path, readyPath, overrides))
}

func shellCommand(p *Proc, shell, path string) string {
	return shellCommandReady(p, shell, path, "", nil)
}

func shellCommandReady(p *Proc, shell, path, readyPath string, overrides []shellOverride) string {
	var script string
	if filepath.Base(shell) == "fish" {
		run := fishQuote(shell) + " -i -c " + fishQuote(withEnvironmentOverrides(p.Command, shell, overrides, false))
		switch p.Availability.Restart {
		case "always":
			script = fmt.Sprintf("while true; %s; sleep 1; end", run)
		case "on_failure", "on-failure":
			script = fmt.Sprintf("while not %s; sleep 1; end", run)
		default:
			script = p.Command
		}
	} else {
		switch p.Availability.Restart {
		case "always":
			// subshell, so an `exit` in the command cannot kill the loop
			script = fmt.Sprintf("while :; do ( %s ); sleep 1; done", p.Command)
		case "on_failure", "on-failure":
			script = fmt.Sprintf("until ( %s ); do sleep 1; done", p.Command)
		default:
			script = p.Command
		}
	}
	// Interactive startup loads the shell's rc; apply config overrides after it.
	if readyPath != "" {
		quote := shellQuote
		marker := "command printf"
		switch filepath.Base(shell) {
		case "fish":
			quote = fishQuote
			marker = "builtin printf"
		case "bash", "zsh":
			marker = "builtin printf"
		}
		script = marker + " x > " + quote(readyPath) + "; " + script
	}
	keepOverrides := filepath.Base(shell) == "fish" && (p.Availability.Restart == "always" || p.Availability.Restart == "on_failure" || p.Availability.Restart == "on-failure")
	script = withEnvironmentOverrides(script, shell, overrides, keepOverrides)
	script = withUserPath(script, shell, path)
	return "exec " + shellQuote(shell) + " -i -c " + shellQuote(script)
}

type shellOverride struct{ key, variable string }

func validEnvironmentKey(key string) bool {
	if key == "" {
		return false
	}
	for i, r := range key {
		if !(r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || i > 0 && r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

func withEnvironmentOverrides(command, shell string, overrides []shellOverride, keep bool) string {
	var prefix strings.Builder
	for _, override := range overrides {
		if filepath.Base(shell) == "fish" {
			prefix.WriteString("set -gx " + override.key + " \"$" + override.variable + "\"; ")
			if !keep {
				prefix.WriteString("set -e " + override.variable + "; ")
			}
		} else {
			prefix.WriteString("export " + override.key + "=\"$" + override.variable + "\"; ")
			if !keep {
				prefix.WriteString("unset " + override.variable + "; ")
			}
		}
	}
	return prefix.String() + command
}

func withUserPath(cmd, shell, path string) string {
	if path == "" {
		return cmd
	}
	if filepath.Base(shell) == "fish" {
		dirs := strings.Split(path, ":")
		for i, dir := range dirs {
			dirs[i] = fishQuote(dir)
		}
		return "set -gx PATH " + strings.Join(dirs, " ") + "; " + cmd
	}
	return "export PATH=" + shellQuote(path) + "; " + cmd
}

func resolvedUserPath() string { return resolvedUserPathForShell(executionShell()) }

func resolvedUserPathForShell(shell string) string {
	home := ""
	if u := invokeUser(); u != nil {
		home = u.HomeDir
	}
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	current := os.Getenv("PATH")
	if sh := userShellPath(shell); sh != "" {
		current = sh + ":" + current
	}
	return userPath(home, current)
}

// userPath puts the account's own bin dirs in front of PATH so a command
// installed for the user wins over /usr/bin after macOS path_helper runs.
func userPath(home, current string) string {
	seen := map[string]bool{}
	var out []string
	add := func(dir string, mustExist bool) {
		if dir == "" || seen[dir] {
			return
		}
		if mustExist {
			fi, err := os.Stat(dir)
			if err != nil || !fi.IsDir() {
				return
			}
		}
		seen[dir] = true
		out = append(out, dir)
	}
	for _, dir := range userBinDirs(home) {
		add(dir, true)
	}
	for _, dir := range strings.Split(current, ":") {
		add(dir, false)
	}
	return strings.Join(out, ":")
}

func userBinDirs(home string) []string {
	if home == "" {
		return nil
	}
	return []string{
		filepath.Join(home, ".local", "bin"),
		filepath.Join(home, "bin"),
	}
}

func userShellPath(shell string) string {
	printPath := `printf '\n__PCX_PATH__%s\n' "$PATH"`
	if filepath.Base(shell) == "fish" {
		printPath = `printf '\n__PCX_PATH__%s\n' (string join : $PATH)`
	}
	out, err := exec.Command(shell, "-l", "-c", printPath).Output()
	if err != nil {
		return ""
	}
	const marker = "__PCX_PATH__"
	text := string(out)
	at := strings.LastIndex(text, marker)
	if at < 0 {
		return ""
	}
	path := text[at+len(marker):]
	if end := strings.IndexByte(path, '\n'); end >= 0 {
		path = path[:end]
	}
	return strings.TrimSpace(path)
}

// executionShell finds the shell that launched pcx rather than assuming that
// $SHELL still describes the current process. Wrappers such as sudo can sit
// between them, so walk the complete parent chain before falling back.
func executionShell() string {
	table := psTable()
	for pid, seen := os.Getppid(), map[int]bool{}; pid > 1 && !seen[pid]; {
		seen[pid] = true
		if p, ok := table.Procs[pid]; ok {
			if sh := supportedShell(strings.Fields(p.Args)); sh != "" {
				return sh
			}
			pid = p.PPID
			continue
		}
		break
	}
	if sh := supportedShell([]string{os.Getenv("SHELL")}); sh != "" {
		return sh
	}
	return "/bin/sh"
}

func supportedShell(argv []string) string {
	if len(argv) == 0 || argv[0] == "" {
		return ""
	}
	candidate := strings.TrimPrefix(argv[0], "-")
	switch filepath.Base(candidate) {
	case "bash", "zsh", "sh", "dash", "ash", "ksh", "mksh", "fish":
	default:
		return ""
	}
	if filepath.IsAbs(candidate) {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
		return ""
	}
	path, err := exec.LookPath(candidate)
	if err != nil {
		return ""
	}
	return path
}

func fishQuote(s string) string {
	return "'" + strings.NewReplacer("\\", "\\\\", "'", "\\'").Replace(s) + "'"
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}

// asCurrentUser runs commands as the person who invoked pcx. A root
// invocation (sudo pcx) would otherwise run every command as root.
func asCurrentUser(cmd string) string {
	u := invokeUser()
	if u == nil || u.Uid == strconv.Itoa(os.Geteuid()) {
		return cmd
	}
	return fmt.Sprintf("sudo -u %s -H -E -- /bin/sh -c %s", shellQuote(u.Username), shellQuote(cmd))
}

func invokeUser() *user.User {
	if os.Geteuid() == 0 {
		if name := os.Getenv("SUDO_USER"); name != "" && name != "root" {
			if u, err := user.Lookup(name); err == nil {
				return u
			}
		}
	}
	u, err := user.Current()
	if err != nil {
		return nil
	}
	return u
}

// clientEnv is the invoking process's environment, minus the multiplexer vars that
// would make a pane think it is the TUI client.
func clientEnv() []string {
	return envFlags(withResolvedPath(os.Environ()), nil)
}

// captureEnvironment excludes only pcx's private daemon bootstrap variable.
func captureEnvironment() []string {
	out := make([]string, 0, len(os.Environ()))
	for _, item := range os.Environ() {
		if !strings.HasPrefix(item, "PCX_MCP_LAUNCH_SHELL=") {
			out = append(out, item)
		}
	}
	return out
}

func (s *Session) launchEnvironment() []string {
	if s.environment != nil {
		return append([]string{}, s.environment...)
	}
	return captureEnvironment()
}

func withResolvedPath(env []string) []string {
	return withPath(env, resolvedUserPath())
}

func withPath(env []string, path string) []string {
	if path == "" {
		return env
	}
	out := append([]string{}, env...)
	for i, e := range out {
		if k, _, ok := strings.Cut(e, "="); ok && k == "PATH" {
			out[i] = "PATH=" + path
			return out
		}
	}
	return append(out, "PATH="+path)
}

func envFlags(base, overlay []string) []string {
	order := make([]string, 0, len(base)+len(overlay))
	vals := map[string]string{}
	add := func(e string) {
		k, v, ok := strings.Cut(e, "=")
		if !ok || strings.HasPrefix(k, "TMUX") || strings.HasPrefix(k, "HERDR_") || k == "PCX_MCP_LAUNCH_SHELL" {
			return
		}
		if _, seen := vals[k]; !seen {
			order = append(order, k)
		}
		vals[k] = v
	}
	for _, e := range base {
		add(e)
	}
	for _, e := range overlay {
		add(e)
	}
	out := make([]string, 0, len(order)*2)
	for _, k := range order {
		out = append(out, "--env", k+"="+vals[k])
	}
	return out
}

func (s *Session) Start(name string) string {
	msg, err := sessionCall(s, func() string { return s.start(name) })
	if err != nil {
		return name + ": " + err.Error()
	}
	return msg
}

func (s *Session) Stop(name string, sig syscall.Signal) string {
	msg, err := sessionCall(s, func() string { return s.stop(name, sig) })
	if err != nil {
		return name + ": " + err.Error()
	}
	return msg
}

func (s *Session) Restart(name string) string {
	msg, err := sessionCall(s, func() string { return s.restart(name) })
	if err != nil {
		return name + ": " + err.Error()
	}
	return msg
}

// Open modes for a process's live output.
const (
	OpenPane      = "pane"      // split the current tab
	OpenTab       = "tab"       // new tab in the current workspace
	OpenWorkspace = "workspace" // new workspace containing a live tail
)

var OpenModes = []string{OpenPane, OpenTab, OpenWorkspace}

// Open shows a process's live output. It returns a command only when the
// terminal has to be handed over (attaching from outside Herdr); the Herdr modes
// do their work immediately and return nil.
func (s *Session) Open(name, mode string) (*exec.Cmd, error) {
	type result struct {
		cmd *exec.Cmd
		err error
	}
	v, managerErr := sessionCall(s, func() result {
		cmd, err := s.open(name, mode)
		return result{cmd, err}
	})
	if managerErr != nil {
		return nil, managerErr
	}
	return v.cmd, v.err
}

func (s *Session) Peeking() bool {
	v, _ := sessionCall(s, s.peeking)
	return v
}

func (s *Session) Peek(name string) error {
	err, managerErr := sessionCall(s, func() error { return s.peek(name) })
	if managerErr != nil {
		return managerErr
	}
	return err
}

func (s *Session) PeekClose() {
	_, _ = sessionCall(s, func() struct{} {
		s.peekClose()
		return struct{}{}
	})
}

func (s *Session) ShowCommands(focus string) error {
	err, managerErr := sessionCall(s, func() error { return s.showCommands(focus) })
	if managerErr != nil {
		return managerErr
	}
	return err
}

func (s *Session) HideCommands() {
	_, _ = sessionCall(s, func() struct{} {
		s.hideCommands()
		return struct{}{}
	})
}

func (s *Session) RefreshCommands(focus string) {
	_, _ = sessionCall(s, func() struct{} {
		s.refreshCommands(focus)
		return struct{}{}
	})
}

// executedCommands is the live argv tree of the process that starter launched.
func (s *Session) executedCommands(focus string) []string {
	if focus == "" {
		return nil
	}
	t := psTable()
	wins := s.windowsWith(t)
	w, ok := wins[focus]
	if strings.HasPrefix(focus, "@") {
		w, ok = s.viewWindow(focus)
	}
	if !ok || w.Dead {
		if p := s.cfg.Processes[focus]; p != nil {
			return []string{p.Command}
		}
		return nil
	}
	return commandTree(t, w.PID, 0)
}

func commandTree(t Table, pid, depth int) []string {
	var lines []string
	var walk func(int, int)
	walk = func(pid, depth int) {
		if p, ok := t.Procs[pid]; ok {
			lines = append(lines, strings.Repeat("  ", depth)+p.Args)
		}
		for _, kid := range t.Kids[pid] {
			walk(kid, depth+1)
		}
	}
	walk(pid, depth)
	return lines
}

func (s *Session) ToggleDebug() (bool, error) {
	type result struct {
		open bool
		err  error
	}
	v, managerErr := sessionCall(s, func() result {
		open, err := s.toggleDebug()
		return result{open, err}
	})
	if managerErr != nil {
		return false, managerErr
	}
	return v.open, v.err
}

func (s *Session) DebugClose() {
	_, _ = sessionCall(s, func() struct{} {
		s.debugClose()
		return struct{}{}
	})
}

// ---------------------------------------------------------------- ps

type PS struct {
	PID, PPID int
	CPU       float64
	RSS       int // kilobytes
	Args      string
}

type Table struct {
	Procs map[int]PS
	Kids  map[int][]int
}

func psTable() Table {
	t := Table{Procs: map[int]PS{}, Kids: map[int][]int{}}
	out, err := exec.Command("ps", "-eo", "pid=,ppid=,pcpu=,rss=,args=").Output()
	if err != nil {
		return t
	}
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 5 {
			continue
		}
		pid, err1 := strconv.Atoi(f[0])
		ppid, err2 := strconv.Atoi(f[1])
		cpu, _ := strconv.ParseFloat(f[2], 64)
		rss, _ := strconv.Atoi(f[3])
		if err1 != nil || err2 != nil {
			continue
		}
		t.Procs[pid] = PS{pid, ppid, cpu, rss, strings.Join(f[4:], " ")}
		t.Kids[ppid] = append(t.Kids[ppid], pid)
	}
	return t
}

func descendants(t Table, pid int) []int {
	var out []int
	stack := append([]int{}, t.Kids[pid]...)
	for len(stack) > 0 {
		p := stack[0]
		stack = stack[1:]
		out = append(out, p)
		stack = append(stack, t.Kids[p]...)
	}
	return out
}

// totals sums cpu and rss over a process and everything it spawned.
func totals(t Table, pid int) (cpu float64, rss int) {
	for _, p := range append([]int{pid}, descendants(t, pid)...) {
		if info, ok := t.Procs[p]; ok {
			cpu += info.CPU
			rss += info.RSS
		}
	}
	return
}

// Logs returns the tail of captured process output.
func (s *Session) Logs(name string, lines int) (string, error) {
	type result struct {
		logs string
		err  error
	}
	v, managerErr := sessionCall(s, func() result {
		logs, err := s.logs(name, lines)
		return result{logs, err}
	})
	if managerErr != nil {
		return "", managerErr
	}
	return v.logs, v.err
}

func human(kb int) string {
	switch f := float64(kb); {
	case f < 1024:
		return fmt.Sprintf("%dK", kb)
	case f < 1024*1024:
		return fmt.Sprintf("%.1fM", f/1024)
	default:
		return fmt.Sprintf("%.1fG", f/1024/1024)
	}
}
