# Rota

Rota decides whose turn it is on one Mac. Several coding agents and scripts
can share the machine's CPU, memory and GPU without tripping over each other,
and without taking it over when you want it for yourself.

Rota is a gatekeeper. It never starts, pauses or stops a process. Agents
announce a job, ask Rota whether they may start, check in while they run,
and say when they are done. Rota answers with one of these:

| Answer | Exit code | What the agent does |
| --- | --- | --- |
| go | 0 | start now |
| wait until 23:10 | 75 | ask again later (`rota wait` does this for you) |
| continue | 0 | keep going |
| wrap up by 13:45 | 10 | stop at a safe point by then, then `rota done ID --paused` |
| pause | 11 | stop at the next safe point, then `rota done ID --paused` |

## What goes into an answer

- **Triggers.** A job can say when it may run: once at a time (`--at`), on a
  cron schedule (`--cron "0 2 * * *"`), only inside a window
  (`--window 22:00-06:00`, optionally `@mon,tue`), or only once the Mac has
  been idle for a while (`--idle 10m`). With no `--at` or `--cron` it is due
  as soon as it is announced.
- **Priority.** low, normal, high or urgent. A higher job always goes first.
  A lower job can slip in ahead only if it will be finished before the higher
  one could start anyway. When a higher job has waited too long (10 minutes
  by default), lower running jobs are asked to wrap up.
- **Resources.** Each job estimates its cores, memory and GPU share, plus its
  run time. Rota counts what running jobs declared and what the Mac is
  actually using, and keeps the total under the share you allow (85% of the
  CPU, everything but 4 GB of memory by default).
- **Your time.** The Mac is available to jobs around the clock until you block
  time, in the dashboard, the menu bar or with `rota block add`. A job that
  would run into your time waits until after it. Running jobs are asked to wrap
  up before it starts, or to pause if it has already started. When you block
  time, Rota tells you which jobs moved and to when.
- **Usage limits.** Jobs can estimate how much of a tool's usage limit they
  will spend (`--usage codex:25`). Rota adds the estimates up against the
  level you last recorded and warns about jobs that may run out. This is only
  ever a warning; it never holds a job back.

## Booking the week ahead

Each project books the work it already knows about for at least the coming
week, so there are fewer surprises. A booking is a job with a time or a
schedule:

```sh
rota book --project mobile-app --name "e2e suite" --at "wed 23:00" --est 1h --cpu 4
rota book --project web-app --name "nightly e2e" --cron "0 2 * * *" --est 40m --cpu 5
```

If the slot is taken, Rota books the nearest free one and says so. At the
booked time, the agent asks as usual (`rota wait ID`). Booked work goes before
ad-hoc work of the same priority. Ad-hoc jobs (`rota add`) still go through the
gatekeeper and are marked "Unplanned" everywhere. The Week view shows every
project's next 7 days, and flags projects with nothing booked
(`rota project add NAME` registers a project before it books anything).
Your blocked time still wins: a booking it covers moves to the next free slot,
and you are told where it went. `rota week` prints the same plan.

## For agents

```sh
id=$(rota add --name "api-server: refactor sync engine" --tool claude \
      --dir ~/Developer/api-server --priority high \
      --cpu 3 --ram 6 --est 90m --usage claude:20)

rota wait "$id"          # returns when it's this job's turn

# … work, and every few minutes:
rota checkin "$id"
case $? in
  10|11) # save state, stop cleanly, ask again later
         rota done "$id" --paused; exit 0 ;;
esac

rota done "$id"          # or: rota done "$id" --failed --note "tests red"
```

`rota ask ID` answers once instead of waiting. Add `--json` to any of these
for machine-readable output. A running job that stops checking in for 20
minutes (and is past its estimate) is marked lost, and its share is released.

Tools Rota knows by name are `claude`, `codex`, `opencode`, `gemini` and
`script`; any other name works too.

## For you

- Dashboard: http://127.0.0.1:7420 (`rota open`). Load, Jobs, My time,
  Activity and Settings. Light by default, with System and Dark.
- Menu bar: load at a glance, what runs next, warnings, "Block next hour".
- Notifications: macOS notifications and the Activity feed in the dashboard.
- Command line: `rota status`, `rota ls`, `rota feed`, `rota block add --for 2h`,
  `rota usage set codex 81 --resets 02:10`, `rota priority ID high`.

## Install

Needs Go and the Xcode command line tools.

```sh
make install
```

That builds `rota` into `~/.local/bin`, registers it with launchd so it runs in
the background and starts at login, and puts the menu bar app in
`~/Applications`. `make uninstall` removes all three. Data stays in
`~/Library/Application Support/Rota`.

## What it's built on

- Go's standard library for the daemon, the API and the command line.
- SQLite, through `github.com/mattn/go-sqlite3`, for jobs, blocked time,
  readings and the feed.
- launchd to keep the daemon running.
- macOS's own tools for machine readings (`sysctl`, `ps`, `vm_stat`, `ioreg`)
  and `osascript` for notifications.
- SwiftUI for the menu bar app.

The dashboard is plain HTML, CSS and JavaScript, built into the binary.
Rota only listens on 127.0.0.1, answers only requests addressed to this Mac,
and refuses changes that come from other web pages.
