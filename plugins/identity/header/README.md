# 🪪 Header Identity Plugin

The `header` identity plugin takes the caller's user name, and optionally their groups, from request
headers.

> [!WARNING]
> **Only safe behind a secure reverse proxy.** `header` trusts whatever the request's headers say;
> it verifies nothing. Run heimdall where it can be reached *only* through a reverse proxy that
> authenticates every caller and sets these headers itself, overwriting any value the client sent.
> Exposed any other way, anyone can act as any user by sending one header.

## ⚙️ Configuration

```yaml
identity:
  plugin: header              # or identity.header
  context:
    user_header: X-Heimdall-User       # required: the header that carries the user name
    groups_header: X-Heimdall-Groups   # optional: the header that carries the user's groups
```

## 🔍 Behaviour

- A request with the header is made by the user it names.
- A request without it is anonymous: it can read, but writes (submitting or cancelling a job,
  setting a command's or cluster's status) are rejected with 401.
- Groups are comma-separated (`ops, data-eng`); spaces around names and empty items are ignored,
  and a repeated groups header adds to the list. Without `groups_header`, callers have no groups.
  Groups are what `admins: groups:` matches (see "Who may do what" in the main README).
- A request with groups but no user is anonymous.
- An empty `user_header` setting is a startup error, since it would make every caller anonymous.
- Without an `identity:` section, every caller is anonymous.
