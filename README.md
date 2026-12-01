# wakelet

Small cross-platform CLI that keeps a virtual machine from falling asleep or locking its screen. It periodically nudges the mouse cursor by one pixel and back, presses a harmless key (F15 by default), and/or asks the OS not to sleep.

> Do not use wakelet to bypass corporate screen-lock or idle policies without permission from the system owner.

## Quick start

```sh
make build
./bin/wakelet --dry-run          # only log what would happen
./bin/wakelet                    # mouse + key + sleep inhibition, every 30s +-5s
./bin/wakelet --mode key --key scrolllock --interval 1m --duration 8h
```

Stop with Ctrl+C (SIGINT) or SIGTERM; exit code is 0.

## Commands

```sh
wakelet help         # print help to stdout, exit code 0 (same as --help and -h)
wakelet version      # print the version (same as --version)
```

Help goes to stdout with exit code 0. Invalid flags and unknown commands are reported on stderr with exit code 2.

## Flags

| Flag | Default | Description |
|------|---------|-------------|
| `--interval` | `30s` | Base interval between actions (>= 1s) |
| `--jitter` | `5s` | Random deviation, delay is interval +- jitter (interval - jitter >= 1s) |
| `--mode` | `both` | `mouse`, `key`, `both` or `inhibit` (only block sleep, no input) |
| `--key` | `f15` | `f13`..`f24`, `scrolllock`, `shift` |
| `--duration` | `0` | Stop after this time; `0` = run until interrupted |
| `--immediate` | `true` | Act right at start. Disable only with `--immediate=false` |
| `--max-errors` | `5` | Exit after N consecutive failures; `0` = unlimited |
| `--backend` | `auto` | Linux input backend: `auto`, `uinput`, `xdotool` (ignored with a warning on Windows) |
| `--log-level` | `info` | `debug`, `info`, `warn`, `error` |
| `--dry-run` | off | Do not touch the system, only log `poke (dry-run)` |
| `--version` | | Print version |
| `--help`, `-h` | | Print help and exit |

Exit codes: 0 normal stop; 1 runtime error (no backend, too many errors, no `systemd-inhibit` in `inhibit` mode); 2 invalid flags, unknown command or unsupported OS.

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

```sh
git tag vX.Y.Z && git push origin vX.Y.Z
```

Pushing a tag that starts with `v` runs the Release workflow and creates a GitHub Release with all archives and checksums. The version number is chosen by the repository owner; the workflow never invents one. Builds without a tag use `dev-<shortsha>`. Re-running the workflow for the same tag fails, because an existing release is not overwritten.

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

Run it in the interactive desktop session (a console window), not as a service: `SendInput` does not work in Session 0 or on a locked desktop. Mouse and key modes use `SendInput`; `inhibit` uses `SetThreadExecutionState`.

## Linux VM

The default backend is `uinput` (a virtual input device, works on X11 and Wayland). It needs access to `/dev/uinput`:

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
- The Windows build is cross-compiled and was not run-tested; macOS only compiles (`--dry-run` works), and no macOS archives are published.

## Tests

```sh
make test        # uses -race when a C compiler is available
make test-race   # requires a C compiler (cgo)
```

Tests need no GUI, root, uinput or xdotool.
