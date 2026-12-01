# Security

## Reporting a vulnerability

Please report security problems privately, not in a public issue. Use
[GitHub's private vulnerability reporting](https://github.com/psardana/rota/security/advisories/new)
for this repository. Include what you found, how to reproduce it, and which
version of Rota (`rota version`) and which operating system you used.

You'll get an answer within a few days. Once a fix is released, the advisory
is published with credit to you, unless you'd rather stay anonymous.

## What Rota exposes

Rota's daemon listens only on `127.0.0.1` (port 7420 by default). It answers
only requests whose Host is this machine, and every request that changes
something needs an `X-Rota` header that a web page on another site can't send.
Nothing is sent off the machine. In enforcer mode, Rota starts, pauses and
stops commands through pueue, and the Claude Code hooks can turn away or
reroute commands; reports about getting around those checks are welcome too.

## Supported versions

Only the latest release gets security fixes.
