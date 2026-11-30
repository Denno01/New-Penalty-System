# NPS – New Penalty System

Automated race control for Assetto Corsa league servers: track limits, pit lane
speeding, drive-throughs, stop-and-gos and steward tools, built to never take a
race down with it.

> **Status:** Phase 1 – server referee core and in-game UI (race control
> banner, driver panel, timing tower, steward panel).

## How it works

```
acServer  ──UDP events──▶  NPS (separate process)  ──▶ chained plugin (optional, e.g. sTracker)
          ◀──commands────                          ◀──
```

* **Runs as its own process.** If NPS ever crashes, acServer and the race keep
  going. Restart NPS and it carries on.
* **A bug can't kill it.** Every packet is handled inside a recovery guard: an
  error is logged and NPS moves on to the next packet.
* **Remembers everything.** Strikes and penalties are saved to disk after every
  change (atomic writes). If NPS restarts mid-session, it restores its state.
* **Server-side authority.** Decisions are made on the server, never in a
  client app that drivers could switch off.
* **One file, no dependencies.** A single executable for Linux or Windows.

## Phase 1 features

**Track limits**
* Uses acServer's own per-lap cut detection (client-side detection via the CSP
  app is planned).
* Configurable strikes per event, e.g. 3 strikes = 5s.
* The counter **resets only when the penalty is given**.
* Private warnings: `strike 1/3`, then a **black & white flag** on the last
  strike before the penalty.
* Only in the session types you choose (default: race only).

**Pit lane**
* Pit lane status comes **from the game itself**: a small CSP script on every
  driver's PC reports when CSP says the car is in the pit lane (see
  [CSP script setup](#csp-script-setup)). No per-track setup needed.
* The server double-checks every report against the car's real position and
  speed: teleports ("return to pits"), impossibly fast or short pit passes,
  and messages with the wrong token can't serve a penalty.
* Speed limit with a tolerance and a grace time (no penalty for a 0.1s spike).
* **Per-track speed limit:** turn it off for historic events, or change the
  value, in the config (`tracks`) or in-game with `!nps limit off`.
* Speeding penalty is configurable (drive-through, time, warning…).
* Fallback: `"source": "zone"` uses a pit lane area recorded in-game instead
  (see [Recording a pit lane](#recording-a-pit-lane-zone-mode-only)).

**Drive-through and stop-and-go**
* Served automatically in the pit lane:
  * drive-through: drive through without stopping;
  * stop-and-go: stop for at least the required seconds.
* Must be served within N laps (default 3). If not: +30s, DSQ, or kick
  (configurable).
* "Return to pits" teleports can't be used to serve a penalty.
* F1 style: if fewer than N laps remain in a lap race, a drive-through
  becomes +20s and a stop-and-go becomes its length +20s.
* Anything still pending when the race ends becomes a time penalty.

**Race control**
* Every decision is announced to everyone in the race control banner.
* Multiclass: classes and their colours are set in the config and shown in
  the banner and the timing tower.
* Drivers get a short rules summary when they join.

## In-game UI

Drawn by the NPS CSP script, in the league palette (carbon black and greys,
red for penalties, green for served/OK). Drivers install nothing.

* **Race control banner** (top centre): penalties, served penalties,
  revoked decisions and announcements slide in for a few seconds.
* **Personal messages** (below the banner): track limit strikes, the black &
  white flag before the last strike, serving instructions.
* **Driver panel** (bottom left, only when needed): strike pips, pending
  drive-through / stop-and-go with laps left to serve, time penalties, DSQ,
  and the pit limit with your speed while in the pit lane (red if over).
* **Timing tower** (top left): position, class colour bar and position in
  class, gap to the class leader (best laps outside races), `PIT`, and
  penalty badges like `+5s DT`.
* Drivers can switch each part on or off, change the size and the number of
  tower rows in **NPS settings** in CSP's online extras menu.

### Steward panel

Stewards get an extra **NPS race control** window in the online extras menu.
It only appears for Steam GUIDs listed under `admins`, and the server
re-checks every button, so the panel itself grants nothing.

* **Drivers:** strikes, pending penalties, time, pit status and whether the
  driver's NPS script is running. Select a driver, type a reason and give a
  warning, +5s, +10s, drive-through or stop & go, or adjust strikes.
* **Decisions:** every decision this session with its status; revoke any of
  them.
* **Track:** pit speed limit on/off/value for this track; pit detection
  test messages.
* Every action asks for confirmation first.

**Results**
* At the end of each session NPS writes
  `nps-data/results/<date>_<track>_<session>.json` with every decision, total
  time penalties per driver and any disqualifications.

## Steward commands (in-game chat)

Only drivers whose Steam GUID is listed under `admins` can use them.

| Command | What it does |
|---|---|
| `!nps pen <car> <penalty> [reason]` | Give a penalty. `<car>` is the car slot number or part of the driver's name. `<penalty>` is `warn`, `5s` (any number of seconds), `dt` or `sg10` (stop-and-go of 10s). |
| `!nps revoke <id>` | Cancel penalty `#id`. |
| `!nps strikes <car> <n>` | Set a driver's track limit strikes (e.g. after a wrong strike). |
| `!nps list` | Show the last six decisions. |
| `!nps limit` | Show the pit speed limit for this track. |
| `!nps limit off` / `on` / `60` | Turn the pit speed limit off or on for this track, or set it to 60 km/h. Saved for future events. |
| `!nps pit test` | Toggle `PIT IN` / `PIT OUT` messages to yourself (handy to check pit detection). |
| `!nps pit start` | Zone mode: start recording the pit lane (at the pit entry line). |
| `!nps pit stop [left] [right]` | Finish recording at the pit exit line. Optional widths in metres on each side of the path you drove (default 6/6). |
| `!nps pit cancel` | Throw away a recording. |

### Recording a pit lane (zone mode only)

Only needed with `"source": "zone"`, e.g. if a mod track's pit lane is not
detected correctly by the game.


1. Join the server with an admin GUID.
2. Stop just before the pit entry line and type `!nps pit start`.
3. Drive slowly down the **middle of the fast lane** to the pit exit line.
4. Type `!nps pit stop 6 12` (6 m on one side, 12 m on the garage side; if
   the garages are not covered, swap the numbers).
5. Type `!nps pit test` and drive through the pits and along the main
   straight to check that `PIT IN` / `PIT OUT` appear only where they should.

The pit lane is saved to `nps-data/tracks.json` and used from then on.

## CSP script setup

The script lives in this repo: `client/nps_online.lua`. CSP downloads it from
GitHub when a driver joins, so drivers install nothing.

Add this to the server's **CSP extra options** (in Server Manager's CSP
extra options field, or attached to the welcome message):

```ini
[SCRIPT_NPS]
SCRIPT = 'https://raw.githubusercontent.com/Denno01/New-Penalty-System/main/client/nps_online.lua'
REQUIRED = 1
token = 'CHANGE-ME-to-a-random-word'   ; same as client.token in nps.json

[CHAT]
MESSAGES_FILTER = '@nps *'              ; hide NPS script messages from drivers
```

* `REQUIRED = 1` makes CSP refuse to join if the script can't load.
* The script also hides the server's `#nps …` UI messages and its own
  `@nps …` lines from the chat by itself; the filter above is a second layer.
* NPS warns any driver whose script doesn't report within 60 s
  (`client.missing_after_seconds`), and can kick them (`client.kick_if_missing`).
* Use a random token and keep it to the admins. It stops drivers typing fake
  pit messages in chat; the server's position and speed checks are the second
  line of defence.

**Pit limiter.** By default AC forces the pit limiter on in the pit lane, so
cars can't speed at all. That is fine, and NPS still checks. Two cases need
CSP options:

* **Historic events (no limit):** turn the forced limiter off and the NPS
  limit off for that track:
  ```ini
  [PITS_SPEED_LIMITER]
  DISABLE_FORCED = 1
  ```
  and in `nps.json`: `"tracks": { "your_track": { "speed_limit": false } }`
  (or `!nps limit off` in-game).
* **Drivers must use their own limiter (real racing style):** set
  `DISABLE_FORCED = 1` and keep the NPS limit on. NPS gives the speeding
  penalties. Don't also set CSP's own `SPEEDING_PENALTY`, or drivers get
  penalised twice.

## Setup

1. Download `nps` (Linux) or `nps.exe` (Windows) for your server.
2. Copy `examples/nps.json` next to it and edit it (admins, classes, rules).
3. Check it: `nps -config nps.json -check`
4. In `server_cfg.ini` (or in Server Manager's plugin settings):
   ```ini
   UDP_PLUGIN_LOCAL_PORT=11000        ; port of server.server_address
   UDP_PLUGIN_ADDRESS=127.0.0.1:12000 ; = server.listen
   ```
5. Run `nps -config nps.json`.

To keep another plugin (e.g. sTracker) working, set `forward_address` to the
port that plugin listens on and `forward_listen` to the port that plugin sends
its commands to. NPS passes everything through both ways.

**Hosted servers (e.g. AssettoHosting):** you usually can't run programs
yourself; send the executable and your config to the host's support team, the
same way as Real Penalty's server plugin.

## Configuration reference

See [`examples/nps.json`](examples/nps.json). Unknown option names are
rejected, so typos are caught by `-check`. Keep one config file per event
format, e.g. `sprint.json`, `endurance-6h.json`.

| Option | Meaning |
|---|---|
| `track_limits.strikes` | Breaches that trigger the penalty. |
| `track_limits.penalty` | `{"type": "time", "seconds": 5}`, `{"type": "drive_through"}`, `{"type": "stop_go", "seconds": 10}` or `{"type": "warning"}`. |
| `track_limits.sessions` | Any of `practice`, `qualify`, `race`. |
| `track_limits.max_strikes_per_lap` | Cap on strikes from one lap (0 = no cap). |
| `pit_lane.source` | `game` (CSP script, default) or `zone` (recorded area). |
| `pit_lane.speed_limit_kmh` / `tolerance_kmh` / `speeding_grace_ms` | Speed limit rules. |
| `pit_lane.min_pass_seconds` | A pit pass shorter than this can't serve a penalty. |
| `client.token` | Shared secret with the CSP script. Required for `game`. |
| `tracks.<track>.speed_limit` | `false` = no pit speed limit at this track (historic events). |
| `tracks.<track>.speed_limit_kmh` | Different limit for this track. |
| `pit_lane.speeding_penalty` | Penalty for speeding. |
| `penalties.serve_within_laps` | Laps allowed to serve a drive-through / stop-and-go. |
| `penalties.unserved_action` | `time`, `dsq` or `kick`. |
| `penalties.resume_window_minutes` | How old saved state can be and still be restored after a restart. |

## Development

```
go test -race ./...
go build ./cmd/nps
```

* `internal/acudp` – acServer UDP plugin protocol.
* `internal/referee` – the rules engine (deterministic; fully unit tested).
* `internal/runner` – sockets, crash safety, plugin chaining.
* `internal/store` – state persistence and reports.
* `internal/config` – config loading and validation.
* `client/nps_online.lua` – CSP online script: pit status reports and the
  whole in-game UI. The server → script message format is documented in
  `internal/referee/ui.go`.
* `client/test` – runs the script in a Lua VM against a mocked CSP API:
  ```
  cd client/test
  go get github.com/yuin/gopher-lua@v1.1.1
  go run . prelude.lua ../nps_online.lua scenario.lua
  ```

## Roadmap

* **Phase 1 (this):** referee core, track limits, pit lane, penalty serving,
  steward commands, in-game UI and steward panel.
* **Next:** client-side track limit detection (wheels off, with the corner).
* **Phase 2:** flags (local yellows, FCY/Code 60, VSC), blue flags, jump starts.
* **Phase 3:** incident log, steward web dashboard, Server Manager results
  integration.
