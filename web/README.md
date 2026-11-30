# Heimdall web UI

The Heimdall web UI is a Next.js 16 app. It shows jobs, commands and clusters from a Heimdall API.

In production, the Heimdall server proxies the UI at `http://localhost:9090/`. For UI work, run the Next.js dev server on port 4000 and point it at a Heimdall API. You can use a local API or a remote one.

All commands on this page run from the `web/` directory, unless the step says something different.

## Prerequisites

- **Node.js 26.** `web/.nvmrc` pins the version. With [nvm](https://github.com/nvm-sh/nvm), run `nvm use` in `web/`. Other version managers can also read `.nvmrc` (for example `fnm use` or `mise use node@26`).
- **pnpm 12.** The `packageManager` field in `web/package.json` pins the version (`pnpm@12.15.0`). Node 25 and later do not include corepack. Install corepack, then enable it:

  ```bash
  npm install --global corepack
  corepack enable
  ```

  Corepack then uses the pinned pnpm version in this directory. If you do not use corepack, install the same version directly: `npm install --global pnpm@12.15.0`.

- **Docker** with Docker Compose v2 (`docker compose`). You need Docker only for `pnpm dev:stack`.

## Install

```bash
cd web
pnpm install
```

## Run the dev server

```bash
pnpm dev
```

This runs `next dev` on [http://localhost:4000](http://localhost:4000).

### Point the UI at a Heimdall API

The browser calls relative paths, `/api/v1/...` (see `src/common/Services/index.ts`). The Next.js dev server forwards these calls to the Heimdall API. `next.config.ts` sets this rewrite and reads the API location from the `API_URL` environment variable:

```ts
const apiUrl = process.env.API_URL || 'http://localhost:9090'
```

`API_URL` is the base URL of the API, without `/api/v1`. When `API_URL` is not set, the UI uses `http://localhost:9090`. That is the port of the API from `docker compose`.

You can set `API_URL` in two ways:

- **In `web/.env.local`.** Next.js loads this file. Git ignores it (see `web/.gitignore`). Example:

  ```bash
  # web/.env.local
  # Local API (docker compose, or `go run` on the default port):
  API_URL=http://localhost:9090
  # Or a remote API:
  # API_URL=https://heimdall.example.com
  ```

- **In the shell, for one run.** A value in the shell has priority over `.env.local`:

  ```bash
  API_URL=https://heimdall.example.com pnpm dev
  ```

Next.js reads `next.config.ts` when the dev server starts. If you change `API_URL`, stop `pnpm dev` and start it again.

The rewrite runs on the dev server, so the browser does not make cross-origin calls. The rewrite sends the request headers from the browser to the API. With `configs/local.yaml`, the API reads the user name from the `X-Heimdall-User` header (the `auth` section).

## One-command local stack

```bash
pnpm dev:stack
```

This command runs `scripts/dev-stack.sh`. The script:

1. Starts the `postgres` and `heimdall` services from the repository's `docker-compose.yaml` with `docker compose up -d`. Postgres is on host port 5433. The Heimdall API is on host port 9090. The API container creates the database schema when it starts.
2. Waits until `http://localhost:9090/api/v1/commands` answers. The default wait is 180 seconds.
3. Runs `next dev` on [http://localhost:4000](http://localhost:4000) with `API_URL=http://localhost:9090`.

Press `Ctrl+C` to stop the dev server. The containers continue to run, so the next `pnpm dev:stack` starts quickly.

The first run builds the Heimdall Docker image from the repository's `Dockerfile`. This can take several minutes. Docker Compose does not rebuild the image automatically. After you change Go code or `configs/local.yaml`, rebuild the image:

```bash
pnpm dev:stack --build
```

Options:

| Setting             | Default                 | Description                                                                                                                                                                                                                                                                          |
| ------------------- | ----------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `--build`           | not set                 | Rebuild the Heimdall image before the start.                                                                                                                                                                                                                                         |
| `DEV_STACK_API_URL` | `http://localhost:9090` | The address that the script waits for and that the dev server uses as `API_URL`. Set it in the shell. Change it only when Docker publishes ports on a different host. The script does not read `API_URL` from the shell, so an `API_URL` for a remote API does not change the stack. |
| `DEV_STACK_TIMEOUT` | `180`                   | The maximum number of seconds to wait for the API.                                                                                                                                                                                                                                   |

`docker-compose.yaml` gives the `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `AWS_SESSION_TOKEN` and `AWS_REGION` variables from your shell to the API container. Only the plugins that use AWS need them. The `ping` command in `configs/local.yaml` does not need them.

To make test data, submit a `ping` job. See "Submit a Test Job" in the [repository README](../README.md).

### Stop the stack

Stop and remove the containers. The database data stays in the `postgres-db` volume:

```bash
pnpm dev:stack:down
```

Also delete the database volume, for a clean start:

```bash
pnpm dev:stack:down --volumes
```

These commands run `docker compose down` (with `--volumes` for the second command) on the repository's `docker-compose.yaml`. You can also run them from the repository root:

```bash
docker compose down            # keep the data
docker compose down --volumes  # delete the data
```

`--build` works only with `pnpm dev:stack`, and `--volumes` works only with `pnpm dev:stack:down`. The script stops with an error when you use a flag with the wrong command. `pnpm dev:stack` also stops before it starts Docker when `pnpm install` was not done.

To see the API logs, run `docker compose logs -f heimdall` from the repository root.

## End-to-end and visual tests

Playwright runs the E2E suite in `e2e/`. The suite starts the repository's `docker-compose.yaml` stack and uses a real Heimdall API and database. The specs do these checks:

- `e2e/jobs.spec.ts`: Submit a job, find it in the jobs list, open its details page, and cancel a running job.
- `e2e/commands.spec.ts` and `e2e/clusters.spec.ts`: Open the list and detail pages for commands and clusters.
- `e2e/visual.spec.ts`: Compare the six list and detail pages (jobs, commands and clusters) with the screenshots in `e2e/__screenshots__/` (`toHaveScreenshot`).

You need Docker with Docker Compose v2. You do not need Node.js on the host for `pnpm e2e`, but `pnpm` must be on the host to start the script. You can also run `sh e2e/run.sh test`.

### Run the suite

```bash
pnpm e2e
```

This command runs `e2e/run.sh test`. The script:

1. Starts the `postgres` and `heimdall` services from `docker-compose.yaml`, with the overlay `e2e/docker-compose.e2e.yaml`. The overlay uses the Compose project `heimdall-e2e`, so it does not touch the `pnpm dev:stack` containers. The overlay mounts `e2e/heimdall.e2e.yaml` as the API configuration. That file is `configs/local.yaml` plus a `sleep-0.0.1` command (shell plugin, `sleep 600`), so the cancel test has a job that stays `RUNNING`. The API is on host port 9190.
2. Waits until the API is healthy.
3. Runs Playwright in the `mcr.microsoft.com/playwright:v1.65.1-noble` container. Playwright builds this working tree (`next build`), starts `next start` on port 4100 with `API_URL` set to the API, and runs the specs.

The first run builds the Heimdall Docker image. This can take several minutes. To rebuild the image after a Go or configuration change, add `--build`:

```bash
pnpm e2e --build
```

To use a published image and not build one, set `E2E_HEIMDALL_IMAGE`:

```bash
E2E_HEIMDALL_IMAGE=patternoss/heimdall:dev pnpm e2e
```

Arguments after `pnpm e2e` go to `playwright test`. For example, `pnpm e2e -g "Jobs"` or `pnpm e2e e2e/clusters.spec.ts`.

After a run, open the HTML report with `pnpm e2e:report`. When a test fails, the report has the trace, the screenshot, and the screenshot diff.

Stop the E2E containers:

```bash
pnpm e2e:down            # keep the database volume
pnpm e2e:down --volumes  # delete the database volume
```

### Update the screenshot baselines

Make the baselines again after an intended UI change, or after a `@patterninc/pattern-ui` update that changes the look:

```bash
pnpm e2e:update-screenshots
```

Then review the changed PNG files in `e2e/__screenshots__/` before you commit them. Make and check the baselines only with `pnpm e2e` and `pnpm e2e:update-screenshots`. These commands use the pinned Playwright container on `linux/arm64`. Fonts and anti-aliasing are different on other systems, so a screenshot from your host does not match. On an x86 host, Docker emulates `linux/arm64`. This is slower, but the screenshots stay the same.

The visual specs keep the screenshots stable:

- The viewport is fixed (1440 × 1280), the time zone is UTC, the color scheme is light, and animations and the text caret are disabled.
- Before the browser gets an API response, the test changes each `created_at` and `updated_at` to 2025-01-01 00:00:00 UTC. It also changes the generated job ID and job name to fixed values (`e2e/support/stable.ts`). The job ID in the job details header comes from the URL, so the test masks it.
- The test waits until skeletons are gone, the network is idle, and the web fonts are loaded.
- The pixel limit is 0. A change of one label fails the check.

The visual specs are part of the default run because of a risk in `package.json`: it pins `@patterninc/pattern-ui` to `latest`, so a lockfile refresh can change the look of every page.

### Run against a stack that is already running

Use these commands to debug with Playwright on the host (for example `--ui` or `--headed`):

```bash
pnpm e2e:stack                                   # start postgres and heimdall on port 9190
pnpm exec playwright install chromium            # one time
pnpm e2e:local                                   # functional specs; visual specs are skipped
pnpm e2e:local --ui                              # Playwright UI mode
```

`pnpm e2e:local` runs `playwright test` on the host. It does not run the visual specs, because the host renders different pixels. To run them on the host anyway, set `E2E_VISUAL=1`. Expect differences.

Settings:

| Setting               | Default                           | Description                                                                                                                                                                                                                                          |
| --------------------- | --------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `E2E_BASE_URL`        | not set                           | `pnpm e2e:local` only. The base URL of a UI that already runs, for example `http://localhost:9190` (the UI in the `heimdall` container). When you set it, Playwright does not build or start a UI. `pnpm e2e` does not use this value from the host. |
| `E2E_DOCKER_BASE_URL` | not set                           | `pnpm e2e` only. The base URL of a UI that already runs, as the Playwright container sees it, for example `http://heimdall:9090` (the UI in the `heimdall` container). The container gets it as `E2E_BASE_URL`.                                      |
| `E2E_API_URL`         | `http://localhost:<E2E_API_PORT>` | The Heimdall API that the UI on port 4100 calls. `pnpm e2e` sets it to the compose service.                                                                                                                                                          |
| `E2E_PORT`            | `4100`                            | The port of the UI that Playwright starts.                                                                                                                                                                                                           |
| `E2E_API_PORT`        | `9190`                            | The host port of the E2E API container. `pnpm e2e:local` uses it for the default `E2E_API_URL`.                                                                                                                                                      |
| `E2E_HEIMDALL_IMAGE`  | not set (build the image)         | A Heimdall image to use, for example `patternoss/heimdall:dev`.                                                                                                                                                                                      |
| `E2E_VISUAL`          | not set                           | Set to `1` to run the visual specs outside the Playwright container.                                                                                                                                                                                 |

`pnpm e2e:local` builds the UI with `API_URL` set to `E2E_API_URL`. Next.js reads this value when it builds the app. If you start `next start` yourself, build with the same `API_URL`.

## Lint, type-check and format

| Command               | What it does                                                                                          |
| --------------------- | ----------------------------------------------------------------------------------------------------- |
| `pnpm lint`           | Runs ESLint (`eslint.config.mjs`, Next.js core-web-vitals and TypeScript rules).                      |
| `pnpm lint-fix`       | Runs ESLint and fixes the problems that it can fix.                                                   |
| `pnpm type-check`     | Generates the Next.js route types (`next typegen`), then runs strict TypeScript (`tsc --noEmit`).     |
| `pnpm format`         | Checks the Prettier format of all files (`.prettierrc`, `.prettierignore`). It does not change files. |
| `pnpm prettier-check` | Checks the Prettier format of the files in `src/` only.                                               |
| `pnpm prettier`       | Formats all files with Prettier. This changes files.                                                  |
| `pnpm build`          | Makes a production build (`next build`).                                                              |

CI runs `./build.sh --go --ui --test` from the repository root. That command installs the dependencies and runs `pnpm run build`. CI does not run the E2E suite yet. Run `pnpm e2e` before you open a pull request that changes the UI.
