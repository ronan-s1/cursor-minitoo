# cursor-minitoo

Display live Cursor Agent status, model-specific pixel-art mascots, approval alerts, and Google/Apple Calendar meeting alerts on a **Divoom MiniToo** over macOS Bluetooth Classic RFCOMM.

- **Model-specific pixel-art mascots**: Distinct 128x128 RGB888 animations for the active Cursor model — **Claude** (Clawd), **Gemini**, **Grok**, **GPT**, **Muse**, **Kimi**, **GLM**, and **Cursor/Composer** — across `MEETING` (violet clock alert), `WORKING` (bouncing), `APPROVE?` (raised arms + `?` + `CHECK CURSOR`), `DONE` (happy hop), `ERROR` (shaking + `!`), and `IDLE` (sleepy Clawd + floating `Z`).
- **Google Calendar & Apple Calendar meeting alerts** (`minitoo-calendar` + `minitoo-menubar`): polls macOS EventKit (including synced Google Calendar accounts and subscribed `.ics` feeds) every 15s and triggers `MEETING` 1 minute before a call starts — lighting up both the MiniToo display and a floating macOS desktop HUD until acknowledged.
- **Fail-open Cursor hooks** (`minitoo hook`): forwards hook events over a local Unix socket (`~/.minitoo/sock`) with a 50ms timeout and always exits `0`.
- **Approval mirror alerts** (`minitoo hook --approve`): non-blocking hooks on `beforeShellExecution` and `beforeMCPExecution` that flash `APPROVE?` on the MiniToo when a command or MCP call stays pending past a 500ms delay (avoids flickering on fast allowlisted commands; note Cursor hooks do not distinguish approval prompts from allowlisted commands running longer than 500ms).
- **Multi-agent aggregator daemon** (`minitoo daemon`): tracks concurrent `conversation_id` sessions with priority `MEETING > APPROVE > ERROR > WORKING > DONE > IDLE`, active subagent counts, a configurable `DONE` hold timer (default `60s`), and a 5-minute stale-session TTL.
- **macOS menu bar & floating Meeting HUD** (`minitoo-menubar`): auto-started alongside the daemon by `minitoo start` (single-instance locked; quitting from the menu bar leaves the daemon running). Left-click the menu bar icon to Ack active alerts, or right-click for status and actions.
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

## Google Calendar / Apple Calendar Alerts

`minitoo-calendar` reads upcoming events from macOS **Calendar** via EventKit, so any Google Calendar account added in **System Settings → Internet Accounts** (or subscribed via a secret `.ics` URL in Apple Calendar) works automatically.

Grant macOS Calendar permission once:

```bash
minitoo-calendar
```

**What comes up when a meeting is about to start** (default 1 minute before start, configurable via `calendar_lead`):

- **On the Divoom MiniToo**: A violet `MEETING` screen showing `CALENDAR` + the start time (e.g. `3:00PM`), animated Clawd with a clock alert, the meeting title, and the calendar name (or `JOIN CALL`).
- **On macOS (Floating HUD)**: A compact, non-activating violet popup card (visible across all Spaces and fullscreen apps) styled like the MiniToo screen with animated Clawd, the start time, meeting title, calendar name, and a 1-click **ACK** button.
- **In the macOS Menu Bar**: The status item switches to a calendar alert badge (`Ack`); left-click to acknowledge or right-click for the menu.
- **Queueing & Dismissal**: Alerts stay on screen until you click **ACK** (on the HUD or menu bar) or run `minitoo ack`. Overlapping or back-to-back meetings queue in order and advance on each Ack.

## Configuration

Create `~/.config/cursor-minitoo/config.json`:

```json
{
  "address": "AA:BB:CC:DD:EE:FF",
  "channel": 1,
  "done_timeout": "60s",
  "stale_ttl": "5m",
  "debounce": "250ms",
  "calendar_enabled": true,
  "calendar_lead": "1m",
  "calendar_poll": "15s"
}
```

All settings can also be overridden via `MINITOO_*` environment variables (`MINITOO_ADDRESS`, `MINITOO_CHANNEL`, `MINITOO_SOCKET`, `MINITOO_TRANSPORT`, `MINITOO_DONE_TIMEOUT`, `MINITOO_STALE_TTL`, `MINITOO_DEBOUNCE`, `MINITOO_ZSTD_CLI`, `MINITOO_DRY_RUN`) or CLI flags on `minitoo daemon` (including `--no-calendar` and `--calendar-lead`).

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
# Start / stop both background macOS LaunchAgents (daemon + menu bar, auto-start at login)
minitoo start
minitoo stop

# Launch the menu bar app standalone (optional; already started by `minitoo start`)
minitoo menubar

# Run daemon in foreground (dry-run mode, no Bluetooth hardware required)
minitoo daemon --dry-run

# Inspect current state
minitoo status

# Clear MEETING, APPROVE, DONE, or ERROR state early
minitoo ack

# Manually test a display mode (optionally with a model mascot: claude, gemini, grok, gpt, muse, kimi, glm, cursor)
minitoo send --workspace Work --detail "DAILY STANDUP" MEETING
minitoo send --model gemini --workspace cursor-minitoo --agents 2 WORKING
minitoo send --model claude --workspace cursor-minitoo --detail "CMD DEPLOY" APPROVE
minitoo send --model gpt --workspace cursor-minitoo --detail Shell ERROR
minitoo send --model grok --workspace cursor-minitoo DONE
minitoo send IDLE
```

Daemon and menu bar logs are written to `~/.minitoo/daemon.err.log` and `~/.minitoo/menubar.err.log`.

## Attribution

`transport/MiniTooTransport.swift` and the `0x8b` RFCOMM packet framing are adapted from [minitoo-control](https://github.com/ruvnet/minitoo-control) (MIT License, copyright 2026 ruvnet).
