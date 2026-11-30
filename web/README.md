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

## Browser monitoring (optional)

The UI can send browser errors and real user monitoring (RUM) data to [Datadog RUM](https://docs.datadoghq.com/real_user_monitoring/browser/). **Monitoring is off by default.**

When monitoring is off:

- The Datadog SDK does not load. The browser does not download it.
- The browser makes no calls to Datadog.
- The page has no Datadog ids or tokens. The build and the Docker image also have none.

### Turn it on

Set `HEIMDALL_DD_RUM_APPLICATION_ID` and `HEIMDALL_DD_RUM_CLIENT_TOKEN`. Monitoring starts only when both variables have a value. Use a Datadog **client token**. A client token is public: the browser receives it. Do not use an API key.

The Next.js server reads these variables **at request time**, not at build time. Thus one image works with different settings, and you set the variables when you start the container. Do not use `NEXT_PUBLIC_*` names for them: `next build` copies `NEXT_PUBLIC_*` values into the bundle, and the image would then contain them. For local development, put the variables in `web/.env.local` (see `web/.env.example`) or set them in the shell. Then restart the server.

| Variable                                     | Default         | Description                                                                                                                                        |
| -------------------------------------------- | --------------- | -------------------------------------------------------------------------------------------------------------------------------------------------- |
| `HEIMDALL_DD_RUM_APPLICATION_ID`             | not set         | Required. The RUM application id.                                                                                                                  |
| `HEIMDALL_DD_RUM_CLIENT_TOKEN`               | not set         | Required. The RUM client token.                                                                                                                    |
| `HEIMDALL_DD_RUM_SITE`                       | `datadoghq.com` | The Datadog site, for example `datadoghq.eu` or `us5.datadoghq.com`.                                                                               |
| `HEIMDALL_DD_RUM_SERVICE`                    | `heimdall-web`  | The service name in Datadog.                                                                                                                       |
| `HEIMDALL_DD_RUM_ENV`                        | not set         | The environment tag, for example `prod`.                                                                                                           |
| `HEIMDALL_DD_RUM_VERSION`                    | not set         | The version tag, for example the image tag.                                                                                                        |
| `HEIMDALL_DD_RUM_SESSION_SAMPLE_RATE`        | `100`           | The percentage of sessions to monitor (0 to 100).                                                                                                  |
| `HEIMDALL_DD_RUM_SESSION_REPLAY_SAMPLE_RATE` | `0`             | The percentage of monitored sessions to record with Session Replay (0 to 100). `0` turns Session Replay off.                                       |
| `HEIMDALL_DD_RUM_DEFAULT_PRIVACY_LEVEL`      | `mask`          | The privacy level for Session Replay: `mask`, `mask-user-input`, `mask-unless-allowlisted` or `allow`. `mask` hides all text and all input values. |

The UI ignores a sample rate that is not a number from 0 to 100, and an unknown privacy level. It then uses the default.

### What the UI sends

- Uncaught errors and unhandled promise rejections.
- Errors that the Next.js error boundaries catch (`src/app/error.tsx` and `src/app/global-error.tsx`). Errors from Server Components include the Next.js `digest`. Use the digest to find the error in the server logs.
- Page views, user actions, resources (for example API calls), long tasks and Core Web Vitals.

Privacy defaults:

- Session Replay is off (`0`).
- If you turn on Session Replay, `mask` hides all text and input values.
- Action names are also masked (`enablePrivacyForActionName`), so the text of a clicked element does not go to Datadog.
- Query strings are removed from page URLs, referrers and resource URLs before an event is sent. The list pages keep their filters (for example `?user=` or `?name=`) in the query string, so filter values do not go to Datadog.

The code is in `src/common/Monitoring/`. The tests are `src/common/Monitoring/*.test.ts(x)`.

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

CI runs `./build.sh --go --ui --test` from the repository root. That command installs the dependencies and runs `pnpm run build`.
