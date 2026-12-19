# Selector plugins

When more than one active command–cluster pair matches a job, a selector picks the one it runs on.
There's one selector per heimdall, set in the `selector:` section:

```yaml
selector:
  plugin: random              # or selector.random; the default when the section is left out
  context: { ... }            # the plugin's settings, if it has any
```

> [!IMPORTANT]
> `random` is compiled into heimdall itself, so every build has it. Don't add
> `plugins/selector/random/`: it would build a second copy that replaces the compiled-in one at
> startup. See "Shipping a plugin" in [plugins/README.md](../README.md).

## `random` (default)

Picks one of the candidates uniformly at random, so jobs spread evenly across them. It has no
settings.

## Writing one

Implement `plugin.Picker` and register it with `plugin.SelectorPlugin`:

```go
var Plugin = plugin.SelectorPlugin(`canary`, func() *Canary { return &Canary{} })

func (c *Canary) Select(ctx context.Context, j *job.Job, candidates []*plugin.Candidate) (int, error)
```

- Heimdall calls `Select` only when there are two or more candidates. Each is a
  `*command.Command` and a `*cluster.Cluster`, with their names, versions, tags and contexts, so a
  selector can choose by any of them: a weight in the cluster's `context`, a tag, the job's user.
- Candidates come sorted by command ID, then cluster ID: the same set always arrives in the same
  order.
- `ctx` has a 1s deadline, because the selector runs inside the submit request. A selector that
  does I/O must honour it.
- Return the index of the candidate to use. An error, or an index out of range, fails the
  submission with a 500. Heimdall doesn't fall back to another choice, so a broken selector shows
  up instead of quietly sending jobs somewhere else.

Each call is measured as `heimdall_method_*{method="heimdallSelectCandidate"}`, with error
markers `select` (the selector returned an error) and `index` (out of range).
