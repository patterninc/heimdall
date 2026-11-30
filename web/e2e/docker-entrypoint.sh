#!/bin/sh
# Runs inside the Playwright container (see docker-compose.e2e.yaml). Installs Linux dependencies,
# runs Playwright with the given arguments, then gives the written files back to the host user.
set -eu

npm install --global --silent "$(node -p "require('./package.json').packageManager")"
pnpm install --frozen-lockfile

status=0
pnpm exec playwright test "$@" || status=$?

owner=$(stat -c %u:%g /work)
for dir in e2e/__screenshots__ test-results playwright-report next-env.d.ts; do
  if [ -e "$dir" ]; then chown -R "$owner" "$dir"; fi
done

exit $status
