# Testing

Before this harness existed, none of courier's channels had ever sent a message: the
package had unit-free confidence only. This document describes the integration
harness under `test/integration/` that actually proves delivery, and is blunt about
where it can't.

## Two tiers

**Tier 1, delivery-proven.** For channels with a real, self-hostable open-source
server, the harness runs that server in a throwaway container, sends a
`Notification` through courier's real backend, and then reads the message back out
through the server's own API. This proves an end-to-end round trip: courier's
request was accepted, parsed, and stored the way the receiving service expects.

**Tier 2, request-shape-verified.** The remaining channels reach a service this
harness does not run: a hosted, account-gated API (the Discord, Slack, Telegram
and Pushover accounts), or a server that a harness scenario could run but does
not yet (Mattermost, and a Matrix homeserver). The generic `webhook` and `http`
channels are a different case and are covered below. For the others the harness
has no real account or instance, so it cannot prove a human would ever see the
message. Instead it points each backend at an in-process HTTP catcher the test
binary itself runs (see `catcher` in `test/integration/harness_test.go`) and
asserts the outbound request courier builds is correct: method, path, headers,
and the JSON or form body.

**Be clear about what tier 2 does not prove.** A request that is shaped exactly
right can still be rejected by the real service for reasons this harness cannot
see: an expired token, a renamed field, a webhook platform quietly changing its
accepted payload. Tier 2 is confidence that courier assembled the request it meant
to, not confidence a person receives it. Closing that gap for any of these channels
means testing against the real service with a real account, which is out of scope
for an automated, self-cleaning harness.

## Coverage matrix

The label column is the honest one. A `proven` row says what it was proven
against, and the "Proven against" column says how far that goes. A row labelled
"proven for the request shape" has not been shown to deliver.

| Channel      | Tier                     | Label | Proven against                              |
|--------------|--------------------------|-------|----------------------------------------------|
| ntfy         | Delivery-proven          | proven | `binwiederhier/ntfy`, read back via its JSON poll API |
| gotify       | Delivery-proven          | proven | `gotify/server`, read back via `GET /message` with a client token |
| smtp         | Delivery-proven          | proven | `axllent/mailpit`, read back via its HTTP API |
| discord      | Request-shape-verified   | proven for the request shape, delivery untested | in-process HTTP catcher |
| slack        | Request-shape-verified   | proven for the request shape, delivery untested | in-process HTTP catcher |
| mattermost   | Request-shape-verified   | proven for the request shape; delivery reachable by a harness scenario, leg owed | in-process HTTP catcher |
| webhook      | Receiver-checked         | proven | an in-process receiver that checks the body and the HMAC `X-Beacon-Signature`, by `TestWebhookRequestShape` in `test/integration/shape_test.go`. The receiver is the thing the channel posts to, so delivery is shown. |
| http         | Receiver-checked         | proven | an in-process receiver that checks the exact rendered body bytes and the headers, by `TestHTTPBackendBodyRender` in `httppost_test.go`. The receiver is the thing the channel posts to, so delivery is shown. |
| telegram     | Request-shape-verified   | proven for the request shape, delivery untested | in-process HTTP catcher (via `api_base` override, see below) |
| pushover     | Request-shape-verified   | proven for the request shape, delivery untested | in-process HTTP catcher (via `endpoint` override, see below) |
| matrix       | Request-shape-verified   | proven for the request shape; delivery reachable by a harness scenario, leg owed | in-process HTTP catcher |
| gatus (telemetry sink) | Proven against captured answers | proven | the request against a golden of the sink's wire, and the status for all 77 recorded keys against answers captured once from Gatus v5.36.0 (see below). No standing live leg. |
| gatus push (`GatusPusher`) | Proven against captured answers | proven | hermetic tests against a local listener, the 77 recorded key vectors, and the same one-off capture of Gatus v5.36.0, read back through its API. No standing live leg. |

Three groups sit under the matrix.

- `webhook` and `http` are delivery-proven against a receiver the test runs,
  because the receiver is the destination.
- Mattermost and Matrix could be taken to delivery by a harness scenario, a
  self-hosted Mattermost or a Synapse or Conduit homeserver run in a throwaway
  container. That leg is not written yet.
- Discord, Slack, Telegram and Pushover are hosted services: delivery needs a
  real account there, which an automated, self-cleaning harness does not have,
  so they stay "proven for the request shape, delivery untested".

None of these is an operator-run scenario, since none is scheduled, so
`operator_run` in `test/integration/LAST-RUN` stays `none`.

The built-in `log` backend is not covered here: it writes to a local `io.Writer` or
`slog.Logger` and never leaves the process, so there is no external delivery to
verify. It has no failure mode this harness could catch that a normal unit test
wouldn't already.

## Labels, per level

Every path courier's tests reach, and how honestly each is covered.

**Level 1, the pure functions.**

- `gatusKeySegment`, the Gatus key encoder: proven by `TestGatusKeySegmentEveryByte`,
  `TestGatusKeySegmentPairs`, `TestGatusKeySegmentPercentRules` and
  `TestGatusKeySegmentVectors`, over every byte, every two-byte rune, every
  ordered pair from a sample of 35 classes, and the 77 vectors recorded from
  Gatus v5.36.0 (`testdata/gatus_keys_v5.36.0.json`).
- The push's query builder: proven by `TestGatusPushQueryInvariants`, which
  parses every success, error and duration combination back through
  `url.ParseQuery`.
- Log formatting and levels: proven by `TestFormatLine`, `TestSlogLevel` and
  `TestSlogAttrs`.

**Level 2, the wiring, with fault injection.** These drive the exported API
(`NewGatusPusher` and `Push`, `New`, `Notify` and `Report`), never an unexported
function. Every fault the host's client and token function can carry has a test
that asserts the failure surfaces, and none accepts a nil error with a zero
response.

- Push request, token and answers: proven by `TestGatusPushRequest`,
  `TestGatusPushSendsOnlyAuthorization`, `TestGatusPushTokenCalledOncePerPush`,
  `TestGatusPushSendsNothing`, `TestGatusPush2xxSurfacesItsStatus`,
  `TestGatusPushNon2xxIsAStatusError` and `TestGatusPushGatusFailureAnswers`.
- Push faults: proven by `TestGatusPushFaultsSurface` (token error, empty token,
  transport error, refused connection, short body), `TestGatusPushClientTimeoutBoundsThePush`
  and `TestGatusPushContextCancelled`.
- Push client and concurrency: proven by `TestGatusPushUsesTheSuppliedClient`
  and `TestGatusPushConcurrent`, which runs under `-race`.
- Transport errors on the HTTP channels: proven by `TestTransportErrorOmitsSecretURL`
  (one subtest each for telegram, `http`, `webhook`, discord, slack and
  mattermost, plus a context-deadline cause and a redirect to a dead port, each
  asserting the host is present and the secret absent), `TestTransportErrorKeepsCause`
  and `TestGatusSinkTransportText`. They build each channel through `courier.New`.
- Fan-out and fail-closed registry: proven by `TestNotifyFansOutToAllChannels`,
  `TestNotifyOneChannelFailingStillAttemptsOthers`, `TestReportOneSinkFailingStillAttemptsOthers`,
  `TestNewUnknownBackendTypeFailsClosed` and `TestNewUnknownSinkTypeFailsClosed`.

**Level 3, the guards.** See "The guards" below. Each guard that lists a committed
negative fixture is proven by `test/enforce/run-all.sh`, which runs that fixture
on every CI. The codename guard has no fixture in this repo, and its proof is
described under that heading.

**Cross-language golden vectors and a tamper matrix.** courier builds requests
rather than verifying them, so these stand in for a live harness.

- The settings sink's wire, recorded at the last commit before its key segment
  changed: proven by `TestGatusSettingsWireGolden`, with the nine changed rows
  edited by hand to the vectors' literal targets and checked by
  `TestGatusSettingsWireChangedRows`.
- The tamper matrix: proven by `TestGatusWireTamperMatrix`. Each row changes one
  element of a known-good captured push and asserts the comparator names it, so
  no golden comparison can pass vacuously.
- The recorder, `gatus_wire_record_test.go`: excluded from the default build.
  It sits behind the `record_wire_golden` build tag, so no CI build compiles or
  runs it. It was run once on the tree it records to produce the golden, and is
  never re-run, because run later it would record the changed sink and agree
  with itself.

**The one-off Gatus capture.** Proven by the hermetic tests that carry it forward:
`TestGatusLiveCaptureProvenance`, `TestGatusLivePushMatchesCapture`,
`TestGatusLiveSinkMatchesCapture` and `TestGatusLiveReadBack`. The capture itself
is not re-run by CI. See the next section.

**Operator-run paths.** None. `test/integration/LAST-RUN` records
`operator_run: none`, and `test/enforce/check-last-run.sh` checks its shape.

**Untested.** Delivery to Discord, Slack, Telegram and Pushover (needs a real
account at a hosted service). Delivery to Mattermost and Matrix (a harness
scenario could reach it, and none is written). Gatus versions other than
v5.36.0. None of these is tracked as an operator-run scenario.

## The Gatus capture

Gatus's answer to a key depends on how it matches the raw request path, and a
keyed behavior like that cannot be settled from the specification alone. So the
facts were captured once from a real Gatus, and the capture is carried in the tree
as data. There is no standing live Gatus leg in `run.sh` or in either workflow,
because an always-on leg would pull a heavy image into every run to re-assert
facts that cannot change while the pinned version stays pinned, and no other Gatus
version is claimed.

What was captured, against Gatus v5.36.0 at the image digest the key vectors were
recorded on (`ghcr.io/twin/gatus@sha256:c5f210d095fa78e6efaa20ffeb14803f2ba4f10615e16a6d12087697149617f0`):

- the status for each of the 77 keys through the settings sink on the old key
  encoding, and after it moved to the push's rule, and through `Push`. The old
  encoding got 43 answers of 200 and 34 of 404. The new one gets 51 and 26;
- what a failure push, a success push carrying an error, and a `1500ms` or `1.5s`
  duration store, read back through Gatus's API;
- the 401 for a wrong token and the 404 for an unconfigured key.

The results are `testdata/gatus_live_v5.36.0.json`. The four `TestGatusLive*` tests
in `gatus_live_test.go` re-assert them on every CI against the code, and fail on
a hand-edited capture. The recipe (a throwaway privileged Docker-in-Docker engine,
Gatus pulled by digest inside it, the config, the driver and the checks of the run
itself) is in `testdata/PROVENANCE.txt`. The capture driver is not committed. The
skip budget is unchanged.

## The guards

`test/enforce/run-all.sh` runs every check below on every CI. Each guard with a
committed negative fixture is also run on that fixture through `expect_red` and
must exit 1 and name the fixture, so a guard that stops failing fails the build.

- `test/enforce/check-no-replace.sh`: no `replace` directive in a pushed `go.mod`.
  Proven, with the negative fixture `test/enforce/testdata/replace/go.mod`.
- `test/enforce/check-spdx.sh`: an SPDX header on every `*.go` and `*.sh` file
  outside `testdata/`. Proven, with the negative fixtures
  `test/enforce/testdata/spdx/missing.go`, `late.go` and `wrongid.go`.
- The internal codename absent from every public file: proven, but not in this
  repo. A committed test or fixture here would have to contain the codename,
  which would publish it, so the gate is the pre-push hook in the maintainers'
  private leak-guard tooling. Its committed negative-fixture test drives the real
  hook and asserts it refuses a push to an external remote that carries the name
  in a file or in a commit message, and lets a push to an on-server remote
  through. That proof lives in the maintainers' private tooling and is not run by
  this repo's CI. Its limits: the blocklist exists only in the maintainers'
  private tooling, a clone without the hook or a push with `--no-verify` is not
  scanned, and a remote on a local path counts as private and is not scanned.
- `test/enforce/check-skip-budget.sh`: no skip in the always-run leg, and at most
  the one resource-absent skip in `test/integration/harness_integration_test.go`
  in the integration leg.
- `test/enforce/check-wiring-coverage.sh`: a coverage floor on the root package
  and on `beacontest` that may only rise.
- `test/enforce/check-deadcode.sh`: `deadcode -test`, no allowlist. Its named blind
  spot is a helper reached only by its own unit test and never by an exported path.
- `test/enforce/check-testing-doc.sh`: every test and path this document cites
  exists in the tree.
- `test/enforce/check-last-run.sh`: `test/integration/LAST-RUN` is well formed.

Run on `golang:1.26.11`, `govulncheck` v1.1.4 reports no vulnerability that affects
courier's code. It is a release check, run by hand at the release commit and not
in CI. `go build ./...` on `golang:1.25.14` proves the module's `go 1.25.0` floor.

## What testing found

Writing these tests surfaced two real bugs, both fixed as part of this work:

- **telegram** and **pushover** built their target URL from a hardcoded constant
  (`https://api.telegram.org`, `https://api.pushover.net/...`) with no way to
  override it. Every other backend that talks to a single service (ntfy, gotify,
  matrix, the generic webhook, gatus) already exposes its target through a setting.
  Telegram and Pushover didn't, which meant nothing could ever verify the shape of
  the request they build without hitting the real, credentialed API. Fixed by
  adding optional settings (`api_base` for telegram, `endpoint` for pushover) that
  override the default when set and change nothing for existing configuration when
  left unset. They exist for testability, not for routing production traffic
  elsewhere.

No other backend needed a code change to be testable or to deliver correctly.

## Running it

```sh
test/integration/run.sh
```

This starts `courier-itest-ntfy`, `courier-itest-gotify`, and `courier-itest-mailpit`
on a `courier-itest-net` Docker network, waits for each to answer its own health
endpoint, then runs `go test -tags=integration -v ./test/integration/...` inside a
`golang:1.26.11` container attached to that same network. Every object the script
creates is named with the `courier-itest-` prefix, and nothing else is touched.
Cleanup runs on exit, whether the run succeeds, fails, or is interrupted, so a
failed run doesn't leave containers or the network behind.

Flags:

- `--keep` skips cleanup at the end, so you can poke at a failure by hand
  (`docker logs courier-itest-ntfy`, etc.). Clean up manually afterward with
  `docker rm -f courier-itest-ntfy courier-itest-gotify courier-itest-mailpit && docker network rm courier-itest-net`.
- `--go-image IMAGE` runs the tests in a different Go image (default
  `golang:1.26.11`, by digest).

The tier 1 delivery tests live behind the `integration` build tag, because they
need the throwaway containers `run.sh` starts, so `go build ./...`, `go vet ./...`,
and `go test ./...` (what CI runs on every push) never touch them. Running
`go test -tags=integration ./test/integration/...` directly, outside `run.sh`,
will skip every tier 1 test with a clear message, since the environment variables
`run.sh` sets (`NTFY_URL`, `GOTIFY_URL`, `MAILPIT_SMTP_HOST`, `MAILPIT_SMTP_PORT`,
`MAILPIT_HTTP_URL`) won't be set.

The tier 2 request-shape tests are hermetic: they need no container, no network,
and no credentials, only the in-process catcher the test binary runs itself. They
carry no build tag, so plain `go test ./...` and CI run them on every push. The
`-tags=integration` run includes them too, alongside the tier 1 tests.
