# pcx

A process manager for a catalog of dev commands, driven by a
[process-compose](https://f1bonacc1.github.io/process-compose/)-style YAML file.
Commands run in the background and keep running when you close the TUI.
[Herdr](https://herdr.dev) or tmux opens a live tail only when you request a pane, tab,
or workspace. Starting processes creates no multiplexer spaces or tabs.

```sh
bash ./install.sh     # builds pcx into ~/.local/bin; Go required; Herdr 0.9.3+ or tmux optional for output views
```

Using `bash` works even when a downloaded copy of `install.sh` is not marked
executable. To run it directly instead:

```sh
chmod +x install.sh
./install.sh
```

### macOS security

The installer removes Gatekeeper's quarantine attribute from the `pcx` binary
that it builds locally. If macOS still says that Apple cannot verify the
developer, run:

```sh
xattr -d com.apple.quarantine ~/.local/bin/pcx
```

Alternatively, try to run `pcx`, then open **System Settings → Privacy &
Security** and choose **Open Anyway**. Only bypass Gatekeeper when you trust the
source you built.

If macOS reports `Killed: 9` immediately after reinstalling, an older installer
may have overwritten the previous executable in place, leaving stale cached
code-signing information. Reinstall with the current `install.sh`, which stages
the new binary and replaces the old file atomically. A macOS crash report that
mentions `Code Signature Invalid` can confirm this cause.

## Use

```sh
pcx                      # TUI (autostarts non-disabled processes in the background)
pcx up [name...]         # start detached; no names = every process without `disabled: true`
pcx down [-9] [name...]  # SIGTERM, or SIGKILL with -9
pcx restart [name...]
pcx status
pcx logs <name> [-n N]   # dump the tail of captured process output
pcx attach <name> [--pane|--tab|--workspace]
pcx kill                 # kill managed processes and forget the session
pcx sessions             # pcx sessions and their config files
pcx -f other.yaml ...    # default: search up for process-compose-x.yaml
pcx -w ../worktree ...   # run all processes in a different working directory
pcx -n scratch ...       # a second, independent instance of the same config
pcx down -y ...          # -y skips the confirmation
```

`down`, `restart` and `kill` ask before they act. Without a terminal to ask on
they refuse rather than assuming yes, so scripts have to pass `-y`.

Config lives in `process-compose-x.yaml` (`process-compose.yaml` also works),
found by walking up from the working directory.

### TUI keys

| key | |
|---|---|
| `↑`/`↓`, `j`/`k`, `g`/`G` | move |
| `space`, `enter` | expand/collapse (process trees start collapsed) |
| `H` `L` | scroll command lines toward the start / back to the end |
| `s` | start |
| `x` `X` `r` | stop (TERM) · kill (KILL) · restart — each asks `[y/N]` first |
| `l` | sneak peek: a pane on the right with the highlighted process's live output, which follows the cursor. Focus the peek pane and use the arrow keys or Page Up/Down to browse; press End to follow live output. `l` again closes it |
| `o` | open the process's live output — then pick `p`ane, `t`ab or `w`orkspace |
| `M` | show or hide the executed command tree below peek/output (hidden until you press it) |
| `D` | show or hide internal process-manager diagnostics in a pane below the TUI |
| `u` `d` | start / stop everything (`d` asks first) |
| `y` | confirm a pending action; any other key cancels |
| `q` | quit — processes keep running |

On a namespace header, `s`/`x`/`r` apply to every process in it.

Each process row shows status and the CPU and memory of the **whole tree** it
spawned. Expand it to see its resolved working directory; expand that row to
see the command lines (the tail of each argv, `H`/`L` to scroll), children,
their own subtrees, and their pids. The working directory starts collapsed.

## One process session per config

A config gets a local process session named after a hash of its contents.
Opening the same file from any directory reconnects to its running commands.
Process sessions do not create Herdr workspaces.

```
$ pcx sessions
pcx-a3f35dc2         /Users/you/work/process-compose-x.yaml
```

Editing the file changes its hash. pcx adopts the processes registered for the
same config path, preserving their PIDs and output. A file lock prevents two
clients from starting the same managed command at once.

Set `name:` in the config, or pass `-n <id>`, to name an instance yourself and
run several from one file. Named instances opt out of adoption across config
edits.

## Already running some other way

A process you started by hand or from another tool shows up as `external` with
its real pid, CPU and memory: pcx matches the config's
command against the process table, so the same process is managed from anywhere
instead of being started twice. `up` refuses it, `down`/`restart` act on it.
Its output has not been captured, so `logs` and `attach` need it started through
pcx.

The match requires exact program arguments or an exact shell `-c` command.
A command that execs something else (`npx`, wrapper scripts) runs under different
args and requires a command-hash lock to be found.
The `running_check` configuration option is no longer used.

A command can also be identified by `~/.pcx/pids/<id>.lock`, where `<id>` is
the first eight hexadecimal digits of the SHA-256 hash of the configured
command value from the config after trimming whitespace from its ends, before
variable expansion. pcx creates this lock when it starts the process and removes
it when the process exits. The lock can identify a process whose runtime
arguments differ from the configured command. Its contents must be a live PID. Legacy numeric `~/.pcx/pids/<pid>.lock` files are also recognized
when their process's exact command matches. Store the actual PID as plain text
in the lock file. These processes appear as `running`, even when launched by another
command. Sending any signal through pcx uses `kill -9` on the stored PID and
removes its lock file. Invalid locks and PIDs absent from the process table are
ignored.

## Opening output

`l` is the quick look: one split on the right that re-points itself at whatever
the cursor is on, so moving down the list scrubs through the output of each
process. It needs pcx running inside Herdr or tmux, closes with `l` again, and closes when
the TUI quits.
`M` toggles a second pane below that output listing the commands that starter
actually launched (the live argv tree). It starts hidden; if peek is closed,
`M` opens it first.

`D` opens a diagnostic pane below the TUI. It follows the internal manager log,
including queued operations, execution order, duration, summarized results,
errors, and recovered panics. Press `D` again to close it; quitting pcx also
closes the pane.

`o` in the TUI (or `pcx attach`) shows a process's live output three ways:

- **pane** — splits the calling terminal tab beside the TUI with a live tail
- **tab** — opens a live tail in one new tab of the calling workspace
- **workspace** — creates one new workspace containing the live tail

The view starts automatically at the end of the output and follows new output.
Focus the pane to navigate with the arrow keys or Page Up/Down; Home goes to the
beginning, End resumes following, and left/right scroll long lines. Mouse text
selection works normally in the terminal. Quiet commands show “No output yet” until they write
something. The shell prompt and pcx's launcher are hidden.

In a focused output view, Enter adds a blank line and Ctrl+L (or Ctrl+K)
clears the visible screen. These are temporary view changes: the captured log
is unchanged, the spacing is remembered when switching between processes, and
reopening the view shows the original output again.

Command+K clears the view when the terminal and multiplexer forward Command
key events using the Kitty keyboard protocol. Some terminals handle Command+K
themselves instead. If it does not reach pcx, bind Command+K in the terminal to
send Ctrl+L (byte `0x0c`). For example, in iTerm2 set a profile key mapping to
**Send Hex Code** `0x0c`; in Ghostty add `keybind = super+k=text:\x0c` to its
configuration. This mapping applies to the terminal, not only to pcx.

Closing any output view leaves its process running. Restarting a process keeps
its output file, so an open tail continues following the replacement. These
views display output; they do not send keyboard input to the managed command.
`M` puts the command tree below the output.

Inside Herdr or tmux, views use the current multiplexer and calling pane. Outside
either, Herdr is the default; set `PCX_MULTIPLEXER=tmux` to create and attach
a tmux session instead. Set `PCX_MULTIPLEXER=herdr` to select Herdr explicitly,
and `PCX_HERDR_SESSION=<name>` to choose its output server. Process management
and captured logs work without either multiplexer running or installed.

## Config

A subset of the process-compose schema, so existing files mostly just work:

```yaml
name: xilo-workspace          # process session name (default: hash of config contents)

vars:
  WORKING_DIR: "."
  XILO_API: "../xilo-api"

processes:
  identity-start:
    command: "npx nx run identity:start"
    working_dir: '{{or "${WORKING_DIR}" .WORKING_DIR}}'
    description: "identity:start"
    namespace: xilo-workspace
    disabled: true            # in the catalog, not autostarted
    environment: ["PORT=3000"]
    availability:
      restart: always         # always | on_failure | no (default)
```

`working_dir` resolves `${ENV}` first and then the Go template against `vars`,
which is what makes `{{or "${WORKING_DIR}" .WORKING_DIR}}` pick the environment
override when set and the `vars` default otherwise. Relative paths resolve
against the config file's directory. Pass `-w <dir>` (or `--workdir <dir>`)
to replace every process working directory with that directory; relative values
of the option resolve from the current directory. Each workdir gets its own
session, so the same config can manage multiple worktrees. An explicit `-n`
selects the exact session name and should be unique for each worktree. External
process detection matches command lines across working directories; identical
commands in separate worktrees can therefore refer to the same process.

See `examples/` for a full catalog and a demo you can run.

## How it works

- A detached pcx runner hosts each command in a pseudoterminal, preserving
  terminal output behavior and capturing stdout and stderr in a private log.
  It records the process PID and exit status independently of Herdr views.
- Commands inherit the exported environment of the shell that started the pcx
  session. Process `environment` entries override those values. The snapshot,
  which may contain secrets, is kept in the private (mode `0600`) session state
  file until the session is removed. Schedulers and MCP launches reuse it.
  Shell variables that were not exported are not available to child processes.
  Launch specifications are removed after the runner reads them.
- pcx detects the invoking shell from its parent process chain (Bash, Zsh, Fish,
  Sh, Dash, Ash, or Ksh), with `$SHELL` and `/bin/sh` as fallbacks. The chosen
  shell is saved for scheduled starts and alternative-instance restarts. Each
  run starts that shell interactively to load its normal rc file (such as
  `.bashrc`, `.zshrc`, or fish's `config.fish`) before the command. The rc file
  can change inherited values; configured `environment` entries are applied
  again after startup. The TUI and command pane show the selected shell.
  `sudo pcx` still runs commands as `$SUDO_USER`.
- Stop signals the managed process and its descendants. Restart sends TERM,
  waits briefly, and uses KILL if needed before launching the replacement.
- Restart policies use the selected shell's own loop syntax inside the runner,
  so they continue working with the TUI closed.
- CPU/memory come from a `ps` sweep, summed over each process's descendants.
- `pcx kill` signals the config's managed processes and removes its process
  session. Output views and unrelated Herdr workspaces are left open.

## Not built

No dependency ordering, health checks, readiness probes, or log rotation.
Use the real process-compose if you need those.

## Process scheduling

By default, pcx starts processes without a concurrency limit. To limit the
number running at once, add a `scheduling` section:

```yaml
scheduling:
  max_parallel: 2          # 0 or omitted means unlimited
  memory:                  # experimental; optional
    enabled: true
    min_available_mb: 1024
    min_available_percent: 20
processes:
  build-api:
    command: make api
  build-web:
    command: make web
  test:
    command: make test
```

Start requests wait in FIFO order, including requests made from the CLI and
TUI. `pcx status` shows `queued`; `pcx down` removes a waiting request. The
queue and its detached scheduler persist after the CLI or TUI exits. A running
process holds a slot until it exits; externally detected processes in the
same config also count. When `availability.restart` requests another attempt,
it joins the back of the same queue and must satisfy the concurrency and memory
limits again. `pcx down` cancels queued and future automatic restarts. A
long-running service can keep later jobs waiting indefinitely.

The experimental memory option checks available host memory before starting
each queued process and checks again as memory changes. Both configured
thresholds must be met; if neither threshold is specified, the default is 20%
available. Measurements use Linux `MemAvailable` or macOS free, inactive and
speculative pages. This is a host-wide estimate, not a reservation or a
per-process memory prediction, and may not reflect container limits. If memory
cannot be measured or the platform is unsupported, the queue waits. The
scheduler reads the config again while it waits, so thresholds can be adjusted
without restarting running processes. Scheduler errors are recorded in the
session's `.scheduler.log` file under the pcx process state directory.

## Alternative instances

Press `a` on a process in the TUI to edit its configured command. Enter starts
an additional instance; Escape cancels. Expand the process to see its instances
from every pcx session with the same trimmed config `command` value. Each row
shows its ID, status, PID, working directory and actual command. Select an
instance to stop (`x`), kill (`X`), restart (`r`), remove (`z`), peek (`l`), or open its
output (`o`). Each run belongs to the session that launched it, even when it is
controlled from another worktree. The original process and other instances are
not replaced.

The CLI provides the same instance operations. Put global flags before the
command; quote an edited command as one shell argument when it contains shell
syntax:

```sh
pcx -f /worktree/process-compose.yaml -w /worktree run web -- 'npm run dev -- --port 3001'
pcx -f /other/process-compose.yaml instances web
pcx -f /other/process-compose.yaml instance logs INSTANCE_ID -n 100
pcx -f /other/process-compose.yaml instance logs INSTANCE_ID -f
pcx -f /other/process-compose.yaml instance attach INSTANCE_ID --workspace
pcx -f /other/process-compose.yaml instance restart INSTANCE_ID -y
pcx -f /other/process-compose.yaml instance stop INSTANCE_ID -y
pcx -f /other/process-compose.yaml instance kill INSTANCE_ID -y
pcx -f /other/process-compose.yaml instance remove INSTANCE_ID -y
pcx -f /other/process-compose.yaml logs web -f
```

Removing an instance stops it if it is running, then removes its entry; its
captured log file is retained. Stopping the main process leaves alternatives
running. Instances use the launching process's working directory, environment and
restart configuration, and capture output independently. The instance ID is
stable across restarts. `pcx kill` removes all runs owned by that session.

## MCP server

The first pcx process-manager launch starts a shared MCP server on loopback. It
stays available while a pcx client, managed process, or scheduled run remains,
and exits after the last one ends. Run `pcx mcp` to print its current HTTP
endpoint; the endpoint is also recorded in `mcp-endpoint.json` under the pcx
state directory. Configure an MCP client to use that URL with Streamable HTTP.
Requests with non-local Origin or Host headers are rejected.

The server advertises the complete README as `pcx://docs` and offers tools for
sessions, status, start, stop, restart, instance creation and control, output
views, and logs. `pcx_sessions` describes each session's config path, absolute
working directory, Git branch and worktree when available, configured environment
variable names, running count, and connected pcx client PIDs. Environment
values are not included in that listing. Each config-scoped tool takes an
absolute `config` path, optional `workdir`, and optional explicit `session`
name for sessions created with `-n`.

Use `pcx_follow_logs` with a process name or instance ID to receive output in
MCP `notifications/message` events on the HTTP response stream until the run
ends or the request is cancelled. `pcx_logs` returns a bounded tail. MCP stop,
restart, kill, and launch actions run when the corresponding tool is called.

| MCP tool | Arguments in addition to `config`, `workdir`, `session` | Operation |
| --- | --- | --- |
| `pcx_sessions` | none | List sessions and their local metadata. |
| `pcx_status` | none | Inspect configured processes and grouped instances. |
| `pcx_start` | `name` | Start a configured process. |
| `pcx_stop` | `name`, optional `signal` (`term` or `kill`) | Stop a configured process. |
| `pcx_restart` | `name` | Restart a configured process. |
| `pcx_kill_session` | none | Kill the session's managed runs and remove it. |
| `pcx_instances` | `name` | List alternative instances matching a config command. |
| `pcx_start_instance` | `name`, `command` | Start an edited command as a new instance. |
| `pcx_instance_action` | `id`, `action` (`stop`, `kill`, `restart`, or `remove`) | Control or remove one instance. |
| `pcx_logs` | `name` or `id`, optional `lines` | Read a captured output tail. |
| `pcx_follow_logs` | `name` or `id`, optional `lines` | Stream the tail and subsequent output. |
| `pcx_open_output` | `name` or `id`, optional `mode` (`pane`, `tab`, or `workspace`) | Open a multiplexer output view. |

`pcx_sessions` is global and does not take a config path. All other tools
require `config`. For long-running log streams, send the MCP cancellation
notification for the request to stop following without stopping the process.
