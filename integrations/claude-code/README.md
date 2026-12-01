# Rota for Claude Code

This plugin connects Claude Code to [Rota](https://github.com/psardana/rota), a
local gatekeeper that lets coding agents, scripts and you share one machine's
CPU, memory and GPU. With it, heavy commands wait their turn, sessions wrap up
before the time you've blocked for yourself, and Claude can announce, check in
on and book heavy work through MCP tools.

The plugin needs Rota itself, installed and running on the same machine:

```sh
curl -fsSL https://raw.githubusercontent.com/psardana/rota/main/install.sh | sh
```

or `brew tap psardana/rota https://github.com/psardana/rota && brew install rota`.
Without Rota, the hooks do nothing and the MCP server reports that Rota isn't
installed.

## What it adds

- **MCP tools** (`rota_status`, `rota_announce`, `rota_ask`, `rota_checkin`,
  `rota_done`, `rota_book`, `rota_week`, `rota_cancel`). Each one runs the
  matching `rota` command, so the answers are the same as on the command line.
- **A skill** that tells Claude when to use those tools: before browser or UI
  tests, renders, media or model work and other long, heavy jobs.
- **Hooks** on session start, before and after each tool call, on stop and on
  session end. They let Rota see the session, send heavy shell commands through
  its queue, turn away a heavy command that would run into your blocked time,
  and ask the session to reach a safe stopping point before that time.
  Builds and unit tests run as they are.

## What it runs and reads

Everything stays on your machine. The plugin's only script,
`hooks/rota.sh`, finds the `rota` command (from `ROTA_BIN`, your `PATH`,
`~/.local/bin`, `/opt/homebrew/bin` or `/usr/local/bin`) and runs it with the
hook or MCP arguments. `rota` talks only to the Rota service on
`127.0.0.1:7420`. Nothing is sent anywhere else.

Before a hook call, the script reads `~/.claude/settings.json` only to check
whether Rota's own hooks were already added there with
`rota hooks install claude-code`. If they were, the plugin's hooks do nothing,
so a session isn't reported twice. The plugin never changes that file.

Rota never stops Claude Code itself. If a session keeps working past its
wrap-up time, Rota can stop that session's heavy child processes (for example
a long browser test), and it says which ones in its activity feed.

## License

MIT. See the [Rota repository](https://github.com/psardana/rota) for the
source, the documentation and how to report a security problem.
