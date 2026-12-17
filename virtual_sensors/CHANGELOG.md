# Changelog

## 0.7.3

Start-up race fix. On 2026-12-17 an add-on restart ended a restored EV
Charge now one second after start (`charge now ended (disconnected)`) while
the car was charging; the controller then paused the charger.

- `ev_control`: the history warm-up replays the last 4 h and stamps its first
  point with the window start (09:39 for a 13:39 restart). A replayed
  `disconnected` from the morning was treated as a live disconnect: it ended
  the restored override and cleared the full flag, before the current-state
  snapshot said `charging`. Replayed points no longer clear either, and a
  `disconnected` older than the override's start cannot end it. Only a live
  transition does.
- Host: service calls made before the first link-up (the end-of-override
  push and Logbook entry, which failed as "notification call failed: not
  connected") are held and sent at link-up.
- `hp_control`: a replayed "armed off" no longer clears a restored manual
  override (the boost was already guarded). `hw_control`: checked, no change. Replayed TV quiet values (timer, boolean) in `hp_control` no longer decide that quiet started, so a stale replayed "active" cannot end a persisted boost; live presses are unchanged.
- Tests: the 2026-12-17 sequence through `host.New`, and the held-call
  behaviour.

## 0.7.2

`hp_control`: boost and TV quiet, last press wins. Before, a boost pressed
during TV quiet did nothing until quiet ended.

- Boost press while TV quiet is active: the add-on calls
  `script.tv_quiet_yield` (in HAM's `tv_quiet.yaml`), which switches
  `input_boolean.tv_quiet_active` off and then cancels `timer.tv_quiet`, so the
  package's restore step does not run. The boost starts at once (no 90 s
  settle wait); no redundant IR commands.
- TV quiet press while a boost runs: the boost ends (`reason_ended`
  `tv_quiet`, Logbook entry) with no replan commands; quiet holds the
  controller back. The package records "was on" as off during a boost, so
  nothing from the boost is restored; the planner takes over after quiet.
- A restart that finds a persisted boost and TV quiet active ends the boost
  (quiet is the silent side). Needs the updated `tv_quiet.yaml` on hass.

## 0.7.1

`hp_control`: **Boost now**, a timed override of the planner (same pattern as
the EV module's Charge now). `button.hp_boost_now` holds the heat pump at
heat / `hp_boost_setpoint_c` (30) / fan `high` (the pump's top fan mode; its
modes are auto, low, medium, high) and the Dyson at 100 % for `hp_boost_hours`
(new, optional, default 2). `button.hp_boost_stop` ends it at once. Status:
`sensor.hp_boost` (`on`/`off`; attributes `until`, `since`, `remaining`,
`remaining_min`, `reason`, `reason_ended`, `ended_at`, `timeout_h`).

- The boost is the executor's own target, so the controller does not fight it:
  it uses the same send-on-change path (no redundant IR beeps; pressing again
  only extends the end time), the same grace window (the Dyson's bounce back
  is not a manual override) and the same retry limits.
- Still in force while boosting: arming (a refused press while disarmed or in
  shadow mode, with a Logbook entry; disarming ends a running boost), TV
  quiet (nothing sent; the boost carries on afterwards), the house budget cap
  (a phase overload still cuts the pump), the night bedroom cap, the
  manual-override hold-off, the retry limits, and the rule not to command a
  device that is unknown or unavailable. Ignored: the plan, the comfort
  minimum, stale-data safe hold.
- End (timer, Stop, or a restart past the end time): replan and a control pass
  at once; the planner's target is then applied. Logbook entries at start and
  end (no phone push). State persists across restarts. The house planner sees
  boost power for the boost's slots.
- Existing installs keep working: `hp_boost_hours` is optional.

Control panel card (storage-mode dashboard; tap starts, hold stops):

```yaml
# One card: tap = start the boost, hold = stop it. Shows off / on and the time left.
type: tile
entity: sensor.hp_boost
name: Heat pump boost
icon: mdi:heat-pump
state_content:
  - state
  - remaining
tap_action:
  action: perform-action
  perform_action: button.press
  target:
    entity_id: button.hp_boost_now
hold_action:
  action: perform-action
  perform_action: button.press
  target:
    entity_id: button.hp_boost_stop
icon_tap_action:
  action: perform-action
  perform_action: button.press
  target:
    entity_id: button.hp_boost_now
```

Tests: `hpcontrol/boost_test.go` (start, stop, expiry, option, refusal,
disarm, restart persistence and expiry while down, Dyson bounce, no redundant
commands, hand change, TV quiet / house cap / bedroom cap, host routing).

## 0.7.0

New module `blanket_control`: keeps dahlia tubers in the tool shed between a
floor and a hard maximum with an electric blanket that only a SwitchBot Bot
can toggle. See DOCS.md "Dahlia blanket controller". Enable via `modules`;
shadow by default (live needs `bc_mode: live` AND
`input_boolean.blanket_controller_armed`); all new `bc_*` options optional.
Existing saved options start unchanged.

- Executor: every ON is a start (plug off, 10 s, plug on, 5 s, one press,
  wait for power); a lost press repeats the whole start; FAILED after 3 tries
  (one push, one Logbook entry, full retry every 10 min, one push on
  recovery); late-toggle restart within 5 min; plug loss or power cut starts
  again; 2 h 50 on-window with a refresh start before it ends; minimum
  on-block and a per-day start cap (the frost backstop may exceed it).
- Planner: 15-min DP over the price horizon on hp_control's 1R1C model
  (online ridge fit of U, H, G with prediction error), minimum on-block,
  refresh and per-day start budget in the DP; frost backstop; sensor-silent
  fail-safe (one on-window, only below target); hysteresis without prices.
- Hard cap `bc_max_c` (6.0): never heat at or above it, overriding the
  planner, backstop, fail-safe and Start now. Defaults for a sensor that
  reads the coolest air above the tubers: floor 4.0, target 4.5, backstop 3.0,
  too-warm alarm 8.0. Optional hot-spot sensor (`bc_hot_sensor`, cap 8.0,
  alarm 10.0).
- Humidity monitor (dew point, absolute humidity, RH at reference) with
  condensation, wet and dry alarms (push once per episode plus Logbook,
  recovery push); temperature alarms (too warm 30 min, too cold while
  heating 30 min). The condensation check uses
  `bc_cold_surface_sensor` (default `sensor.outdoor_temperature_best`).
- Dead-man `timer.blanket_deadman` (00:31:00 every 30 min while armed, live,
  healthy). Entities `sensor.blanket_*`, `button.blanket_replan`,
  `button.blanket_start_now`.
- `hp_control` gains exported `ParseForecast` / `OutdoorAt` (no behaviour
  change), reused for the SMHI forecast.

Tests: new `internal/modules/blanketcontrol` suite (protocol with a simulated
plug/blanket/Bot, planner, cap, alarms, humidity maths, shadow/disarmed,
dead-man, host routing).

## 0.6.17

Why: on 2026-11-23 the Zoe charged 1-phase at 16 A on L3 while L2 carried the
heat pump, and the controller's own per-phase limits and ceiling got in the way
(11-24/25 the car stayed uncharged). Rule from the owner: **the controller
decides only WHEN to charge; the charger and the Easee Equalizer decide HOW
MUCH.** The Equalizer already protects every phase the car uses.

Stage A, when only:
- ev_control while armed and live sends only `easee.action_command`
  start/resume/pause (at planned slot boundaries, plus Charge now and the
  fallbacks). No `set_charger_dynamic_limit` / `set_circuit_dynamic_limit`
  while charging, no phase-mode commands, no `ev_controller_breach` alert, no
  limit lowering, no reaction to the house planner's EV cap or to a stale grid
  meter. ONE release of the charger and circuit dynamic limits (16 A, 1 min
  TTL) goes out when the module starts or is armed, never otherwise (a failed
  one is retried up to 3 times). `ev_limit_in_force` stays published (so
  dashboards keep working) but is always 0 A; its attributes now carry
  `limits_written: false`, `release_sent`, `deadman_postponed_at`.
- Planner: the per-slot current ceiling is replaced by a realistic estimate of
  the energy the charger can DELIVER per 15-min slot, from the forecast non-EV
  load per phase against a fuse of `ev_fuse_a` (new, default 20) per phase:
  three phases `min(F - load)` capped at `ev_max_a`, zero below `ev_min_a`;
  single phase on L3 `F - load(L3)` likewise; the larger of the two kW, times
  `ev_derate` (new, default 0.9). Without a forecast: base 3 A per phase, heat
  pump on L2 (it was on L3), heater on L1+L2 only in hot-water-ON slots 16-23.
  `sensor.ev_plan` slots keep the order `[start, amps, kw, price_kr_per_kwh]`;
  `kw` is now the deliverable power and `amps` the expected current.
- House planner (`internal/house`): new `Forecast.NonEVLoadA` and
  `Hub.NonEVLoadA` publish the per-phase non-EV amps (budget minus headroom).
  The existing outputs (headroom, `EVCeilingA`, caps, sensors) are unchanged.
  NOTE: the house planner's default `house_phase_map` still puts the heat pump
  on L3; set `house_phase_map: heater=L1+L2;hp=L2;ev=L1+L2+L3` for this house.
- `ev_limit_ttl_min` and `ev_stale_after_min` are obsolete: accepted in saved
  options, ignored.

Stage B, honest when disarmed:
- While `input_boolean.ev_controller_armed` is off or `ev_mode` is not live,
  `sensor.ev_controller_state` reads `disarmed` (reason "disarmed: will not
  start or pause the charger"); the would-do state is in the attributes
  `would_state` and `would_reason`, and `ev_would_command` is unchanged.
- Charge now pressed while disarmed does not activate the override: a Logbook
  entry and a phone push say the controller is disarmed and nothing was started.
- The disarm push no longer claims "the charger is resumed": it says a resume
  was sent only when one was, otherwise that none was needed or is pending.
  Disarming no longer writes a 32 A limit release.

Stage C, dead-man postponement:
- While armed AND live AND healthy (link up, charger id known) the controller
  calls `timer.start` on `timer.ev_deadman` with duration `00:31:00` at once on
  start/arm and every 30 minutes (retry after 90 s on failure). Never while
  disarmed or not live. It does not touch `ev_last_command`.

Tests: new `stage_test.go` (the 11-23 night: feasible plan of at least 20 kWh
via single-phase L3 in the heater window, no limit commands while charging,
host-routed run through `HandleState`/`Tick`, disarmed state, Charge now while
disarmed, removed options tolerated), exec tests for the one-shot release, the
dead-man cadence and disarmed/unhealthy cases, and `house` tests for the
per-phase load.

## 0.6.16

- Fix ev_control: a brief `completed` no longer means the car is full. On
  2026-11-20 the Zoe flashed `completed` for seconds mid-session; 0.6.13 latched
  `car_full` and 0.6.15 ended Charge now at once, and the car then sat asking to
  charge (`awaiting_start`/`ready_to_charge`) all night with no start sent.
- Debounce: the car counts as full only after `sensor.loaver_status` has stayed
  `completed` for `ev_full_confirm_min` minutes (new OPTIONAL option, default
  10) with no charger draw (`sensor.loaver_power` / `sensor.loaver_current`
  near zero; any draw restarts the clock). Any change away from `completed`
  cancels it. While pending, `sensor.ev_controller_state` reasons read
  "completed - confirming full (3/10 min)".
- Charge now ends only on a confirmed full, `disconnected`, Stop, or the
  timeout. A `completed` blip does not end it, and a blip no longer triggers
  its one start/resume attempt (that is only for a press while `completed`).
- Full clears when the car asks to charge: while full, `awaiting_start` or
  `ready_to_charge` held for `ev_full_clear_min` minutes (new OPTIONAL option,
  default 5) clears it and replans (the planner then plans/starts as normal; with
  the need unknown it uses its default). The preheat rule is unchanged: a car
  that draws by itself (`charging`) while full is never paused or throttled.
- Stop (`button.ev_charge_now_stop`) always replans at once and runs one control
  pass, also when the override was already off, so planned behaviour resumes
  immediately (pause outside slots, start/resume in slots). Choice: Stop does NOT
  clear full. It means "stop forcing"; full clears by the rule above, or by
  Charge now. If full, the sensor reason says so.
- Logbook entries for confirmed full ("EV car full") and cleared full
  ("EV car no longer full"); `ev_controller_state` gains attributes `full` and
  `confirming`.
- Restart: the full flag persists as before; a pending confirmation does not
  (the clock restarts from the first tick after the restart, so a restart can
  only delay confirming, never wrongly latch full). A replayed `completed` no
  longer comes up full by itself.
- Tests: the real 11-20/21 status sequence, long completed, draw blocks
  confirmation, clear by asking, Stop (override on, already off, while full),
  restart during a pending confirmation, and a host-routed run
  (`HandleState`/`Press`).

## 0.6.15

- ev_control: "Charge now" override. New buttons `button.ev_charge_now`
  ("Charge car now") and `button.ev_charge_now_stop` ("Stop charge now"), and
  a status sensor `sensor.ev_charge_now` (`on`/`off`; attributes `since`,
  `until`, `reason`, `reason_ended`, `ended_at`, `timeout_h`).
- While on, the plan's slots are ignored and the charger is driven at the
  highest current the phase guard allows (the 19 A-per-phase guard and the
  house budget cap stay in force). A paused / awaiting_start / ready_to_charge
  charger gets start and/or resume as for a planned slot.
  `sensor.ev_controller_state` reads `charge_now`, with a reason.
- Ends on charger `completed` (which sets the full flag as before),
  `disconnected`, a timeout, or the Stop button; planning then resumes at once
  (and may pause the charger if outside a slot). New OPTIONAL option
  `ev_charge_now_hours` (default 12).
- Pressing it while the car is full clears the full flag for the session and
  starts the override; a new `completed` ends it and sets full again. Pressing
  it while disconnected does nothing but log and put a reason on the sensor.
- The override survives an add-on restart until it expires. Start and end are
  Logbook entries only (no phone push).
- Tests include host-level routing (`host.Press`) of both buttons.

## 0.6.14

- Fix: controller alert Logbook entries (added in 0.6.12) failed with
  `invalid_format: value should be a string at 'entity_id'`. The host sent
  `entity_id` of every service call as a call target, which HA turns into a
  list; `logbook.log` wants it as a string in the service data. For
  `logbook` calls the host now keeps `entity_id` in the data. Affects the EV,
  hot-water and heat-pump controllers alike (shared host path). Phone pushes
  were unaffected. New test covers all three logbook entities.

## 0.6.13

- ev_control: the charger status `completed` now means the car is full. The
  planner does not know the car's state of charge, so on 2026-11-15 it kept
  asking for 39.9 kWh (`feasible: false`, deadline mode) after the car had
  stopped itself at ~5 kWh. While `sensor.loaver_status` is `completed` the
  controller state is `car_full` (reason "car reports charging complete"),
  `sensor.ev_plan` has need 0, no slots and `feasible: true`, and no
  start/resume/pause or charger-limit command is sent. The circuit-limit /
  phase-current guard keeps running.
- The full state lasts until the charger reads `disconnected`; the next
  plug-in plans afresh. If the car starts drawing again by itself (e.g.
  preheating) it is not paused or throttled; the flag stays set.
- A restart while the charger reads `completed` comes up full (also persisted).
  The Replan EV button does not resurrect a plan while full.
- Tests include a host-level routing test (full `sensor.` ids through
  `host.HandleState`).

## 0.6.12

- Controller alerts (hot water, heat pump, EV) no longer create persistent
  notifications, which every Home Assistant user sees. The second channel is
  now a Logbook entry on the controller's own sensor
  (`sensor.hot_water_controller_alert`, `sensor.hp_controller_state`,
  `sensor.ev_last_command`); the phone push is unchanged.
- `modules.Effect` gains `Tag`, a label for logs and tests that is never sent
  to Home Assistant.

## 0.6.11

- hot_water_control: overload pause. The immersion heater draws ~7.3 A on both
  L1 and L2; a kettle on L1 during a reheat pushed the 20 A main fuse over
  (2026-11-15 10:55, L1 20.1 A). When `max(L1, L2)` from `sensor.equalizer_current`
  is above `hwc_overload_amps` (default 19.8) on two consecutive fresh samples
  at least 30 s apart, while the heater is drawing, the controller switches the
  heater OFF as `HOLD_OFF(overload)` (log `overload pause: L1=..A L2=..A -> OFF`).
  The cover is moved only by hwcontrol's own state machine, with the usual move
  caps, move reserve, strikes and electrical verification; a pause the reserve
  forbids is logged and not done. Resume when `max(L1, L2) + 7.4 <= 19.8` on
  fresh samples for 60 s, after at least 3 min; or after 20 min regardless. At
  most one pause per 30 min. On resume: an active Boost continues; a plan OFF
  period still covering now keeps it OFF; otherwise ON is commanded. Stale
  (>90 s) or offline Equalizer data never triggers. An overload pause may
  interrupt a Boost; it never interrupts Override On/Off (Override Off is
  already off). A reheat cut by a pause does not stamp the tank clock.
- New `sensor.hot_water_overload` (state `off`/`paused`; attributes
  `last_pause_at`, `phase`, `amps`, `resumes_at`, ...); `off_gate` reads
  `overload_pause` while paused. Options `hwc_overload_enabled` (default true),
  `hwc_overload_amps` (default 19.8, 10..20), both optional. The Equalizer
  inputs are declared without the `sensor.` prefix (host convention) and use
  the existing `ev_equalizer_entity` / `ev_equalizer_online_entity` options.

## 0.6.10

- Fix: price_shed named its price input `sensor.nordpool_…`, but the host
  delivers sensor inputs without the `sensor.` prefix, so no price ever
  arrived and the module treated every hour as ON. The prefix is now
  stripped (default and option), with a regression test.

## 0.6.9

- New module `price_shed` (add it to `modules`): keeps a load ON except during
  the N most expensive clock hours of each local day, with a manual override
  (a person switching it ON in an off period keeps it on until that period
  ends). First load: `switch.tool_shed_lights`. Publishes
  `sensor.price_shed_tool_shed_lights` and `button.replan_price_shed`. Options
  `ps_enabled`, `ps_switch`, `ps_off_hours` (all optional). See DOCS.md
  "Price shed".
- Internal: mqttpub's connect handler is now `setup`, and main's spec gathering
  `collectSpecs`, so button/sensor wiring is unit-tested.

## 0.6.8

- hot_water_control: selecting "Override Off" now cancels an active Boost
  (explicit user intent wins over Boost). The boost ends (`boost ended:
  override_off`), the controller leaves HOLD_ON(boost) by its normal exit to
  IDLE_ON, then the usual Override Off logic runs. If it refuses (tank clock,
  stale inputs, strikes, battery, move reserve) the alert fires and the boost
  stays cancelled: the controller is on its normal ON path. If Override Off is
  selected in a state where it cannot act yet, logs
  `hot_water_control: override_off pending (state X)` once.
- The first press of a never-pressed input_button (boost, test move, test
  probe) is no longer swallowed: an unknown/unavailable snapshot now counts as
  the baseline. Replayed warm-up values and restart snapshots still never press.

## 0.6.7

- hot_water_control: new `sensor.hot_water_controller_off_gate` ("Hot water
  controller OFF gate") says why the heater is or is not being switched OFF.
  Observability only; no control change. Logs `hot_water_control: off_gate -> <value>` on change.

## 0.6.6

- hot_water_control duration learner: a reheat cut by our own OFF is now a lower
  bound for the full-heat time. `Full` = max(estimate, longest cut full-type run),
  clamped to the 6 h cap; cuts raise but never lower it and never count in
  `n_full`. New plan attributes `learned.n_full_cut` and
  `learned.full_lower_bound_min`.
- Phase-confirmed thermostat end: `hot_water` reports whether L1 and L2 each
  dropped >= 5 A within 60 s of a cycle's end; the reheat record gains
  `satisfied` / `phase_seen`. An uncut reheat is a learning sample only if
  satisfied or if no phase data existed (silent Equalizer = as before). Old
  records load unchanged. Logs `hot_water_control: reheat logged 50m cut=false satisfied=true`.

## 0.6.5

- Fix: 0.6.4 published the replan buttons but never subscribed to their
  command topics, so presses did nothing. They are now subscribed on every
  MQTT (re)connect.

## 0.6.4

- Replan buttons: three MQTT-discovery `button` entities, `button.replan_hot_water`,
  `button.replan_ev` and `button.replan_heat_pump` (shown only for enabled modules).
  A press replans that module at once and logs `<module>: replan requested (button)`.
  Harmless with no prices or no session (the plan is just cleared, as a tick would).
- hot_water_control: replayed price updates now seed the prices when no live price
  has been seen, so a restart no longer leaves it with no plan (the boot logic gave
  up after 3 min). The next tick replans. `ev_control` and `hp_control` already
  consumed replayed prices and were unchanged.

## 0.6.3

- Own log history: every log line now also goes to `/data/logs/virtual_sensors.log`
  (rotated at 5 MiB, 5 backups `.1`-`.5`, about 30 MiB max), because the HAOS
  journal is size-capped and shared and loses everything older than a few hours.
  If the file cannot be opened a warning goes to stderr and logging continues
  there only. The `backfill` subcommand does not write the file.

## 0.6.2

Detector and learner fixes after 2026-11-13.

- hot_water: a reheat that began while the EV charger was starting was missed
  for 45 min (19:24Z: EV step 22 s before the heater; the two chained into one
  +7 kW event, outside the 2.5-3.6 kW step band and vetoed by the moving EV
  load). New residual plateau fallback (`hw_plateau_rescue`, on): residual at
  heater level for 120 s opens the cycle, back-dated; one without a seen off step
  is credited when the residual falls.
- hot_water: `kettle_power` and `air_fryer_power` (W) are now known loads.
- hot_water: switch gate (`hw_switch_gate`, on, uses `hwc_cover_entity`): no cycle
  opens while the cover is `closed`, and an open one is closed 3 min after it
  closed (the 06:32 kettle draw was credited with the switch closed).
- hot_water: phase gate (`hw_phase_gate`, on; `hw_phase_step_a` 7.3,
  `hw_phase_tol_a` 2.0): an ON step must show about +7.3 A on both L1 and L2 and
  nothing on L3 in the Equalizer (read from the attributes on every update);
  tested L1-L3 / L2-L3 in a wider band while the EV charges. Falls back to the
  step logic when the Equalizer is offline or stale (15 min). Phases found:
  heater L1+L2 (7.4/7.3 A), kettle L1 (10.6 A), dishwasher heater L3 (9.5 A),
  heat pump L2. See DOCS "Heater detection gates".
- hwcontrol planner v2 learner: reheats under 15 min are thermostat
  maintenance and feed no statistic; "full" now needs a tag, or 45 min of draw
  (30 min after a gap of 4 h or more). Before, five 5-10 min top-ups made
  "full p50 = 6 min" while the real full heat ran 96 min.
- hwcontrol: tank thermostat is now 80 C: the full-heat floor goes from 90 to
  180 min, cap 4 h to 6 h, `hwc_v2_full_default_min` default 150 to 180 (never below
  the floor). New options `hwc_v2_full_min_min` (default 180) and
  `hwc_v2_learn_from` (default `2026-11-13T20:00` local): older reheats are ignored
  by the learner, so the stats restart on the 80 C tank with no state-file edit.

## 0.6.1

- hwcontrol: BOOT no longer decides before its plan exists. It holds (no move)
  until the planner has a plan from fresh prices or `hwc_boot_plan_wait_s`
  (optional, default 180 s) passes; a plan saying OFF then takes effect at once
  (persisted OFF resume, v2 default-OFF), otherwise it fails ON as before.
  A boot counts as no reheat. Cause: `runBoot` settled to `IDLE_ON/boot_on` at
  once, before the plan arrived (2026-11-10 21:18, plan at 21:18:11), and the
  15 min settle then blocked any OFF. (2026-11-12 under v2 the OFF was also
  held by the move budget: 6 moves in 24 h plus the reserve of 3 exceeds 8.)
- hpcontrol: the minimum applies to each comfort sensor. The executor's
  below-minimum rule uses the coldest live sensor, and the plan's floor binds on
  the predicted coldest sensor (live offset, at least the bedroom offset).
  The desired temperature still uses the mean.

## 0.6.0

Hot-water planner v2 (hwcontrol): a 24 h planner, selectable and in shadow
by default.

- `hwc_planner: greedy_v1|v2`, default `greedy_v1` (nothing changes unless
  chosen). While `greedy_v1` drives, v2's plan is published in shadow on
  `sensor.hot_water_controller_plan_v2` (windows, learned durations, expected
  24 h cost against greedy_v1) and never reaches the controller.
- v2 plans heating WINDOWS (switch ON) and permits OFF everywhere else: one
  FULL heat in the cheapest contiguous night window (`hwc_v2_night_from/to`,
  22:00-07:00), a TOP-UP in the cheapest midday window (`hwc_v2_midday_from/to`,
  10:00-16:00, `hwc_v2_topup`), a CATCH-UP when a full heat produced no
  finished reheat or was cut short (alert `FULL_HEAT_INCOMPLETE`), an
  optional evening top-up (`hwc_v2_evening_topup`, default off), and an early
  end of a window once the tank is full (`hwc_v2_early_end_min`). A window
  that is still drawing at its end is extended; a window about to start is
  pinned (it does not slide to the next quarter).
- Durations are learned from the controller's own reheat log (persisted,
  60 entries): full = p85 clamped 90 min-4 h (default 150 min, 5 samples
  needed), top-up = p50 clamped 30-120 min (default 60 min).
- `HeaterSchedule()` reports v2's OFF stretches, clipped to what the tank
  clock would let the controller hold; in SHADOW it reports ON throughout.
- Safety rows (the core still decides every OFF through `MayGoOff`; the plan
  only permits): unchanged for the tank clock, evening rule, boost,
  override, backstops (still ON-time only), battery, detector and stale-input
  faults, watchdog latch, move budget and C10 restart. Changes: (1) under v2
  condition G (an expected step after a long OFF) waits until the tank
  clock has run out (`hwc_g_since_reheat_h` is raised to the clock limit),
  otherwise every window start would count as a missing step; (2) the core
  keeps a reheat log and the active plan's windows in its state file (absent
  in older files, read as empty). A missing price or window means no OFF.
- `hwc_v2_window_resets_clock` (default **false**, v2 only, NOT approved): a
  heating window in which the thermostat never called counts as a satisfied
  tank for the 14 h tank clock, on strict evidence (see DOCS.md). Off, a
  no-call midday window lets the clock run out. The evening rule is
  unchanged either way: it needs a real finished reheat on the same local
  day. Closed-loop replay (`hwcontrol/closedloop_test.go`, 48 h, modelled
  tank and winter prices): greedy_v1 255 ore/kWh paid, v2 with the reset 127,
  v2 without it 198 (house with morning/evening draws); on days with no call
  at midday, 313 / 122 / 213.
- config.yaml: new optional schema keys only, none under `options:`.

## 0.5.1

Heat-pump live executor (hpcontrol): fix a false manual override.

- On 2026-11-10 arming turned the Dyson off and hass-dyson reported it `on`
  again 150 ms later; the module took that for a hand change and held off
  for 2 h. A state change within `hp_command_grace_s` (new, optional,
  default 120 s, 10-900) of our own command to that device is no longer an
  override; this covers `climate.heat_pump` too (IR, no feedback).
- If the target is still not reached when the window ends the same command
  is sent again, at most twice; after that a notification and
  `hp_last_command` with `ok: false`. Never an override.
- Turning `input_boolean.hp_controller_armed` off now clears any active
  override, so off-then-on re-arms cleanly.
- The HA event context is not exposed by the WebSocket layer, so the grace
  window alone is used.

## 0.5.0

Integrates the three phase-3 branches and adds the house planner.

- Hot-water fixes (hwcontrol): `HeaterSchedule()` / `core.HeaterScheduleSource`,
  a read-only snapshot of the heater's planned ON/OFF windows for the next 24 h.
- EV live executor (evcontrol): `ev_mode: live` plus
  `input_boolean.ev_controller_armed` drives the Easee charger (dynamic charger
  and circuit limits with a time-to-live, pause and resume, fallbacks), with a
  guard that uses the Easee Equalizer's per-phase current. The Equalizer
  freshness window is now 15 min by default (it updates on change only), one
  rule shared with the house planner.
- Heat-pump live executor (hpcontrol): `hp_mode: live` plus
  `input_boolean.hp_controller_armed` drives `climate.heat_pump` and the Dyson
  fan; `haws.CallServiceResponse`; refitted model defaults. New accessor
  `PlannedPowerW()`.
- New module `house_planner` (package `internal/house` + `housebudget`): one
  19 A per-phase budget (manual, hot water, heat pump, EV), a 24 h headroom
  forecast the EV planner uses as its per-slot ceiling, and live overload
  handling (EV first, then the heat pump to hold then off; never the heater),
  acting only through the modules' own armed live executors. Publishes
  `house_budget_headroom_l1/l2/l3`, `house_budget_state`,
  `house_budget_heartbeat`. Options `house_*`, all optional schema keys.
  Needs `ev_control` enabled.

## 0.4.1

- hwcontrol: C10 revised. A restart or reconnect with the cover below 90 now
  RESUMES a valid OFF (`boot_resume_off`: IDLE_OFF, no motor move, OffSince and
  clocks kept) instead of commanding ON (`boot_below_90`). Resume only if the
  controller itself put the switch OFF (persisted `off_since` set and last
  command OFF), now is inside a period of the current plan (or a valid Override
  Off), and the normal running-OFF checks still pass (`offRevoked`: armed/live,
  tank clock, fresh inputs, no boost, no hold incl. latch/battery/strikes,
  selector) plus the evening rule. Otherwise ON as before. No new persisted
  field. Cover >= 90 at boot (`boot_on`) is unchanged.

## 0.4.0

- New module `hp_control` (Go package `hpcontrol`): SHADOW-ONLY heat-pump and
  Dyson planner, per ham `services/hp-planner/PLAN.md`. Dynamic programming over
  15-minute slots x 0.1 C house-mean grid x {off, hold, boost} against the
  all-in spot price, with a floor (`input_number.house_minimum_temperature`),
  desired average, evening penalty and night bedroom cap. Publishes
  `hp_controller_state`, `hp_plan`, `hp_would_command`, `hp_model_error`,
  `hp_shadow_cost`. It calls no service; there is no live mode. Not enabled
  unless `hp_control` is added to `modules`. Every `hp_*` option is optional
  with its default applied in Go. The thermal model defaults are PROVISIONAL
  until `services/house-model/RESULTS.md`. Missing helpers fall back to
  defaults (minimum 19.0, presence Home, auto off) and say so in `reason`.
  hwcontrol and evcontrol are unchanged.

## 0.3.0

- New module `ev_control` (Go package `evcontrol`): SHADOW-ONLY EV planner
  and guard for the Easee charger, per ham `services/ev-planner/PLAN.md`.
  Reads entities, plans the night against quarter-hour prices, publishes
  `ev_*` sensors and one evaluation line per session under
  `/data/evcontrol/`. It calls no service; there is no live mode. Not
  enabled unless `ev_control` is added to `modules`. Every `ev_*` option is
  optional with its default applied in Go. hwcontrol is unchanged.

## 0.2.0

- New module `hot_water_control`: the hot-water immersion controller of
  ham `services/hot-water-switch/go-plan/PLAN.md` (rev 2026-11-09). It
  ships DISARMED: `hwc_mode` defaults to `shadow`, and live also needs
  `input_boolean.hot_water_controller_armed` (two keys). Not enabled
  unless `hot_water_control` is added to `modules`. Every `hwc_*` option
  is optional with its default applied in Go.
- Host refactor: one serial event loop, 5 s ticks, effects with
  `call_service` results, string states, whitelisted attributes, a
  replay flag, a current-state snapshot at connect, atomic state files.
  The clock and the HA client are injectable (`internal/host`).
- hot_water: an in-process signal hook for the controller (observation
  only; parity and replay tests unchanged).
- `packages/hot_water_watchdog.yaml`: the HA watchdog package, for
  review; not deployed and not in the image.
- Interpretations where PLAN is silent or inconsistent (each chosen to
  keep the heater ON):
  - The 30-min "no update" staleness rule applies to the residual only.
    Event-driven entities (cover, target, select, battery...) are
    stale only when `unavailable`/`unknown` or the HA link is down.
    Residual, cover, select and target withhold the heartbeat; battery,
    motor state, EV, arming and latch only block or end an OFF.
  - Move verification (scenario suite D-2, D-3): needs a motor_state
    report in a stopped state after the send, with the position within
    ±5; the +10 s/+15 s checks read held values. A missing motor_state
    entity blocks every OFF (option `hwc_motor_state_entity: ""` to use
    an 8 s time fallback once M0 confirms there is none).
  - call_service: 3 attempts (0, +5 s, +20 s). An ON retry runs to 0
    first only if 2 moves remain in budget, so it never strands at 0.
  - Probes and recycles need the move reserve like an OFF; probes run
    under Override On and the backstop hold; an inconclusive probe
    counts as no rise. The 10-min gap applies to OFF/probe starts only.
  - Row 20's ON_FAILED hold clears when the cover reads ON with target
    99; the strikes hold clears by the 24 h decay.
  - Any discontinuity in an ON window gives `on_pending`. In an OFF
    window DeltaW is subtracted: a drop gives `off_unverified`, no drop
    gives `off_failed` (back ON).
  - Condition G counts as met if the last reheat is unknown.
  - Override Off is also refused on stale inputs, 3 strikes, low
    battery or no move reserve, and is not re-honoured after expiry or
    refusal until the select changes.
  - HA link lost mid-command or while OFF gives DEGRADED, not a strike.
- Review rulings (HAM, 2026-11-10):
  - Warm-up replay reconstructs the ON-time clock and restamps genuine
    starts from history; replay never actuates.
  - Any target or position >= 99 is ON (the switch rests at 100).
  - The OFF "heater drawing" test needs a step sustained 5 min; an
    unsustained step is idle (no spurious `off_failed`). A sustained step
    with an inconclusive window, or with a discontinuity near it, and no
    drop returns ON.
  - A started OFF period is frozen: a re-plan may only shorten it.
  - After an OFF is abandoned (rows 10, 11, 14, an ambiguous check, heat
    while OFF) the next OFF needs a new planned period.
  - No DEGRADED before the first snapshot; `""`/null persisted times read
    as unset.
  - R3 manual test moves (`input_button.hot_water_test_move`,
    `_test_probe`; options `hwc_test_moves_only`, `hwc_test_off_min`).
  - `saving_month` is not published (no estimate is computed yet).
- hot_water: `sonoff_1001721983_power` (the spa floor-heating Sonoff,
  which left Home Assistant in 2024) is no longer a known load of the
  live residual, so it stops sitting permanently in `missing_loads`. The
  backfill CLI still subtracts it, so re-runs over the years when it
  reported are unchanged.

## 0.1.7

- hot_water: a known load reporting `unavailable`/`unknown` is dropped
  from `sensor.hot_water_residual_power` immediately (no held value) and
  re-added on its next numeric value. Each loss/regain is published as a
  discontinuity in the sensor's retained JSON attributes
  (`missing_loads`, `discontinuity_seq`, `last_discontinuity`,
  `recent_discontinuities`) with the signed `delta_w` it caused.
- The detector uses the same residual and does not count a discontinuity
  as an on/off step (window rejection plus cycle-level correction).
- Known blind spot: a plug that freezes while still `available` is not
  detectable. See DOCS.md.

## 0.1.6

- hot_water: a third published sensor, `sensor.hot_water_residual_power`
  (W, `device_class: power`, `state_class: measurement`) - the live
  residual (grid minus every known load's held/LOCF value, same
  `knownSum` the detector itself uses) rounded to the nearest whole W,
  published on every fresh grid sample. Grouped under the same MQTT
  device as the other two sensors, with `default_entity_id:
  sensor.hot_water_residual_power` in its discovery config, same as
  they already have.
  - No change at all to the detector's own behaviour or its two
    existing outputs (`hot_water_estimated_power`/`_energy`): the new
    output is computed and published independently, before step
    detection/pairing runs, and a known load going unavailable is
    handled exactly as before - its LAST held value simply keeps being
    subtracted (see DOCS.md "Entities published").
  - When the GRID input itself is unavailable, this new sensor (only)
    goes `unavailable` in Home Assistant, so a consumer can fail safe
    rather than read a stale or fabricated number - via its own
    per-entity MQTT availability topic
    (`virtual_sensors/hot_water_residual_power/availability`), not the
    add-on's existing shared `virtual_sensors/status` topic (which
    would have taken the other two sensors down with it). See
    `modules.OutputSpec.PerEntityAvailability` and
    `modules.OutputUpdate.Unavailable`, new this release, and
    `mqttpub.Publisher.PublishState`.
  - New unit tests
    (`internal/modules/hotwater/module_test.go`): published on every
    fresh grid sample, the `loaver_power` kW-to-W conversion feeding
    into the residual, a known load going unavailable (held-value rule
    applies, no change), the grid itself going unavailable (residual
    only goes unavailable, detector untouched, recovers once grid
    reports available again), and rounding to the nearest whole W.

## 0.1.5

- hot_water: brought the LIVE path into line with 0.1.4's batch fixes,
  so the add-on stops cutting cycles short in production.
  - Gap handling: `onNewGridSample` now only hard-breaks its merge-run
    on a REAL gap (>= `RealGapMinS`/30min, or no other known load
    reported anything either via the new `hadActivity`), not any raw
    gap > `MaxGapS` (120s) - mirrors `FindGapMarkers`/`FindMergedEvents`
    exactly. Each known load's ring is now retained for
    `activityRetentionS` (45 min, bounded - the add-on still runs at a
    few MiB) instead of `RejectWindowS*2` (120s), so `hadActivity` can
    see back across the full span a gap might still be benign for.
  - Post-off dwell: `handleEvent` no longer commits an off-candidate
    immediately. It's held as `pendingOff` for `PostOffDwellS` (90s);
    `OnStateUpdate` resolves it every sample against the residual at/
    just before the on-step (`onBaseline`) + `FloorTol` - a bounce-back
    cancels it (cycle resumes, nothing published either way), a clean
    dwell commits it (backdated to the original off-event's time, so
    energy is credited for the real interval, not "now"). A fresh
    genuine on-step (re-anchor) or a `MaxOnDurationS` timeout also
    cancels/discards any pending off, so energy is never double-counted
    or dropped.
  - New unit tests (`internal/modules/hotwater/module_test.go`): a flat
    3kW stretch with 140s gaps (no premature close), a staged on
    (+2.08kW then +0.85kW, 4 min apart), the oscillating-load case (no
    premature off), and a clean on/off.
  - New replay test (`tests/replay_test.go`): feeds the real
    2026-11-05 19:20-21:40 and 2026-10-20 00:00-20:00 raw samples
    through the live module and compares against
    `detect.DetectCyclesArrays` over the same window. Both agree
    closely: the 2026-11-05 staged reheat matches on/off times exactly
    and kWh within 3.5% (4.638 vs 4.799); the 2026-10-20 Case B cycle
    matches within 5s and 0.3% kWh (3.486 vs 3.497), both ~68 minutes.

## 0.1.4

- hot_water: a raw-sample gap (> MaxGapS, 120s) no longer force-closes an
  open ON cycle just because the recorder had nothing new to log.
  Verified against this household's data that gaps > 120s have a median
  |delta| of 1-10W (i.e. flat, consistent with Home Assistant/InfluxDB
  only logging on change, not periodically) -- so a gap is now a REAL
  data-loss event (`FindGapMarkers`) only if it's long (>= RealGapMinS,
  30 min) or coincides with a true outage (no OTHER known load reported
  anything either, `MakeSampleActivityCheck`/`MakeArrayActivityCheck`).
  `FindMergedEvents` carries the same fix into step detection: a step
  that happens to follow a benign quiet gap is no longer silently
  dropped (found 118/283/3 such step-sized deltas across the three
  buckets that were previously invisible).
- hot_water: an off-candidate is now rejected unless the residual
  actually STAYS down afterward (`MakePostOffLookup`, a new post-off
  dwell check, 90s by default) -- fixes a regression where an unmetered
  oscillating load (2026-10-20 18:30-19:38, grid swinging
  ~3850<->6530W, no change in any metered entity) produced a dip that
  satisfied the existing PairTol tie-break and closed a real ~68-minute
  cycle at 21 minutes. The dwell check rejects that dip (it bounced back
  up within ~20s) and the pairer keeps looking for the real off-step.
- Together these fixes close tonight's (2026-11-05) staged reheat
  end-to-end: 19:53-21:27 (~1.55h, ~4.6kWh), previously left unmatched
  by a 140s benign gap at 20:13-20:15.
- Parity re-verified against the full history: 4,535/4,535 accepted
  cycles match the Python reference exactly across `homeassistant_legacy`
  (3,312), `homeassistant_2026` (1,207) and the committed `homeassistant`
  fixture (16).

## 0.1.3

- hot_water: recognise a STAGED reheat - the immersion heater switching
  on or off in 1-3 sub-steps seconds to minutes apart (e.g. +2.08kW then
  +0.85kW four minutes later, confirmed live 2026-11-05) - which
  previously read 0W throughout. `detect.FindMergedEvents` now builds a
  chain of consecutive same-sign deltas (catching a transition whose
  individual samples never reach the 800W seed threshold but whose sum
  does) and `detect.FindStagedEvents` bridges up to 3 such sub-threshold
  events across a stable plateau within a 450s window; the live path
  mirrors this with a small residual ring buffer (`admitMergedEvent`).
  The on/off band widened from 2500-3300W to 2500-3600W to absorb the
  modest shoulder the chain-based merge can legitimately pick up around
  a real step. A new `MinOnDurationS` (60s) guard rejects a brief
  reversal (a kettle/toaster-like blip) that the wider chain made
  easier to nudge into the band.
- Fixed a pre-existing `pointsToArrays` bug (`cmd/virtual_sensors/
  backfill_hotwater.go`): a duplicate timestamp in `fridge_power`
  (`homeassistant_2026` bucket) broke the bisect helpers' sortedness
  assumption and panicked; points are now sorted and de-duplicated
  (keeping the last of exact ties) before use, matching the Python
  reference's own `load_series`.
- Parity re-verified against the full history, not just the committed
  live-bucket fixture: 5,676/5,676 accepted cycles match the Python
  reference exactly across `homeassistant_legacy` (4,399),
  `homeassistant_2026` (1,262) and the committed `homeassistant` fixture
  (15) - see DOCS.md "Parity with the Python reference".

## 0.1.2

- MQTT discovery now sends `default_entity_id`, which current Home
  Assistant uses to pick the entity id (`object_id` alone produced
  `sensor.virtual_sensors_...`). Existing installs keep whatever id the
  entity registry already holds.
- Modules may publish initial states once MQTT is up; hot_water
  publishes its restored energy total and current power at start, so the
  energy sensor is never `unknown` after a restart.

## 0.1.1

- Fix live inputs never matching: Home Assistant events carry `sensor.`
  ids while modules name inputs without the domain (as the InfluxDB
  buckets do); the prefix is now stripped before routing.
- Fix the warm-up history request: one comma-separated
  `filter_entity_id` of full ids (was rejected with 400), and keep the
  entity id across a `minimal_response` series, where only the first
  entry carries it.
- hot_water: convert `loaver_power` (the EV charger, kW) to W live, as
  the backfill already does by InfluxDB measurement.

## 0.1.0

- First release: a small Go add-on hosting pluggable "virtual sensor"
  modules (`internal/modules`), published to Home Assistant via MQTT
  discovery, with a `backfill` CLI subcommand sharing the same detection
  code for historical re-runs against InfluxDB.
- First module: `hot_water`, a port of the validated Python
  hot-water-estimate detector (Taiga #237) -
  `sensor.hot_water_estimated_power` (W) and
  `sensor.hot_water_estimated_energy` (kWh). Energy is credited only on
  an accepted, finalised cycle, matching backfill exactly; see DOCS.md
  "Live vs backfill" for exactly where live's necessarily-simplified
  (no-lookahead) pairing can diverge from a backfill re-run.
- Live inputs over the Home Assistant WebSocket API with a 4h
  history warm-up on every (re)connect, so a restart mid-cycle isn't
  lost; state (energy total, open-cycle, step-merge run,
  processed-until watermark) persisted to `/data/hot_water-state.json`.
- MQTT credentials from the Supervisor services API with an explicit
  options override/fallback, since the Supervisor has been observed
  reporting `mqtt` unavailable while Mosquitto was running; a failure to
  get credentials from either path is logged loudly and retried, never
  silently idled.
- Parity test (`tests/parity_test.go`) against the Python reference's
  own cached data: exact match on accepted cycles, every stats counter,
  and total kWh, on both the committed `homeassistant` (live) bucket
  fixture and (checked during development, not committed) the full
  `homeassistant_2026` bucket - 847/847 cycles, see DOCS.md "Parity".
- `example_passthrough`, a trivial second module (off by default), to
  demonstrate the module interface is genuinely reusable.
- Local test harness in `tests/test.sh`.
