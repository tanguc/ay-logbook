# ay-logbook

A conversation logbook for [ay-gateway](https://github.com/tanguc/ay-gateway). It keeps a copy of every request, streamed response, routing decision and usage record that passes through the gateway, writes it to a local disk spool, and ships sealed files to a remote receiver over SSH. Part of AyStack. The gateway plugin registers as `archive`.

The logbook never changes what the client sends or receives. Callbacks only enqueue copies; disk I/O, logging and uploads happen in separate processes.

It can run with no receiver at all: the writer then keeps everything in the local spool and the usage ledger. The technical reference (architecture, capture rules, spool, delivery protocol) starts at [Architecture](#architecture).

## AyStack

- [ay-gateway](https://github.com/tanguc/ay-gateway): one local endpoint for all your AI providers
- [AyBar](https://github.com/tanguc/aybar): menu bar usage and quotas across every account
- [ay-logbook](https://github.com/tanguc/ay-logbook): durable archive of every request and response
- [ay-bulkhead](https://github.com/tanguc/ay-bulkhead): keeps one set of accounts sealed off from another inside a gateway

## Requirements

- macOS on Apple silicon. Verified on macOS 26.7.3 (arm64). An Intel build compiles (`GOARCH=amd64`) but has not been run, and older macOS releases are untested.
- Go 1.26.10 or newer (the `go` line in `go.mod`); built and tested with Go 1.27.4.
- Xcode Command Line Tools, because the plugin is built with cgo and needs `clang`: `xcode-select --install`.
- ay-gateway 0.2.0 or later. The plugin is built against the plugin contract of the gateway module pinned in `go.mod` (v0.2.1); a release names it in `compat.txt`, and the gateway must be that version.
- Bun 1.x, only for the TypeScript scripts and the OmniRoute adapter tests (tested with 1.4.5). `scripts/test-native.py` needs Python 3 and nothing beyond its standard library.
- A receiver speaking the protocol under [Delivery](#delivery) is optional. Without one, do not run the senders.

Each [release](https://github.com/tanguc/ay-logbook/releases) has `ay-logbook_<version>_darwin_<arch>.tar.gz` (arch `aarch64` or `amd64`) holding `archive.dylib`, `archive-write`, `archive-send` and `archive-usage`, ad-hoc signed and not notarized, with a `checksums.txt` and a `compat.txt` (`gateway=<version>`). The ay-shipyard installer (`--components logbook`) downloads and checks it for you. Releases are cut on every push to `main` with a `fix:` or `feat:` commit, and rebuilt daily when ay-gateway publishes a new version. A source build, below, gives the same files.

## Install on macOS

Nothing here needs `sudo`. All paths are under your home directory.

### Build

```sh
git clone https://github.com/tanguc/ay-logbook.git
cd ay-logbook
CGO_ENABLED=1 go build -buildmode=c-shared -trimpath -o bin/archive.dylib ./cmd/archive-plugin
go build -trimpath -o bin/archive-write ./cmd/archive-write
go build -trimpath -o bin/archive-send ./cmd/archive-send
go build -trimpath -o bin/archive-usage ./cmd/archive-usage
```

The plugin build also writes `bin/archive.h`; you can ignore it. `bin/` is ignored by git.

### Sign the binaries

On Apple silicon the Go linker already signs every binary ad hoc, so the build runs as is. An ad hoc signature is a hash of the file, so it changes with every build:

```sh
codesign -dr - bin/archive-write
# designated => cdhash H"..."
```

macOS ties its permission grants (for example access to a removable volume) to that identity, so after each rebuild it asks again. To keep one grant across rebuilds, sign with a stable self-signed identity. In Keychain Access choose Certificate Assistant, Create a Certificate, name it (for example `ay-logbook local signing`), set Identity Type to Self Signed Root and Certificate Type to Code Signing. Then sign the three programs with that name:

```sh
codesign --force --sign "ay-logbook local signing" bin/archive-write bin/archive-send bin/archive-usage
```

To sign ad hoc again by hand, use `codesign --force --sign - bin/archive-write bin/archive-send bin/archive-usage`. The plugin library needs no extra signing: it is loaded into the gateway process, which owns the permissions.

### Install the files

```sh
PLUGIN_DIR=~/.local/share/ay-gateway/plugins/$(go env GOOS)/$(go env GOARCH)
mkdir -p ~/.local/bin "$PLUGIN_DIR" ~/.config/llm-archive ~/Library/Logs/ay-gateway
install -m 755 bin/archive-write bin/archive-send bin/archive-usage ~/.local/bin/
install -m 644 bin/archive.dylib "$PLUGIN_DIR/"
install -d -m 700 ~/.local/share/llm-archive ~/.local/share/llm-archive/queue ~/.local/share/llm-archive/spill
```

| What | Where |
| --- | --- |
| `archive-write`, `archive-send`, `archive-usage` | `~/.local/bin/` (add it to `PATH` to run them by name) |
| plugin | `~/.local/share/ay-gateway/plugins/darwin/arm64/archive.dylib` (`darwin/amd64` on Intel) |
| settings | `~/.config/llm-archive/archive.yaml` (mode 0600) |
| client labels, optional | `~/.config/llm-archive/client-labels.yaml` |
| data: spool, spill, usage ledger, writer socket | `~/.local/share/llm-archive/` (mode 0700) |
| logs | `~/Library/Logs/ay-gateway/` |

The gateway looks for plugins in `<plugins.dir>/<os>/<arch>/` first and then in `<plugins.dir>/` itself, and loads files ending in `.dylib` on macOS. The default `plugins.dir` is `plugins`, relative to the gateway's working directory, so set it explicitly as shown under [Configure](#configure). Queue directories must exist beforehand with mode 0700; the programs do not create them.

## Configure

### Gateway

Add the plugin to the gateway's own configuration file. `plugins.dir` accepts a leading `~`; `settings_file` must be an absolute path with no `~`.

```yaml
plugins:
  enabled: true
  dir: "~/.local/share/ay-gateway/plugins"
  configs:
    archive:
      enabled: true
      settings_file: "/Users/you/.config/llm-archive/archive.yaml"
```

Replace `/Users/you` with your home directory. The gateway loads plugins at start, so restart it after adding the block or replacing `archive.dylib`. The plugin reads `settings_file` at registration and reconfiguration. A gateway plugin error does not stop the gateway on its own; add `require: ["archive"]` under `plugins` if the gateway must refuse to serve without the logbook.

### Local-only setup

This is the smallest working setup: everything on the internal disk, the writer running, no external drive and no receiver. [deploy/archive.local.example.yaml](deploy/archive.local.example.yaml) holds it. Fill in your home directory and the internal volume UUID with `sed`:

```sh
UUID=$(diskutil info -plist /System/Volumes/Data | plutil -extract VolumeUUID raw -)
sed -e "s|<HOME>|$HOME|g" -e "s|REPLACE-WITH-VERIFIED-INTERNAL-UUID|$UUID|g" \
  deploy/archive.local.example.yaml > ~/.config/llm-archive/archive.yaml
chmod 600 ~/.config/llm-archive/archive.yaml
```

The result looks like this, with your own home directory and UUID:

```yaml
schema_version: 1
writer_socket: /System/Volumes/Data/Users/you/.local/share/llm-archive/writer.sock
log_file: /Users/you/Library/Logs/ay-gateway/archive-writer.log
queue:
  path: /System/Volumes/Data/Users/you/.local/share/llm-archive/queue
  volume_uuid: 00000000-0000-0000-0000-000000000000
  internal: true
  max_gib: 25
  min_free_gib: 20
  segment_mib: 32
spill:
  path: /System/Volumes/Data/Users/you/.local/share/llm-archive/spill
  volume_uuid: 00000000-0000-0000-0000-000000000000
  internal: true
  max_gib: 5
  min_free_gib: 20
  segment_mib: 4
sender:
  host: user@192.0.2.10
  command: /usr/local/bin/llm-archive-receive
```

Points that trip people up:

- Internal paths start with `/System/Volumes/Data`, the real mount point, not `/Users/...`. The volume check compares the actual mount.
- `queue` is normally an external disk. Marking it `internal: true` is accepted and puts it on the system disk, which is what a machine without a spare drive needs. There is no `fallback` section in this setup.
- The disk needs more than `min_free_gib` (20 GiB at least) free, or the queue refuses to open.
- `sender.host` must be present and valid even though nothing uploads: the parser checks it for every program that reads the file. `192.0.2.10` is a documentation address that never routes.
- Without a receiver, do not start `archive-send`. Nothing then leaves the Mac, and sealed files stay in `queue/` (up to `max_gib`) next to the usage ledger. If you start the sender anyway, each upload fails, the file is kept and retried with backoff.
- Spill turns on durable mode, which the usage ledger and the native metadata need. Leave `spill` out for the older memory-only mode.

### Logbook settings

The plugin, writer and sender all read the same YAML file. [deploy/archive.example.yaml](deploy/archive.example.yaml) is a complete example with an external primary disk, an internal fallback and a receiver. Unknown keys are rejected, which disables capture at the next gateway start, so only add keys this version knows.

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

### Usage ledger and client labels

`--usage-ledger DIR` and `--client-labels FILE` are flags of `archive-write`; the service definitions below pass `--usage-ledger`. [Client labels](#client-labels) explains the labels file, and [deploy/client-labels.example.yaml](deploy/client-labels.example.yaml) is a template for `~/.config/llm-archive/client-labels.yaml`.

## Run as a service

The writer must run whenever the gateway runs. Run it as a per-user LaunchAgent. The sender runs only if you have a receiver.

The chezmoi templates in `deploy/` (`local.ay-logbook-writer`, `local.ay-logbook-sender` and `local.ay-logbook-sender-fallback`) describe the same jobs, but they expect the binaries in `~/.local/share/llm-archive/bin`. The files below use the `~/.local/bin` location from the install step, with your home directory filled in by the shell. The unquoted `EOF` makes the shell replace `$HOME`, so the file you get has no placeholders left.

### Writer

```sh
mkdir -p ~/Library/LaunchAgents
cat > ~/Library/LaunchAgents/local.ay-logbook-writer.plist <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>local.ay-logbook-writer</string>
  <key>ProgramArguments</key>
  <array>
    <string>$HOME/.local/bin/archive-write</string>
    <string>--config</string>
    <string>$HOME/.config/llm-archive/archive.yaml</string>
    <string>--usage-ledger</string>
    <string>/System/Volumes/Data$HOME/.local/share/llm-archive/usage</string>
  </array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>ThrottleInterval</key><integer>30</integer>
  <key>ExitTimeOut</key><integer>20</integer>
  <key>Umask</key><integer>63</integer>
  <key>StandardOutPath</key><string>$HOME/Library/Logs/ay-gateway/archive-writer.out.log</string>
  <key>StandardErrorPath</key><string>$HOME/Library/Logs/ay-gateway/archive-writer.err.log</string>
</dict>
</plist>
EOF
plutil -lint ~/Library/LaunchAgents/local.ay-logbook-writer.plist
```

To name client labels in the usage ledger, add `<string>--client-labels</string>` and `<string>$HOME/.config/llm-archive/client-labels.yaml</string>` after the ledger path. A missing or invalid labels file is logged and the writer runs without labels.

### Sender (only with a receiver)

The sender has the same keys with a different label, arguments and log names:

```sh
cat > ~/Library/LaunchAgents/local.ay-logbook-sender.plist <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>local.ay-logbook-sender</string>
  <key>ProgramArguments</key>
  <array>
    <string>$HOME/.local/bin/archive-send</string>
    <string>--config</string>
    <string>$HOME/.config/llm-archive/archive.yaml</string>
  </array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>ProcessType</key><string>Background</string>
  <key>ThrottleInterval</key><integer>30</integer>
  <key>ExitTimeOut</key><integer>20</integer>
  <key>Umask</key><integer>63</integer>
  <key>StandardOutPath</key><string>$HOME/Library/Logs/ay-gateway/archive-sender.out.log</string>
  <key>StandardErrorPath</key><string>$HOME/Library/Logs/ay-gateway/archive-sender.err.log</string>
</dict>
</plist>
EOF
plutil -lint ~/Library/LaunchAgents/local.ay-logbook-sender.plist
```

A configuration with a `fallback` queue needs a second sender for it: the same file with label `local.ay-logbook-sender-fallback`, an extra `<string>--fallback</string>` after the config path, and the log names `archive-sender-fallback.out.log` and `archive-sender-fallback.err.log`. Do not load it without a `fallback` section; `archive-send --fallback` exits with an error then, and launchd keeps retrying.

### Start, restart, stop

```sh
launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/local.ay-logbook-writer.plist
launchctl print gui/$(id -u)/local.ay-logbook-writer | grep -E '^\s+(state|pid)'
launchctl kickstart -k gui/$(id -u)/local.ay-logbook-writer    # restart
launchctl bootout gui/$(id -u)/local.ay-logbook-writer         # stop and unload
```

`bootstrap` fails with `Input/output error` if the label is already loaded; `bootout` first. `bootout` of a label that is not loaded fails with `No such process`, which is harmless. Do not edit a plist while it is loaded: `bootout`, edit, `bootstrap`. The job also starts at every login because of `RunAtLoad`.

### Logs

| File | Written by |
| --- | --- |
| `~/Library/Logs/ay-gateway/archive-writer.log` | the writer itself (`log_file`): queue opened, socket ready, a stats line every minute, warnings |
| `~/Library/Logs/ay-gateway/archive-writer.out.log`, `.err.log` | launchd, for anything the writer prints outside its log (start-up errors land here) |
| `~/Library/Logs/ay-gateway/archive-sender.out.log`, `.err.log` | launchd, for the sender, which writes its log lines to standard error |

Without `log_file` the writer logs to its standard error, which launchd sends to the `.err.log` file. These files grow without limit; rotate or truncate them yourself.

### Launch agents and external volumes

A LaunchAgent starts at login, in your user session, possibly before an external disk is mounted. If the primary queue is not there yet, the writer logs `queue open failed` and tries again every 30 seconds, so it needs no restart when the disk shows up. A queue on an external disk also depends on the removable-volume permission described under [Permissions and sudo](#permissions-and-sudo). With the local-only setup none of this applies.

## Verify

1. The writer is up and the socket exists:

   ```sh
   launchctl print gui/$(id -u)/local.ay-logbook-writer | grep -E '^\s+(state|pid)'
   tail -n 3 ~/Library/Logs/ay-gateway/archive-writer.log
   ls -l ~/.local/share/llm-archive/writer.sock
   ```

   The log shows `queue opened` and `writer socket ready`.

2. The gateway loaded the plugin. Restart the gateway, then look in its log for `plugin registered plugin_id=archive`.

3. Send one model request through the gateway (a normal chat or messages request; `/v1/models` is not captured). Wait a couple of seconds after the gateway starts, because capture starts a moment after the plugin loads. Then:

   ```sh
   ls -l ~/.local/share/llm-archive/queue
   grep -ho '"event_type":"[a-z_]*"' ~/.local/share/llm-archive/queue/*.archive | sort | uniq -c
   tail -n 1 ~/.local/share/llm-archive/usage/usage-*.jsonl
   ```

   The queue holds one `active-<id>.archive`. It is sealed and renamed `ready-<id>.archive` after 60 seconds or 32 MiB. Each request produces a `request`, `request_headers`, `routing`, `response_headers`, `usage` and `completion` event, plus `response` events that carry the body. The last command prints the newest usage line (numbers only, no content).

4. Offline check of an archive file without the writer:

   ```sh
   archive-usage backfill --out /tmp/usage-check ~/.local/share/llm-archive/queue
   ```

   It prints `N usage lines from M archive files` and writes `/tmp/usage-check/backfill-YYYY-MM-DD.jsonl`.

If the zsh glob `*.archive` reports `no matches found`, nothing has been written yet.

## Update

```sh
cd ay-logbook
git pull
CGO_ENABLED=1 go build -buildmode=c-shared -trimpath -o bin/archive.dylib ./cmd/archive-plugin
go build -trimpath -o bin/archive-write ./cmd/archive-write
go build -trimpath -o bin/archive-send ./cmd/archive-send
go build -trimpath -o bin/archive-usage ./cmd/archive-usage
codesign --force --sign "ay-logbook local signing" bin/archive-write bin/archive-send bin/archive-usage
install -m 755 bin/archive-write bin/archive-send bin/archive-usage ~/.local/bin/
install -m 644 bin/archive.dylib ~/.local/share/ay-gateway/plugins/$(go env GOOS)/$(go env GOARCH)/
launchctl kickstart -k gui/$(id -u)/local.ay-logbook-writer
```

Use the signing line that matches what you chose at install time. Restart the sender the same way if you run one. The gateway keeps the old library loaded until it restarts, so restart it to pick up the new plugin. Read the release notes for new settings keys before you pull: an old plugin rejects keys it does not know and then stops capturing. Before any sender is upgraded across the format rename (`tosun-logbook-v1` to `ay-logbook-v1`), the receiver must already accept both, see [Delivery](#delivery). Your settings, spool and usage ledger stay where they are.

## Uninstall

Stop the agents, remove the files, take the plugin block out of the gateway configuration and restart the gateway:

```sh
for label in local.ay-logbook-writer local.ay-logbook-sender local.ay-logbook-sender-fallback; do
  launchctl bootout gui/$(id -u)/$label 2>/dev/null
  rm -f ~/Library/LaunchAgents/$label.plist
done
rm -f ~/.local/bin/archive-write ~/.local/bin/archive-send ~/.local/bin/archive-usage
rm -f ~/.local/share/ay-gateway/plugins/darwin/arm64/archive.dylib ~/.local/share/ay-gateway/plugins/darwin/amd64/archive.dylib
rm -f ~/.config/llm-archive/archive.yaml ~/.config/llm-archive/client-labels.yaml
rmdir ~/.config/llm-archive
rm -f ~/Library/Logs/ay-gateway/archive-writer{,.out,.err}.log ~/Library/Logs/ay-gateway/archive-sender{,-fallback}.{out,err}.log
```

That removes every file the install created except the data directory, which is left on purpose. The gateway also keeps its own copy of a loaded plugin in a `.shadow` directory next to the library (`ay-plugin-archive-*.dylib`); it is the gateway's file and harmless to leave or delete once the gateway is stopped. `~/.local/share/llm-archive/` holds conversation content (`queue/`, `spill/`), the usage ledger (`usage/`) and the writer socket and locks. Sealed files in `queue/` that were never uploaded stay there; delete the directory only when you are sure you no longer need them: `rm -r ~/.local/share/llm-archive`. If you signed with a self-signed certificate, delete it in Keychain Access as well.

## Permissions and sudo

A per-user install on macOS needs no `sudo`: the programs, the data, the LaunchAgents and the logs are all under your home directory, and the sockets and queues are private to your user.

You may see these prompts:

- Removable volume access, when a program first touches a queue on an external disk. Accept it. The grant belongs to the program's code signature, so an ad hoc build asks again after every rebuild; see [Sign the binaries](#sign-the-binaries). A program started by launchd has no terminal to inherit permissions from, so its prompt appears in your login session and has to be answered there.
- Local Network, when the sender first connects to a receiver on your LAN. Allow it for the sender in System Settings, Privacy and Security, Local Network. A denied prompt makes the upload fail.
- Keychain access, when `codesign` uses your self-signed identity for the first time. Choose Always Allow.

The local-only setup writes only to your internal disk and shows no prompt of the first two kinds.

On Linux, the receiver that stores the uploads and the loop-mounted disks used by `TestLinuxMountLab` need root. Everything else, including the unprivileged interface-binding test, runs as a normal user.

## Troubleshooting

**The writer does not start, or exits at once.** `archive writer configuration invalid` in `archive-writer.err.log` means the file is unreadable, has an unknown key, fails validation or has no `writer_socket`. Compare it with the example file. Run the writer by hand to see the message: `archive-write --config ~/.config/llm-archive/archive.yaml`.

**`queue open failed ... archive queue unavailable` in the writer log.** The queue directory is not a private (0700), existing directory you own, its `volume_uuid` is not the one of the disk it is on, `internal` does not match the disk (a system-disk directory needs `internal: true`, an external one must not have it), the path does not start with `/System/Volumes/Data` for internal paths, or the disk has less than `min_free_gib` free. The writer retries every 30 seconds. Print the UUID of a volume with `diskutil info -plist /System/Volumes/Data | plutil -extract VolumeUUID raw -` (use the mount point of your external disk instead for that one).

**The gateway works but nothing is captured.** Check, in this order: the gateway log has `plugin registered plugin_id=archive`; the writer runs and `writer.sock` exists (the socket path may be at most 100 bytes); the `spill` directory exists with mode 0700, belongs to you and is on the internal volume named by its `volume_uuid`. If the spill directory is unusable the plugin lets every request through uncaptured and says nothing in the gateway log; the writer log shows no traffic.

**The usage ledger has lines but the archive has no request or response events.** Requests that arrive within the first moments after the gateway starts are not captured, because the plugin first checks the spill directory in the background. Wait a second or two after a restart before the first request.

**`launchctl bootstrap` fails with `Input/output error`.** The label is already loaded, or the plist is not valid or not owned by you. Run `launchctl bootout gui/$(id -u)/<label>`, check with `plutil -lint`, and bootstrap again.

**A job keeps restarting.** `launchctl print gui/$(id -u)/<label>` shows `last exit code`. Read the job's `.err.log`. The most common cause is a configuration the program rejects.

**The sender logs `upload failed ... dial tcp ...`.** The receiver at `sender.host` is not reachable, or there is no receiver. The file is kept and retried with a growing delay (30 seconds up to 15 minutes by default). Uploads also need `sender.host` to be a literal IP routed through a wired interface; on Wi-Fi they are deferred. Stop the sender if you have no receiver.

**macOS asks for removable volume access again after every update.** The binaries are ad hoc signed. Sign them with a stable identity, see [Sign the binaries](#sign-the-binaries).

**The gateway refuses to start.** You set `require: ["archive"]` and the plugin did not load or register. Look for the plugin lines in the gateway log, check `settings_file` is an absolute path, and check the plugin file is under `<dir>/darwin/arm64/` or `<dir>/`.

## Build and test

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

### End-to-end run against a gateway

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

The receiver must answer with one JSON line and exit 0:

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
