# CLI reference

Every `rota` command, grouped by who uses it. `rota help` prints the same list.

## Agents and scripts

| Command | What it does |
| --- | --- |
| `rota add --name NAME [options]` | Announces a job and prints its id. |
| `rota ask ID` | Answers once: go (exit `0`) or wait (exit `75`). |
| `rota wait ID [--timeout 12h]` | Blocks until the job may go. |
| `rota checkin ID` | While running: continue (`0`), wrap up (`10`) or pause (`11`). |
| `rota done ID [--failed \| --paused] [--note TEXT]` | Says the job stopped. |
| `rota cancel ID` | Takes the job off the list. |
| `rota hold [--name NAME [options] \| ID] -- COMMAND` | Announces a job (or takes one already announced), waits for its go, runs the command in a [process group of its own](#children-in-the-background) and holds the job until every process in it has ended. Then says it is done and exits with the command's status. Takes the options of `add` and `--timeout 12h`. |

### `rota hold`

```sh
rota hold --name "web-app: e2e suite" --est 40m --cpu 6 --ram 12 --needs port:3000 -- npm run e2e
```

- Exit `3` and nothing runs when Rota is not running; exit `75` when the wait
  timed out. Otherwise the exit status is the command's.
- The command gets the job's id in `ROTA_JOB`, so it can call
  `rota checkin "$ROTA_JOB"` by itself. `rota hold` checks in every five
  minutes and prints a wrap-up or pause answer, but it does not stop the
  command.
- Ctrl-C, `kill` and hang-ups are passed to the whole group. In a terminal, the
  command gets the keyboard as it would without `rota hold`.
- If the command exits but left processes running in its group, `rota hold`
  says which and waits for them. If `rota hold` itself is killed, Rota still
  frees the job only once the group is empty.

### Exit codes

| Code | Meaning |
| --- | --- |
| `0` | Go, or continue. |
| `2` | The command was used wrongly. |
| `3` | The daemon is not running. |
| `10` | Wrap up: stop at a safe point by the given time. |
| `11` | Pause: stop at the next safe point. |
| `75` | Wait: ask again later. |

## Booking the week ahead

| Command | What it does |
| --- | --- |
| `rota book --name NAME --at TIME --est 2h [options]` | Books a one-off job. Use `--cron` instead of `--at` for repeating work. |
| `rota week [--project NAME]` | Shows what every project booked for the next 7 days. |
| `rota project add NAME [--dir PATH]` | Registers a project before it books anything. |
| `rota project ls` | Lists projects. |
| `rota project rm NAME` | Removes a project. |

## Options for `add` and `book`

| Option | What it sets |
| --- | --- |
| `--project NAME` | The project. Defaults to the folder's name. |
| `--tool NAME` | `claude` (Claude Code), `codex`, `opencode`, `gemini`, `script`, or any other name. |
| `--dir PATH` | The repo folder. Defaults to the current folder. |
| `--detail TEXT` | A longer description. |
| `--priority LEVEL` | `low`, `normal`, `high` or `urgent`. |
| `--est 45m` | The expected run time. |
| `--cpu CORES` | Cores the job needs. |
| `--ram GB` | Memory the job needs. |
| `--gpu PERCENT` | Share of the GPU the job needs. |
| `--needs NAME` | A [named resource](#named-resources) it holds while running. Repeat, or separate with commas. Also works on `run`. |
| `--usage TOOL:PERCENT` | Expected spend of a tool's usage limit. Repeat for several tools. |
| `--at TIME` | Run once at a time. |
| `--cron "0 2 * * *"` | Run on a five-field cron schedule. |
| `--window 22:00-06:00[@mon,tue]` | Run only inside a daily window, optionally on some days. |
| `--idle 10m` | Run only once the machine has been idle this long. |
| `--pid PID` | The process that does the work, e.g. `--pid $$` in a script. The job [ends when it does](#when-a-job-dies). Also works on `ask`, `wait` and `checkin`; a booking takes it when it asks. |
| `--pgid PGID` | The process group that does the work, instead of `--pid`. The job ends when every process in the group has, [children in the background](#children-in-the-background) included. Works where `--pid` does. |
| `--ask` | Also ask for a go straight away. |
| `--json` | Print JSON. Also works on `ask`, `checkin` and `ls`. |

## You

| Command | What it does |
| --- | --- |
| `rota open` | Opens the dashboard. |
| `rota status` | Shows the load now and what runs next. |
| `rota ls [--all]` | Lists jobs and their answers. `--all` adds finished jobs. Rota deletes finished jobs and activity after 7 days; change it in Settings. |
| `rota show ID` | Shows one job in detail. |
| `rota feed` | Shows what Rota decided, and why. |
| `rota block add --from TIME --to TIME [--label TEXT] [--weekly]` | Blocks time for yourself. Use `--for 2h` instead of `--to`. |
| `rota block ls` | Lists blocked time. |
| `rota block rm ID` | Removes a block. |
| `rota usage set TOOL PERCENT [--resets TIME]` | Records how much of a tool's usage limit is spent. |
| `rota usage` | Shows the recorded usage levels. |
| `rota priority ID LEVEL` | Changes a job's priority. |

## Named resources

For anything only so many jobs may use at once that is not CPU, memory or GPU:
a login token, a port, a shared database, a git lock.

| Command | What it does |
| --- | --- |
| `rota resource ls` | Shows each resource, who holds it and how many wait. |
| `rota resource set NAME CAPACITY` | Lets that many jobs hold it at once. |
| `rota resource rm NAME` | Goes back to one at a time. |

A name takes letters, digits, `.`, `_`, `:` and `-`, and needs no setting up:
until you set a capacity, one job holds it at a time. A job gets its names with
its go and gives them back when it says it is done or paused. A command Rota
froze in enforcer mode keeps them, because it is still holding the thing.

### When a job dies

A job that crashes cannot say it is done. What it held is freed anyway:

| The job | Freed |
| --- | --- |
| Named its process with `--pid` | As soon as that process is gone, when the next job asks or within 10 seconds. While the process lives, the job keeps its names, however long it takes. |
| Ran through `rota hold`, or named its group with `--pgid` | As soon as the last process in the group is gone, in the same way. |
| Runs through `rota run --enforce` | Within about 10 seconds of the command ending, however it ended. |
| Was announced by an agent, without `--pid` | Once the agent's process is gone and two check-ins were missed (10 minutes by default). Work the agent left running keeps its names by checking in. |
| None of these | After 20 minutes without a check-in, but not before its estimate plus 20 minutes. |

Rota remembers a process by its id and start time, so a new process with the
same id is not mistaken for it. Holds survive a restart of the daemon, and it
checks them again when it is back.

### Children in the background

`--pid` follows that one process. If a killed script leaves a child running
(`server &`), the child no longer counts and the next job gets the names while
it still runs. To count the children too, use a process group:

- `rota hold … -- COMMAND` starts the command in a group of its own and ties
  the job to it. This is the simple way, from an agent too.
- `--pgid PGID` ties a job to a group you already have. A script's `$$` is
  often not a group of its own: an agent's shell and the scripts it starts
  usually share one group, and then the job would wait for the agent as well.
  `ps -o pgid= -p $$` shows the group.

Rota remembers the group's leader by its start time and the boot it was made
in, so a later group that gets the same id is not mistaken for it.

A process that leaves the group (with `setsid`, or a daemon that forks itself
away) is not followed. When Rota sees one, it warns in the feed, and `rota hold`
prints a warning, but the job still ends when the group is empty. A process that
has also left its parent cannot be seen at all, so run a server that must keep
a name as a plain child of the command, not as a daemon.

A job that waits with `--pid` leaves the queue when its process dies. Any other
job that could start but does not ask for 20 minutes lets the others go first
until it asks again.

## Enforcer mode (optional, needs pueue)

| Command | What it does |
| --- | --- |
| `rota run --enforce --name NAME [add options] -- COMMAND` | Runs the command through pueue, so Rota can start, pause, resume or stop it. Exits with the command's status. `--detach` returns at once. |
| `rota logs ID [--follow]` | Shows an enforced job's output, kept after it ends. |
| `rota enforce` | Checks that pueue is installed and answering. |
| `rota hooks print claude-code` | Prints the hook settings for Claude Code. |
| `rota hooks install claude-code [--settings PATH]` | Adds the hooks to Claude Code's settings. |
| `rota hooks uninstall claude-code [--settings PATH]` | Removes them. |
| `rota mcp` | Runs an MCP server on stdin and stdout for agent tools, e.g. `claude mcp add rota -- rota mcp`. |

## The daemon

| Command | What it does |
| --- | --- |
| `rota daemon [--port 7420] [--db PATH]` | Runs the daemon in the foreground. |
| `rota service install` | Runs the daemon in the background and at login (launchd or systemd). |
| `rota service uninstall` | Removes the background service. |
| `rota service status` | Shows whether the service is running. |
| `rota tray` | Linux only: the tray icon. macOS has the menu bar app. |
| `rota version` | Prints the version. |

## Times

`TIME` can be:

- `14:30`, the next time that clock time comes round
- `"tue 22:00"`
- `"tomorrow 09:00"`
- `"2026-12-01 09:00"`
- `+2h`, relative to now

Set `ROTA_URL` to reach a daemon on another port, for example
`ROTA_URL=http://127.0.0.1:7421`.
