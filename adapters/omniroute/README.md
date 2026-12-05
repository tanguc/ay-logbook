# OmniRoute producer

Lab-only tosun-logbook producer for OmniRoute package 3.8.52, pinned source `7f3cbb046b3706bf0bbc047b7eaa0cbada8d9e50`. Version 0.1.0. It is not a plugin-only integration: full SSE capture requires the included core patch. Canonical HTTP JSON and SSE success paths are verified; it is not qualified for production.

## Boundary

```text
client -> patched OmniRoute -> provider
                 |
                 +-> plugin child -> private Unix socket -> archive-write -> spool
```

The writer, sender and receiver are the same as for the gateway plugin. Installing this producer does not start a sender or import an account.

The outer route wrapper copies the original request body and the HTTP response body exposed to the client, including transformed SSE. The client stream does not await archive delivery or capture disk I/O. Request preparation still awaits the existing plugin loader and a short health callback.

Supported boundaries in this lot:

- `/v1/chat/completions`, via its `/api/v1` handler
- `/v1/messages`, via its `/api/v1` handler
- `/v1/responses`, via its `/api/v1` handler

WebSocket inference, other routes and independent relay/provider aliases are not qualified. Request headers, body, response body, status and completion are represented by the existing writer protocol. Response headers are not archived. `succeeded` is an HTTP/body boundary outcome, not a claim that a model task or an SSE-embedded operation succeeded.

## Apply to an isolated snapshot

Do not patch a reference checkout or an active gateway. The commands below are for a disposable lab snapshot. Do not reuse production HOME, DATA_DIR, accounts or queue paths.

Use a pristine `git archive` snapshot of the pinned commit, outside any Git checkout. Set `APP` to its absolute directory and `ADAPTER` to this repository's `adapters/omniroute` directory. An already patched snapshot is not a fresh target. Resolve Bun and Node explicitly; the verified versions were Bun 1.3.1 and Node 26.5.0 on macOS, with Task 3.53.1.

```sh
ADAPTER="/absolute/path/to/tosun-logbook/adapters/omniroute"
APP="/absolute/path/to/pristine-omniroute-lab"

task --taskfile "$ADAPTER/Taskfile.yml" patch:check APP="$APP"
task --taskfile "$ADAPTER/Taskfile.yml" patch:apply APP="$APP"
```

`patch:check` is read-only. It verifies all seven original SHA-256 hashes and runs git apply --check. It rejects missing/relative paths, Git checkouts, symlinked source paths and existing added modules. `patch:apply` repeats this gate, applies the patch and copies capture.ts/archiveHook.ts into the snapshot. A second application is refused, not forced or silently skipped.

The tasks do not create a snapshot, install dependencies, build or start a service. They stop on errors but are not a filesystem transaction: a disk error after patching can leave a partial application. Keep the original snapshot available. The two added modules are copied from the adapter, not separately maintained implementations. Patch replay and the tasks were checked against pristine source and compared byte for byte with the verified lab files.

Build with the pinned project's locked dependencies and existing minimal build profile. In an isolated lab environment, its build entry is `node scripts/build/build-next-isolated.mjs` with `OMNIROUTE_BUILD_PROFILE=minimal` and `NEXT_TELEMETRY_DISABLED=1`. Use the official standalone runner, `.build/next/standalone/scripts/dev/run-standalone.mjs`, not bare `server.js`; localhost management authorization uses its peer stamp. A successful build does not imply a full project typecheck: this profile skips it and has upstream build warnings.

Build the plugin with Bun, using the isolated lab HOME:

```sh
env -i HOME="$LAB/home" PATH=/usr/bin:/bin \
  "$BUN" "$ADAPTER/build.ts"
```

`dist/index.mjs` and `dist/plugin.json` are the installable plugin, with a generated SHA-256 integrity field. `dist/go-interop.mjs` is a test fixture, not a runtime dependency. Generated bundles stay out of Git.

Install the local bundle through the patched lab's authenticated plugin management API and activate `llm-archive`. Run `archive-write` separately with its own private synthetic queue. Required gateway environment:

```text
OMNIROUTE_ARCHIVE_CAPTURE=true
OMNIROUTE_ARCHIVE_SOCKET=<short absolute path to the private writer socket>
```

The patch forwards only this nonsecret socket path to the plugin child, not arbitrary gateway environment. The socket parent must be owned, private (0700), not a symlink; the existing socket must be owned and a socket. The complete path must fit 100 bytes. There is no production-path default. Capture is off unless the flag equals the exact string `true`. An active plugin entry alone does not prove capture works: the loader can swallow lifecycle errors. Verify actual spool records.

## Delivery and loss

The host copy queue and the plugin's socket queue each have a 256 MiB budget. These are separate bounds on accounted pending data, not a total process RSS limit; JSON, IPC and runtime allocations add overhead. Serialization also consumes event-loop time. No unlimited-load or latency guarantee is made.

Wire format matches the Go implementation: four-byte big-endian length, PascalCase JSON fields, version 1, base64 body, stable producer/sequence on retries. Headers exclude Authorization, Proxy-Authorization, X-Api-Key, X-Goog-Api-Key, Api-Key, Cookie and Set-Cookie, case-insensitively. Conversation content remains raw; credentials embedded in a body are not redacted.

A socket reply acknowledges memory acceptance, not fsync. Missing/stalled writer is fail-open with bounded copies and drops. Only a fresh explicit both-queues-blocked state refuses a new inference with 503; stale blocked health expires after three seconds. Rejected deliveries and host copy overflows mark a completion incomplete where it can be emitted. Transport sequence gaps and writer-side loss handling also matter. Missing completion is incomplete, never assumed successful. A crash or writer restart can lose capture or repeat accepted data; there is no exactly-once or hard one-second loss guarantee.

Records can coalesce output fragments. Reconstruct by capture ID and event sequence, concatenating response payloads; do not compare network chunk counts.

## Gates

`ARCHIVE` is the root of this repository.

```sh
env -i HOME="$LAB/home" PATH=/usr/bin:/bin \
  "$BUN" test "$ADAPTER/tests" "$ARCHIVE/scripts/gateway-watch.test.ts"
cd "$ARCHIVE"
ARCHIVE_NODE="$NODE" \
ARCHIVE_NODE_INTEROP="$ADAPTER/dist/go-interop.mjs" \
  go test -race -count=1 ./...
go vet ./...
```

The interop gate must be enabled explicitly; otherwise that Go test skips. It executes the compiled fixture under Node against the actual Go IPC server, not a TypeScript protocol replica.

`tests/lab-smoke.ts LAB DIST` requires a separately started patched lab on loopback 20129 and a real Go writer configured for `LAB/archive-queue`. It uses the lab's private management setup, activates the plugin, creates synthetic localhost-only provider/key entries, compares raw requests and client response bodies against the actual spool, then removes its entries and deactivates the plugin. It does not stop the externally started gateway/writer; the operator must stop and verify those processes. Never use it against another environment.

Verified success cases: JSON Chat Completions, SSE Chat Completions, SSE Messages and SSE Responses. Each reached the local mock once, with exact request/client-response byte reconstruction and auth-header exclusion. Cancellation, stream error, stalled consumer, bounded overflow, concurrent IDs, invalid ACKs, reconnect and disabled/blocked behavior have component coverage. They are not a full framework fault or load campaign.

No real provider call or receiver upload was used.
