# 🪪 Header Identity Plugin

The `header` identity plugin takes the caller's user name from a request header.

> [!WARNING]
> **Only safe behind a secure reverse proxy.** `header` trusts whatever the request's header says;
> it verifies nothing. Run heimdall where it can be reached *only* through a reverse proxy that
> authenticates every caller and sets this header itself, overwriting any value the client sent.
> Exposed any other way, anyone can act as any user by sending one header.

## ⚙️ Configuration

```yaml
identity:
  plugin: header              # or identity.header
  context:
    header: X-Heimdall-User   # required: the header that carries the user name
```

## 🔍 Behaviour

- A request with the header is made by the user it names.
- A request without it is anonymous: it can read, but writes (submitting or cancelling a job,
  registering a command or cluster) are rejected with 401.
- An empty `header` setting is a startup error, since it would make every caller anonymous.
- Without an `identity:` section, every caller is anonymous.
