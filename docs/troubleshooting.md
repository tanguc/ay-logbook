# Check it and fix it

Paths are those of the local-only setup. The labels are `com.tanguc.ay-logbook-writer` and `-sender` after a one-command install, `local.ay-logbook-writer` and `-sender` if you followed [install.md](install.md). The installer's services write what they print outside their own log to `~/Library/Logs/ay-logbook/`.

## Check a setup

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

## Errors

**The writer does not start, or exits at once.** `archive writer configuration invalid` in `archive-writer.err.log` means the file is unreadable, has an unknown key, fails validation or has no `writer_socket`. Compare it with [the example](../deploy/archive.local.example.yaml). Run the writer by hand to see the message: `archive-write --config ~/.config/llm-archive/archive.yaml`.

**`queue open failed ... archive queue unavailable` in the writer log.** The queue directory is not a private (0700), existing directory you own, its `volume_uuid` is not the one of the disk it is on, `internal` does not match the disk (a system-disk directory needs `internal: true`, an external one must not have it), the path does not start with `/System/Volumes/Data` for internal paths, or the disk has less than `min_free_gib` free. The writer retries every 30 seconds. Print the UUID of a volume with `diskutil info -plist /System/Volumes/Data | plutil -extract VolumeUUID raw -` (use the mount point of your external disk instead for that one).

**The gateway works but nothing is captured.** Check, in this order: the gateway log has `plugin registered plugin_id=archive`; the writer runs and `writer.sock` exists (the socket path may be at most 100 bytes); the `spill` directory exists with mode 0700, belongs to you and is on the internal volume named by its `volume_uuid`. If the spill directory is unusable the plugin lets every request through uncaptured and says nothing in the gateway log; the writer log shows no traffic.

**The usage ledger has lines but the archive has no request or response events.** Requests that arrive within the first moments after the gateway starts are not captured, because the plugin first checks the spill directory in the background. Wait a second or two after a restart before the first request.

**`launchctl bootstrap` fails with `Input/output error`.** The label is already loaded, or the plist is not valid or not owned by you. Run `launchctl bootout gui/$(id -u)/<label>`, check with `plutil -lint`, and bootstrap again.

**A job keeps restarting.** `launchctl print gui/$(id -u)/<label>` shows `last exit code`. Read the job's `.err.log`. The most common cause is a configuration the program rejects.

**The sender logs `upload failed ... dial tcp ...`.** The receiver at `sender.host` is not reachable, or there is no receiver. The file is kept and retried with a growing delay (30 seconds up to 15 minutes by default). Uploads also need `sender.host` to be a literal IP routed through a wired interface; on Wi-Fi they are deferred. Stop the sender if you have no receiver.

**macOS asks for removable volume access again after every update.** The binaries are ad hoc signed. Sign them with a stable identity, see [Sign the binaries](install.md#sign-the-binaries).

**The gateway refuses to start.** You set `require: ["archive"]` and the plugin did not load or register. Look for the plugin lines in the gateway log, check `settings_file` is an absolute path, and check the plugin file is under `<dir>/darwin/arm64/` or `<dir>/`.
