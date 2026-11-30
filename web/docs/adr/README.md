# Web UI architecture decision records

An architecture decision record (ADR) is a short file that records one important decision about the web UI in `web/`. It tells why the code is the way it is. The ADRs here are only for the Next.js UI. ADRs for the Go server and plugins are not in this folder.

## Index

| ADR                                            | Title                                              | Status   |
| ---------------------------------------------- | -------------------------------------------------- | -------- |
| [0001](0001-migrate-react-ui-to-pattern-ui.md) | Use `@patterninc/pattern-ui` instead of `react-ui` | Accepted |
| [0002](0002-url-state-with-nuqs.md)            | Keep list filters in the URL with `nuqs`           | Accepted |
| [0003](0003-pagination-and-auto-refresh.md)    | Pagination and auto-refresh on the list pages      | Accepted |

ADRs 0001 to 0003 were written on 2026-11-30, after the decisions were made. They come from the code and the git history at that date. When the history does not give the reason for a decision, the ADR says so. Do not add a reason that nobody recorded.

## Format

We use the format of Michael Nygard ([Documenting Architecture Decisions](https://cognitect.com/blog/2011/11/15/documenting-architecture-decisions)). Each ADR has these sections:

| Section          | Content                                                                                                  |
| ---------------- | -------------------------------------------------------------------------------------------------------- |
| **Title**        | `# NNNN. Short decision as a phrase`.                                                                    |
| **Status**       | `Proposed`, `Accepted`, `Deprecated`, or `Superseded by [NNNN](NNNN-title.md)`.                          |
| **Date**         | The date of the decision (`YYYY-MM-DD`). For an ADR written later, also give the date that you wrote it. |
| **Context**      | The problem and the facts at the time. Give file paths, commits and pull requests as evidence.           |
| **Decision**     | What we do. Write it in the present tense ("The list pages use ...").                                    |
| **Alternatives** | The other options and why we did not use them. If nobody recorded the alternatives, say so.              |
| **Consequences** | The results, good and bad. Include the rules that a contributor must obey because of the decision.       |

## Add an ADR

1. Find the next free number in the index above. Numbers have four digits and start at `0001`. Do not use a number again, also for a rejected ADR.
2. Copy the template below to `web/docs/adr/NNNN-short-title.md`. Use lowercase words and hyphens in the file name.
3. Fill in each section. Link to the code, the commits and the pull requests that support each statement.
4. Add a row to the index table in this file.
5. Open a pull request with the ADR. You can put the ADR in the same pull request as the code change that it describes.

Do not change the decision in an accepted ADR. When a decision changes, write a new ADR. Then set the status of the old ADR to `Superseded by [NNNN](NNNN-title.md)`. You can correct a typo, a broken link or a wrong file path in an accepted ADR.

### Template

```markdown
# NNNN. Short decision as a phrase

- **Status:** Proposed
- **Date:** YYYY-MM-DD

## Context

## Decision

## Alternatives

## Consequences
```
