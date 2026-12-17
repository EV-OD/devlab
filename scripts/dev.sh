#!/usr/bin/env bash
# Runs the server on your laptop with a shell on this machine as the only console target.
# Needs .dev-hash (a bcrypt hash of a password you choose: `go run ./cmd/devlab hash-password`)
# and .dev-secret (any 32+ random characters). Both are git-ignored.
set -euo pipefail
cd "$(dirname "$0")/.."
export LAB_ADMIN_HASH="$(cat .dev-hash)"
export LAB_SESSION_SECRET="$(cat .dev-secret)"
export LAB_COOKIE_SECURE=false
export LAB_ALLOW_LOCAL=1
export LAB_TASKS_DIR="$PWD/tasks"
export LAB_ADDR=127.0.0.1:8080
(cd web && pnpm build >/dev/null)
exec go run ./cmd/devlab
