# Runbook: upgrade web dependencies

This runbook tells you how to upgrade the npm dependencies of the web UI in `web/`. It covers Next.js, React, `@patterninc/pattern-ui`, and urgent security (CVE) fixes. It does not cover Go modules, the Go version or the Docker base images.

All commands run from `web/`, unless the step says something different. The commands were tested on 2026-11-30 with Node 26.13.1 and pnpm 12.15.0.

## Before you start

### Tools

Use the versions that the repository pins. See [Prerequisites](../../README.md#prerequisites) in the web README.

- **Node 26** from `web/.nvmrc`. `nvm use`, `fnm use` or `mise use node@26`.
- **pnpm 12.15.0** from `packageManager` in `web/package.json`. If pnpm is not installed:

  ```bash
  npm install --global "$(node -p "require('./package.json').packageManager")"
  ```

### How the repository controls installs

Know these four rules before you change a dependency:

| Rule                      | Where                                                             | What it does                                                                                                                                                                                                                                                                          |
| ------------------------- | ----------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Frozen lockfile**       | `build.sh` (`pnpm install --frozen-lockfile`)                     | CI and the Docker build install exactly the versions in `pnpm-lock.yaml`. If `package.json` and the lockfile do not agree, the install fails. Always commit `package.json` and `pnpm-lock.yaml` together.                                                                             |
| **Minimum release age**   | pnpm default, `minimumReleaseAgeExclude` in `pnpm-workspace.yaml` | pnpm does not select a version that is less than one day old (1440 minutes) when it resolves a range or a dist-tag. This lowers the risk of a compromised release. `@patterninc/pattern-ui` is excluded, so it installs with no delay. See [Release age gate](#the-release-age-gate). |
| **Build scripts**         | `allowBuilds` in `pnpm-workspace.yaml`                            | Dependency install scripts do not run unless the package is listed. `unrs-resolver: false` blocks one. If a new dependency needs its install script, add it here and say why in the pull request.                                                                                     |
| **Skipped optional deps** | `ignoredOptionalDependencies` in `pnpm-workspace.yaml`            | `sharp` is never installed, because Heimdall does not use `next/image` optimization.                                                                                                                                                                                                  |

### The release age gate

pnpm 12 applies `minimumReleaseAge` (default 1440 minutes) when it **selects** a version for a range or a tag. We saw this on 2026-11-30:

- `pnpm add next@canary` selected `16.5.0-canary.72`, not `16.5.0-canary.73`, which was 9 hours old.
- `pnpm add next@16.5.0-canary.73` (an exact version) installed it with no error and no warning.

Thus an exact version is a way past the gate. Use it only for an urgent CVE fix (see [Urgent CVE](#urgent-cve-fix)). Do not use an exact version only to get a release faster. Do not add packages to `minimumReleaseAgeExclude`, and do not set `minimumReleaseAge` to `0` in the repository. The only exclusion is pattern-ui (see [ADR 0001](../adr/0001-migrate-react-ui-to-pattern-ui.md)).

### What CI checks

Branch protection on `main` requires the **`build`** check. This is the **Build and Test** workflow (`.github/workflows/build.yml`). It runs:

```bash
./build.sh --go --ui --test
```

For the web UI, this does `pnpm install --frozen-lockfile`, then `pnpm test`, then `pnpm run build`. `next build` also runs the TypeScript type check. CI does **not** run `pnpm lint`, `pnpm type-check` or `pnpm format`. Run them yourself.

Merges to `main` use squash only. One pull request is one commit on `main`, so you can revert an upgrade with one `git revert`.

Wiz scans each pull request and adds a comment with its findings (vulnerabilities, secrets, SAST). Read it before you merge.

## The standard check

Run this after each dependency change. The times in the comments were measured on a Linux arm64 machine on 2026-11-30, with a warm pnpm store.

```bash
pnpm install --frozen-lockfile   # the lockfile agrees with package.json (2 s)
pnpm lint                        # ESLint (3 s)
pnpm type-check                  # next typegen + tsc --noEmit, TypeScript 7 (2 s)
pnpm format                      # Prettier check, does not change files (1 s)
pnpm test                        # Vitest with coverage thresholds (5 s)
pnpm build                       # next build, the same build that CI runs (3 to 10 s)
pnpm audit --prod                # known advisories in runtime dependencies (1 s)
```

Then do a manual check in a browser:

```bash
pnpm dev:stack        # local API in Docker + next dev on http://localhost:4000
# or, against an API that runs already:
pnpm dev
```

Open each page and look for errors in the browser console and in the terminal:

1. `/jobs`: filters, the `status` and `tags` filters, sort on `Created At`, go to page 2 and back, select an auto-refresh interval and wait for one refresh.
2. `/jobs/<id>`: SQL code block, "API response" button, cancel button on a running job.
3. `/commands` and `/clusters`: filters, sort, pages, a detail page.
4. Light and dark theme (the theme switcher in the nav).
5. A narrow window (less than 640 px) for the mobile nav and filter drawers.

To get test data, submit a `ping` job (see "Submit a Test Job" in the [repository README](../../../README.md)).

If you can, run the full CI command from the repository root. It needs Go 1.27.3:

```bash
./build.sh --go --ui --test
```

### The Next.js security reminder

Next.js 16.4 and later can stop `next build` or `next dev` when the installed version has a known security advisory (`experimental.agentUpgrade`, default `security`):

- In an interactive terminal, it shows a prompt for 10 seconds. If you do not answer, it continues.
- When a coding agent runs the command, the first run stops with `SecurityFatalError: Your version of Next.js is affected by a known security vulnerability.` Run the same command again and it continues.
- In CI it does not stop the build.

The reminder is a correct signal that Next.js needs an upgrade. It is not a failure of your change. Do the upgrade in a separate pull request.

## Find and evaluate an upgrade

1. List the old packages:

   ```bash
   pnpm outdated
   ```

2. List known advisories:

   ```bash
   pnpm audit --prod      # runtime dependencies only
   pnpm audit             # all, also devDependencies
   ```

3. Find why a package is installed (direct or transitive):

   ```bash
   pnpm why <package>
   ```

4. See when a version was published, to know if the release age gate will allow it:

   ```bash
   pnpm view <package> time --json | grep '"<version>"'
   ```

5. Read the release notes from the current version to the target version. Look for breaking changes, removed APIs and changed peer dependencies:

   | Package                      | Release notes                                                                                                                                                                                                            |
   | ---------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
   | `next`, `eslint-config-next` | [github.com/vercel/next.js/releases](https://github.com/vercel/next.js/releases). After an install, the guides for the installed version are in `node_modules/next/dist/docs/` (see [`web/AGENTS.md`](../../AGENTS.md)). |
   | `react`, `react-dom`         | [react.dev/versions](https://react.dev/versions) and [github.com/facebook/react/releases](https://github.com/facebook/react/releases)                                                                                    |
   | `@patterninc/pattern-ui`     | No release notes. Read the commits to `lib/pattern-ui` in `patterninc/pattern-exp` between the two build SHAs (the last part of the version, for example `...65d5c2ce3a27`).                                             |
   | `nuqs`                       | [github.com/47ng/nuqs/releases](https://github.com/47ng/nuqs/releases)                                                                                                                                                   |
   | `@tanstack/react-query`      | [github.com/TanStack/query/releases](https://github.com/TanStack/query/releases)                                                                                                                                         |

6. Check the peer ranges of the packages that depend on the one you upgrade:

   ```bash
   pnpm view nuqs peerDependencies
   pnpm view @patterninc/pattern-ui peerDependencies
   pnpm peers check
   ```

   On 2026-11-30, `pnpm peers check` reports unmet `eslint` peers for `eslint-plugin-import`, `eslint-plugin-jsx-a11y` and `eslint-plugin-react` (from `eslint-config-next`) with ESLint 10. This is a known state, and `pnpm lint` passes. Look for **new** problems only.

7. Make one pull request for each upgrade group (for example "Next.js 16.4.6" or "pattern-ui"). Do not mix an upgrade with application changes.

## Upgrade Next.js

`next` and `eslint-config-next` have the same exact version in `package.json`. Keep them the same.

**Patch or minor version** (for example 16.4.3 to 16.4.6):

```bash
pnpm add next@16.4.6
pnpm add --save-dev eslint-config-next@16.4.6
```

Give an exact version. pnpm writes it to `package.json` with no range, the same as the current entries.

**Major version** (for example 16 to 17):

1. Read the upgrade guide for the new version on [nextjs.org/docs](https://nextjs.org/docs/app/guides/upgrading).
2. Run the codemod. It changes `package.json` and code:

   ```bash
   pnpm dlx @next/codemod@latest upgrade <version>
   ```

3. Read the diff of the codemod. It can change files in `src/`, `next.config.ts` and `tsconfig.json`.
4. Check that `nuqs` supports the new Next.js version (`pnpm view nuqs peerDependencies`). Upgrade `nuqs` in the same pull request if necessary. See [ADR 0002](../adr/0002-url-state-with-nuqs.md).

**Check these areas** in addition to the [standard check](#the-standard-check):

- `next.config.ts`: `reactCompiler: true`, the `/api/v1/:path*` rewrite to `API_URL`, and the CORS headers. Check that `pnpm dev` still forwards `/api/v1/...` to the API.
- `src/proxy.ts`: the Next.js proxy (it was `middleware.ts` before Next.js 16). It copies the `X-Heimdall-User` and `X-Heimdall-Version` headers into cookies. `src/proxy.test.ts` tests its matcher.
- `next typegen` in `pnpm type-check`.
- `web/AGENTS.md`: `next dev` rewrites the block between `<!-- BEGIN:nextjs-agent-rules -->` and `<!-- END:nextjs-agent-rules -->`. If the block changes after the upgrade, commit the change.
- The Docker image runs `./node_modules/.bin/next start` (`entrypoint.sh`). If the major version changes how `next start` works, build and run the image (see [Rollback](#rollback) for the build command).

## Upgrade React

`react` and `react-dom` must have the same version. Upgrade `@types/react` and `@types/react-dom` at the same time.

For a minor or patch version, update within the current ranges (`^19.2.4`):

```bash
pnpm update react react-dom @types/react @types/react-dom
```

For a new major version, add `--latest`. It ignores the ranges in `package.json` and writes the new ranges. Check the peer ranges below before you do this.

Check these areas:

- **Peer ranges.** `@patterninc/pattern-ui` needs `react ^19` and `react-dom ^19`. `nuqs` and `@tanstack/react-query` also have React peer ranges. For a new major version of React, all of them must support it before you upgrade.
- **Next.js.** The App Router (all pages are in `src/app/`) does not run the `react` and `react-dom` from `package.json`. Next.js aliases them, on the server and in the browser, to its own copy in `node_modules/next/dist/compiled/react` (`createVendoredReactAliases` in `next/dist/build/create-compiler-aliases.js`). The React version in `package.json` is used only by the tests, the types and the peer checks. `pnpm audit` and Wiz also report only that version, because the bundled copy (`react-builtin`) has no package version. So a React upgrade does not change the React that users run, and a React CVE in the shipped UI is fixed by a [Next.js upgrade](#upgrade-nextjs). To close the scanner finding, also upgrade `react` and `react-dom` (see [Urgent CVE fix](#urgent-cve-fix)). Read the Next.js release notes for the React version that it bundles.
- **React Compiler.** `next.config.ts` sets `reactCompiler: true` with `babel-plugin-react-compiler`. Upgrade the compiler plugin when the React release notes tell you to.
- **Tests.** `@testing-library/react` must support the new React version.

## Upgrade pattern-ui

`package.json` has `"@patterninc/pattern-ui": "latest"`. The lockfile decides the installed build. There is no semver: each build is `0.0.0-main.<timestamp>.<sha>`. See [ADR 0001](../adr/0001-migrate-react-ui-to-pattern-ui.md).

1. Find the current and the newest build:

   ```bash
   grep "^  '@patterninc/pattern-ui@" pnpm-lock.yaml
   pnpm view @patterninc/pattern-ui dist-tags
   ```

2. Read the commits to `lib/pattern-ui` in `patterninc/pattern-exp` between the two SHAs. Look for removed or renamed exports, changed props and changed CSS.

3. Update the lockfile:

   ```bash
   pnpm update @patterninc/pattern-ui
   ```

   This changes only `pnpm-lock.yaml`. `package.json` stays `latest`. pattern-ui is in `minimumReleaseAgeExclude`, so pnpm takes the newest build, also one that is minutes old.

4. Run the [standard check](#the-standard-check). Pay attention to:

   - **Type errors** from removed exports or changed props. All imports use subpaths (`@patterninc/pattern-ui/<component>`). Find each use with:

     ```bash
     grep -rhn "from '@patterninc/pattern-ui[^']*'" src | sed "s/.*from //" | sort | uniq -c | sort -rn
     ```

   - **Snapshot tests.** `src/components/ListPage/__snapshots__/` and `src/components/DetailPage/__snapshots__/` contain pattern-ui markup. A snapshot change is normal after a pattern-ui update. Read the `.snap` diff. If the change is correct, update the snapshots and commit them:

     ```bash
     pnpm vitest run -u
     ```

   - **Providers.** `src/common/ClientLayout/AppRoot.tsx` and `src/test/render.tsx` use `SimpleProvider`, `ThemeProvider` and `i18n`. If pattern-ui changes them, update both files.
   - **jsdom stubs.** If a test fails with a missing browser API, add a stub to `src/test/setup.ts`.

5. Do the manual check in a browser. Visual changes do not show in a type check. Do the check in light and dark theme and at mobile width.

## Urgent CVE fix

Use this procedure when Wiz, `pnpm audit`, GitHub, the Next.js security reminder, or a vendor advisory reports a vulnerability in a web dependency.

### 1. Find the facts

- Get the CVE or GHSA ID, the vulnerable package, the vulnerable versions and the fixed version. Wiz gives these in its pull request comment (open "View scan details in Wiz") or in the pull request from Pattern Security Automation. `pnpm audit --prod` gives the same facts for known advisories.
- Find if the package is direct or transitive:

  ```bash
  pnpm why <package>
  ```

- Find if the package is in the runtime image. Dependencies in `dependencies` are in the image. `devDependencies` are used only for build and test. The Docker image copies the full `web/` folder, with `node_modules`, so a dev dependency is in the image too. Wiz can report it.

### 2. Fix a direct dependency

Upgrade to the fixed version. For a CVE in `react` or `react-dom`, do two things. First, upgrade Next.js to a version that bundles the fixed React (see [Upgrade React](#upgrade-react)). Check the bundled version with `grep -o 'version = "[^"]*"' node_modules/next/dist/compiled/react/cjs/react.production.js`, because `pnpm audit` cannot see this copy. Second, upgrade `react` and `react-dom` in `package.json` to the fixed version, so that `pnpm audit` and Wiz stop reporting the advisory. For other packages, use the procedure for the package above (Next.js, pattern-ui), or:

```bash
pnpm add <package>@<fixed-version>            # dependencies
pnpm add --save-dev <package>@<fixed-version> # devDependencies
```

### 3. Fix a transitive dependency

First, try to upgrade the direct dependency that pulls it in (from `pnpm why`). This is the best fix.

If that is not possible, add an override. `pnpm audit --fix` writes overrides for all known advisories:

```bash
pnpm audit --fix override
pnpm install
```

This adds an `overrides` block to `pnpm-workspace.yaml`, for example:

```yaml
overrides:
  minimatch@>=7.0.0 <11.0.1: ^11.0.1
```

Remove the overrides that you do not need for this CVE. Keep each override as narrow as possible (a vulnerable range on the left side). Add a comment with the CVE ID. For example:

```yaml
overrides:
  # CVE-2026-XXXXX, remove when eslint-config-next pulls a fixed version
  'minimatch@>=7.0.0 <11.0.1': ^11.0.1
```

`pnpm audit --fix update` is the other method. It re-resolves the lockfile to versions that are not vulnerable, with no override. Use it when the fixed version is in the current ranges.

Remove an override when the direct dependency includes the fix. An old override can block a later upgrade.

### 4. When the fixed version is less than one day old

The release age gate stops pnpm from selecting it with a range or a tag. You have two options:

1. **Wait** until the version is one day old. Then do the normal upgrade. This is the best option if the risk allows it.
2. **Give the exact version** (`pnpm add next@16.4.6`, or an exact version on the right side of an override). pnpm installs an exact version that is less than one day old (see [Release age gate](#the-release-age-gate)). Before you do this:
   - Make sure that the version is from the official maintainers: it is in the advisory, in the release notes, and in the GitHub release.
   - Say in the pull request that the version was less than one day old and why you did not wait.

Do not change `minimumReleaseAge` or `minimumReleaseAgeExclude` to install the fix.

### 5. Ship

1. Run the [standard check](#the-standard-check). Make sure that `pnpm audit --prod` no longer reports the advisory.
2. Open a pull request. Give the CVE ID, the package, the old and new versions, and the Wiz finding link in the description.
3. If Pattern Security Automation opened a pull request but could not update the lockfile (for example PR [#135](https://github.com/patterninc/heimdall/pull/135), "lock regen timed out"), check out its branch. Run `pnpm install` in `web/` and commit `pnpm-lock.yaml` to that branch. Its instructions say `npm install`. Do not use npm in this repository.
4. Wait for the `build` check and the Wiz comment. If you need help with a Wiz finding, ask in `#wiz-alerts`.
5. After the merge, the **Build and Push Docker image** workflow pushes `patternoss/heimdall:dev` from `main`. A release tag (`v*`) pushes a version tag. Deploy the new image as usual.

### If no fix exists

If no fixed version exists, do not add an override to a version that is not fixed. Record the finding, the risk, and how the UI uses the package, in the Wiz finding or a ClickUp task. Ask in `#wiz-alerts` for an exception. Check again when a fix is released.

## Rollback

An upgrade is one squash commit on `main`. To roll it back:

```bash
git revert <commit>
cd web
pnpm install --frozen-lockfile
pnpm test && pnpm build
```

Open the revert as a pull request. The `build` check must pass.

If you revert a CVE fix, the vulnerability comes back. Make a plan to fix it again, for example an override or a different version.

To test the Docker image before or after a merge, run this from the repository root (it builds the Go server too):

```bash
docker build -t heimdall:upgrade-test .
```

Or run the full local stack from `web/`:

```bash
pnpm dev:stack --build
```

## Checklist for the pull request

- [ ] `package.json` and `pnpm-lock.yaml` changed together. `pnpm install --frozen-lockfile` passes.
- [ ] `next` and `eslint-config-next` have the same version (if changed).
- [ ] `react` and `react-dom` have the same version (if changed).
- [ ] `pnpm lint`, `pnpm type-check`, `pnpm format`, `pnpm test` and `pnpm build` pass.
- [ ] `pnpm audit --prod` shows no new advisories.
- [ ] Snapshot changes were read and are correct.
- [ ] Manual check in a browser done: pages, themes, mobile width.
- [ ] Release notes read. Breaking changes are listed in the pull request.
- [ ] Each new override has a comment with its reason. Each override that you do not need is removed.
- [ ] For a CVE: CVE ID, versions and Wiz link are in the pull request. If you used a version less than one day old, the pull request says so and gives the reason.
