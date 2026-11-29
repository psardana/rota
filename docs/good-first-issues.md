# Good first issues

Small, well-scoped tasks for a first contribution. Each one can be done in an
afternoon without knowing the whole codebase. Comment on the matching issue (or
open one) before you start, so two people don't pick the same thing.

## Command line

- **Shell completions.** Add `rota completion zsh|bash|fish` that prints a
  completion script for the commands and flags listed in `rota help`.
  *Where:* `cmd/rota/main.go`.
- **`--json` for `rota done`.** `add`, `ask`, `checkin` and `ls` already accept
  `--json`. Make `done` print the final job state as JSON too.
  *Where:* `cmdDone` in `cmd/rota/main.go`.
- **Help for one command.** Make `rota help book` (and `rota book --help`)
  print just that command's options instead of the whole usage text.
  *Where:* `cmd/rota/main.go`.

## Tests

- **Tests for the store.** `internal/store` has no tests yet. Add tests that
  open a temporary database and round-trip a job, a blocked time and a feed entry.
  *Where:* new `internal/store/store_test.go`.
- **More cron cases.** Extend `internal/cronexpr/cron_test.go` with ranges,
  steps (`*/15`), day-of-week names and month boundaries.

## Dashboard

- **Keyboard and screen-reader pass.** Check that every button and tab in the
  dashboard can be reached with the keyboard, has a visible focus ring and a
  sensible label. *Where:* `web/static/`.
- **Empty states.** Make sure every view (Load, Week, Jobs, My time, Activity)
  shows a helpful message and a next step when there is no data.

## Docs

- **Agent recipes.** Add a `docs/recipes.md` with short, tested examples of
  wrapping common jobs (a test suite, a Docker build, a video render) in
  `rota add`, `wait`, `checkin` and `done`.
- **Troubleshooting.** Write a short guide covering "the daemon is not
  running" (exit code 3), checking `rota service status`, and where the logs
  and database live.

## Bigger, once you know your way around

- **GPU readings on NVIDIA and AMD.** Linux readings for NVIDIA and AMD GPUs
  exist but have never been tested on real hardware. If you have one, run Rota
  and report or fix what you see. *Where:* `internal/sysinfo`.
- **More agent hooks.** Enforcer mode starts with hooks for one coding agent.
  Add the same for Codex, OpenCode or Gemini CLI.
- **Windows support.** Readings, a background service and notifications for
  Windows. Open an issue first to agree on the approach.
- **CI.** A GitHub Actions workflow that runs `go vet` and `go test` on macOS
  and Linux for every pull request.
