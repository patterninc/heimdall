# 0002. Keep list filters in the URL with `nuqs`

- **Status:** Accepted
- **Date:** 2025-05-08 (decision, first commit `6d20d36`, PR [#1](https://github.com/patterninc/heimdall/pull/1)). Written on 2026-11-30, after the decision.

## Context

The Jobs, Commands and Clusters pages are lists with filters. A user filters a list (for example, failed jobs of one user) and often wants to share that view or open it again later.

`nuqs` (`^2.4.1`) was in `package.json` in the first commit, and the first `Jobs.tsx` already read its filters with `useQueryState`. **The history does not record why the team chose URL state or why they chose `nuqs`.** The first commit has no description. The reasons in [Consequences](#consequences) come from what the code does. They are not reasons that a person recorded.

## Decision

On the list pages, each filter value is a URL query parameter, read and written with `useQueryState` from `nuqs`. The URL is the only place that stores the filter value. There is no copy in React state.

Where it is:

- **Adapter.** `src/app/layout.tsx` wraps the app in `NuqsAdapter` from `nuqs/adapters/next/app`.
- **Pages.** `src/modules/Jobs/Jobs.tsx`, `src/modules/Commands/Commands.tsx`, `src/modules/Clusters/Clusters.tsx`.
- **Parameters.**

  | Page     | URL parameters                                                              |
  | -------- | --------------------------------------------------------------------------- |
  | Jobs     | `id`, `name`, `user`, `version`, `clusterId`, `commandId`, `status`, `tags` |
  | Commands | `id`, `name`, `user`, `plugin`, `version`, `status`                         |
  | Clusters | `id`, `name`, `user`, `version`, `status`                                   |

- **Encoding.** Text filters use `{ defaultValue: '' }`. `status` is a list with a custom `parse`/`serialize` pair that joins values with commas (`status=FAILED,KILLED`). `tags` on Jobs uses `parseTags`/`serializeTags` from `src/modules/Jobs/Helper.tsx` (`tags=team:data,env:prod`). That is the same format as the `tags` parameter of the `/api/v1/jobs` API.
- **Options.** The code uses the `nuqs` defaults: `history: 'replace'`, `shallow: true`, `clearOnDefault: true`. A filter change does not add a browser history entry and does not run a server request in Next.js. A filter at its default value is removed from the URL.
- **Clear filters.** "Clear all" sets each parameter to `null`, which removes it from the URL.
- **From the URL to the API.** Each page builds an `ApiParams` object from the URL values. It renames some keys (`user` to `username`, `clusterId` to `cluster`, `commandId` to `command`). It waits 300 ms (`useDebounceValue`, `FILTER_DEBOUNCE_MS`) before it sends the request, so that each keystroke does not call the API.

Only filters are in the URL. These values are not in the URL:

| Value                 | Where it is stored                                   | See                                         |
| --------------------- | ---------------------------------------------------- | ------------------------------------------- |
| Sort column and order | `useState` in each list page                         | —                                           |
| Current page          | `useState` (Jobs) or `useClientPagination` (others)  | [0003](0003-pagination-and-auto-refresh.md) |
| Auto-refresh interval | React context and `localStorage` (`refreshInterval`) | [0003](0003-pagination-and-auto-refresh.md) |
| Theme                 | `localStorage` (`theme`)                             | —                                           |

**The history does not say why sort and page are not in the URL.** A possible reason, not recorded: on Jobs, the page is a list of opaque cursors. A URL could hold the cursor of one page, but the earlier cursors would be lost after a reload, so the user could not go back to earlier pages.

## Alternatives

The history does not record the alternatives. These were the usual options:

- **React state or context only.** Filters are lost on reload and you cannot share them.
- **`useSearchParams` and `router.replace` from `next/navigation`.** This needs custom parse and serialize code and causes more re-renders. `nuqs` gives a typed `useState`-like API on top of this.
- **`localStorage`.** It keeps filters for one browser. You cannot share them in a link.

## Consequences

- A filtered list has a URL that you can bookmark and share. A reload keeps the filters.
- A filter change does not add a history entry. The browser Back button goes to the previous page, not to the previous filter.
- **The URL parameter names are a public interface.** Users have bookmarks and links. Do not rename or remove a parameter unless you have a migration plan. PR [#149](https://github.com/patterninc/heimdall/pull/149) changed the Jobs labels to "Cluster name" and "Command name" but kept the `clusterId` and `commandId` keys, "to avoid breaking bookmarked links". These two keys contain names, not IDs, because the API matches them against `cluster_name` and `command_name`.
- A new filter on a list page must use `useQueryState`. Add the key to "Clear all". Add it to the `ApiParams` mapping, and to the table above.
- Commas separate list values. A `status` or tag value that contains a comma does not survive the round trip. `parseTags` splits each tag at the first `:`, so a tag key that contains `:` is also not safe.
- The `nuqs` major version and its Next.js adapter must support the installed Next.js. Version 2.10.2 has the peer range `next >=14.2.0`. Check it when you upgrade Next.js (see the [dependency upgrade runbook](../runbooks/dependency-upgrade.md#upgrade-nextjs)).
- Tests do not use the Next.js adapter. `renderWithProviders` in `src/test/render.tsx` uses `NuqsTestingAdapter` and accepts a `searchParams` option, for example `renderWithProviders(<Jobs />, { searchParams: '?status=FAILED' })`.
