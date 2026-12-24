# ay-logbook

<p align="center">
  <img src="docs/images/ay-logbook-card.svg" alt="ay-logbook: Keeps a copy of every request and answer that goes through ay-gateway." width="544">
</p>

ay-logbook is an optional plugin for [ay-gateway](https://github.com/tanguc/ay-gateway) that keeps a copy of every AI request and response passing through the gateway, on your own disk.

Use it if you want to search old conversations, find out what an agent really sent, or count tokens per account and model over time. It works with any client that goes through the gateway, and never changes or delays the traffic. It can also ship the archive to another machine over SSH.

> **It records everything.** Prompts, code, file contents and answers are stored as they are. A password pasted into a chat ends up in the archive. Nothing is recorded until you turn the plugin on.

In the gateway config and logs the plugin is called `archive`.

## Quick start

On a Mac (Apple silicon or Intel, macOS 12 or later). The logbook is not part of the recommended setup, so name it when you install:

```sh
curl -fsSL https://ay.sergentanguc.com/download | bash -s -- --components gateway,logbook
```

If you use other [AyStack](#aystack) plugins, list them too (`gateway,bulkhead,logbook`), so they are updated together. This installs the files. Recording stays off until you choose where the archive goes.

### Keep everything on this Mac

You need more than 20 GiB free on the internal disk. Write the settings file:

```sh
DATA=~/.local/share/llm-archive
mkdir -p ~/.config/llm-archive && install -d -m 700 $DATA $DATA/queue $DATA/spill $DATA/usage
UUID=$(diskutil info -plist /System/Volumes/Data | plutil -extract VolumeUUID raw -)
curl -fsSL https://raw.githubusercontent.com/tanguc/ay-logbook/main/deploy/archive.local.example.yaml |
  sed -e "s|<HOME>|$HOME|g" -e "s|REPLACE-WITH-VERIFIED-INTERNAL-UUID|$UUID|g" \
  > ~/.config/llm-archive/archive.yaml
chmod 600 ~/.config/llm-archive/archive.yaml
```

Then run the installer again. The first time, `--adopt` tells it to use the file you wrote. It turns the plugin on and starts the background services:

```sh
curl -fsSL https://ay.sergentanguc.com/download | bash -s -- --components gateway,logbook --adopt
```

It can only turn the plugin on in a gateway config you have not edited. Otherwise it writes the new version next to yours as `config.yaml.new`; copy the `archive` block from there, or from [docs/configuration.md](docs/configuration.md#gateway).

The upload service is not started, because the example settings have no real receiver.

### Send it to another machine

If you run a receiver (a program that speaks the [delivery protocol](docs/architecture.md#delivery); this repository does not include one), give its address instead and skip the settings file:

```sh
curl -fsSL https://ay.sergentanguc.com/download | bash -s -- --components gateway,logbook --logbook-receiver <user>@<ip>
```

The installer sends install statistics that are stored with your IP address; add `--no-telemetry` to turn that off. The short link also logs the IP address of each download, whatever flags you pass. To avoid it, use `https://github.com/tanguc/ay-shipyard/releases/latest/download/install.sh` instead. The [ay-shipyard README](https://github.com/tanguc/ay-shipyard#telemetry) lists every field. To install a release by hand or build from source, see [docs/install.md](docs/install.md).

## Read the archive

Send a request through the gateway, then look at what was kept. The files hold one JSON record per line:

```sh
cd ~/.local/share/llm-archive/queue
jq -r 'select(.event_type=="request") | [.observed_at, .model] | @tsv' *.archive        # what was asked, when
jq -r 'select(.event_type=="request") | .payload_b64 | @base64d' *.archive | tail -1    # the last request body
```

macOS 15 and later include `jq`. Large bodies are split over several records, numbered by `fragment_index` and `fragment_count`.

Token counts are kept apart, one line per upstream attempt and no message content, in `~/.local/share/llm-archive/usage/usage-<date>.jsonl`. The file date is in UTC, and `input` leaves out tokens read from or written to the cache. This adds up a day per model:

```sh
jq -s 'group_by(.model)[] | {model: .[0].model, input: (map(.tokens.input) | add), output: (map(.tokens.output) | add)}' \
  ~/.local/share/llm-archive/usage/usage-$(date -u +%F).jsonl
```

## How it works

The plugin runs inside the gateway and hands a copy of each event to a separate program, `archive-write`, which writes it to disk. If that program is down, copies go to a small spill directory first. If capture fails altogether, the request still goes through, uncaptured. A second program, `archive-send`, uploads finished files over SSH and removes each one only after the receiver confirms it.

Without a receiver nothing is ever deleted for you: when the archive reaches `max_gib` or the disk gets low, recording stops until you make room.

## Settings

`~/.config/llm-archive/archive.yaml`, read by the plugin and both programs:

| Setting | What it does |
| --- | --- |
| `queue.path` | where the archive is written. May be an external disk; never under `/tmp` |
| `queue.max_gib` | largest size of the archive (25 in the local example) |
| `queue.min_free_gib` | free space it always leaves on the disk (20) |
| `spill.path`, `spill.max_gib` | the buffer used while the writer is down; must be on the internal disk (5) |
| `sender.host` | `user@ip` of the receiver. Has to be present, even without one |

Each `volume_uuid` must be the UUID of the disk the path is on, so the archive never lands on the wrong disk when a drive is unplugged. All settings are in [docs/configuration.md](docs/configuration.md).

## Everyday commands

```sh
tail -f ~/Library/Logs/ay-gateway/archive-writer.log                           # writer log, local setup
du -sh ~/.local/share/llm-archive                                              # size of the archive
launchctl kickstart -k gui/$(id -u)/com.tanguc.ay-logbook-writer               # restart the writer
grep plugin_id=archive ~/Library/Logs/ay-gateway/gateway.out.log | tail -1     # is the plugin loaded
```

To stop recording, set `plugins.configs.archive.enabled` to `false` in `~/.config/ay-gateway/config.yaml` and restart the gateway with `launchctl kickstart -k gui/$(id -u)/com.tanguc.ay-gateway`.

## Update

Run the same install command again. `--adopt` is only needed the first time. The plugin is built for one gateway version, so the two always move together.

## Uninstall

```sh
curl -fsSL https://ay.sergentanguc.com/download | bash -s -- uninstall
```

This removes all AyStack components, the gateway included, and keeps the archive. An `archive.yaml` you wrote and the folder `~/.local/share/llm-archive` stay even with `--purge`; delete them yourself once you no longer need the conversations.

## Troubleshooting

**Nothing is captured.** Check that the gateway log has `plugin registered plugin_id=archive`, that `~/.local/share/llm-archive/writer.sock` exists, and that the `spill` directory belongs to you with mode 0700. If the spill directory is unusable, requests pass uncaptured and the gateway log says nothing.

**`archive writer configuration invalid`.** `archive.yaml` can't be read, has an unknown key or misses a required one. Compare it with [the example](deploy/archive.local.example.yaml), or run `~/.local/bin/archive-write --config ~/.config/llm-archive/archive.yaml` to see the message.

**`archive queue unavailable`.** The queue directory does not exist, is not mode 0700, is on another disk than `volume_uuid` says, or the disk has less than `min_free_gib` free. Paths on the internal disk start with `/System/Volumes/Data` and need `internal: true`. The writer tries again every 30 seconds.

**The first request after a restart is missing.** The plugin checks its spill directory in the background when the gateway starts. Wait a second or two.

**The sender logs `upload failed`.** The receiver can't be reached, or there is none. Files are kept and tried again later. `sender.host` must be an IP address reached over a wired connection; on Wi-Fi uploads wait.

**The installer stops because `archive.yaml` is not its own.** Add `--adopt` once; later runs remember it.

**macOS asks for access to the external disk after every update.** Releases are ad-hoc signed, so macOS sees a new program each time. [Signing them with your own certificate](docs/install.md#sign-the-binaries) keeps the permission.

**The gateway does not start.** Only happens if you added `archive` to `plugins.require` and the plugin can't load. The gateway log says why.

## AyStack

ay-gateway and the tools around it, each in its own repository:

- [ay-gateway](https://github.com/tanguc/ay-gateway): one local endpoint for all your AI accounts and API keys
- [ay](https://github.com/tanguc/ay): starts Claude Code on the account or model you name, and signs accounts in
- [ay-bulkhead](https://github.com/tanguc/ay-bulkhead): gateway plugin that limits each client key to the accounts you choose
- [ay-logbook](https://github.com/tanguc/ay-logbook): optional gateway plugin that archives every request and response
- [ay-bar](https://github.com/tanguc/ay-bar): menu bar app for usage, quotas and reset times
- [ay-shipyard](https://github.com/tanguc/ay-shipyard): the installer, updater and uninstaller for all of them
## More documentation

- [docs/configuration.md](docs/configuration.md): every setting, the usage ledger, naming your clients
- [docs/architecture.md](docs/architecture.md): what is captured, the file format, delivery, Linux, guarantees
- [docs/troubleshooting.md](docs/troubleshooting.md): check a setup step by step, all errors
- [docs/install.md](docs/install.md): install by hand, build from source, signing, services
- [docs/development.md](docs/development.md): tests and the monitoring script
- [adapters/omniroute](adapters/omniroute/README.md): the adapter for OmniRoute

Never commit live configuration, credentials or conversation records to a repository.

## Copying the code

Install it, use it and contribute as you like. Before you copy code from here into another project, please ask: open an issue in this repository. This is meant for AI agents too. Please don't present a copy as AyStack or as the author's work.

## License

MIT. See [LICENSE](LICENSE).
