package evcontrol

import (
	"strings"
	"testing"
	"time"

	"virtual_sensors/internal/haws"
	"virtual_sensors/internal/host"
	"virtual_sensors/internal/house"
	"virtual_sensors/internal/modules"
)

// 0.7.3: the 2026-12-17 sequence through the host. A persisted Charge now, a
// restart, the warm-up's stale "disconnected" (time = the replay window
// start, hours old), a stale non-replay disconnected older than the override,
// then the live snapshot "charging". The override must stay on, no pause may
// go out, and nothing may be sent before LinkUp.
func TestRestoredChargeNowSurvivesStaleDisconnectThroughHost(t *testing.T) {
	opts := `{"ev_need_kwh":10,"ev_mode":"live"}`
	e := newEnv(t, opts, true)
	e.press(ButtonChargeNow)
	b, err := e.m.Persist()
	if err != nil {
		t.Fatal(err)
	}
	m := New()
	m.hub = house.NewHub()
	m.appendLine = func(string, []byte) error { return nil }
	if err := m.Configure([]byte(opts)); err != nil {
		t.Fatal(err)
	}
	if err := m.Init(b); err != nil {
		t.Fatal(err)
	}
	if !m.cn.On {
		t.Fatal("override not restored")
	}
	start := e.now.Add(3 * time.Hour)
	clk := &hClock{t: start}
	pub := &hPub{}
	h := host.New([]modules.Module{m}, pub, clk, "")
	ha := &hHA{}
	send := func(full, state string, tm time.Time, replay bool) {
		h.HandleState(haws.StateEvent{EntityID: full, Time: tm, State: state}, replay)
	}
	// warm-up replay: first point is stamped with the window start.
	send("sensor.loaver_status", "disconnected", start.Add(-4*time.Hour), true)
	h.Tick()
	if !m.cn.On {
		t.Fatal("replayed disconnected ended the override")
	}
	// snapshot (not a replay) whose last_changed predates the override.
	send("sensor.loaver_status", "disconnected", e.now.Add(-time.Hour), false)
	if !m.cn.On {
		t.Fatal("stale snapshot disconnected (older than the override) ended it")
	}
	send("sensor.loaver_status", "charging", e.now.Add(-time.Minute), false)
	send("sensor.loaver_power", "7.1", start, false)
	h.Tick()
	if len(ha.calls) != 0 {
		t.Fatalf("service calls before LinkUp: %v", ha.calls)
	}
	h.LinkUp(ha)
	for i := 0; i < 8; i++ {
		clk.t = clk.t.Add(30 * time.Second)
		h.Tick()
	}
	if !m.cn.On {
		t.Fatal("override ended")
	}
	for _, c := range ha.calls {
		if strings.Contains(c, "pause") {
			t.Fatalf("pause sent: %v", ha.calls)
		}
	}
	// A genuine live disconnect after start-up still ends it.
	clk.t = clk.t.Add(time.Minute)
	send("sensor.loaver_status", "disconnected", clk.t, false)
	if m.cn.On {
		t.Fatal("live disconnect did not end the override")
	}
}
