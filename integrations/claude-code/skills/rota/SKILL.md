---
name: rota
description: Use before any heavy work on this machine - browser or UI tests, end-to-end suites, renders, video or audio work, model runs, benchmarks, large migrations or long agent runs - and when booking recurring work for a project. Rota decides whose turn it is on the machine. Ordinary builds and unit tests are not heavy.
---

# Heavy work goes through Rota

This machine is shared by several agents and by its owner. Rota decides whose
turn it is. Use the `rota_*` tools (or the `rota` command if the tools are not
available).

## Ad-hoc heavy work

1. Announce it with `rota_announce`: a name that starts with the project
   (`"web-app: e2e suite"`), an estimate (`est`, e.g. `40m`), and `cpu`, `ram`
   and `gpu` if you can guess them. Add `usage`, e.g. `["claude:15"]`, for a
   long agent run.
2. Start only on **GO**. On **WAIT**, do light work and call `rota_ask` again
   after the time given. Never start the heavy part early.
3. While it runs, call `rota_checkin` every few minutes. **CONTINUE** means keep
   going. **WRAP UP** means stop at a safe point by the time given. **PAUSE**
   means stop at the next safe point.
4. When it stops, call `rota_done`: result `ok`, `failed` (with a `note`), or
   `paused` after a wrap-up or pause. Tell the user where you stopped.

When the heavy part is one shell command you run yourself, you can do all of
this in one step: `rota hold --name "web-app: e2e suite" --est 40m -- npm run e2e`.
It waits for the go, runs the command, holds the job until every process the
command started has ended, and says it is done. Run it in the background if it
is long, and stop the command yourself if Rota says WRAP UP or PAUSE.

## Logins, ports and shared databases

If the work uses something only one job may use at a time (a release tool's
login, a fixed port, a shared database), pass it in `needs`, e.g.
`["release-login"]`, even when the work is light. Start only on **GO**, and call
`rota_done` as soon as you have finished with it.

## Known and recurring work

Book it a week ahead with `rota_book`, using `at` (`"tue 22:00"`) for one-off
work or `cron` (`"0 2 * * *"`) for repeating work. Rota moves a booking whose
slot is taken and says where. Check the plan with `rota_week`.

## Rules

- The owner's blocked time always wins. Never work around WAIT, WRAP UP or
  PAUSE, and never change the owner's blocks or priorities.
- Usage warnings are only warnings. Mention them to the user; don't stop for them.
- If Rota is not running, say so and ask the user before starting heavy work.
- If you can't tell whether something is heavy, ask the user.
