# 0001. Use `@patterninc/pattern-ui` instead of `react-ui`

- **Status:** Accepted
- **Date:** 2026-10-09 (decision, PR [#149](https://github.com/patterninc/heimdall/pull/149)). Written on 2026-11-30, after the decision.

## Context

From the first commit (`6d20d36`, May 2025) to October 2026, the web UI used `@patterninc/react-ui` (`^4.17.1`, later `^5.0.3`). The pages used large react-ui components, for example `StandardTable`, `InformationPane`, `TrimText` and `MdashCheck`, and a react-ui `LeftNav`. `globals.css` imported `@patterninc/react-ui/pattern-themed-tailwind.css`. A `get-types` script ran `pnpm update @patterninc/react-ui@latest`.

Known problems with react-ui in the history:

- In October 2025, a react-ui release used `tailwind-merge` but did not declare it as a dependency. The build installed packages without a lockfile, so it took that release and failed. PR [#56](https://github.com/patterninc/heimdall/pull/56) (`d6f0a6e`) fixed this with pnpm and a lockfile.
- PR [#27](https://github.com/patterninc/heimdall/pull/27) (`b0fb2df`, "Fix build error and update latest react-ui") changed the three list pages in the same pull request as a react-ui update.

PR #149 has only a short description: "Replace the app shell, list pages, detail pages and filters with pattern-ui components, add a light/dark/system theme switcher, a right-aligned filter row above a viewport-sized table with sticky header". **The history does not say why the team changed libraries.** It does not say if react-ui was deprecated, or if Pattern wanted all apps on pattern-ui. Ask the owners of PR #149 if you need the reason.

## Decision

The web UI uses `@patterninc/pattern-ui` for all components, icons and styles. `react-ui` is not a dependency.

How the code uses it today:

- **Imports by subpath.** Each import names one component, for example `@patterninc/pattern-ui/button`, `@patterninc/pattern-ui/table` or `@patterninc/pattern-ui/icons/RefreshIcon`. There is no import from the package root.
- **Styles.** `src/app/globals.css` has one line: `@import '@patterninc/pattern-ui/styles.css';`. The app has no theme CSS of its own.
- **Providers.** `src/common/ClientLayout/AppRoot.tsx` wraps the app in `SimpleProvider` and `ThemeProvider`. `SimpleProvider` replaced `I18nEnglishProvider` when pattern-ui removed it (PR [#159](https://github.com/patterninc/heimdall/pull/159)). `AppRoot` also activates the `en` locale on the pattern-ui `i18n` object, because pattern-ui formats dates with that locale.
- **Thin app wrappers.** Shared Heimdall components wrap pattern-ui: `HeimdallShell` (app shell and nav), `ListPage` (content header, filter row, table), `DetailPage`, `FilterMenu`, `TruncatedText`, `ApiResponseButton`.
- **Version.** `package.json` has `"@patterninc/pattern-ui": "latest"` since PR #159. At first PR #149 pinned the exact build `0.0.0-play-cdn.202610020641`. The lockfile decides the installed build (`0.0.0-main.202610271737.65d5c2ce3a27` on 2026-11-30). pattern-ui is published only as `0.0.0-main.<timestamp>.<sha>` builds from `lib/pattern-ui` in `patterninc/pattern-exp`. There is no semver.
- **No release delay.** `pnpm-workspace.yaml` puts pattern-ui in `minimumReleaseAgeExclude`, so a new pattern-ui build installs on the day it is published. react-ui had the same exception before (`d6f0a6e`).
- **Tests.** `vitest.config.mts` inlines pattern-ui (`server.deps.inline`). `src/test/setup.ts` stubs the jsdom APIs that pattern-ui reads. Snapshot tests for `ListPage` and `DetailPage` contain pattern-ui markup.

## Alternatives

The history does not record the alternatives that the team examined. These options existed:

- **Stay on react-ui.** No recorded reason was given against it, apart from the build problems above.
- **Migrate one page at a time.** PR #149 changed all pages, the shell and the filters in one pull request (52 files). The history does not say why the team chose a single change.
- **Pin a pattern-ui build in `package.json`.** PR #149 did this. PR #159 changed it to `latest` and did not give a reason for this specific change. Its summary says only "`@patterninc/pattern-ui` tracks `latest`".

## Consequences

- The UI looks like other Pattern apps that use pattern-ui. It has light, dark and system themes. `layout.tsx` applies the theme before hydration, so dark mode does not flash light.
- Most styling decisions belong to pattern-ui. Do not add custom CSS for a thing that pattern-ui supplies.
- A pattern-ui update can change markup, styles or exports with no semver signal. Example: pattern-ui removed `I18nEnglishProvider`, and PR #159 had to change `AppRoot`. Treat every pattern-ui update as a possible breaking change. Run the snapshot tests and examine the pages in a browser. See the [dependency upgrade runbook](../runbooks/dependency-upgrade.md#upgrade-pattern-ui).
- `"latest"` in `package.json` does not make installs float. `build.sh` runs `pnpm install --frozen-lockfile`, so CI and Docker install the build in the lockfile. Only a lockfile change moves pattern-ui.
- pattern-ui does not have the one-day release delay. This is a supply-chain risk that the team accepted for an internal package. Read the diff of each new build in `patterninc/pattern-exp` before you update.
- Some agent docs still describe react-ui: `.agents/skills/heimdall-ui.md` names `InformationPane`, `TrimText` and `MdashCheck`, and `.agents/personas/frontend-reviewer.md` tells reviewers to reuse `@patterninc/react-ui`. Both are out of date. Use the components in `src/components/` and the pattern-ui imports in the code.
