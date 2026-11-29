# Contributing to Rota

Thanks for your interest in Rota. Bug reports, ideas, docs fixes and code are all
welcome. This guide explains how to get set up and what makes a change easy to
accept.

## Ways to help

- **Report a bug.** Open an issue with the bug template. Include `rota version`,
  your OS version and the output of `rota feed` around the time it went wrong.
- **Suggest a feature.** Open an issue with the feature template and describe the
  problem before the solution.
- **Pick up a first issue.** See [docs/good-first-issues.md](docs/good-first-issues.md)
  or issues labelled `good first issue`.
- **Improve the docs.** If something in the README confused you, it will confuse
  others too.

For anything larger than a small fix, please open an issue first so we can agree
on the approach before you spend time on it.

## Development setup

You need Go 1.27 or later. No C compiler is needed, because the SQLite driver is
pure Go. To build the macOS menu bar app you also need the Xcode command line
tools. Rota builds and runs on macOS and Linux, and `make cross` builds Linux
and macOS binaries from either.

```sh
git clone https://github.com/psardana/rota.git
cd rota
make build        # builds build/rota
make test         # go test ./...
make vet          # go vet ./...
make menubar      # macOS only: builds the menu bar app into build/Rota.app
```

To try your build without touching an installed copy, run a daemon on another
port with its own database:

```sh
./build/rota daemon --port 7421 --db /tmp/rota-dev.db
```

In a second terminal:

```sh
export ROTA_URL=http://127.0.0.1:7421
./build/rota add --name "try it" --est 5m --cpu 1
./build/rota status
```

The dashboard for that daemon is at http://127.0.0.1:7421.

## Project layout

| Path                | What lives there                                            |
| ------------------- | ----------------------------------------------------------- |
| `cmd/rota`          | The command line, service setup and the Linux tray.        |
| `internal/gate`     | The decision engine. Pure functions, no I/O, well tested.   |
| `internal/server`   | The daemon: HTTP API, background loop, bookings.           |
| `internal/store`    | SQLite storage.                                             |
| `internal/sysinfo`  | Machine readings for macOS and Linux.                       |
| `internal/enforce`  | Optional enforcer mode (pueue backend, agent hooks).        |
| `internal/cronexpr` | Cron expression parsing.                                    |
| `internal/notify`   | Desktop notifications.                                      |
| `web/`              | The dashboard (plain HTML, CSS and JavaScript, embedded).   |
| `macos/`            | The SwiftUI menu bar app.                                   |

## Principles

These shape most design decisions, so please keep them in mind:

1. **Gatekeeper by default.** Rota answers questions and leaves running the job
   to the agent. Enforcer mode, where Rota pauses or stops jobs itself, is
   strictly opt-in.
2. **The person's time wins.** Blocked time always beats any job.
3. **Warn, don't block, on usage limits.** Usage estimates produce warnings only.
4. **Local only.** Rota listens on 127.0.0.1 and sends nothing off the machine.
5. **Few dependencies.** The standard library is preferred. Please discuss a new
   dependency in an issue before adding it.

## Making a change

1. Fork the repo and create a branch from `main`.
2. Keep each pull request focused on one thing.
3. Add or update tests. Changes to `internal/gate` need a test that shows the
   decision before and after.
4. Run `make vet test` and make sure both pass.
5. Format Go code with `gofmt`.
6. Update the README or `rota help` text if behaviour changes.
7. Open a pull request and fill in the template.

### Commit messages

Write the subject in the imperative mood ("Add idle trigger to rota book"),
keep it under about 72 characters, and use the body to explain *why*.

### Code style

- Go: standard `gofmt` formatting and the usual `go vet` checks. Prefer small,
  clear functions and comments that explain why, not what.
- Dashboard: plain HTML, CSS and JavaScript with no build step and no framework.
  Check both light and dark themes.
- User-facing text: short, plain sentences. Times in 24-hour format.

## Reporting a security issue

Please do not open a public issue for a security problem. Use GitHub's
[private vulnerability reporting](../../security/advisories/new) instead.

## Code of conduct

Everyone taking part is expected to follow the [code of conduct](CODE_OF_CONDUCT.md).
