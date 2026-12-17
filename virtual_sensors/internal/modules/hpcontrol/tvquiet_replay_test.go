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

// 0.7.3: a persisted boost, a restart, a replayed TV-quiet "active", then the
// snapshot "inactive": the boost survives and no end-of-boost Logbook entry
// or call goes out before the link is up.
func TestReplayedTVQuietDoesNotEndPersistedBoostThroughHost(t *testing.T) {
	opts := `{"hp_mode":"live","hp_forecast_entity":""}`
	r := boostRig(t)
	r.press(ButtonBoost)
	if !r.m.boost.On {
		t.Fatal("boost not started")
	}
	b, err := r.m.Persist()
	if err != nil {
		t.Fatal(err)
	}
	m := New()
	m.hub = house.NewHub()
	if err := m.Configure([]byte(opts)); err != nil {
		t.Fatal(err)
	}
	if err := m.Init(b); err != nil {
		t.Fatal(err)
	}
	if !m.boost.On {
		t.Fatal("boost not restored")
	}
	clk := &bClock{t: r.m.boost.Until.Add(-time.Hour)}
	h := host.New([]modules.Module{m}, &bPub{}, clk, "")
	ha := &bHA{}
	send := func(full, state string, replay bool, attrs map[string]json.RawMessage) {
		h.HandleState(haws.StateEvent{EntityID: full, Time: clk.t, State: state, Attrs: attrs}, replay)
	}
	send("input_boolean.hp_controller_armed", "on", true, nil)
	send("timer.tv_quiet", "active", true, nil)
	send("input_boolean.tv_quiet_active", "on", true, nil)
	h.Tick()
	send("input_boolean.hp_controller_armed", "on", false, nil)
	send("timer.tv_quiet", "idle", false, nil)
	send("input_boolean.tv_quiet_active", "off", false, nil)
	h.Tick()
	if len(ha.calls) != 0 {
		t.Fatalf("calls before link up: %v", ha.calls)
	}
	h.LinkUp(ha)
	for i := 0; i < 4; i++ {
		clk.t = clk.t.Add(30 * time.Second)
		h.Tick()
	}
	if !m.boost.On {
		t.Fatal("replayed TV quiet ended the persisted boost")
	}
	for _, c := range ha.calls {
		if strings.HasPrefix(c, "logbook.") {
			t.Fatalf("logbook entry (boost ended?): %v", ha.calls)
		}
	}
}
