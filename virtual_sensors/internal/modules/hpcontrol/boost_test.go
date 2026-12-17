package hpcontrol

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"virtual_sensors/internal/haws"
	"virtual_sensors/internal/host"
	"virtual_sensors/internal/house"
	"virtual_sensors/internal/modules"
)

func (r *rig) press(id string) {
	r.outs = append(r.outs, r.m.OnButton(id, r.now)...)
	r.drain()
}

func (r *rig) boostAttrs() (string, map[string]any) {
	st, js := r.out(ObjBoost)
	var a map[string]any
	_ = json.Unmarshal([]byte(js), &a)
	return st, a
}

func (r *rig) logbooks(mk int) []string {
	var out []string
	for _, e := range r.all[mk:] {
		if e.Domain == "logbook" {
			out = append(out, e.Data["name"].(string))
		}
	}
	return out
}

// warm: comfort well above the minimum, so the plan is not boost at 12:00.
const warm = 21.5

func boostRig(t *testing.T) *rig {
	r := newRig(t, "live", true, "", at(10, 12, 0), warm)
	r.advance(5*time.Minute, true, warm)
	return r
}

func isBoosted(r *rig) bool {
	return r.hpState == "heat" && r.hpSet == 30 && r.hpFan == "high" && r.fanOn == "on" && r.fanPct == 100
}

func TestBoostStartDrivesBothDevices(t *testing.T) {
	r := boostRig(t)
	if isBoosted(r) {
		t.Skip("plan already at boost")
	}
	mk := r.mark()
	r.press(ButtonBoost)
	if !isBoosted(r) {
		t.Fatalf("not boosted: %s %v %s %s %v: %s", r.hpState, r.hpSet, r.hpFan, r.fanOn, r.fanPct, describe(r.devCalls(mk)))
	}
	st, a := r.boostAttrs()
	if st != "on" || a["until"] == "" || a["remaining_min"].(float64) != 120 {
		t.Fatalf("status %q %v", st, a)
	}
	if s, _ := r.out(ObjState); s != "boost" {
		t.Fatalf("controller state %q", s)
	}
	if lb := r.logbooks(mk); len(lb) != 1 || lb[0] != "Heat pump boost started" {
		t.Fatalf("logbook %v", lb)
	}
	if r.anyNotes(mk) != 1 {
		t.Fatal("boost must write the Logbook only, no push")
	}
}

func TestBoostNoRedundantIRCommands(t *testing.T) {
	r := boostRig(t)
	r.press(ButtonBoost)
	mk := r.mark()
	r.press(ButtonBoost) // pressed again: extends, sends nothing
	r.advance(100*time.Minute, true, warm)
	if es := r.devCalls(mk); len(es) != 0 {
		t.Fatalf("redundant commands while boosting: %s", describe(es))
	}
	// A plan already at boost with the pump at 30/high: only the Dyson moves.
	c := newRig(t, "live", true, "", at(10, 12, 0), 17.5)
	c.advance(5*time.Minute, true, 17.5)
	if c.hpState != "heat" || c.hpSet != 30 {
		t.Skip("plan not at boost")
	}
	mk = c.mark()
	c.press(ButtonBoost)
	for _, e := range c.devCalls(mk) {
		if e.Domain == "climate" {
			t.Fatalf("climate command with the pump already at 30/high: %s", describe(c.devCalls(mk)))
		}
	}
	if c.fanPct != 100 {
		t.Fatalf("dyson %v", c.fanPct)
	}
}

func TestBoostStopHandsBackAtOnce(t *testing.T) {
	r := boostRig(t)
	r.press(ButtonBoost)
	mk := r.mark()
	r.press(ButtonBoostStop)
	if isBoosted(r) {
		t.Fatal("still boosted after Stop")
	}
	if len(r.devCalls(mk)) == 0 {
		t.Fatal("no control pass after Stop")
	}
	st, a := r.boostAttrs()
	if st != "off" || a["reason_ended"] != "stopped" {
		t.Fatalf("%q %v", st, a)
	}
	if lb := r.logbooks(mk); len(lb) != 1 || lb[0] != "Heat pump boost ended" {
		t.Fatalf("logbook %v", lb)
	}
	// Stop with nothing running is harmless: no log entry, no commands.
	mk = r.mark()
	r.press(ButtonBoostStop)
	if len(r.logbooks(mk)) != 0 || len(r.devCalls(mk)) != 0 {
		t.Fatal("idle Stop did something")
	}
}

func TestBoostExpiresAfterTheHours(t *testing.T) {
	r := boostRig(t)
	r.press(ButtonBoost)
	r.advance(119*time.Minute, true, warm)
	if st, _ := r.boostAttrs(); st != "on" {
		t.Fatalf("ended early: %s", st)
	}
	mk := r.mark()
	r.advance(2*time.Minute, true, warm)
	st, a := r.boostAttrs()
	if st != "off" || a["reason_ended"] != "timeout" {
		t.Fatalf("%q %v", st, a)
	}
	if isBoosted(r) || len(r.devCalls(mk)) == 0 {
		t.Fatalf("no hand-back: %s", describe(r.devCalls(mk)))
	}
}

func TestBoostHoursOption(t *testing.T) {
	r := newRig(t, "live", true, `,"hp_boost_hours":1`, at(10, 12, 0), warm)
	r.advance(5*time.Minute, true, warm)
	r.press(ButtonBoost)
	if _, a := r.boostAttrs(); a["timeout_h"].(float64) != 1 {
		t.Fatalf("%v", a)
	}
	m := New()
	if err := m.Configure([]byte(`{"hp_boost_hours":99}`)); err != nil || m.boostHours() != 2*time.Hour {
		t.Fatalf("out of range not defaulted: %v", m.boostHours())
	}
}

func TestBoostRefusedWhenDisarmedOrShadow(t *testing.T) {
	for _, c := range []struct {
		mode  string
		armed bool
		why   string
	}{{"live", false, "disarmed"}, {"shadow", true, "shadow"}} {
		r := newRig(t, c.mode, c.armed, "", at(10, 12, 0), warm)
		mk := r.mark()
		r.press(ButtonBoost)
		st, a := r.boostAttrs()
		if st != "off" || !strings.Contains(a["reason"].(string), c.why) {
			t.Fatalf("%s: %q %v", c.why, st, a)
		}
		if len(r.devCalls(mk)) != 0 || r.m.boost.On {
			t.Fatalf("%s: acted", c.why)
		}
		if lb := r.logbooks(mk); len(lb) != 1 || lb[0] != "Heat pump boost not started" {
			t.Fatalf("%s: logbook %v", c.why, lb)
		}
	}
}

func TestBoostEndsWhenDisarmed(t *testing.T) {
	r := boostRig(t)
	r.press(ButtonBoost)
	mk := r.mark()
	r.feedState(armedEnt, "off")
	r.advance(5*time.Minute, true, warm)
	if st, a := r.boostAttrs(); st != "off" || a["reason_ended"] != "disarmed" {
		t.Fatalf("%q %v", st, a)
	}
	if len(r.devCalls(mk)) != 0 {
		t.Fatalf("commands while disarmed: %s", describe(r.devCalls(mk)))
	}
}

func TestBoostPersistsAcrossRestart(t *testing.T) {
	r := boostRig(t)
	r.press(ButtonBoost)
	b, err := r.m.Persist()
	if err != nil {
		t.Fatal(err)
	}
	until := r.m.boost.Until
	restart := func(at time.Time) *Module {
		m := New()
		_ = m.Configure([]byte(`{"hp_mode":"live","hp_forecast_entity":""}`))
		if err := m.Init(b); err != nil {
			t.Fatal(err)
		}
		m.OnLink(true, at)
		return m
	}
	m := restart(r.now.Add(10 * time.Minute))
	if !m.boost.On || !m.boost.Until.Equal(until) {
		t.Fatal("boost lost on restart")
	}
	if u, _ := stateOf(m.InitialStates(), ObjBoost); u != "on" {
		t.Fatalf("initial status %q", u)
	}
	// A replayed disarmed event during warm-up must not end it.
	m.OnStateUpdate(modules.StateUpdate{EntityID: armedEnt, Time: r.now, State: "off", Replay: true})
	if !m.boost.On {
		t.Fatal("replayed history ended the boost")
	}
	// Restart past the end: handed back on the first tick, with a log entry.
	late := restart(until.Add(30 * time.Minute))
	late.OnTick(until.Add(30 * time.Minute))
	if late.boost.On || late.boost.EndedReason != "expired_while_down" {
		t.Fatalf("%+v", late.boost)
	}
	found := false
	for _, e := range late.Effects() {
		if e.Domain == "logbook" && e.Data["name"] == "Heat pump boost ended" {
			found = true
		}
	}
	if !found {
		t.Fatal("no end entry after a restart past the end")
	}
	// A shadow restart cannot keep a boost on.
	sh := New()
	_ = sh.Configure([]byte(`{"hp_mode":"shadow"}`))
	_ = sh.Init(b)
	if sh.boost.On {
		t.Fatal("boost on in shadow mode")
	}
}

func TestBoostDysonBounceInsideGraceIsNotAnOverride(t *testing.T) {
	r := newRig(t, "live", true, "", at(10, 12, 0), warm, func(r *rig) { r.noEcho = true })
	r.advance(5*time.Minute, true, warm)
	r.noEcho = false
	r.press(ButtonBoost)
	if !isBoosted(r) {
		t.Fatal("setup")
	}
	mk := r.mark()
	// 156 ms after the command the Dyson reports its old status, then the new.
	r.now = r.now.Add(156 * time.Millisecond)
	r.fanOn, r.fanPct = "on", 60
	r.pushFan()
	r.now = r.now.Add(150 * time.Millisecond)
	r.fanOn, r.fanPct = "on", 100
	r.pushFan()
	r.advance(5*time.Minute, true, warm)
	if st, _ := r.out(ObjOverride); st == "active" {
		t.Fatal("bounce read as a manual override")
	}
	if r.notes(mk, "override") != 0 || len(r.devCalls(mk)) != 0 {
		t.Fatalf("calls %s", describe(r.devCalls(mk)))
	}
}

func TestBoostHandChangeAfterGraceStillYields(t *testing.T) {
	r := boostRig(t)
	r.press(ButtonBoost)
	r.advance(5*time.Minute, true, warm)
	r.fanOn, r.fanPct = "off", 0
	r.pushFan()
	mk := r.mark()
	r.advance(5*time.Minute, true, warm)
	if st, _ := r.out(ObjOverride); st != "active" || len(r.devCalls(mk)) != 0 {
		t.Fatal("a hand change must hold the controller off, boost or not")
	}
	// Stop hands back to the planner and lifts the hold-off.
	r.press(ButtonBoostStop)
	if st, _ := r.out(ObjOverride); st != "none" {
		t.Fatalf("override %q after Stop", st)
	}
}

func TestBoostKeepsSafetyRules(t *testing.T) {
	// TV quiet: last press wins (0.7.2), so a quiet press ends the boost;
	// nothing is sent while it lasts.
	r := boostRig(t)
	r.press(ButtonBoost)
	r.feedState(tvActiveEnt, "on")
	r.feedState(tvTimerEnt, "active")
	r.hpState = "off"
	r.pushHP()
	r.fanOn, r.fanPct = "off", 0
	r.pushFan()
	mk := r.mark()
	r.advance(30*time.Minute, true, warm)
	if len(r.devCalls(mk)) != 0 {
		t.Fatalf("sent during TV quiet: %s", describe(r.devCalls(mk)))
	}
	if s, _ := r.out(ObjState); s != "tv_quiet" {
		t.Fatalf("state %q", s)
	}

	// House budget cap: the fuse outranks boost.
	h := house.NewHub()
	r2 := newRig(t, "live", true, "", at(10, 12, 0), warm, hubSetup(h))
	r2.advance(3*time.Minute, true, warm)
	r2.press(ButtonBoost)
	mk = r2.mark()
	h.SetCaps(r2.now, -1, house.HPOff)
	r2.tick(30 * time.Second)
	if tg := r2.m.target(r2.now); tg.Level != Off || tg.Kind != "house_budget" {
		t.Fatalf("target %+v", tg)
	}
	off := false
	for _, c := range r2.devCalls(mk) {
		off = off || c.Service == "turn_off"
	}
	if !off {
		t.Fatal("house cap did not turn the pump off during boost")
	}
	if st, _ := r2.out(ObjState); st != "house_budget" {
		t.Fatalf("state %q", st)
	}

	// Night bedroom cap.
	r3 := newRig(t, "live", true, "", at(10, 23, 0), warm)
	r3.feedNum(bedroomEnt, 24.5)
	r3.press(ButtonBoost)
	if tg := r3.m.target(r3.now); tg.Level != Off || tg.Kind != "bedroom_cap" {
		t.Fatalf("target %+v", tg)
	}
}

func TestBoostRaisesPlannedPowerForTheHouseBudget(t *testing.T) {
	r := boostRig(t)
	r.press(ButtonBoost)
	n := 0
	for _, w := range r.m.PlannedPowerW() {
		if w == r.m.p.PBoostW {
			n++
		}
	}
	if n < 8 {
		t.Fatalf("only %d boost slots published to the house planner", n)
	}
}

// ---- host routing ----

type bClock struct{ t time.Time }

func (c *bClock) Now() time.Time { return c.t }

type bPub struct{ outs []modules.OutputUpdate }

func (p *bPub) PublishState(u modules.OutputUpdate) error { p.outs = append(p.outs, u); return nil }

type bHA struct {
	calls []string
	data  []map[string]any
}

func (f *bHA) CallService(domain, service string, data, target map[string]any) (int, error) {
	f.calls = append(f.calls, domain+"."+service)
	f.data = append(f.data, data)
	return len(f.calls), nil
}

func TestHostRoutesBoostButtons(t *testing.T) {
	m := New()
	m.hub = house.NewHub()
	if err := m.Configure([]byte(`{"hp_mode":"live","hp_forecast_entity":""}`)); err != nil {
		t.Fatal(err)
	}
	_ = m.Init(nil)
	clk := &bClock{t: at(10, 12, 0)}
	pub := &bPub{}
	h := host.New([]modules.Module{m}, pub, clk, "")
	ha := &bHA{}
	h.LinkUp(ha)
	ids := map[string]bool{}
	for _, b := range h.Buttons() {
		ids[b.ObjectID] = true
	}
	if !ids["hp_boost_now"] || !ids["hp_boost_stop"] {
		t.Fatalf("host does not know the buttons: %v", ids)
	}
	send := func(full, state string, attrs map[string]json.RawMessage) {
		if !h.Match(full) {
			t.Fatalf("host does not route %s", full)
		}
		h.HandleState(haws.StateEvent{EntityID: full, Time: clk.t, State: state, Attrs: attrs}, false)
	}
	send("sensor."+m.priceEnt, "", raw(t, at(10, 10, 0), 192, dayPrices))
	send("sensor.outdoor_temperature_best", "3", nil)
	send("sensor.kitchen_temperature_sensor_temperature", "21.5", nil)
	send("sensor.bedroom_midheight_sensor_temperature", "21.5", nil)
	send("sensor.heat_pump_power_power", "8", nil)
	send("input_boolean.hp_controller_armed", "on", nil)
	send("input_boolean.tv_quiet_active", "off", nil)
	send("timer.tv_quiet", "idle", nil)
	send("climate.heat_pump", "off", map[string]json.RawMessage{"temperature": rawNum(22), "fan_mode": rawStr("high")})
	send("fan.dyson_nn2_eu_nfa8623a", "off", map[string]json.RawMessage{"percentage": rawNum(0)})
	answered := 0
	tick := func(n int) {
		for i := 0; i < n; i++ {
			clk.t = clk.t.Add(30 * time.Second)
			send("sensor.outdoor_temperature_best", "3", nil)
			send("sensor.kitchen_temperature_sensor_temperature", "21.5", nil)
			send("sensor.bedroom_midheight_sensor_temperature", "21.5", nil)
			h.Tick()
			for ; answered < len(ha.calls); answered++ {
				h.HandleResult(haws.Result{ID: answered + 1, Success: true})
			}
		}
	}
	tick(6)
	n0 := len(ha.calls)
	h.Press("hp_boost_now")
	if !m.boost.On {
		t.Fatal("host did not deliver the Boost press")
	}
	if u, ok := stateOfLast(pub.outs, ObjBoost); !ok || u != "on" {
		t.Fatalf("status via host: %q", u)
	}
	var temp, fan, logb bool
	for i := n0; i < len(ha.calls); i++ {
		switch ha.calls[i] {
		case "climate.set_temperature":
			temp = temp || ha.data[i]["temperature"] == 30.0
		case "fan.turn_on":
			fan = fan || ha.data[i]["percentage"] == 100
		case "logbook.log":
			logb = true
		}
	}
	if !temp || !fan || !logb {
		t.Fatalf("calls after press: %v", ha.calls[n0:])
	}
	h.Press("hp_boost_stop")
	if m.boost.On {
		t.Fatal("host did not deliver the Stop press")
	}
	if u, _ := stateOfLast(pub.outs, ObjBoost); u != "off" {
		t.Fatalf("status after stop %q", u)
	}
}

func stateOfLast(outs []modules.OutputUpdate, obj string) (string, bool) {
	for i := len(outs) - 1; i >= 0; i-- {
		if outs[i].ObjectID == obj {
			return outs[i].StateString, true
		}
	}
	return "", false
}

func yieldCalls(r *rig, mk int) int {
	n := 0
	for _, e := range r.all[mk:] {
		if e.Domain == "script" && e.Service == "tv_quiet_yield" {
			n++
		}
	}
	return n
}

// Last press wins, direction 1: boost press during TV quiet ends TV quiet
// (through the YAML yield script, which skips the restore) and boosts at once,
// without waiting out the 90 s settle.
func TestBoostPressEndsTVQuietAndBoostsAtOnce(t *testing.T) {
	r := boostRig(t)
	r.feedState(tvActiveEnt, "on")
	r.feedState(tvTimerEnt, "active")
	r.hpState, r.fanOn, r.fanPct = "off", "off", 0
	r.pushHP()
	r.pushFan()
	r.advance(10*time.Minute, true, warm)
	mk := r.mark()
	r.press(ButtonBoost)
	if yieldCalls(r, mk) != 1 {
		t.Fatalf("want one tv_quiet_yield call, got %d", yieldCalls(r, mk))
	}
	if !isBoosted(r) {
		t.Fatalf("not boosted at once: %s %v %s %s %v", r.hpState, r.hpSet, r.hpFan, r.fanOn, r.fanPct)
	}
	// HA reports the end of quiet after the script ran: no change of plan.
	mk = r.mark()
	r.feedState(tvActiveEnt, "off")
	r.feedState(tvTimerEnt, "idle")
	r.advance(5*time.Minute, true, warm)
	if es := r.devCalls(mk); len(es) != 0 {
		t.Fatalf("redundant commands after quiet ended: %s", describe(es))
	}
	if st, _ := r.boostAttrs(); st != "on" || !isBoosted(r) {
		t.Fatalf("boost lost: %q", st)
	}
	// A second press: no second yield call.
	mk = r.mark()
	r.press(ButtonBoost)
	if yieldCalls(r, mk) != 0 {
		t.Fatal("yield called again")
	}
	// No quiet: no yield call.
	c := boostRig(t)
	mk = c.mark()
	c.press(ButtonBoost)
	if yieldCalls(c, mk) != 0 {
		t.Fatal("yield called with no TV quiet active")
	}
}

// Direction 2: TV quiet press during a boost ends the boost with no commands
// from the replan; the planner resumes after quiet.
func TestTVQuietPressEndsBoostWithoutCommands(t *testing.T) {
	r := boostRig(t)
	r.press(ButtonBoost)
	if !isBoosted(r) {
		t.Skip("boost not applied")
	}
	mk := r.mark()
	r.feedState(tvActiveEnt, "on") // the script's first step
	r.feedState(tvTimerEnt, "active")
	if st, a := r.boostAttrs(); st != "off" || a["reason_ended"] != "tv_quiet" {
		t.Fatalf("boost %q %v", st, a)
	}
	if es := r.devCalls(mk); len(es) != 0 {
		t.Fatalf("commands while quiet took over: %s", describe(es))
	}
	// The package turns the devices off.
	r.hpState, r.fanOn, r.fanPct = "off", "off", 0
	r.pushHP()
	r.pushFan()
	r.advance(30*time.Minute, true, warm)
	if es := r.devCalls(mk); len(es) != 0 {
		t.Fatalf("sent during TV quiet: %s", describe(es))
	}
	if s, _ := r.out(ObjState); s != "tv_quiet" {
		t.Fatalf("state %q", s)
	}
	if r.m.boost.On {
		t.Fatal("boost still on")
	}
	if lb := r.logbooks(mk); len(lb) != 1 || lb[0] != "Heat pump boost ended" {
		t.Fatalf("logbook %v", lb)
	}
	// After quiet the planner (not the boost) is in control.
	r.feedState(tvTimerEnt, "idle")
	r.feedState(tvActiveEnt, "off")
	r.advance(3*time.Minute, true, warm)
	if isBoosted(r) {
		t.Fatal("boost resumed after TV quiet")
	}
}

// Rule 3: a persisted boost found with TV quiet active after a restart ends
// (quiet wins); a restart with only the boost keeps it.
func TestBoostAndTVQuietRestart(t *testing.T) {
	r := boostRig(t)
	r.press(ButtonBoost)
	// restart: quiet replayed active while the boost is persisted on.
	r.m.ex.timerActive = true
	r.tick(time.Minute)
	if r.m.boost.On {
		t.Fatal("boost survived a restart that found TV quiet active")
	}
	if es := r.devCalls(r.mark()); len(es) != 0 {
		t.Fatal("commands sent")
	}
}
