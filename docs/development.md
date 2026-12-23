# Build and test

Unit tests and static checks, on macOS or Linux:

```sh
go vet ./...
go test -race ./...
bun test scripts/gateway-watch.test.ts adapters/omniroute/tests/capture.test.ts adapters/omniroute/tests/ipc-client.test.ts
```

All of it passes on macOS 26 (arm64). Two Go tests skip by design and say why: `TestSignatureFilterLocalSample` needs `ARCHIVE_SIGNATURE_SAMPLE_PATH` (a private sample) and `TestOmniRouteNodeInterop` needs `ARCHIVE_NODE_INTEROP` and `ARCHIVE_NODE` (a built Node producer). The Linux-only tests are compiled out on macOS.

`go.mod` pins the gateway module at a released tag, so the plugin compiles against the plugin contract the gateway runs. Point a `go.work` `replace` at a local checkout to build against unreleased gateway changes.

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

Unit tests cover bounded memory with an absent or stalled writer, reconnection, duplicate-message handling, spool ownership, recovery and capacity, durable sender retry state and a 32 MiB transfer to a mock receiver.

## End-to-end run against a gateway

`scripts/test-native.py` starts a real ay-gateway binary (`--host`) with the plugin from `bin/archive.dylib`, `bin/archive-write` and a mock provider, with private synthetic queues on two disks. It needs no receiver and never reads your real configuration or queues: it runs the gateway with a scratch home and refuses a non-empty test queue.

Modes (`--expect`):

- `primary`: records land in the primary queue.
- `fallback`: the primary queue is unavailable, so records land in the fallback queue.
- `uncaptured`: no queue is usable; requests still succeed and reach the upstream, and nothing is stored.
- `load`: 5000 sealed files are queued first, then 120 parallel requests with 300 KB bodies must finish with the worst latency under one second and every capture complete.
- `paused`: like `load`, but the writer process is suspended, which forces an IPC timeout and a reconnect, and the buffered captures must reconstruct correctly after it resumes.

`--no-plugin` with `load` gives a baseline of the same gateway without the plugin. Pass `--spill-queue` and `--spill-volume-uuid` together to exercise durable mode. These are synthetic latency and completeness checks, not a load or power-loss qualification.

The primary queue must be on its own disk, so on a Mac use a scratch disk image. Build the gateway and the logbook binaries first, then:

```sh
# gateway binary, from an ay-gateway checkout
(cd ../ay-gateway && go build -trimpath -o /tmp/ay-gateway ./cmd/server)

# a 40 GiB sparse APFS image stands in for the external disk (the queue check wants more than 20 GiB free)
hdiutil create -size 40g -type SPARSE -fs APFS -volname aylb-test /tmp/aylb-test.sparseimage
hdiutil attach -nobrowse /tmp/aylb-test.sparseimage
EXT=/Volumes/aylb-test
EXT_UUID=$(diskutil info -plist $EXT | plutil -extract VolumeUUID raw -)
INT_UUID=$(diskutil info -plist /System/Volumes/Data | plutil -extract VolumeUUID raw -)

# internal scratch queues: private, empty, real mount path, not under /tmp
T=/System/Volumes/Data$HOME/.cache/aylb-native
mkdir -p -m 700 $EXT/q $T/fb $T/spill

python3 scripts/test-native.py --host /tmp/ay-gateway \
  --queue $EXT/q --volume-uuid $EXT_UUID \
  --fallback-queue $T/fb --fallback-volume-uuid $INT_UUID \
  --spill-queue $T/spill --spill-volume-uuid $INT_UUID --expect primary
```

Empty the three queue directories between runs (`find $EXT/q $T/fb $T/spill -mindepth 1 -delete`). For `fallback` pass a `--volume-uuid` that matches nothing, for `uncaptured` do that for both `--volume-uuid` and `--fallback-volume-uuid`, and `load` and `paused` use the same arguments as `primary` with the spill options left out. Each prints a one-line JSON result with `"native_e2e": "pass"`. Clean up with `hdiutil detach $EXT`, then remove `/tmp/aylb-test.sparseimage` and `$T`.

## Monitoring script

`scripts/gateway-watch.ts` (Bun, no dependencies) is a read-only observer. It queries the gateway's model catalogue on `127.0.0.1:8317`, the LaunchAgent state of the gateway and logbook services, and scans new ranges of the logs under `WORKSPACE/logs`. It saves classifications and cursors only: no raw log text, keys or conversation bodies. It never starts or restarts a service.

```sh
bun scripts/gateway-watch.ts WORKSPACE REPORT_DIR
# retrospective review of a time window
bun scripts/gateway-watch.ts WORKSPACE REPORT_DIR --window FROM_ISO_TIME TO_ISO_TIME
```

## Versioning

Semantic versioning, starting at 0.1.0. A push to `main` with a `fix:` or `feat:` commit cuts a
release, and a daily job rebuilds the plugin when ay-gateway publishes a new version. `compat.txt` in
each release names the gateway version it was built against.
