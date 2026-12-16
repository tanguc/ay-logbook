# ay-logbook

A conversation logbook for [ay-gateway](https://github.com/tanguc/ay-gateway). It keeps a copy of every request, streamed response, routing decision and usage record that passes through the gateway, writes it to a local disk spool, and ships sealed files to a remote receiver over SSH. Part of AyStack. The gateway plugin registers as `archive`.

The logbook never changes what the client sends or receives. Callbacks only enqueue copies; disk I/O, logging and uploads happen in separate processes.

## AyStack

- [ay-gateway](https://github.com/tanguc/ay-gateway): one local endpoint for all your AI providers
- [AyBar](https://github.com/tanguc/aybar): menu bar usage and quotas across every account
- [ay-logbook](https://github.com/tanguc/ay-logbook): durable archive of every request and response
- [ay-bulkhead](https://github.com/tanguc/ay-bulkhead): keeps one set of accounts sealed off from another inside a gateway

## Requirements

ay-gateway 0.2.0 or later for the plugin. The writer, sender and usage tool are plain Go programs for macOS and Linux. Delivery needs an SSH receiver that speaks the protocol described under [Delivery](#delivery).

## Architecture

```text
client <-> ay-gateway <-> provider
               |
               | archive plugin (in the gateway process)
               v
        bounded memory queue (256 MiB)
               |
               | background journal worker
               v
        durable spill (internal disk, optional)
               |
               | private Unix socket
               v
        archive-write ----> spool: primary queue, internal fallback queue
                                     |
                                     | archive-send (one per queue)
                                     v
                             SSH receiver (one file per invocation)
```

- `cmd/archive-plugin`: native gateway plugin built with `-buildmode=c-shared`. Copies request, output, routing, response-header, usage and completion events into a bounded memory queue. It never opens a queue, fsyncs, logs to a file or waits for a socket reply inside an inference callback.
- `cmd/archive-write`: separate process that receives the copies on a private Unix socket and owns all capture disk I/O and operational logging.
- `cmd/archive-send`: uploads sealed spool files to the receiver. `--fallback` drains the internal fallback queue; `--once` drains one bounded batch and exits.
- `cmd/archive-usage`: `archive-usage backfill` rebuilds usage lines from existing archive files.
- `adapters/omniroute`: a lab producer for OmniRoute that speaks the same writer protocol. See its [README](adapters/omniroute/README.md).

## Configuration

### Gateway

```yaml
plugins:
  enabled: true
  dir: "<plugin dir>"            # archive.dylib (macOS) or archive.so (Linux), in <dir>/<os>/<arch>/ or <dir>/
  configs:
    archive:
      enabled: true
      settings_file: "/absolute/path/to/archive.yaml"
```

The plugin reads `settings_file` at registration and reconfiguration. A gateway plugin error does not stop the gateway on its own; add `require: ["archive"]` under `plugins` if the gateway must refuse to serve without the logbook.

### Logbook settings

The plugin, writer and sender all read the same YAML file. [deploy/archive.example.yaml](deploy/archive.example.yaml) is a complete example. Unknown keys are rejected, which disables capture at the next gateway start, so only add keys this version knows.

| Key | Meaning |
| --- | --- |
| `schema_version` | must be `1` |
| `writer_socket` | absolute path, at most 100 bytes, in an owned directory with mode 0700 |
| `log_file` | optional writer log (clean absolute path); the writer logs to stderr without it |
| `queue` | primary spool, usually on a dedicated external disk |
| `fallback` | optional spool on the internal disk (`internal: true`), used when the primary queue is unavailable or full |
| `spill` | optional durable journal on the internal disk (`internal: true`, at most 5 GiB) that turns on durable mode |
| `sender.host` | `user@host` of the receiver; must be a literal IP for uploads to pass the wired-link check |
| `sender.command` | must be `/usr/local/bin/llm-archive-receive` |
| `sender.max_batch_files`, `sender.max_batch_mib` | bounds of one drain pass (defaults 32 files, 256 MiB) |
| `sender.rescan_seconds`, `sender.retry_min_seconds`, `sender.retry_max_seconds` | rescan interval and retry backoff (defaults 60, 30, 900) |

Each queue (`queue`, `fallback`, `spill`) takes:

| Key | Meaning |
| --- | --- |
| `path` | clean absolute directory, owned, mode 0700, created beforehand; never under `/tmp`, `/private/tmp`, `/var/tmp` or `/dev/shm` |
| `volume_uuid` | UUID of the volume the directory must live on |
| `internal` | the queue lives on the system disk; without it the queue must be on its own mounted disk |
| `max_gib` | size cap (defaults: 256 primary, 25 fallback, 5 spill) |
| `min_free_gib` | free-space floor, at least 20 |
| `segment_mib` | seal size target (default 32) |
| `seal_seconds` | maximum age of the active file before sealing (default 60) |

On macOS, internal paths must use the real mount point, `/System/Volumes/Data/...`, because the volume check compares the actual mount. Do not place an internal queue under a symlink that points to an external disk. Neither the volume check nor the plugin creates a substitute mount point. Linux rules are in [Linux](#linux).

The writer takes `--usage-ledger DIR` and `--client-labels FILE` as flags, not YAML keys, because the gateway plugin loads the same file and rejects keys it does not know.

### macOS services

`deploy/` holds LaunchAgent templates (chezmoi syntax) for the writer and both senders: `local.ay-logbook-writer`, `local.ay-logbook-sender` and `local.ay-logbook-sender-fallback`. They expect binaries in `~/.local/share/llm-archive/bin`, settings in `~/.config/llm-archive/archive.yaml`, the writer's client labels in `~/.config/llm-archive/client-labels.yaml` and write their stdout/stderr to `~/Library/Logs/ay-gateway`.

## Capture and admission

Auth headers and cookies are dropped. In durable mode the archive copy also omits Claude-style thinking-block `signature` fields and SSE `signature_delta.signature` before it reaches disk. Live request and response bytes are unchanged. User text, tool arguments (including business fields named `signature`) and thinking configuration are not filtered. Other provider-specific opaque blobs are not treated as signatures. Sealed files are never rewritten.

The plugin queues serialized copies in bounded memory: 256 MiB including in-flight frames. This bounds accounted data, not total process RSS or JSON allocations. With `spill` configured, a background goroutine hands each batch straight to the writer and waits for its durable reply (5 s at most). Only when that fails, or while older spill files still wait, does it write the batch as a private JSONL file on the verified internal volume (default cap 5 GiB, 20 GiB free-space floor), so a healthy writer means no spill writes. A stalled or missing writer does not stop local journaling. A reply lost after the writer stored the batch leaves a duplicate, which readers drop by (producer, sequence). A pending spill file is removed only after an accepted, durable writer reply; a memory-only reply does not count. The writer appends the batch to its primary or fallback spool and syncs it before acknowledging.

Pending spill files survive gateway restarts. Replay keeps producer and request IDs and observation timestamps; capture IDs and event sequences are deterministic. Sequences are producer-wide and therefore sparse within one capture. A lost reply or writer crash can duplicate events with the same `(producer_id, event_seq)` identity, so readers must not concatenate duplicates blindly. The writer stores a durable batch older than the newest one it has seen from that producer (logged `late capture batch`) instead of refusing it. Replay moves past a file the writer refuses while it accepts later ones, and after 50 such passes renames it to `.rejected`, which stays on disk and counts toward the cap. Eight refusals in a row mean the writer itself is unavailable, so replay stops and retries later.

Callbacks never wait for disk. An abrupt gateway failure can therefore lose copies not yet journaled, and sustained input above disk throughput can exhaust the memory queue. The logbook never refuses inference: when the spill cannot persist or the memory queue reaches 7/8 of its budget, new requests go through uncaptured and count as dropped. Output already being streamed is never held back, so overload can lose output copies. Later completions from a producer that reported lost copies are marked incomplete until that producer restarts. Partial temporary spill files are kept for diagnosis, not replayed as complete batches.

Without `spill`, a memory-only mode remains for existing adapters: a writer reply acknowledges memory, not disk, and new requests go uncaptured only while the writer reports, within the last three seconds, that both queues are unavailable.

`/v1/models` can invoke response and completion hooks without a request-admission hook. Those non-model callbacks are ignored. Streaming chunks are never modified or dropped by the plugin.

## Signature omission and native metadata

These features require durable mode (`spill`). Building this source does not replace a plugin the gateway has already loaded.

Signature filtering runs in the background journal worker. JSON is reserialized only when a protocol signature is removed, preserving decoded values and numeric precision. `payload_filter` records the policy, the omitted-field count and byte sizes. Such a payload is an analysis copy, not a byte-identical replay of the original request.

For streamed copies, complete SSE events are assembled before filtering. Client delivery is never buffered by this worker, so archive chunk boundaries can differ from callback boundaries; use `event_seq` to order stored payloads. A complete final SSE event without a trailing blank line is emitted before completion. Malformed or truncated data, buffer exhaustion and too many active streams are marked incomplete rather than storing an unfiltered signature. Pending SSE storage is bounded to 4 MiB and 1,024 active streams. A crash can lose the partial event still held in memory.

Native event metadata includes:

- client and lifecycle `trace_id`, path, selected model and format, native start and end timestamps
- `routing` events from after credential selection, labelled `after_auth_before_executor`; this is not the final converted provider payload
- filtered `response_headers` events, including the streaming header-init callback
- `usage` events with provider, a SHA-256 account reference, a SHA-256 of the client API key (`client_ref`), native token and cache counters, latency and time to first byte when supplied

Native usage request IDs identify upstream execution attempts and differ from the lifecycle request ID. Join usage to client captures on `(producer_id, trace_id)`, not on `capture_id` or request IDs. The producer identity scopes trace IDs across gateway and plugin restarts; an empty trace ID is not a join key. Usage callbacks are asynchronous and do not guarantee coverage of every internal transport retry. Client API keys, account names, arbitrary host metadata and failure-body strings are not copied into usage metadata; the plugin hashes the client key in the usage callback and keeps only the hash. URL credentials, query strings and fragments are removed from base URLs.

Unknown HTTP method, final upstream payload, complete transport retry count and billed cost are declared unavailable. Cost is `not_reported`, never zero or an API-price estimate for a subscription account. Memory-only adapters keep their old behavior and do not get the signature policy or metadata sidecars.

## Usage ledger

With `archive-write --usage-ledger <absolute dir>`, the writer also appends one JSON line per native usage event to `<dir>/usage-YYYY-MM-DD.jsonl` (UTC day, mode 0600) after the batch is stored. It holds numbers only: time, provider, `auth_ref`, auth type, `client` (a label, see [Client labels](#client-labels)), `base_url` (API-key entries only), model, session ID, parent session ID (a subagent's), failure flag, attempt latency and time to first byte in milliseconds when measured (`latency_ms`, `ttft_ms`) and tokens (`input`, `output`, `reasoning`, `cache_read`, `cache_write`). Input excludes cache reads and writes. `quota` holds the plan's own counters after the attempt, read from the upstream's response headers: Claude's unified `5h`/`7d` used fractions (0.16 = 16%), `status` and `claim`; Copilot's `credits_used` per `X-Quota-Snapshot-*` (chat, completions, premium-interactions). No other header, no payload and no credential goes in, and the file is never uploaded. Local usage meters can read it.

A failed ledger write is logged and never refuses or defers the archive batch. A replayed batch writes its lines again under the same `id` (`producer/request/attempt`), so readers drop repeats by `id`.

### Client labels

With `--client-labels FILE`, each line also names the client app that sent the request in `client`. The file maps a label to the SHA-256 hex of that client's gateway API key:

```yaml
client_labels:
  claude-mem: <sha-256 hex of its client key>
  westep: <sha-256 hex>
```

Compute a hash with `printf %s "$key" | shasum -a 256`, the same value the gateway's `client_keys_sha256` lists hold. Labels use lowercase letters, digits, `-`, `_` and `.`; `other` is reserved. A key the file does not list gives `"client":"other"`. Without the flag, for a request without a client key, and for archives written by a plugin older than `client_ref`, `client` is left out; a reader cannot tell those apart, so the writer does not guess. An unreadable or invalid file is logged and the ledger runs without `client`; it never stops the writer. The file is read at writer start, so a change needs a writer restart, not a gateway restart. [deploy/client-labels.example.yaml](deploy/client-labels.example.yaml) is a template.

The ledger holds only the label. The archive keeps `client_ref`, so a relabelled backfill can name clients later.

### Backfill

`archive-usage backfill --out DIR [--client-labels FILE] ARCHIVE_FILE_OR_DIR...` rebuilds lines from existing archive files into `backfill-YYYY-MM-DD.jsonl` with the same ids. It decodes only usage events, which only durable-mode archives carry. With `--client-labels`, it names the client of events that carry `client_ref`.

## Spool

The primary queue is preferred; the internal fallback takes over when it is unavailable. Each queue has one append-only `active-<id>.archive`. Lines from different captures are interleaved and correlated by `capture_id` and `event_seq`. Payloads are base64; each event currently has `fragment_count: 1`.

The writer syncs batches and seals the shared file at 32 MiB or 60 seconds by default, so many capture events travel in one receiver invocation. A single large event can exceed the seal-size target.

Appends use an in-memory usage counter and constant-time mount checks, not directory scans. Retained, quarantined and legacy sizes are refreshed every 30 seconds in the writer. A writer-only lock prevents another writer from recovering an active file. The sender uses a different lock and cannot block capture. Paths stay anchored to the opened queue, and mount revocation and generation checks prevent a silent replacement of the disk.

Recovery keeps complete JSONL lines from an active file and truncates only its unfinished last line before sealing it. No unacknowledged sealed data is pruned. Files named `segment-*.ready` from an older layout stop the sender until they are handled; nothing here deletes or migrates them.

## Delivery

`archive-send` runs one SSH invocation per sealed file: `ssh -T -o BatchMode=yes -o StrictHostKeyChecking=yes ... user@host /usr/local/bin/llm-archive-receive`. The receiver is not part of this repository. It reads a one-line JSON header, then exactly the declared payload bytes, then EOF:

```json
{"version":1,"id":"<32 lowercase hex>","bytes":123,"sha256":"<64 lowercase hex>","format":"ay-logbook-v1"}
```

Senders before the rename wrote `"format":"tosun-logbook-v1"`. A receiver must accept both ids, and must accept `ay-logbook-v1` before any sender is upgraded.

and must answer with one JSON line and exit 0:

```json
{"version":1,"stored":true,"id":"<sender id>","bytes":123,"sha256":"<same hash>","relative_path":"records/YYYY/MM/DD/<sender id>-<receiver id>.archive"}
```

The source file is deleted only after an ACK whose ID, size and hash match and a recheck of the source hash. Retry state is saved before each attempt and survives sender restarts. An ambiguous ACK can leave duplicate remote copies; the receiver is not exactly-once storage. A receiver that prints `llm-archive-receive: capacity` on stderr makes the sender write a `receiver-full` marker, which pauses every sender sharing the lock until an operator frees space and removes the file.

Uploads require a literal receiver IP routed through a wired interface. On macOS the hardware port must be identified as Ethernet or USB LAN; Wi-Fi, tunnels, unknown ports and detection failures defer delivery without changing the retry state. SSH uses this binary's `--wired-proxy` helper as its proxy command, which binds the TCP socket to that interface with `IP_BOUND_IF`/`IPV6_BOUND_IF` on macOS or `SO_BINDTOIFINDEX` on Linux, so losing the wired link cannot move a connected upload to Wi-Fi. No user SSH configuration, jump host or multiplexed connection is used. Other platforms fail closed.

## Linux

The writer, sender and plugin also build for Linux. The rules are the same as on macOS; only the way a disk is identified differs.

A queue without `internal` needs its own mounted disk. The directory's open handle names its mount (`/proc/self/fdinfo` `mnt_id`), which must be a writable, block-backed mount in `/proc/self/mountinfo` whose mount point contains the path, with a device number matching the directory's. Its device must differ from the root filesystem's, so a disk that failed to mount, whose empty mount point sits on `/` (or is bind-mounted onto itself by systemd's `ReadWritePaths=`), is refused even before the UUID check. The UUID comes from the `/dev/disk/by-uuid` link that resolves to that block device, and exactly one link may match. tmpfs, overlay and other anonymous filesystems are refused.

`internal: true` means the root filesystem: the queue's device must be the one `/` is on. Fallback and spill live there, for example under `/var/lib/ay-logbook`, with the root filesystem's UUID. A separate `/var` partition does not count as internal.

The open directory pins its mount, so a plain `umount` of the queue disk fails while the writer runs. A lazy unmount, a mount stacked on the same mount point, a move or a read-only remount is caught through `POLLPRI` on `/proc/self/mountinfo` and closes the queue for good, like a revoked vnode on macOS. The writer has to reopen it.

`fsync` on ext4 flushes the drive cache when barriers are on (the default). The spool also syncs the directory after creating or renaming a file. In a VM the flush only reaches stable storage if the virtual disk honors it: with Proxmox, use `cache=none` or `writeback`, never `unsafe`.

Uploads leave through the interface the kernel routes the receiver to (`RTM_GETROUTE`). It must be an Ethernet device (`ARPHRD_ETHER`) with a bus device behind it (physical, USB or virtio) and without `wireless`, `phy80211` or `tun_flags` in `/sys/class/net/<if>`. Bridges, veth, VLAN, bond, VXLAN, WireGuard, tun/tap and Tailscale devices are refused. Since Linux 5.7 an unprivileged process may bind an unbound socket to an interface, so the sender needs no `CAP_NET_RAW`. If the bind is refused anyway, the upload fails and nothing is sent unbound.

A service that opens a queue (the gateway with `spill`, the writer and the sender) needs `/dev/disk/by-uuid` and the disk's device node, so its unit must not use `PrivateDevices=yes`. The SSH client uses the service user's `~/.ssh` keys and `known_hosts`.

## Build and test

```sh
go vet ./... && go test -race ./...
CGO_ENABLED=1 go build -buildmode=c-shared -trimpath -o bin/archive.dylib ./cmd/archive-plugin
go build -trimpath -o bin/archive-write ./cmd/archive-write
go build -trimpath -o bin/archive-send ./cmd/archive-send
go build -trimpath -o bin/archive-usage ./cmd/archive-usage
bun test scripts/gateway-watch.test.ts adapters/omniroute/tests/capture.test.ts adapters/omniroute/tests/ipc-client.test.ts
```

`go.mod` pins the gateway module at a released tag, so the plugin compiles against the plugin contract the gateway runs. Point a `go.work` `replace` at a local checkout to build against unreleased gateway changes.

On macOS, sign `archive-write` and `archive-usage` with a stable identity: an ad-hoc signature changes with every build, and macOS then asks again for removable-volume access.

Linux-only tests run in a container, for example `golang:1.26-bookworm`:

```sh
go test -race -count=1 ./... && go vet ./...
# privileged: two loop-mounted ext4 images (dedicated disk, root stand-in, busy and lazy unmount, stacked and read-only mounts)
LLM_ARCHIVE_MOUNT_TEST=1 go test -race -count=1 -run TestLinuxMountLab ./internal/queue
# kernel interface binding as an unprivileged user without capabilities
go test -c -o /tmp/sender.test ./internal/sender
setpriv --reuid=65534 --regid=65534 --clear-groups --inh-caps=-all --bounding-set=-all \
  /tmp/sender.test -test.run TestUploadSocketIsKernelBoundToInterface
```

### End-to-end run against a gateway

`scripts/test-native.py` starts a real ay-gateway binary (`--host`) with the plugin from `bin/archive.dylib`, `bin/archive-write` and a mock provider, with private synthetic queues on two disks. Pass `--spill-queue` and `--spill-volume-uuid` together to exercise durable mode. It refuses a non-empty test queue. Modes (`--expect`): `primary`, `fallback`, `refuse`, `load`, `paused`; `--no-plugin` gives a gateway baseline. `paused` suspends the writer process, forces an IPC timeout and reconnect, then checks that the buffered captures reconstruct correctly after resume. These are synthetic latency and completeness checks, not a load or power-loss qualification.

Unit tests cover bounded memory with an absent or stalled writer, reconnection, duplicate-message handling, spool ownership, recovery and capacity, durable sender retry state and a 32 MiB transfer to a mock receiver.

## Monitoring

`scripts/gateway-watch.ts` (Bun, no dependencies) is a read-only observer. It queries the gateway's model catalogue on `127.0.0.1:8317`, the LaunchAgent state of the gateway and logbook services, and scans new ranges of the logs under `WORKSPACE/logs`. It saves classifications and cursors only: no raw log text, keys or conversation bodies. It never starts or restarts a service.

```sh
bun scripts/gateway-watch.ts WORKSPACE REPORT_DIR
# retrospective review of a time window
bun scripts/gateway-watch.ts WORKSPACE REPORT_DIR --window FROM_ISO_TIME TO_ISO_TIME
```

## Guarantees and limits

- Client bytes are never changed, delayed by disk I/O or refused because capture is unavailable.
- Durable mode survives gateway and writer restarts for everything already journaled; copies still in memory can be lost on an abrupt failure.
- Delivery is at least once: duplicates are possible on both the writer side (replay) and the receiver side (lost ACK). Deduplicate on `(producer_id, event_seq)`.
- A completion alone does not prove that earlier events exist, and a capture without completion is incomplete.
- There is no hard bound on loss time and no unlimited-load guarantee.
- Conversation content is stored raw apart from the signature omission above. Credentials embedded in a body are not redacted.

Never commit live configuration, credentials or conversation records.

## Versioning

Semantic versioning, starting at 0.1.0. The plugin reports its version in its gateway metadata; each release names the minimum ay-gateway version it needs.
