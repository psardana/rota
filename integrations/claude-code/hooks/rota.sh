#!/bin/sh
# Finds the rota command and runs it. It never gets in the session's way:
# when Rota is not installed, a hook call does nothing and exits 0.
ROTA="${ROTA_BIN:-}"
[ -n "$ROTA" ] && [ -x "$ROTA" ] || ROTA=$(command -v rota 2>/dev/null)
[ -n "$ROTA" ] || { [ -x "$HOME/.local/bin/rota" ] && ROTA="$HOME/.local/bin/rota"; }
[ -n "$ROTA" ] || [ ! -x /opt/homebrew/bin/rota ] || ROTA=/opt/homebrew/bin/rota
[ -n "$ROTA" ] || [ ! -x /usr/local/bin/rota ] || ROTA=/usr/local/bin/rota

if [ "$1" = "hook" ]; then
	[ -n "$ROTA" ] || exit 0
	# Hooks added with `rota hooks install claude-code` already do this; don't report twice.
	grep -q 'hooks/claude-code.sh' "$HOME/.claude/settings.json" 2>/dev/null && exit 0
	exec "$ROTA" "$@"
fi

if [ -z "$ROTA" ]; then
	echo "rota is not installed. See https://github.com/psardana/rota#install" >&2
	exit 1
fi
exec "$ROTA" "$@"
