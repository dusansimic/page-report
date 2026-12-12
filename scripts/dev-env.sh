#!/bin/sh
# Run a dev daemon command with the worktree's local settings.
#
# Usage: scripts/dev-env.sh <command> [args...]
#
# Needs DB_PORT, SERVER_PORT and WEB_PORT in the environment (mise exports
# them from the [daemons] ports). Loads the optional, gitignored .env and
# .env.local (shell KEY=value syntax: secrets such as PR_SESSION_SECRET,
# PR_PROVIDER, PR_GITHUB_*), then sets the per-worktree PR_* values, which win
# over the files and over config.yml. The values are set per daemon on
# purpose: exporting PR_* from mise [env] would leak them into `go test`.
set -eu

: "${DB_PORT:?}" "${SERVER_PORT:?}" "${WEB_PORT:?}"

set -a
for f in .env .env.local; do
	if [ -f "$f" ]; then
		# shellcheck disable=SC1090
		. "./$f"
	fi
done
set +a

export PR_DEV=true
export PR_LISTEN_ADDR="127.0.0.1:${SERVER_PORT}"
export PR_BASE_URL="http://localhost:${WEB_PORT}"
export PR_DATABASE_URL="postgres://postgres:dev@127.0.0.1:${DB_PORT}/page_report?sslmode=disable"
export PR_DEV_BACKEND="http://127.0.0.1:${SERVER_PORT}"

exec "$@"
