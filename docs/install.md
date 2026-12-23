# Install by hand

The [one-command installer](../README.md#quick-start) downloads the release, checks it and matches it to
the gateway version. Use this page to install a release yourself, build from source, or write the
background services by hand. Nothing here needs `sudo`; all paths are under your home directory.

The installer labels its services `com.tanguc.ay-logbook-writer` and `com.tanguc.ay-logbook-sender`.
This page uses `local.ay-logbook-writer` and `local.ay-logbook-sender`. Don't run both on one Mac: two
writers would compete for the same socket and queue.

## Requirements

- macOS on Apple silicon or Intel (Intel builds exist but have not been run). For Linux see
  [architecture.md](architecture.md#linux).
- [ay-gateway](https://github.com/tanguc/ay-gateway), in the version named by the release's
  `compat.txt`.
- To build from source: Go 1.26.10 or newer (the `go` line in `go.mod`) and the Xcode Command Line
  Tools (`xcode-select --install`), because the plugin is built with cgo and needs `clang`.
- Bun 1.x, only for the TypeScript scripts and the OmniRoute adapter tests.
- A receiver that speaks the protocol under [Delivery](architecture.md#delivery) is optional. Without
  one, do not run the senders.

## Get the files

### From a release

Each [release](https://github.com/tanguc/ay-logbook/releases) has
`ay-logbook_<version>_darwin_<arch>.tar.gz` with `archive.dylib`, `archive-write`, `archive-send` and
`archive-usage`, ad-hoc signed and not notarized, plus `checksums.txt` and `compat.txt`. For the latest:

```sh
mkdir -p ~/Downloads/ay-logbook/bin && cd ~/Downloads/ay-logbook
URL=https://github.com/tanguc/ay-logbook/releases/latest/download
ARCH=$(uname -m | sed 's/arm64/aarch64/; s/x86_64/amd64/')
curl -fsSLO "$URL/checksums.txt"
curl -fsSLO "$URL/compat.txt"
FILE=$(awk '{print $2}' checksums.txt | grep "_darwin_$ARCH.tar.gz$")
curl -fsSLO "$URL/$FILE"
grep "$FILE" checksums.txt | shasum -a 256 -c -
grep gateway= compat.txt          # the gateway version it was built for
tar -xzf "$FILE" -C bin
```

### From source

```sh
git clone https://github.com/tanguc/ay-logbook.git
cd ay-logbook
CGO_ENABLED=1 go build -buildmode=c-shared -trimpath -o bin/archive.dylib ./cmd/archive-plugin
go build -trimpath -o bin/archive-write ./cmd/archive-write
go build -trimpath -o bin/archive-send ./cmd/archive-send
go build -trimpath -o bin/archive-usage ./cmd/archive-usage
```

The plugin build also writes `bin/archive.h`; you can ignore it. `bin/` is ignored by git.

## Sign the binaries

Release binaries are already signed ad hoc. This section matters for your own builds, and if your
queue is on an external disk.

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

## Copy the files into place

```sh
PLUGIN_DIR=~/.local/share/ay-gateway/plugins/darwin/$(uname -m | sed 's/x86_64/amd64/')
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

The gateway looks for plugins in `<plugins.dir>/<os>/<arch>/` first and then in `<plugins.dir>/` itself, and loads files ending in `.dylib` on macOS. The default `plugins.dir` is `plugins`, relative to the gateway's working directory, so set it explicitly as shown under [Gateway](configuration.md#gateway). Queue directories must exist beforehand with mode 0700; the programs do not create them.

Then write the settings file and enable the plugin: [configuration.md](configuration.md).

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

## Update

For a release, repeat [From a release](#from-a-release) and [Copy the files into place](#copy-the-files-into-place)
for the version that matches your gateway, then restart the writer and the gateway. For a source build:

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

Use the signing line that matches what you chose at install time. Restart the sender the same way if you run one. The gateway keeps the old library loaded until it restarts, so restart it to pick up the new plugin. Read the release notes for new settings keys before you pull: an old plugin rejects keys it does not know and then stops capturing. Your settings, spool and usage ledger stay where they are.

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
