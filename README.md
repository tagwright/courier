# courier

A small Go library for sending notifications and pushing telemetry. courier gives a
program one place to tell the outside world what is happening: fire an alert when
something needs attention, and push health and status to a monitor on a schedule.

> Naming note: this library used to be called beacon. The name "beacon" is being
> handed to a forthcoming label-driven notification service, and courier is the
> delivery library that service will use to actually send messages. If you are
> looking for the service, this is not it. This is the library it builds on.

It is deliberately narrow. courier knows about notification channels and telemetry
sinks and nothing else, so it drops into any project without dragging along
unrelated dependencies. Secret resolution is injected, so the host program supplies
tokens and passwords its own way.

Status: early, and built first for Ballast, the label-driven backup tool. The API
will move until it settles.

## Two axes

- Notifications: alerts to the channels people actually watch, including email,
  [ntfy](https://ntfy.sh), [Gotify](https://gotify.net),
  [Telegram](https://core.telegram.org/bots), [Discord](https://discord.com),
  [Slack](https://slack.com), [Mattermost](https://mattermost.com),
  [Pushover](https://pushover.net), and [Matrix](https://matrix.org), with a
  generic webhook or a templatable HTTP channel for anything else.
- Telemetry: health and status push to a monitor, starting with
  [Gatus](https://github.com/TwiN/gatus) external endpoints. A program that
  wants one push per call, with its own HTTP client and a result it can read,
  uses the Go push API (`GatusPusher`). The settings-driven `gatus` sink
  stays for the fan-out path.

## Install

    go get github.com/tagwright/courier

## Design

courier is configured through a plain struct and returns a small interface you call
when something happens. It imports nothing from any particular application. A host
wires its own events into it and provides a function that resolves secret names to
values, so courier never assumes where secrets live.

Every channel and telemetry sink, with the settings and config keys it reads, is
listed in [docs/CHANNELS.md](docs/CHANNELS.md).

## OAuth access tokens

Some targets need an OAuth2 access token rather than a password. The SMTP channel
speaks XOAUTH2, which Gmail and O365 now require since they disabled basic-auth
SMTP, and the webhook and templatable HTTP channels can send an
`Authorization: Bearer` header for a receiver behind a bearer-token scheme.

In every case the token is just another injected secret: courier resolves it
through the host's secret resolver at send time, the same way it resolves an SMTP
password, and uses it as handed. courier never runs the OAuth flow. It does not
acquire, refresh, or store a token, and it holds no background loop. Keeping a
valid token available to the resolver is the host's job.

- SMTP XOAUTH2: set `auth: xoauth2` on the smtp channel, with `username_secret`
  (the account) and `token_secret` (the access token). The default auth mode is
  unchanged, so existing username/password relays need no edits.
- Webhook / HTTP bearer: set `bearer_secret` on the webhook or http channel to the
  secret naming the token.

## Testing

`test/integration/` holds courier's delivery tests: real end-to-end sends against
throwaway ntfy, Gotify, and mailpit containers for the channels with a
self-hostable server, and outbound-request-shape checks against an in-process
catcher for the rest. See [docs/TESTING.md](docs/TESTING.md) for the coverage
matrix and how to run it.

For how courier handles credentials and where it sends them, and what it does
not defend against, see [docs/SECURITY.md](docs/SECURITY.md).

## Versions

### v0.4.0

- Added the Go push API for Gatus external endpoints: `GatusPusher`,
  `GatusPusherConfig`, `NewGatusPusher`, `GatusPusher.Push`, `GatusResult`,
  `GatusResponse` and `HTTPStatusError`. A push takes the endpoint key per
  call, uses the caller's HTTP client, resolves the token on every push, and
  returns the status and body of a 2xx answer or an `*HTTPStatusError` for any
  other. The API is additive. Nothing exported was removed or changed.
- Since v0.3.0, `main` gained the delivery harness as a CI gate, the
  enforceability checks under `test/enforce/`, two new docs (`docs/CHANNELS.md`
  and `docs/SECURITY.md`), a much larger `docs/TESTING.md` (it existed at
  v0.3.0), and `go-mail` v0.8.1 with `golang.org/x/crypto` v0.55.0 and
  `golang.org/x/text` v0.41.0.
- v0.4.0 needs Go 1.25 or newer to build. v0.3.0 declared `go 1.23`. The line
  rose to `go 1.25.0` when the dependencies moved to the patched versions that
  clear their advisories, because `golang.org/x/crypto` v0.55.0 and
  `golang.org/x/text` v0.41.0 declare `go 1.25.0` themselves. CI and the release checks run on
  Go 1.26.11, and the `toolchain` line names it, which binds only courier's own
  builds.
- Behavior change: the settings `gatus` sink now builds the key segment of its
  URL the way the push does. A key holding any of `! ' ( ) * , ;`, or a valid
  `%XX`, now goes out differently: the old form wrote `url.PathEscape`'s
  `%21` and the like for those bytes, and the new one leaves them as they are.
  A valid `%XX` was escaped to `%25XX` before and is not now, unless the same
  key also holds a `%` that starts no valid escape.
  Of the 77 recorded keys nine change their request target, and eight of them
  reached no endpoint before (Gatus answered 404) and now do. A key that
  reached its endpoint before is reached the same way now, unless the
  endpoint's Gatus name itself holds a literal percent-encoding such as `%28`.
- Behavior change: a transport error (a refused connection, a timeout) no
  longer carries the request URL, for every channel that sends one. It reads
  `request to <host>: <cause>`. The error no longer wraps a `*url.Error`, so
  `errors.As(err, &urlErr)` is now false, while `errors.Is` for a context
  error still holds. The settings `gatus` sink's transport error reads the same. The
  push's own transport error keeps the URL, which holds no secret.

## License

GPL-3.0-or-later. See [LICENSE](LICENSE). Each source file carries an
`SPDX-License-Identifier: GPL-3.0-or-later` header.
