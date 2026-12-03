package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/charmbracelet/x/term"
)

const usage = `pcx - Herdr-backed process manager

  pcx                      open the TUI (autostarts enabled processes in the background)
  pcx up [name...]         start processes detached (no names: every non-disabled one)
  pcx down [-9] [name...]  stop processes (SIGTERM, or SIGKILL with -9)
                           down, restart and kill ask before acting
  pcx restart [name...]
  pcx status
  pcx run <name> -- <command>   start an editable alternative instance
  pcx instances <name>          list instances for a config command
  pcx instance <stop|kill|restart|remove|logs|attach> <id> [options]
  pcx mcp                       print the local HTTP MCP endpoint
  pcx logs <name> [-n N] [-f] dump or follow the tail of a process's captured output
  pcx attach <name> [--pane|--tab|--workspace]
                           show a process's live output: split the current
                           tab, open a new tab, or create an output workspace
                           (default). Outside a multiplexer, all three attach.
  pcx kill                 kill all managed processes and forget the session
  pcx sessions             list pcx sessions and their config files

Commands run detached without creating multiplexer spaces or tabs. A multiplexer
is used only when you explicitly open an output view. Opening the same config reconnects to
its managed processes. A process already running some other way shows as
"external": pcx will not start a second copy, and down/restart act on it.

  -f <file>                config file (default: search up for process-compose-x.yaml)
  -n <id>                  run a second, independent instance of the same config
  -w <dir>, --workdir <dir> override every process working directory
  -y                       skip the confirmation on destructive commands

Output views use the current Herdr or tmux session. Outside either, Herdr is the
default; set PCX_MULTIPLEXER=tmux to use tmux. Set PCX_HERDR_SESSION to select
a different named Herdr server.
`

func main() {
	fs := flag.NewFlagSet("pcx", flag.ExitOnError)
	file := fs.String("f", "", "config file")
	id := fs.String("n", "", "instance id (default: a hash of the config's contents)")
	var workDir string
	fs.StringVar(&workDir, "w", "", "override process working directories")
	fs.StringVar(&workDir, "workdir", "", "override process working directories")
	fs.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	_ = fs.Parse(os.Args[1:])
	args := fs.Args()

	cmd := ""
	if len(args) > 0 {
		cmd, args = args[0], args[1:]
	}
	if cmd == "mcp" {
		url, err := ensureMCPServer()
		check(err)
		fmt.Println(url)
		return
	}
	if cmd == "sessions" { // global: no config needed
		listSessions()
		return
	}

	path, err := FindConfig(*file)
	check(err)
	cfg, err := LoadWithWorkDir(path, workDir)
	check(err)
	if *id != "" {
		cfg.Name, cfg.Derived = sanitize(*id), false
	}
	sess := NewSession(cfg)
	if cmd == "" || cmd == "up" || cmd == "run" {
		// Register the pcx client before starting the shared MCP service.
		unregister, err := registerMCPClient(cfg)
		if err == nil {
			defer unregister()
		} else {
			fmt.Fprintln(os.Stderr, "pcx MCP registration:", err)
		}
		if _, err := ensureMCPServer(); err != nil {
			fmt.Fprintln(os.Stderr, "pcx MCP:", err)
		}
	}
	check(sess.Adopt())
	if record, err := sess.record(); err == nil && record.Environment != nil {
		reloaded, err := loadWithEnvironment(path, workDir, record.Environment)
		check(err)
		reloaded.Name, reloaded.Derived = cfg.Name, cfg.Derived
		*cfg = *reloaded
	}

	// accepted anywhere, so `pcx down web -y` works like `pcx -y down web`
	args, yes := takeFlag(args, "-y", "--yes")

	switch cmd {
	case "":
		created, err := sess.Ensure()
		check(err)
		if created {
			for _, n := range cfg.names() {
				if !cfg.Processes[n].Disabled {
					sess.Start(n)
				}
			}
		}
		check(runTUI(cfg, sess))

	case "up":
		for _, n := range pick(cfg, args, true) {
			fmt.Println(sess.Start(n))
		}

	case "down":
		args, hard := takeFlag(args, "-9", "--kill")
		sig := syscall.SIGTERM
		if hard {
			sig = syscall.SIGKILL
		}
		names := pick(cfg, args, false)
		confirm(yes, "send %v to %s", sig, describe(names))
		for _, n := range names {
			fmt.Println(sess.Stop(n, sig))
		}

	case "restart":
		names := pick(cfg, args, false)
		confirm(yes, "restart %s", describe(names))
		for _, n := range names {
			fmt.Println(sess.Restart(n))
		}

	case "run":
		if len(args) < 3 || args[1] != "--" {
			fatal("run: use pcx run <name> -- <command>")
		}
		alt, err := sess.StartAlternative(args[0], strings.Join(args[2:], " "))
		check(err)
		fmt.Printf("%s: started instance %s (pid %d)\n", args[0], alt.ID, alt.Window.PID)

	case "instances":
		if len(args) != 1 {
			fatal("instances: need a process name")
		}
		alts, err := sess.Alternatives(args[0])
		check(err)
		for _, alt := range alts {
			fmt.Printf("%s\t%s\t%d\t%s\t%s\n", alt.ID, alt.Window.Status(), alt.Window.PID, alt.WorkDir, alt.Command)
		}

	case "instance":
		if len(args) < 2 {
			fatal("instance: need an action and instance id")
		}
		action, instanceID := args[0], args[1]
		if action == "attach" {
			mode := OpenWorkspace
			for _, candidate := range OpenModes {
				for _, arg := range args[2:] {
					if arg == "--"+candidate {
						mode = candidate
					}
				}
			}
			c, err := sess.Open("@"+instanceID, mode)
			check(err)
			if c != nil {
				c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
				check(c.Run())
			}
		} else if action == "logs" {
			lines, follow := 200, false
			for i := 2; i < len(args); i++ {
				switch args[i] {
				case "-f", "--follow":
					follow = true
				case "-n":
					i++
					if i >= len(args) {
						fatal("instance logs: -n wants a number")
					}
					var err error
					lines, err = strconv.Atoi(args[i])
					check(err)
				default:
					fatal("instance logs: unknown option %q", args[i])
				}
			}
			if follow {
				check(sess.FollowAlternative(instanceID, lines, os.Stdout))
			} else {
				out, err := sess.AlternativeLogs(instanceID, lines)
				check(err)
				fmt.Print(out)
			}
		} else {
			if action != "stop" && action != "kill" && action != "restart" && action != "remove" {
				fatal("instance: unknown action %q", action)
			}
			confirm(yes, "%s instance %s", action, instanceID)
			alt, err := sess.AlternativeAction(instanceID, action)
			check(err)
			fmt.Printf("%s: %s (pid %d)\n", instanceID, action, alt.Window.PID)
		}

	case "status":
		printStatus(cfg, sess)

	case "logs":
		if len(args) == 0 {
			fatal("logs: need a process name")
		}
		name, lines, follow := args[0], 200, false
		for i := 1; i < len(args); i++ {
			switch args[i] {
			case "-f", "--follow":
				follow = true
			case "-n":
				i++
				if i >= len(args) {
					fatal("logs: -n wants a number")
				}
				var err error
				lines, err = strconv.Atoi(args[i])
				check(err)
			default:
				fatal("logs: unknown option %q", args[i])
			}
		}
		if follow {
			check(sess.FollowLogs(name, lines, os.Stdout))
		} else {
			out, err := sess.Logs(name, lines)
			check(err)
			fmt.Print(out)
		}

	case "attach":
		mode := OpenWorkspace
		for _, m := range OpenModes {
			var found bool
			if args, found = takeFlag(args, "--"+m); found {
				mode = m
			}
		}
		if len(args) == 0 {
			fatal("attach: need a process name")
		}
		c, err := sess.Open(args[0], mode)
		check(err)
		if c != nil {
			c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
			check(c.Run())
		}

	case "kill":
		confirm(yes, "kill every managed process in session %s", cfg.Name)
		check(sess.Kill())
		fmt.Println(cfg.Name + ": session removed")

	default:
		fatal("unknown command %q\n\n%s", cmd, usage)
	}
}

// pick resolves the requested names, defaulting to every process. skipDisabled
// only applies to the default set — naming a disabled process still starts it.
func pick(cfg *Config, names []string, skipDisabled bool) []string {
	if len(names) > 0 {
		for _, n := range names {
			if cfg.Processes[n] == nil {
				fatal("unknown process %q", n)
			}
		}
		return names
	}
	var out []string
	for _, n := range cfg.names() {
		if skipDisabled && cfg.Processes[n].Disabled {
			continue
		}
		out = append(out, n)
	}
	return out
}

func printStatus(cfg *Config, sess *Session) {
	snapshot := sess.Snapshot()
	table, wins := snapshot.Table, snapshot.Windows
	fmt.Printf("%-24s %-16s %-14s %8s %10s %s\n", "NAME", "NAMESPACE", "STATUS", "CPU", "MEM", "PID")
	for _, n := range cfg.names() {
		p := cfg.Processes[n]
		w, ok := wins[n]
		switch {
		case !ok:
			fmt.Printf("%-24s %-16s %-14s\n", n, p.Namespace, "stopped")
		case w.Dead:
			fmt.Printf("%-24s %-16s %-14s\n", n, p.Namespace, w.Status())
		default:
			cpu, rss := totals(table, w.PID)
			fmt.Printf("%-24s %-16s %-14s %7.1f%% %10s %d\n", n, p.Namespace, w.Status(), cpu, human(rss), w.PID)
		}
	}
}

func listSessions() {
	infos, err := sessionInfos()
	check(err)
	for _, info := range infos {
		fmt.Printf("%-20s %s  workdir=%s  branch=%s  worktree=%s  running=%d\n", info.Name, info.Config, info.WorkDir, info.Branch, info.Worktree, info.Running)
	}
}

// takeFlag removes a boolean flag from args, wherever it appears.
func takeFlag(args []string, names ...string) ([]string, bool) {
	found := false
	out := args[:0:0]
	for _, a := range args {
		if slices.Contains(names, a) {
			found = true
			continue
		}
		out = append(out, a)
	}
	return out, found
}

func describe(names []string) string {
	if len(names) == 1 {
		return names[0]
	}
	return fmt.Sprintf("%d processes (%s)", len(names), strings.Join(names, ", "))
}

// confirm gates destructive commands. Without a terminal to ask on it refuses
// rather than assuming yes, so scripts have to opt in with -y.
func confirm(yes bool, format string, a ...any) {
	if yes {
		return
	}
	if !term.IsTerminal(os.Stdin.Fd()) { // never block a script on an answer
		fatal("%s: no terminal to confirm on, pass -y", fmt.Sprintf(format, a...))
	}
	fmt.Fprintf(os.Stderr, "%s? [y/N] ", fmt.Sprintf(format, a...))
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	resp := strings.TrimSpace(line)
	if errors.Is(err, io.EOF) && resp == "" { // no terminal to answer on
		fatal("\nnothing to read an answer from, pass -y to skip the confirmation")
	}
	if resp != "y" && resp != "Y" && resp != "yes" {
		fatal("cancelled")
	}
}

func check(err error) {
	if err != nil {
		fatal("%v", err)
	}
}

func fatal(format string, a ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", a...)
	os.Exit(1)
}
