<!-- BEGIN:nextjs-agent-rules -->

## This is NOT the Next.js you know

This version has breaking changes — APIs, conventions, and file structure may all differ from your training data. Read the relevant guide in `node_modules/next/dist/docs/` (resolved from this file's directory; in monorepos the `next` package may not be visible from the repo root) before writing any code. Heed deprecation notices.

This block is written and re-added by `next dev` — verify at `node_modules/next/dist/server/lib/generate-agent-files.js`. Removing it from a diff only re-creates the uncommitted change; committing it with your work keeps the tree clean.

<!-- END:nextjs-agent-rules -->

## Tests

Vitest, React Testing Library and MSW. Run from `web/`:

| Command                                          | What it does                                                                                 |
| ------------------------------------------------ | -------------------------------------------------------------------------------------------- |
| `pnpm test`                                      | Runs every test once with coverage. Fails on a failing test or coverage below the threshold. |
| `pnpm test:watch`                                | Watch mode, no coverage.                                                                     |
| `pnpm vitest run src/test/integration -t "Jobs"` | Runs a subset by path and test name.                                                         |
| `pnpm vitest run -u`                             | Rewrites snapshots after an intended UI change. Review the `.snap` diff before you commit.   |

CI: the **Build and Test** workflow runs `./build.sh --go --ui --test`. With `--test`, `build.sh` runs `pnpm test` after the Go tests and before `pnpm run build`, so a failing test or a coverage drop fails the required `build` check.

Layout:

- **Unit tests** sit next to the code: `*.test.ts(x)` (for example `src/common/Services/index.test.ts`, `src/common/hooks/*.test.ts`).
- **Integration tests** for the list and detail pages are in `src/test/integration/`. They render the real page components and serve the API with MSW.
- **Snapshot tests** for the shared `DetailPage` and `ListPage` are next to those components, with `__snapshots__/`. Wrap the container in `withStableIds()` (`src/test/snapshot.ts`) so React ids do not change the snapshot.
- **Shared fixtures** are in `src/test/fixtures/`: typed builders (`buildJob`, `buildCommand`, `buildCluster`), default data, and the MSW `handlers` and `server`. Every test type uses them. To change a response in one test, call `server.use(http.get(api('/jobs'), ...))`. The handlers reset after each test.
- `src/test/render.tsx` (`renderWithProviders`) wraps a component in the same providers as `AppRoot` and returns a `user` from `userEvent`. `src/test/setup.ts` mocks `next/navigation` (assert on `mockRouter` and set `mockLocation` from `src/test/router.ts`), adds the jsdom stubs, and starts MSW. A request with no handler fails the test.
- `*ByTestId` queries read the `qa-test-id` attribute.

Coverage thresholds are in `vitest.config.mts` (`coverage.thresholds`). Raise them when coverage goes up. Do not lower them to make a change pass.

## Flaky tests

A flaky test passes and fails on the same code. Do not retry it until it passes, and do not add `retry` to hide it. Quarantine it, then fix it or delete it.

To quarantine a flaky test:

1. Make a ClickUp ticket for the flaky test. Write the test name, the error, and how often it fails (for example a CI run link).
2. Add the `flaky` tag to the test, and a comment with the ticket link and the fix-by date. The fix-by date is **14 days** after the day that you add the tag.

   ```ts
   // Quarantined: https://app.clickup.com/t/<ticket-id> (fix by 2026-12-14)
   it(
     'applies a filter typed in the filter menu',
     { tags: ['flaky'] },
     async () => {
       // ...
     },
   )
   ```

3. Do one test per tag. Do not tag a full `describe` block, because that also hides the stable tests in it.

Where quarantined tests run:

- `vitest.config.mts` defines the `flaky` tag (`test.tags`). A test with this tag is skipped in `pnpm test`, in the **Build and Test** CI check, and in the mutation run. It shows as skipped in the output.
- `pnpm test:quarantine` runs only the quarantined tests (`VITEST_QUARANTINE=1 vitest run --tags-filter=flaky --passWithNoTests`). Use it to reproduce the failure and to make sure that your fix works. No CI check runs it.
- An unknown tag (for example `flakey`) fails the run, because Vitest checks tags against the config (`strictTags`).

Before the fix-by date, do one of these:

- Fix the cause (for example a missing `await`, a shared state between tests, or a timer), remove the tag, and close the ticket.
- Delete the test if it gives no value, and close the ticket with the reason.

If you cannot fix it in 14 days, write the reason in the ticket and set a new date. Do not move the date more than one time. To find all quarantined tests, search for `tags: ['flaky']` in `src/`.

## Bundle size and mutation testing

- `pnpm build` runs `pnpm check:bundle-size` after `next build`. It fails when a list page is over its JS budget in `bundle-budgets.json`. Read "Bundle-size budget" in `README.md` before you change a budget.
- `pnpm test:mutation` runs StrykerJS (`stryker.config.mjs`) on `src/common` and `src/modules/*/Helper.tsx`. It is not a PR check. The scheduled workflow for it is pending ([#190](https://github.com/patterninc/heimdall/issues/190)), so run it locally. Read "Mutation testing" in `README.md`.
