#!/bin/sh
# Starts the docker-compose stack with the E2E config and runs the Playwright suite.
#   run.sh test [--build] [playwright args]  run the suite in the pinned Playwright container
#   run.sh up [--build]                      start postgres and heimdall only, for `pnpm e2e:local`
#   run.sh down [--volumes]                  stop and remove the E2E containers
set -eu

WEB_DIR=$(cd "$(dirname "$0")/.." && pwd)
REPO_DIR=$(cd "$WEB_DIR/.." && pwd)

compose() {
  docker compose -p heimdall-e2e \
    -f "$REPO_DIR/docker-compose.yaml" \
    -f "$WEB_DIR/e2e/docker-compose.e2e.yaml" "$@"
}

MODE=${1:-test}
[ $# -gt 0 ] && shift

BUILD=false
VOLUMES_FLAG=
PASSTHROUGH_FILE=$(mktemp)
trap 'rm -f "$PASSTHROUGH_FILE"' EXIT
for arg in "$@"; do
  case "$arg" in
    --build) BUILD=true ;;
    --volumes) VOLUMES_FLAG=--volumes ;;
    *) printf '%s\n' "$arg" >> "$PASSTHROUGH_FILE" ;;
  esac
done

case "$MODE" in
  test | up | down) ;;
  *) echo "e2e: unknown command: $MODE (use test, up or down)" >&2; exit 1 ;;
esac
if [ "$MODE" != down ] && [ -n "$VOLUMES_FLAG" ]; then
  echo "e2e: --volumes works only with down (pnpm e2e:down --volumes)" >&2; exit 1
fi
if [ "$MODE" != test ] && [ -s "$PASSTHROUGH_FILE" ]; then
  echo "e2e: unknown flag for $MODE: $(tr '\n' ' ' < "$PASSTHROUGH_FILE")" >&2; exit 1
fi

if ! docker info > /dev/null 2>&1; then
  echo "e2e: Docker is not running or not installed. Start Docker and try again." >&2
  exit 1
fi

# docker-compose.yaml passes these through to the API container; only the AWS plugins need them.
export AWS_ACCESS_KEY_ID="${AWS_ACCESS_KEY_ID:-}"
export AWS_SECRET_ACCESS_KEY="${AWS_SECRET_ACCESS_KEY:-}"
export AWS_SESSION_TOKEN="${AWS_SESSION_TOKEN:-}"
export AWS_REGION="${AWS_REGION:-}"

if [ "$MODE" = down ]; then
  compose --profile e2e down $VOLUMES_FLAG
  exit 0
fi

# E2E_HEIMDALL_IMAGE runs another image (a published one such as patternoss/heimdall:dev, or one
# that CI built) instead of building the repository's Dockerfile.
if [ -n "${E2E_HEIMDALL_IMAGE:-}" ]; then
  if [ "$BUILD" = true ]; then
    echo "e2e: --build cannot be used with E2E_HEIMDALL_IMAGE" >&2; exit 1
  fi
  if ! docker image inspect "$E2E_HEIMDALL_IMAGE" > /dev/null 2>&1; then
    compose pull heimdall
  fi
  UP_FLAGS=--no-build
elif [ "$BUILD" = true ]; then
  UP_FLAGS=--build
else
  UP_FLAGS=
fi

echo "e2e: starting postgres and heimdall (project heimdall-e2e)..."
compose up -d --wait $UP_FLAGS postgres heimdall

if [ "$MODE" = up ]; then
  echo "e2e: API is up on http://localhost:${E2E_API_PORT:-9190}. Run 'pnpm e2e:local'."
  exit 0
fi

set --
while IFS= read -r arg; do set -- "$@" "$arg"; done < "$PASSTHROUGH_FILE"
compose run --rm playwright "$@"
