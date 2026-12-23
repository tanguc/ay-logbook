# Configuration

Two files matter: the gateway's own config, which loads the plugin, and
`~/.config/llm-archive/archive.yaml`, which the plugin, the writer and the sender all read. The
one-command installer writes both when you give it a receiver.

- [Gateway](#gateway)
- [Local-only setup](#local-only-setup)
- [archive.yaml](#archiveyaml)
- [Usage ledger and client labels](#usage-ledger-and-client-labels)

## Gateway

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

## Local-only setup

This is the smallest working setup: everything on the internal disk, the writer running, no external drive and no receiver. [deploy/archive.local.example.yaml](../deploy/archive.local.example.yaml) holds it. From a checkout, fill in your home directory and the internal volume UUID with `sed` (the [README](../README.md#keep-everything-on-this-mac) has the same command without a checkout):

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

## archive.yaml

The plugin, writer and sender all read the same YAML file. [deploy/archive.example.yaml](../deploy/archive.example.yaml) is a complete example with an external primary disk, an internal fallback and a receiver. Unknown keys are rejected, which disables capture at the next gateway start, so only add keys this version knows.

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

On macOS, internal paths must use the real mount point, `/System/Volumes/Data/...`, because the volume check compares the actual mount. Do not place an internal queue under a symlink that points to an external disk. Neither the volume check nor the plugin creates a substitute mount point. Linux rules are in [Linux](architecture.md#linux).

The writer takes `--usage-ledger DIR` and `--client-labels FILE` as flags, not YAML keys, because the gateway plugin loads the same file and rejects keys it does not know.

## Usage ledger and client labels

`--usage-ledger DIR` and `--client-labels FILE` are flags of `archive-write`. The installer's service and the one in [install.md](install.md#run-as-a-service) pass `--usage-ledger`. The line format is under [Usage ledger](architecture.md#usage-ledger), and [Client labels](architecture.md#client-labels) explains the labels file. [deploy/client-labels.example.yaml](../deploy/client-labels.example.yaml) is a template for `~/.config/llm-archive/client-labels.yaml`.
