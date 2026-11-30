# 0003. Pagination and auto-refresh on the list pages

- **Status:** Accepted
- **Date:** 2025-06-04 (auto-refresh, PR [#8](https://github.com/patterninc/heimdall/pull/8)); 2026-06-25 (Jobs server-side pagination, PR [#109](https://github.com/patterninc/heimdall/pull/109)); 2026-10-09 (Commands and Clusters client-side pagination, PR [#149](https://github.com/patterninc/heimdall/pull/149)). Written on 2026-11-30, after the decisions.

## Context

The UI has three list pages: Jobs, Commands and Clusters. The data is different in each one:

- **Jobs** increase all the time. A production database can have a very large number of jobs.
- **Commands and clusters** are configuration. There are few of them.

The API is different for each one too:

- `GET /api/v1/jobs` supports keyset (cursor) pagination since PR #109. It accepts `limit`, `order_by`, `direction` and `cursor`. It returns `data`, `has_more` and `next_cursor`. `order_by` accepts `id`, `created_at` and `updated_at`. The server adds `system_job_id` as a tiebreaker. It reads one extra row to set `has_more`. It caps `limit` at 101 (`defaultPageSize` in `internal/pkg/heimdall/job_dal.go`).
- `GET /api/v1/commands` and `GET /api/v1/clusters` have no pagination. The SQL returns at most 101 rows, newest first (`limit 101` in `internal/pkg/heimdall/queries/command/select_commands.sql` and `.../cluster/select_clusters.sql`).

Users watch running jobs, so the lists must show new data without a manual reload.

History:

- At first (`6d20d36`), Jobs used `useInfiniteQuery` with a `page` number and the infinite scroll of react-ui `StandardTable`. Sorting was on the client, so it sorted only the rows already loaded.
- PR #109 changed Jobs to server-side pagination and sorting. The PR description gives these reasons: "Retained keyset/cursor pagination (not offset) for performance and consistency under inserts", and "a single-column cursor can't support multiple sort orders", so the API had to accept `order_by`.
- PR #149 (migration to pattern-ui, see [0001](0001-migrate-react-ui-to-pattern-ui.md)) added numbered pages to Commands and Clusters. Before that, they showed all rows in one table. Review comments on PR #149 added the "commit the reset" rule and the `100+` count on Commands.
- PR #8 added the auto-refresh selector. The PR has no description.

## Decision

### Jobs: server-side keyset pagination

`src/modules/Jobs/Jobs.tsx` and `src/app/api/jobs/jobs.ts`:

- Each request sends `limit=20` (`JOBS_PAGE_SIZE`), `order_by` and `direction`. It sends `cursor` for all pages after the first one. The default sort is `created_at`, descending.
- Only `Job ID`, `Created At` and `Updated At` are sortable (`JOB_COLUMNS` in `Helper.tsx`). The column keys are the `order_by` values.
- The page keeps a list of cursors, one for each page that the user has opened (`cursors[i]` gets page `i`). The user can go back to any page that they opened, and forward one page at a time. They can go forward only when the current data is not placeholder data.
- The API does not return a total. The pager shows one page more than the current page while `has_more` is true (`totalPages = pageIndex + (hasMore ? 2 : 1)`). The result count shows `20+`, `40+`, and so on, while more rows exist.
- A filter or sort change goes back to page 1 and deletes the cursors. The page stores the reset in state (`paging.key`). Thus if the user goes back to an earlier filter or sort, the old page does not come back.

### Commands and Clusters: client-side pagination

`src/modules/Commands/Commands.tsx`, `src/modules/Clusters/Clusters.tsx` and `src/common/hooks/useClientPagination.ts`:

- The page gets the full API result (at most 101 rows). It sorts the rows in the browser with `sortData` (default: `name`, ascending). Then it shows 20 rows for each page (`CLIENT_PAGE_SIZE`).
- `useClientPagination` goes back to page 1 when the filters or the sort change. It uses the same "store the reset" rule as Jobs. It also limits the page number to the last page.
- When the API returns more than 100 rows, the count shows `100+` (`COMMAND_RESULT_CAP`, `CLUSTER_RESULT_CAP`).

### Data fetching for all list pages

- All list data comes from TanStack Query (`useQuery`). The query key contains the filters after the debounce, and for Jobs also the sort and the cursor.
- `placeholderData: (prev) => prev` keeps the old rows on the screen while a new query loads. The table shows its loading state (`isPending || isPlaceholderData`), and the count is hidden, so the user does not see an old count.
- `ReactQueryProvider` sets `refetchOnWindowFocus: false` for all queries.

### Auto-refresh

`src/common/AutoRefreshProvider/context.tsx` and `src/common/AutoRefreshSelect/AutoRefreshSelect.tsx`:

- `AutoRefreshProvider` (in `AppRoot`) stores one interval for the whole app. The value is `{ label, value }`, with `value` in milliseconds. `localStorage` key `refreshInterval` stores the value, so it is kept after a reload. The default is off (`0`).
- `ListPage` shows `AutoRefreshSelect` in the page header. The options are off, 5 s, 15 s, 30 s, 1 min and 5 min.
- Each list query passes `refetchInterval: refreshInterval.value`. TanStack Query does not set a timer when the value is `0`. `refetchIntervalInBackground` is not set, so it refreshes only while the tab is visible (`document.visibilityState` is not `hidden`). A hidden tab does not refresh.
- A refresh gets the same query again, with the same filters, sort and cursor. On Jobs, it refreshes the page that is open now.
- Only the three list queries refresh. The status option lists (`jobStatuses`, `commandStatuses`, `clusterStatuses`) and the detail pages do not refresh. The user reloads a detail page to see changes.

## Alternatives

Recorded in PR #109:

- **Offset pagination for Jobs** (`LIMIT ... OFFSET ...`). Not used, because of performance on a large table and because rows move between pages when new jobs are added.
- **A single-column cursor.** Not used, because it cannot support sorting on more than one column.

Not recorded. These are options that existed:

- **Server-side pagination for Commands and Clusters.** The API does not support it. The history does not say why client-side pagination was enough. A possible reason is the small number of rows.
- **Infinite scroll on Jobs**, as before PR #109. PR #109 changed to numbered pages but does not compare the two.
- **Push updates (WebSocket or server-sent events) instead of polling.** The Heimdall API has no push endpoint. The history does not say if the team examined one.
- **Auto-refresh on by default, or a different interval for each page.** The history does not say why the default is off or why one interval applies to all pages.

## Consequences

- Jobs pages load quickly and stay correct while new jobs are added. But the user cannot go directly to the last page or to page N, and the UI cannot show a total count.
- Jobs can sort on only three columns. To sort on a new column, the API must accept it in `order_by` (`resolveSortColumns` in `job_dal.go`). A change in the UI only is not sufficient.
- Commands and Clusters show at most 101 rows. When there are more than 101, the oldest rows (by `system_*_id`) are not in the UI, and the sort and pages apply only to the rows that the UI received. The `100+` count is the only sign of this. If these lists become larger, add pagination to the API and use the Jobs pattern.
- The page size (20) is a constant in two places: `JOBS_PAGE_SIZE` and `CLIENT_PAGE_SIZE`. The history does not say why the value is 20.
- With auto-refresh at 5 s, each visible list tab sends one request every 5 s. Users can select this without limits.
- On Jobs, the cursors for earlier pages do not change when the list refreshes. If new jobs arrive while the user is on page 2, page 2 continues to show the rows after its old cursor. When the user goes forward again, the page uses the newest `next_cursor`.
- Any new list page must use the same rules: `refetchInterval` from `AutoRefreshContext`, `placeholderData: (prev) => prev`, `isLoading: isPending || isPlaceholderData`, and a page reset that is stored in state when filters or sort change.
