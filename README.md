# wakelet

Small cross-platform CLI with two independent functions, both off by default:

- `--awake` keeps a virtual machine from falling asleep or locking its screen. It periodically nudges the mouse cursor by one pixel and back, presses a harmless key (F15 by default), and/or asks the OS not to sleep.
- `--watch-slack` watches your Slack presence status and sends you a Telegram message when it becomes `away`, and another one when it is `active` again.

> Do not use wakelet to bypass corporate screen-lock or idle policies without permission from the system owner.

## Quick start

```sh
make build
./bin/wakelet --awake --dry-run  # only log what would happen
./bin/wakelet --awake            # mouse + key + sleep inhibition, every 30s +-5s
./bin/wakelet --awake --mode key --key scrolllock --interval 1m --duration 8h
```

Stop with Ctrl+C (SIGINT) or SIGTERM; exit code is 0.

Migration note: earlier versions started keep-awake when run without flags. Now no mode is enabled by default: plain `wakelet` prints an error and exits with code 2. Use `wakelet --awake` instead.

## Modes

```sh
wakelet --awake                 # keep the machine awake
wakelet --watch-slack           # watch Slack presence, report to Telegram
wakelet --awake --watch-slack   # both, in one process
```

At least one mode is required. `help`, `version`, `--help` and `--version` work without a mode. Flags of a mode cannot be used without that mode (for example `--mode` without `--awake`, or `--env-file` without `--watch-slack`): this is an error with exit code 2. Both modes stop together: when one of them stops, the whole process stops.

## Commands

```sh
wakelet help         # print help to stdout, exit code 0 (same as --help and -h)
wakelet version      # print the version (same as --version)
```

Help goes to stdout with exit code 0. Invalid flags, unknown commands and a missing mode are reported on stderr with exit code 2.

## Flags

| Flag | Default | Description |
|------|---------|-------------|
| `--awake` | off | Enable keep-awake mode |
| `--watch-slack` | off | Enable Slack presence monitoring |
| `--interval` | `30s` | Base interval between actions (>= 1s) |
| `--jitter` | `5s` | Random deviation, delay is interval +- jitter (interval - jitter >= 1s) |
| `--mode` | `both` | `mouse`, `key`, `both` or `inhibit` (only block sleep, no input) |
| `--key` | `f15` | `f13`..`f24`, `scrolllock`, `shift` |
| `--duration` | `0` | Stop after this time; `0` = run until interrupted |
| `--immediate` | `true` | Act right at start. Disable only with `--immediate=false` |
| `--max-errors` | `5` | Exit after N consecutive failures; `0` = unlimited |
| `--backend` | `auto` | Linux input backend: `auto`, `uinput`, `xdotool` (ignored with a warning on Windows) |
| `--slack-interval` | `60s` | Time between Slack checks (>= 10s); needs `--watch-slack` |
| `--slack-timeout` | `10s` | Timeout of one Slack check (>= 1s, less than `--slack-interval`); needs `--watch-slack` |
| `--slack-failures` | `3` | Consecutive `away` readings before notifying (>= 1); needs `--watch-slack` |
| `--env-file` | `./.env` | Settings file, read only with `--watch-slack` (see Configuration) |
| `--log-level` | `info` | `debug`, `info`, `warn`, `error` |
| `--dry-run` | off | Do not touch the system, only log `poke (dry-run)`. With `--watch-slack`, Slack is still queried (read-only) and Telegram messages are only logged |
| `--version` | | Print version |
| `--help`, `-h` | | Print help and exit |

The keep-awake flags (`--interval`, `--jitter`, `--mode`, `--key`, `--immediate`, `--max-errors`, `--backend`) need `--awake`; `--slack-interval`, `--slack-timeout`, `--slack-failures` and `--env-file` need `--watch-slack`. `--duration` applies to every enabled mode.

Exit codes: 0 normal stop; 1 runtime error (no backend, too many errors, no `systemd-inhibit` in `inhibit` mode, or a permanent Slack error before the first successful Slack response); 2 invalid usage: no mode selected, invalid flags or flag combinations, unknown command, unsupported OS, a missing Slack/Telegram token or Slack user id, or a broken env file.

## Slack presence monitoring

`wakelet --watch-slack` checks the presence status of one Slack user (`users.getPresence`) every `--slack-interval`. This is the presence status, not the availability of slack.com.

- When `--slack-failures` consecutive readings (default 3) say `away`, you get one Telegram message. There are no reminders.
- When the status is `active` in 2 consecutive readings, you get a second message with the time spent away.
- A failed check (network error, rate limit, server error) is not counted as `away`; it is only logged.
- Presence from a mobile device also counts as `active`. A manually set `away` status also triggers a notification.
- Slack switches you to `away` when your client is inactive (about 10 minutes; an assumption, it may differ). Running `--awake` on the machine with the Slack client helps to keep it `active`.
- A permanent Slack configuration error (wrong or revoked token, missing scope, unknown user id) before the first successful Slack response stops the whole process with code 1, including `--awake`. After at least one successful response such an error is not fatal: you get one Telegram message `Cannot check Slack presence: <code>` per error period.

### Slack token and user id

1. Create a Slack app in your workspace, add the `users:read` scope and install the app.
2. Use the user token (`xoxp-...`) or the bot token (`xoxb-...`) as `WAKELET_SLACK_TOKEN`. Slack's interface and permissions depend on the workspace, and an administrator's approval may be needed (assumptions, check Slack's documentation).
3. `WAKELET_SLACK_USER_ID` is always required: open the profile of the watched user and choose "Copy member ID". Without it a bot token would return the presence of the bot itself.

### Telegram

Create a bot with BotFather (search for BotFather, without the at sign), copy its token to `WAKELET_TELEGRAM_TOKEN`, send any message to the bot and find your chat id in the response of `https://api.telegram.org/bot<token>/getUpdates` (`message.chat.id`); put it in `WAKELET_TELEGRAM_CHAT_ID`. Telegram settings are not needed with `--dry-run`.

### Passing the token safely

```sh
read -rs WAKELET_SLACK_TOKEN; export WAKELET_SLACK_TOKEN
read -rs WAKELET_TELEGRAM_TOKEN; export WAKELET_TELEGRAM_TOKEN
export WAKELET_SLACK_USER_ID=<your-slack-user-id> WAKELET_TELEGRAM_CHAT_ID=<your-chat-id>
wakelet --watch-slack
```

Tokens in environment variables are visible to processes of the same user. Secrets are never printed to logs or error messages.

## Configuration (.env)

Instead of environment variables you can use a file:

```sh
cp .env.example .env
chmod 600 .env
```

```
WAKELET_SLACK_TOKEN=<your-slack-token>
WAKELET_SLACK_USER_ID=<your-slack-user-id>
WAKELET_TELEGRAM_TOKEN=<your-bot-token>
WAKELET_TELEGRAM_CHAT_ID=<your-chat-id>
```

- Only these four keys are used, other keys are ignored. A non-empty environment variable wins over the file.
- The file is read only with `--watch-slack`. By default it is `./.env` in the current directory (when running as a service, pass `--env-file PATH`). A missing default file is fine; a missing `--env-file` file or a broken file is an error (exit code 2). `--env-file` without `--watch-slack` is an error too.
- Format: `KEY=value` lines, optional `export `, `#` comments (inline ones need a space before `#`), empty lines, single quotes (literal) and double quotes (with `\"`, `\\`, `\n`, `\r`, `\t`). `$` and `\` are literal outside of double quotes, there is no interpolation and no multi-line values. The file may be up to 64 KiB. For duplicate keys the last one wins.
- Do not commit `.env`: it is listed in `.gitignore`. On Unix wakelet warns when the file is readable by group or others.

## Download

Prebuilt archives are published on the [Releases](https://github.com/darmoise/wakelet/releases) page:

- `wakelet-<version>-<os>-<arch>.tar.gz` for Linux
- `wakelet-<version>-<os>-<arch>.zip` for Windows
- `SHA256SUMS` and a separate `*.sha256` file for each archive (both are published on purpose)

Platforms: linux amd64/arm64 and windows amd64/arm64. macOS archives are not published (the macOS build is only a stub that supports `--dry-run`).

Verify a download:

```sh
sha256sum -c SHA256SUMS --ignore-missing
```

```powershell
Get-FileHash .\wakelet-<version>-windows-amd64.zip -Algorithm SHA256
```

CI builds are also available as workflow artifacts: open Actions, pick a CI run, and download from Artifacts. Artifacts are kept for 14 days and require a GitHub login. Their version is `dev-<shortsha>`. GitHub wraps each artifact in a zip file, so you get a zip containing the `.tar.gz` or `.zip` archive.

## Releasing

The version number is chosen and entered by the repository owner; the workflow never invents one. Either way, the Release workflow builds all archives and creates a GitHub Release with checksums.

### Via GitHub (recommended)

Open Actions, pick the Release workflow, click Run workflow, keep the default branch selected, enter the version (for example `v1.2.3`) and run it. The workflow creates the tag on the current head of the default branch and publishes the release in one step.

### Via tag

```sh
git tag vX.Y.Z && git push origin vX.Y.Z
```

Pushing a tag that starts with `v` runs the same workflow.

### Rules and notes

- Format: the `v` prefix, three numbers (`vX.Y.Z`, no leading zeros) and an optional suffix such as `-rc.1`. A suffix starting with `-` creates a pre-release. `v1`, `v1.2` and `+metadata` are rejected, for both ways of releasing.
- A manual run is accepted only from the default branch (not from other branches or tags).
- If the tag already exists, the run fails with an error; nothing is overwritten. Re-running the workflow for the same tag fails too, because an existing release is not overwritten.
- After publishing you can edit the release notes in GitHub.
- Builds without a tag use `dev-<shortsha>`.
- The workflow requests `contents: write` itself, only in the release job. If rulesets or tag protection forbid creating `v*` tags, allow GitHub Actions to create them; otherwise publishing fails with 403 or 422.
- If your organization policy restricts the GITHUB_TOKEN, ask an administrator to allow it.

## Build

```sh
make build           # bin/wakelet
make build-windows   # dist/wakelet-windows-amd64.exe
make build-linux     # dist/wakelet-linux-amd64
make vet
```

Without make:

```sh
CGO_ENABLED=0 go build -o bin/wakelet ./cmd/wakelet
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -o dist/wakelet-windows-amd64.exe ./cmd/wakelet
```

Build a release-style archive (output in `dist/`):

```sh
scripts/package.sh <version> linux amd64
```

Only the standard library is used; no cgo. Version: `-ldflags "-X main.version=..."` (`make VERSION=...`).

## Windows VM

Start it with `--awake`. Run it in the interactive desktop session (a console window), not as a service: `SendInput` does not work in Session 0 or on a locked desktop. Mouse and key modes use `SendInput`; `inhibit` uses `SetThreadExecutionState`.

## Linux VM

Start it with `--awake`. The default backend is `uinput` (a virtual input device, works on X11 and Wayland). It needs access to `/dev/uinput`:

```sh
sudo modprobe uinput
# /etc/udev/rules.d/99-uinput.rules
KERNEL=="uinput", GROUP="input", MODE="0660"
sudo usermod -aG input "$USER"      # then log in again
```

Fallback: `xdotool` (X11 only, needs `DISPLAY`; it does not work under Wayland). Sleep inhibition uses `systemd-inhibit`; in `both` mode its absence is only a warning.

## Limitations

- An RDP session that is minimized or disconnected may not receive input.
- Sleep inhibition does not reset the idle timer in every hypervisor; use `mouse`/`key` mode too.
- The `shift` key may trigger Sticky Keys on Windows; prefer `f15`.
- Slack monitoring checks your presence status, not the availability of Slack. It needs a Slack token and a Telegram bot.
- With token rotation enabled the Slack token expires (`token_expired`), which is a permanent error: fatal before the first successful response, one notification after it. Prefer not to enable token rotation.
- When checks fail (network, rate limit), there are no notifications about being "blind", only log messages.
- After the machine was suspended the reported away time is approximate.
- The Windows build is cross-compiled and was not run-tested; macOS only compiles (`--dry-run` works), and no macOS archives are published.

## Tests

```sh
make test        # uses -race when a C compiler is available
make test-race   # requires a C compiler (cgo)
```

Tests need no GUI, root, uinput or xdotool. The Slack and Telegram tests use local fake servers and never access the network.
