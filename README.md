# cursor-minitoo

Display live Cursor Agent status and approval alerts with an animated **Clawd** pixel-art mascot on a **Divoom MiniToo** over macOS Bluetooth Classic RFCOMM.

- **Animated Clawd mascot**: Distinct 128x128 RGB888 animations for `MEETING` (violet clock alert), `WORKING` (bouncing), `APPROVE?` (raised arms + `?` + `CHECK CURSOR`), `DONE` (happy hop), `ERROR` (shaking + `!`), and `IDLE` (sleepy eyes + floating `Z`).
- **Apple Calendar meeting alerts** (`minitoo-calendar`): polls macOS EventKit (including subscribed Google Calendar `.ics` feeds) every 15s and pops up `MEETING` 1 minute before a call starts, held on screen until `minitoo ack`.
- **Fail-open Cursor hooks** (`minitoo hook`): forwards hook events over a local Unix socket (`~/.minitoo/sock`) with a 50ms timeout and always exits `0`.
- **Approval mirror alerts** (`minitoo hook --approve`): non-blocking hooks on `beforeShellExecution` and `beforeMCPExecution` that flash `APPROVE?` on the MiniToo when a command or MCP call stays pending past a 500ms delay (avoids flickering on fast allowlisted commands; note Cursor hooks do not distinguish approval prompts from allowlisted commands running longer than 500ms).
- **Multi-agent aggregator daemon** (`minitoo daemon`): tracks concurrent `conversation_id` sessions with priority `MEETING > APPROVE > ERROR > WORKING > DONE > IDLE`, active subagent counts, a configurable `DONE` hold timer (default `60s`), and a 5-minute stale-session TTL.
- **Silent when idle**: stays quiet over Bluetooth with zero reconnect traffic until Cursor sends a hook event (or `minitoo send`).
- **Pure-Go zstd + native RFCOMM**: `klauspost/compress/zstd` (`1 << 17` window) with optional `--zstd-cli` fallback, framed in the Divoom `0x8b` protocol and sent via `minitoo-transport` (Swift `IOBluetooth`).

## Requirements

- macOS with Xcode Command Line Tools (`swiftc`)
- Go 1.25+
- A paired Divoom MiniToo (find its Bluetooth address via `system_profiler SPBluetoothDataType`)

## Build & Install

```bash
make build
make test
make install
```

This compiles `bin/minitoo`, `bin/minitoo-transport`, `bin/minitoo-calendar`, and `bin/minitoo-menubar` and installs them to `~/bin` (override with `INSTALL_DIR=/path/to/bin`).

To launch the macOS menu bar 1-click **Ack** button (left-click to Ack active alerts, right-click for menu):

```bash
minitoo menubar
```

To grant macOS Calendar permission once (for Apple Calendar / subscribed Google Calendar meeting alerts), run:

```bash
minitoo-calendar
```

## Configuration

Create `~/.config/cursor-minitoo/config.json`:

```json
{
  "address": "AA:BB:CC:DD:EE:FF",
  "channel": 1,
  "done_timeout": "60s",
  "stale_ttl": "5m",
  "debounce": "250ms"
}
```

All settings can also be overridden via `MINITOO_*` environment variables (`MINITOO_ADDRESS`, `MINITOO_CHANNEL`, `MINITOO_SOCKET`, `MINITOO_TRANSPORT`, `MINITOO_DONE_TIMEOUT`, `MINITOO_STALE_TTL`, `MINITOO_DEBOUNCE`, `MINITOO_ZSTD_CLI`, `MINITOO_DRY_RUN`) or CLI flags on `minitoo daemon`.

## Cursor Hooks Setup

Safely merge `minitoo` into `~/.cursor/hooks.json` without disturbing existing hooks (such as `rtk hook cursor`):

```bash
# Status display + APPROVE? alert on Shell & MCP approval prompts
minitoo install-hooks --approve

# Status display only (no APPROVE? screen)
minitoo install-hooks
```

To remove only `minitoo` entries later:

```bash
minitoo uninstall-hooks
```

See `docs/hooks.example.json` for an example hook configuration.

## Usage

```bash
# Start / stop the background macOS LaunchAgent daemon (auto-starts at login)
minitoo start
minitoo stop

# Run daemon in foreground (dry-run mode, no Bluetooth hardware required)
minitoo daemon --dry-run

# Inspect current state
minitoo status

# Clear APPROVE, DONE, or ERROR state early
minitoo ack

# Manually test a display mode
minitoo send --workspace Work --detail "DAILY STANDUP" MEETING
minitoo send --workspace cursor-minitoo --agents 2 WORKING
minitoo send --workspace cursor-minitoo --detail "CMD DEPLOY" APPROVE
minitoo send --workspace cursor-minitoo --detail Shell ERROR
minitoo send --workspace cursor-minitoo DONE
minitoo send IDLE
```

Daemon logs are written to `~/.minitoo/daemon.err.log`.

## Attribution

`transport/MiniTooTransport.swift` and the `0x8b` RFCOMM packet framing are adapted from [minitoo-control](https://github.com/ruvnet/minitoo-control) (MIT License, copyright 2026 ruvnet).
