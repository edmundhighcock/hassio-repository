package evcontrol

import (
	"encoding/json"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"virtual_sensors/internal/house"
	"virtual_sensors/internal/modules"
	"virtual_sensors/internal/modules/hotwater"
	"virtual_sensors/internal/modules/hwcontrol/planner"
)

// Name is the module's registry key.
const Name = "ev_control"

// ButtonReplan is the object id of the "Replan EV" button.
const ButtonReplan = "replan_ev"

// Charge-now override (0.6.15): button.ev_charge_now / button.ev_charge_now_stop
// and the status sensor.ev_charge_now. Object ids carry no domain prefix: the
// host routes presses by object id (host.Press).
const (
	ButtonChargeNow     = "ev_charge_now"
	ButtonChargeNowStop = "ev_charge_now_stop"
	ObjChargeNow        = "ev_charge_now"
	// DefaultChargeNowHours is the override's timeout when
	// ev_charge_now_hours is absent.
	DefaultChargeNowHours = 12.0
	// DefaultFullConfirm: "completed" must hold this long (0.6.16) before the
	// car counts as full. DefaultFullClear: awaiting_start / ready_to_charge
	// must hold this long to clear a full flag.
	DefaultFullConfirm = 10 * time.Minute
	DefaultFullClear   = 5 * time.Minute
	// drawKW / drawA: charger draw above either means the car is not done.
	drawKW = 0.1
	drawA  = 1.0
)

// Output object ids (sensor.<id>).
const (
	ObjState     = "ev_controller_state"
	ObjPlan      = "ev_plan"
	ObjWould     = "ev_would_command"
	ObjGuard     = "ev_guard_limit_a"
	ObjBreaches  = "ev_guard_breaches_tonight"
	ObjSaving    = "ev_shadow_saving"
	ObjHeartbeat = "ev_controller_heartbeat"
	hwPlanEntity = "hot_water_controller_plan"
	gridEntity   = "grid_meter_power"
	hpEntity     = "heat_pump_power_power"
)

// SessionsDir is where the per-session evaluation lines go.
const SessionsDir = "/data/evcontrol"

func init() {
	modules.Register(Name, func() modules.Module { return New() })
}

type options struct {
	Prefix     *string  `json:"ev_entity_prefix"`
	Departure  *string  `json:"ev_departure"`
	NeedKWh    *float64 `json:"ev_need_kwh"`
	MinA       *int     `json:"ev_min_a"`
	MaxA       *int     `json:"ev_max_a"`
	BudgetA    *float64 `json:"ev_phase_budget_a"`
	HouseBaseA *float64 `json:"ev_house_base_a"`
	MinBlock   *int     `json:"ev_min_block_min"`
	HeaterA    *float64 `json:"ev_heater_phase_a"`
	HPA        *float64 `json:"ev_hp_phase_a"`
	PriceEnt   *string  `json:"hwc_price_entity"`
	AdderOre   *float64 `json:"hwc_price_adder_ore"`
	VAT        *float64 `json:"hwc_vat_factor"`
	Mode       *string  `json:"ev_mode"`
	Notify     *string  `json:"ev_notify_service"`
	ChargerID  *string  `json:"ev_charger_id"`
	FuseA      *float64 `json:"ev_fuse_a"`
	Derate     *float64 `json:"ev_derate"`
	EqEntity   *string  `json:"ev_equalizer_entity"`
	EqOnline   *string  `json:"ev_equalizer_online_entity"`
	EqFreshMin *int     `json:"ev_equalizer_fresh_min"`
	ChargeNowH *float64 `json:"ev_charge_now_hours"`
	FullConfM  *int     `json:"ev_full_confirm_min"`
	FullClrM   *int     `json:"ev_full_clear_min"`
}

// persisted is the module's restart state.
type persisted struct {
	Session *session          `json:"session,omitempty"`
	Prices  map[int64]float64 `json:"prices,omitempty"` // quarter start (unix) -> SEK/kWh ex VAT
	Sum     savingTotals      `json:"totals"`
	Exec    *execPersist      `json:"exec,omitempty"`
	Full    bool              `json:"car_full,omitempty"`
	CN      *cnPersist        `json:"charge_now,omitempty"`
}

// cnPersist is the charge-now override's restart state.
type cnPersist struct {
	On          bool      `json:"on"`
	Since       time.Time `json:"since"`
	Until       time.Time `json:"until"`
	Kicked      bool      `json:"kicked,omitempty"`
	EndedReason string    `json:"ended_reason,omitempty"`
	EndedAt     time.Time `json:"ended_at,omitempty"`
	Note        string    `json:"note,omitempty"`
}

type savingTotals struct {
	Sessions int     `json:"sessions"`
	SavingKr float64 `json:"saving_kr"`
	ActualKr float64 `json:"actual_kr"`
	PlanKr   float64 `json:"plan_kr"`
}

// session is one plug-in to unplug.
type session struct {
	PlugIn       time.Time         `json:"plug_in"`
	Departure    time.Time         `json:"departure"`
	QuarterKW    map[int64]float64 `json:"quarter_kwh"` // quarter start -> kWh actually delivered
	Breaches     int               `json:"breaches"`
	FirstPlan    *planSummary      `json:"first_plan,omitempty"`
	DeliveredKWh float64           `json:"delivered_kwh"`
}

type planSummary struct {
	PlannedKWh float64 `json:"planned_kwh"`
	NeedKWh    float64 `json:"need_kwh"`
	Feasible   bool    `json:"feasible"`
	CostKr     float64 `json:"cost_kr"`
}

// Module is the ev_control module (shadow only).
type Module struct {
	p        Params
	prefix   string
	depHHMM  int // minutes after local midnight
	priceEnt string

	// readings
	status      string
	statusOK    bool
	evKW        float64
	evKWAt      time.Time
	sessionKWh  float64
	gridW, hpW  float64
	gridOK      bool
	residualW   float64
	hwOff       []period
	hwPlanKnown bool
	prices      map[int64]float64
	now         time.Time

	// full: the car is confirmed full. The planner does not know the car's
	// state of charge, so Easee's "completed" is taken at its word, but only
	// once it has stayed "completed" for fullConfirm with no charger draw
	// (0.6.16: the Zoe flashes "completed" for seconds mid-session). Then:
	// need 0, no slots, no start/resume commands. Cleared by "disconnected"
	// or when the car asks to charge (awaiting_start / ready_to_charge for
	// fullClear). A car that starts charging by itself (preheat) is neither
	// paused nor throttled; we only keep guarding currents.
	full bool
	// doneSince: when the current uninterrupted "completed" (with no draw)
	// began; zero = no confirmation pending. askSince: while full, when the
	// current awaiting_start / ready_to_charge run began. Neither is
	// persisted: a restart restarts both clocks (never latches full wrongly;
	// at worst it delays confirming by one fullConfirm).
	doneSince, askSince time.Time
	fullConfirm         time.Duration
	fullClear           time.Duration
	lastReason          string

	// charge-now override (0.6.15). While on, the plan's slots are ignored
	// and the charger is driven at the highest current the phase guard
	// allows (the guard stays in force). Ends on completed, disconnected,
	// the timeout or the Stop button.
	cn      cnPersist
	cnHours float64
	cnPub   string // last published status payload

	sess                 *session
	totals               savingTotals
	plan                 Result
	havePlan             bool
	lastPlanAt           time.Time
	guard                GuardOut
	haveGuard            bool
	inBreach             bool
	lastGuardPub         time.Time
	lastLimit            int
	lastWould, lastState string
	lastWouldState       string

	sessionsPath string
	appendLine   func(path string, b []byte) error
	lastSaving   *sessionResult

	x            exec
	lastArmedPub string
	lastHB       time.Time
	eqA          [3]float64
	eqAt         time.Time
	eqOK         bool
	eqOnline     bool
	eqEnt, eqOnE string
	eqFresh      time.Duration
	chargerA     float64
	chargerAOK   bool

	hub *house.Hub
}

// DefaultEqFresh is the Equalizer freshness window. The Equalizer's
// attributes update ON CHANGE only, so a steady house is silent for
// minutes; the rule is "online AND last update inside this window", and the
// window is generous (15 min). The house planner reads the guard's
// measurement, so it uses this same rule.
const DefaultEqFresh = 15 * time.Minute

// eqIsFresh is the one Equalizer freshness rule.
func (m *Module) eqIsFresh(now time.Time) bool {
	return EqualizerFresh(m.eqOK, m.eqOnline, m.eqAt, now, m.eqFresh)
}

// EqualizerFresh: a reading is usable when it parsed (ok), the Equalizer
// reports online, and it was last updated less than window ago.
func EqualizerFresh(ok, online bool, at, now time.Time, window time.Duration) bool {
	return ok && online && now.Sub(at) < window
}

// forecastMaxAge: the house planner's forecast is refreshed every minute;
// one this old is not used and the static assumptions apply.
const forecastMaxAge = 30 * time.Minute

// houseLoad is the house planner's forecast of the non-EV load per phase
// (amps) for slot t; ok=false when there is none.
func (m *Module) houseLoad(t time.Time) ([3]float64, bool) {
	return m.hub.NonEVLoadA(m.now, t, forecastMaxAge)
}

type period struct{ start, end time.Time }

// New returns a module with defaults applied.
func New() *Module {
	m := &Module{p: DefaultParams(), prefix: "loaver", depHHMM: 6*60 + 30,
		priceEnt: "nordpool_kwh_se3_sek_3_06_0", cnHours: DefaultChargeNowHours, prices: map[int64]float64{},
		fullConfirm: DefaultFullConfirm, fullClear: DefaultFullClear,
		sessionsPath: filepath.Join(SessionsDir, "sessions.jsonl"), appendLine: appendFile,
		x: newExec(), hub: house.Default, eqEnt: "equalizer_current", eqOnE: "binary_sensor.equalizer_online", eqFresh: DefaultEqFresh}
	return m
}

func appendFile(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(b)
	return err
}

// Name implements modules.Module.
func (m *Module) Name() string { return Name }

func (m *Module) ent(s string) string { return m.prefix + "_" + s }

// Inputs implements modules.Module.
func (m *Module) Inputs() []modules.InputSpec {
	return []modules.InputSpec{
		{EntityID: m.ent("status"), Attributes: []string{"id"}}, {EntityID: m.ent("power")}, {EntityID: m.ent("session_energy")},
		{EntityID: m.ent("current")}, {EntityID: ArmedEntity},
		{EntityID: m.eqEnt, Attributes: []string{"state_currentL1", "state_currentL2", "state_currentL3"}}, {EntityID: m.eqOnE},
		{EntityID: gridEntity}, {EntityID: hpEntity},
		{EntityID: hotwater.OutPowerObjectID},
		{EntityID: hwPlanEntity, Attributes: []string{"periods", "valid_until"}},
		{EntityID: m.priceEnt, Attributes: []string{"today", "tomorrow", "raw_today", "raw_tomorrow", "tomorrow_valid"}},
	}
}

// Outputs implements modules.Module.
func (m *Module) Outputs() []modules.OutputSpec {
	mk := func(obj, name, unit, class string) modules.OutputSpec {
		return modules.OutputSpec{ObjectID: obj, UniqueID: "virtual_sensors_" + obj, Name: name, Unit: unit, StateClass: class, HasAttributes: true}
	}
	return []modules.OutputSpec{
		mk(ObjState, "EV controller state", "", ""),
		mk(ObjPlan, "EV plan", "kWh", ""),
		mk(ObjWould, "EV would command", "", ""),
		mk(ObjGuard, "EV guard limit", "A", "measurement"),
		mk(ObjBreaches, "EV guard breaches tonight", "", "measurement"),
		mk(ObjSaving, "EV shadow saving", "kr", ""),
		mk(ObjMode, "EV controller mode", "", ""),
		mk(ObjArmed, "EV controller armed", "", ""),
		mk(ObjLastCmd, "EV last command", "", ""),
		mk(ObjLimitForce, "EV limit in force", "A", "measurement"),
		mk(ObjHeartbeat, "EV controller heartbeat", "s", ""),
		mk(ObjChargeNow, "EV charge now", "", ""),
	}
}

// Configure implements modules.Configurable. Every key optional; out of
// range falls back to the default (logged).
func (m *Module) Configure(raw []byte) error {
	var o options
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &o); err != nil {
			return err
		}
	}
	p := DefaultParams()
	var msgs []string
	if o.Prefix != nil && *o.Prefix != "" {
		m.prefix = *o.Prefix
	}
	if o.Departure != nil {
		if v, ok := parseHHMM(*o.Departure); ok {
			m.depHHMM = v
		} else {
			msgs = append(msgs, "option ev_departure does not parse; default applied")
		}
	}
	if o.NeedKWh != nil && *o.NeedKWh > 0 && *o.NeedKWh <= 100 {
		p.NeedKWh = *o.NeedKWh
	}
	if o.MinA != nil && *o.MinA >= 6 && *o.MinA <= 32 {
		p.MinA = float64(*o.MinA)
	}
	if o.MaxA != nil && *o.MaxA >= 6 && *o.MaxA <= 32 {
		p.MaxA = float64(*o.MaxA)
	}
	if o.BudgetA != nil && *o.BudgetA > 0 && *o.BudgetA <= 63 {
		p.BudgetA = *o.BudgetA
	}
	if o.HouseBaseA != nil && *o.HouseBaseA >= 0 && *o.HouseBaseA <= 20 {
		p.HouseBaseA = *o.HouseBaseA
	}
	if o.MinBlock != nil && *o.MinBlock >= 0 && *o.MinBlock <= 240 {
		p.MinBlock = time.Duration(*o.MinBlock) * time.Minute
	}
	if o.HeaterA != nil && *o.HeaterA >= 0 && *o.HeaterA <= 20 {
		p.HeaterA = *o.HeaterA
	}
	if o.HPA != nil && *o.HPA >= 0 && *o.HPA <= 20 {
		p.HPA = *o.HPA
	}
	if o.PriceEnt != nil && *o.PriceEnt != "" {
		m.priceEnt = strings.TrimPrefix(*o.PriceEnt, "sensor.")
	}
	if o.AdderOre != nil {
		p.Price.AdderOre = *o.AdderOre
	}
	if o.VAT != nil && *o.VAT > 0 {
		p.Price.VAT = *o.VAT
	}
	x := newExec()
	x.live = o.Mode != nil && *o.Mode == "live"
	if o.Notify != nil && strings.HasPrefix(*o.Notify, "notify.") {
		x.notify = *o.Notify
	}
	if o.ChargerID != nil {
		x.chargerOpt = strings.TrimSpace(*o.ChargerID)
	}
	// ev_limit_ttl_min and ev_stale_after_min (removed in 0.6.17) are
	// tolerated if still present in the saved options: they are ignored.
	if o.FuseA != nil {
		if *o.FuseA >= 6 && *o.FuseA <= 63 {
			p.FuseA = *o.FuseA
		} else {
			msgs = append(msgs, "option ev_fuse_a out of range 6..63; default applied")
		}
	}
	if o.Derate != nil {
		if *o.Derate > 0 && *o.Derate <= 1 {
			p.Derate = *o.Derate
		} else {
			msgs = append(msgs, "option ev_derate out of range (0,1]; default applied")
		}
	}
	if o.EqEntity != nil && *o.EqEntity != "" {
		m.eqEnt = strings.TrimPrefix(*o.EqEntity, "sensor.")
	}
	if o.EqOnline != nil && *o.EqOnline != "" {
		m.eqOnE = *o.EqOnline
	}
	if o.EqFreshMin != nil && *o.EqFreshMin >= 1 && *o.EqFreshMin <= 60 {
		m.eqFresh = time.Duration(*o.EqFreshMin) * time.Minute
	}
	m.cnHours = DefaultChargeNowHours
	if o.ChargeNowH != nil {
		if *o.ChargeNowH >= 0.1 && *o.ChargeNowH <= 48 {
			m.cnHours = *o.ChargeNowH
		} else {
			msgs = append(msgs, "option ev_charge_now_hours out of range 0.1..48; default applied")
		}
	}
	m.fullConfirm, m.fullClear = DefaultFullConfirm, DefaultFullClear
	if o.FullConfM != nil {
		if *o.FullConfM >= 1 && *o.FullConfM <= 120 {
			m.fullConfirm = time.Duration(*o.FullConfM) * time.Minute
		} else {
			msgs = append(msgs, "option ev_full_confirm_min out of range 1..120; default applied")
		}
	}
	if o.FullClrM != nil {
		if *o.FullClrM >= 1 && *o.FullClrM <= 120 {
			m.fullClear = time.Duration(*o.FullClrM) * time.Minute
		} else {
			msgs = append(msgs, "option ev_full_clear_min out of range 1..120; default applied")
		}
	}
	m.x = x
	if p.MaxA < p.MinA {
		msgs = append(msgs, "ev_max_a < ev_min_a; defaults applied")
		p.MinA, p.MaxA = 6, 16
	}
	for _, s := range msgs {
		log.Printf("%s: %s", Name, s)
	}
	m.p = p
	return nil
}

func parseHHMM(s string) (int, bool) {
	var h, mi int
	if n, err := fmt.Sscanf(strings.TrimSpace(s), "%d:%d", &h, &mi); err != nil || n != 2 || h < 0 || h > 23 || mi < 0 || mi > 59 {
		return 0, false
	}
	return h*60 + mi, true
}

// Init implements modules.Module.
func (m *Module) Init(b []byte) error {
	if len(b) > 0 {
		var ps persisted
		if err := json.Unmarshal(b, &ps); err != nil {
			log.Printf("%s: persisted state unreadable (%v); starting fresh", Name, err)
		} else {
			m.sess, m.totals, m.full = ps.Session, ps.Sum, ps.Full
			if ps.Exec != nil {
				m.x.st = *ps.Exec
			}
			if ps.CN != nil {
				m.cn = *ps.CN
				if m.cn.On {
					log.Printf("%s: charge now override restored, until %s", Name, m.cn.Until.Format(time.RFC3339))
				}
			}
			if ps.Prices != nil {
				m.prices = ps.Prices
			}
		}
	}
	if m.x.live {
		log.Printf("%s: mode live (needs %s on too)", Name, ArmedEntity)
	} else {
		log.Printf("%s: mode shadow: reads Home Assistant, publishes sensors, calls no service", Name)
	}
	return nil
}

// Persist implements modules.Module.
func (m *Module) Persist() ([]byte, error) {
	return json.Marshal(persisted{Session: m.sess, Prices: m.prices, Sum: m.totals, Exec: &m.x.st, Full: m.full, CN: &m.cn})
}

// InitialStates implements modules.InitialStater.
func (m *Module) InitialStates() []modules.OutputUpdate { return m.publishAll(m.now, true) }

func (m *Module) hwOn(t time.Time) bool {
	if !m.hwPlanKnown {
		return true
	}
	for _, p := range m.hwOff {
		if !t.Before(p.start) && t.Before(p.end) {
			return false
		}
	}
	return true
}

func (m *Module) priceList() []planner.Price {
	out := make([]planner.Price, 0, len(m.prices))
	for k, v := range m.prices {
		out = append(out, planner.Price{Start: time.Unix(k, 0), Dur: quarter, SEK: v})
	}
	return out
}

func (m *Module) plugged() bool {
	switch m.status {
	case "awaiting_start", "awaiting_authorization", "ready_to_charge", "charging", "completed":
		return true
	}
	return false
}

// nextDeparture is the first departure time strictly after t.
func (m *Module) nextDeparture(t time.Time) time.Time {
	l := t.In(m.p.Loc)
	d := time.Date(l.Year(), l.Month(), l.Day(), m.depHHMM/60, m.depHHMM%60, 0, 0, m.p.Loc)
	if !d.After(t) {
		d = time.Date(l.Year(), l.Month(), l.Day()+1, m.depHHMM/60, m.depHHMM%60, 0, 0, m.p.Loc)
	}
	return d
}

// OnStateUpdate implements modules.Module.
func (m *Module) OnStateUpdate(u modules.StateUpdate) []modules.OutputUpdate {
	if u.Time.After(m.now) {
		m.now = u.Time
	}
	var outs []modules.OutputUpdate
	replan := false
	switch u.EntityID {
	case m.ent("status"):
		was := m.plugged()
		m.integrate(u.Time)
		if raw, ok := u.Attrs["id"]; ok {
			var id string
			if json.Unmarshal(raw, &id) == nil && id != "" {
				m.x.chargerID = id
			}
		}
		m.status, m.statusOK = u.State, u.Available || u.State != ""
		if u.State == "unavailable" || u.State == "unknown" {
			m.statusOK = false
			m.status = ""
		}
		now := m.plugged()
		if m.status == "disconnected" {
			// 0.7.3: only a genuine, current disconnect clears the latches.
			// A replayed history point (the warm-up's first point carries the
			// window start as its time, hours old) must not: it ended a
			// restored Charge now one second after start-up on 2026-12-17.
			if !u.Replay && m.full {
				log.Printf("%s: charger disconnected: full flag cleared", Name)
				m.full = false
			}
			// An event older than the override itself cannot end it either
			// (a stale snapshot last_changed; the override can only start
			// while the car is connected).
			if m.cn.On && !u.Replay && !u.Time.Before(m.cn.Since) {
				outs = append(outs, m.endChargeNow(u.Time, "disconnected", "car disconnected")...)
				replan = true
			}
		}
		m.trackStatus(u.Time, u.Replay)
		o2, r2 := m.checkFull(u.Time)
		outs, replan = append(outs, o2...), replan || r2
		switch {
		case now && !was:
			m.startSession(u.Time)
			replan = true
		case !now && was:
			outs = append(outs, m.endSession(u.Time)...)
		}
	case m.ent("power"):
		m.integrate(u.Time)
		if u.Available {
			m.evKW = u.Value
		} else {
			m.evKW = 0
		}
		m.evKWAt = u.Time
		m.noteDraw(u.Time)
		outs = append(outs, m.runGuard(u.Time)...)
	case m.ent("session_energy"):
		if u.Available {
			m.sessionKWh = u.Value
			if m.sess != nil {
				m.sess.DeliveredKWh = u.Value
			}
		}
	case ArmedEntity:
		m.x.armedKey = u.State == "on"
	case m.ent("current"):
		m.chargerA, m.chargerAOK = u.Value, u.Available
		m.noteDraw(u.Time)
	case m.eqEnt:
		ok := u.Available
		var a [3]float64
		for i, k := range []string{"state_currentL1", "state_currentL2", "state_currentL3"} {
			raw, has := u.Attrs[k]
			if !has || json.Unmarshal(raw, &a[i]) != nil {
				ok = false
			}
		}
		if ok {
			m.eqA, m.eqAt, m.eqOK = a, u.Time, true
		}
		outs = append(outs, m.runGuard(u.Time)...)
	case m.eqOnE:
		m.eqOnline = u.State == "on"
		outs = append(outs, m.runGuard(u.Time)...)
	case gridEntity:
		m.gridW, m.gridOK = u.Value, u.Available
		outs = append(outs, m.runGuard(u.Time)...)
	case hpEntity:
		if u.Available {
			m.hpW = u.Value
		}
	case hotwater.OutPowerObjectID:
		if u.Available {
			m.residualW = u.Value
		}
	case hwPlanEntity:
		if m.parseHWPlan(u) {
			replan = true
		}
	case m.priceEnt:
		if len(u.Attrs) > 0 {
			for _, pr := range planner.ParseNordpool(u.Attrs, u.Time, m.p.Loc) {
				for k := 0; k < int(pr.Dur/quarter); k++ {
					m.prices[pr.Start.Add(time.Duration(k)*quarter).Unix()] = pr.SEK
				}
			}
			m.prunePrices(u.Time)
			replan = true
		}
	default:
		return nil
	}
	if replan {
		m.replan(u.Time)
	}
	return append(outs, m.publishAll(u.Time, replan)...)
}

// drawing: the charger is delivering current (power or current reading).
func (m *Module) drawing() bool {
	return m.evKW > drawKW || (m.chargerAOK && m.chargerA >= drawA)
}

// noteDraw restarts a pending full confirmation when the charger draws.
func (m *Module) noteDraw(t time.Time) {
	if !m.doneSince.IsZero() && m.drawing() {
		m.doneSince = t
	}
}

func askingToCharge(s string) bool { return s == "awaiting_start" || s == "ready_to_charge" }

// trackStatus maintains the two debounce clocks from the latest status.
// A replayed (history) status does not start a clock; the next tick does,
// so a restart never counts time it did not observe.
func (m *Module) trackStatus(t time.Time, replay bool) {
	if m.status != "completed" || m.full {
		m.doneSince = time.Time{}
	} else if m.doneSince.IsZero() && !replay {
		m.doneSince = t
	}
	if !m.full || !askingToCharge(m.status) {
		m.askSince = time.Time{}
	} else if m.askSince.IsZero() && !replay {
		m.askSince = t
	}
}

// checkFull confirms full (completed held for fullConfirm without draw) or
// clears it (asking to charge held for fullClear). Returns whether to replan.
func (m *Module) checkFull(t time.Time) (outs []modules.OutputUpdate, replan bool) {
	if m.status == "completed" && !m.full && !m.doneSince.IsZero() && m.plugged() {
		if m.drawing() {
			m.doneSince = t
		} else if t.Sub(m.doneSince) >= m.fullConfirm {
			m.full, m.doneSince = true, time.Time{}
			log.Printf("%s: charger completed for %s with no draw: car confirmed full until unplugged or it asks to charge", Name, m.fullConfirm)
			m.logbookOnly("full", "EV car full", fmt.Sprintf("The charger has read completed for %d min with no current: the car is treated as full.", int(m.fullConfirm.Minutes())))
			outs = append(outs, m.endChargeNow(t, "completed", "car confirmed full")...)
			replan = true
		}
	}
	if m.full && !m.askSince.IsZero() && askingToCharge(m.status) && t.Sub(m.askSince) >= m.fullClear {
		m.full, m.askSince = false, time.Time{}
		m.x.pauseAt = time.Time{}
		log.Printf("%s: charger reads %s for %s while marked full: full cleared, replanning", Name, m.status, m.fullClear)
		m.logbookOnly("full_cleared", "EV car no longer full", fmt.Sprintf("The charger has read %s for %d min: the car is asking to charge, so the full flag is cleared and charging is planned again.", m.status, int(m.fullClear.Minutes())))
		replan = true
	}
	return outs, replan
}

// pendingNote is the state-reason text for a running debounce, or "".
func (m *Module) pendingNote(now time.Time) string {
	min := func(since time.Time, of time.Duration) string {
		return fmt.Sprintf("%d/%d min", int(now.Sub(since).Minutes()), int(of.Minutes()))
	}
	switch {
	case !m.full && m.status == "completed" && !m.doneSince.IsZero():
		return "completed — confirming full (" + min(m.doneSince, m.fullConfirm) + ")"
	case m.full && askingToCharge(m.status) && !m.askSince.IsZero():
		return "car full but " + m.status + " — confirming it wants to charge (" + min(m.askSince, m.fullClear) + ")"
	}
	return ""
}

func (m *Module) prunePrices(now time.Time) {
	cut := now.Add(-72 * time.Hour).Unix()
	for k := range m.prices {
		if k < cut {
			delete(m.prices, k)
		}
	}
}

func (m *Module) parseHWPlan(u modules.StateUpdate) bool {
	raw, ok := u.Attrs["periods"]
	if !ok {
		return false
	}
	var rows []struct{ Start, End string }
	if json.Unmarshal(raw, &rows) != nil {
		return false
	}
	var off []period
	for _, r := range rows {
		s, e1 := time.Parse(time.RFC3339, r.Start)
		e, e2 := time.Parse(time.RFC3339, r.End)
		if e1 == nil && e2 == nil {
			off = append(off, period{s, e})
		}
	}
	changed := !m.hwPlanKnown || len(off) != len(m.hwOff)
	if !changed {
		for i := range off {
			if off[i] != m.hwOff[i] {
				changed = true
			}
		}
	}
	m.hwOff, m.hwPlanKnown = off, true
	return changed
}

func (m *Module) startSession(t time.Time) {
	if m.sess != nil && m.sess.Departure.After(t) {
		return // re-connected within the same night: keep the session
	}
	m.sess = &session{PlugIn: t, Departure: m.nextDeparture(t), QuarterKW: map[int64]float64{}}
	m.sess.DeliveredKWh = 0
}

// integrate attributes the held EV power since the last reading to
// quarter-hour slots of the open session (hold-last, capped at 30 min).
func (m *Module) integrate(t time.Time) {
	if m.sess != nil && !m.evKWAt.IsZero() && t.After(m.evKWAt) && m.evKW > 0 {
		from, to := m.evKWAt, t
		if to.Sub(from) > 30*time.Minute {
			to = from.Add(30 * time.Minute)
		}
		for s := from; s.Before(to); {
			q := s.Truncate(quarter)
			e := q.Add(quarter)
			if e.After(to) {
				e = to
			}
			m.sess.QuarterKW[q.Unix()] += m.evKW * e.Sub(s).Hours()
			s = e
		}
	}
	if t.After(m.evKWAt) {
		m.evKWAt = t
	}
}

type sessionResult struct {
	PlugIn, Departure time.Time
	DeliveredKWh      float64
	ActualKr, PlanKr  float64
	PlanFinished      bool
	Breaches          int
	SavingKr          float64
}

func (m *Module) endSession(t time.Time) []modules.OutputUpdate {
	s := m.sess
	if s == nil {
		return nil
	}
	kwh := 0.0
	actual := 0.0
	for q, e := range s.QuarterKW {
		kwh += e
		if sek, ok := m.prices[q]; ok {
			actual += e * m.p.Price.AllInOre(sek) / 100
		}
	}
	if kwh < 0.05 {
		m.sess = nil
		return nil
	}
	planKr, _ := CostOfKWh(kwh, s.PlugIn, s.Departure, m.priceList(), m.hwOn, m.p)
	fin := s.FirstPlan != nil && s.FirstPlan.Feasible
	r := sessionResult{PlugIn: s.PlugIn, Departure: s.Departure, DeliveredKWh: kwh, ActualKr: actual,
		PlanKr: planKr, PlanFinished: fin, Breaches: s.Breaches, SavingKr: actual - planKr}
	m.totals.Sessions++
	m.totals.SavingKr += r.SavingKr
	m.totals.ActualKr += actual
	m.totals.PlanKr += planKr
	m.lastSaving = &r
	line, _ := json.Marshal(map[string]any{
		"plug_in": r.PlugIn.Format(time.RFC3339), "departure": r.Departure.Format(time.RFC3339),
		"unplug": t.Format(time.RFC3339), "delivered_kwh": round(kwh, 2), "actual_cost_kr": round(actual, 2),
		"plan_cost_kr": round(planKr, 2), "saving_kr": round(r.SavingKr, 2),
		"plan_finishes_by_departure": fin, "guard_breaches": r.Breaches,
	})
	if err := m.appendLine(m.sessionsPath, append(line, '\n')); err != nil {
		log.Printf("%s: could not append session line: %v", Name, err)
	}
	m.sess = nil
	m.havePlan = false
	return nil
}

func round(v float64, n int) float64 { p := math.Pow10(n); return math.Round(v*p) / p }

func (m *Module) replan(now time.Time) {
	m.lastPlanAt = now
	if m.full && m.plugged() {
		// Car full: nothing to plan. Feasible, so nothing reads as a failure.
		m.plan = Result{Feasible: true}
		m.havePlan = true
		return
	}
	if m.sess == nil || !m.plugged() || len(m.prices) == 0 {
		m.havePlan = false
		return
	}
	m.plan = Plan(Input{Now: now, Departure: m.sess.Departure, DeliveredKWh: m.sessionKWh,
		Prices: m.priceList(), HotWaterOn: m.hwOn, LoadA: m.houseLoad}, m.p)
	m.havePlan = true
	if m.sess.FirstPlan == nil || !m.plan.AwaitingPrices {
		// The plan for the "would it have finished" record is made for the
		// FULL need from plug-in, and is the final one made once prices
		// are complete (overwritten on each replan except while awaiting).
		full := Plan(Input{Now: m.sess.PlugIn, Departure: m.sess.Departure, Prices: m.priceList(), HotWaterOn: m.hwOn, LoadA: m.houseLoad}, m.p)
		if full.AwaitingPrices && m.sess.FirstPlan != nil {
			return
		}
		m.sess.FirstPlan = &planSummary{PlannedKWh: full.PlannedKWh, NeedKWh: full.NeedKWh, Feasible: full.Feasible, CostKr: full.CostKr}
	}
}

func (m *Module) runGuard(t time.Time) []modules.OutputUpdate {
	eqFresh := m.eqIsFresh(t)
	if !m.gridOK && !eqFresh {
		return nil
	}
	g := Guard(GuardIn{GridW: m.gridW, EVkW: m.evKW, HPW: m.hpW, ImmersionOn: m.residualW >= 1500,
		EqA: m.eqA, EqOK: eqFresh, ChargerA: m.chargerA, ChargerOK: m.chargerAOK}, m.p)
	m.guard, m.haveGuard = g, true
	// The house planner's live data: the guard's per-phase current, the
	// Equalizer when fresh, else the grid-power estimate.
	m.hub.PublishMeasure(house.Measure{At: t, PhaseA: g.PhaseA, EVA: g.EVA, Measured: g.Measured})
	if g.Breach && !m.inBreach && m.sess != nil {
		m.sess.Breaches++
	}
	m.inBreach = g.Breach
	return nil
}

// Buttons implements modules.Buttoned.
func (m *Module) Buttons() []modules.ButtonSpec {
	return []modules.ButtonSpec{
		{ObjectID: ButtonReplan, UniqueID: "virtual_sensors_" + ButtonReplan, Name: "Replan EV"},
		{ObjectID: ButtonChargeNow, UniqueID: "virtual_sensors_button_" + ButtonChargeNow, Name: "Charge car now"},
		{ObjectID: ButtonChargeNowStop, UniqueID: "virtual_sensors_button_" + ButtonChargeNowStop, Name: "Stop charge now"},
	}
}

// OnButton implements modules.Buttoned. Replan: replan now (with no session
// or no prices replan just clears the plan, so a press is harmless).
// Charge now / Stop: the override (see startChargeNow, endChargeNow).
func (m *Module) OnButton(objectID string, now time.Time) []modules.OutputUpdate {
	if now.After(m.now) {
		m.now = now
	}
	switch objectID {
	case ButtonReplan:
		log.Printf("%s: replan requested (button)", Name)
		m.replan(now)
		return m.publishAll(now, true)
	case ButtonChargeNow:
		outs := m.startChargeNow(now)
		return append(outs, m.publishAll(now, true)...)
	case ButtonChargeNowStop:
		// Stop means "stop forcing": it always hands back to normal
		// operation, whether or not the override was still on (it may have
		// ended on its own). It does NOT clear full (that clears by rule:
		// the car asking to charge for ev_full_clear_min). Replan and one
		// control pass run at once, with the pause hold-back lifted.
		var outs []modules.OutputUpdate
		if m.cn.On {
			outs = m.endChargeNow(now, "stopped", "Stop pressed")
		} else {
			log.Printf("%s: charge now stop pressed with the override already off; replanning", Name)
			m.cn.Note = "stop pressed; override was already off, planning re-run"
			if m.full {
				m.cn.Note += "; car still marked full (clears when it asks to charge)"
			}
		}
		m.x.pauseAt = time.Time{}
		m.replan(now)
		m.control(now)
		return append(outs, m.publishAll(now, true)...)
	}
	return nil
}

// logbookOnly writes a Logbook entry (no phone push) through the same
// logbook.log path as the controller alerts.
func (m *Module) logbookOnly(kind, title, text string) {
	m.x.notifyC++
	m.x.effects = append(m.x.effects, modules.Effect{Kind: modules.EffectCallService, Domain: "logbook", Service: "log",
		Data: map[string]any{"name": title, "message": text, "entity_id": "sensor." + ObjChargeNow}, CorrID: corrNotify + m.x.notifyC, Tag: "ev_controller_" + kind})
}

func (m *Module) chargeNowHours() time.Duration {
	h := m.cnHours
	if h <= 0 {
		h = DefaultChargeNowHours
	}
	return time.Duration(h * float64(time.Hour))
}

// startChargeNow turns the override on. Not connected: log and leave a reason
// on the status sensor, nothing else. While full: the press is the user's
// explicit wish, so the full flag is cleared for this session (a fresh
// "completed" ends the override and sets it again).
func (m *Module) startChargeNow(now time.Time) []modules.OutputUpdate {
	if !m.plugged() {
		log.Printf("%s: charge now pressed but the car is not connected (status %q); nothing done", Name, m.status)
		m.cn.Note = "not started: car not connected"
		return nil
	}
	if m.disarmed() {
		// Stage B: do not pretend. Nothing is started while the controller
		// is disarmed (or not live): no override, and the user is told.
		log.Printf("%s: charge now pressed while disarmed: nothing started", Name)
		m.cn.Note = "not started: controller disarmed"
		m.notifyNow("charge_now_disarmed", "EV charge now not started", "The EV controller is disarmed, so Charge now did nothing: no charging was started. Arm it (input_boolean.ev_controller_armed) or start the charger yourself.")
		return nil
	}
	was := m.cn.On
	m.cn.On = true
	m.cn.Until = now.Add(m.chargeNowHours())
	m.cn.Note = "charge now active"
	if !was {
		m.cn.Since = now
		// Start/resume is kicked once, and only when pressed while the car
		// reads completed; a later completed blip must not send commands.
		m.cn.Kicked = m.status != "completed"
		m.cn.EndedReason, m.cn.EndedAt = "", time.Time{}
		if m.status == "completed" {
			m.doneSince = now // the car gets a full confirm window to start
		}
		if m.full {
			log.Printf("%s: charge now pressed while full: full flag cleared", Name)
			m.full = false
			m.askSince = time.Time{}
		}
		m.x.pauseAt = time.Time{} // do not hold the first command back
		log.Printf("%s: charge now ON until %s", Name, m.cn.Until.In(m.p.Loc).Format(time.RFC3339))
		m.logbookOnly("charge_now", "EV charge now started", fmt.Sprintf("Charge now is on until %s at the highest current the phase guard allows; the plan is ignored.", m.cn.Until.In(m.p.Loc).Format("15:04")))
	} else {
		log.Printf("%s: charge now pressed while on: timeout extended to %s", Name, m.cn.Until.In(m.p.Loc).Format(time.RFC3339))
	}
	m.replan(now)
	return nil
}

// endChargeNow turns the override off, writes the Logbook entry and leaves
// the caller to replan (callers set replan or call m.replan).
func (m *Module) endChargeNow(now time.Time, code, text string) []modules.OutputUpdate {
	if !m.cn.On {
		return nil
	}
	m.cn.On = false
	m.cn.EndedReason, m.cn.EndedAt, m.cn.Note = code, now, "ended: "+text
	m.cn.Kicked = false
	log.Printf("%s: charge now ended (%s)", Name, code)
	m.logbookOnly("charge_now", "EV charge now ended", fmt.Sprintf("Charge now ended: %s. Normal planning resumes.", text))
	m.replan(now)
	return nil
}

func (m *Module) chargeNowOutput(now time.Time) (modules.OutputUpdate, string) {
	st, since, until := "off", "", ""
	if m.cn.On {
		st = "on"
	}
	f := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.In(m.p.Loc).Format(time.RFC3339)
	}
	since, until = f(m.cn.Since), f(m.cn.Until)
	if !m.cn.On && m.cn.EndedReason == "" {
		since, until = "", ""
	}
	attrs := jsonStr(map[string]any{"since": since, "until": until, "reason": m.cn.Note,
		"reason_ended": m.cn.EndedReason, "ended_at": f(m.cn.EndedAt), "timeout_h": round(m.chargeNowHours().Hours(), 2)})
	return modules.OutputUpdate{ObjectID: ObjChargeNow, Time: now, StateString: st, AttributesJSON: attrs}, st + attrs
}

// OnTick implements modules.Ticker.
func (m *Module) OnTick(now time.Time) []modules.OutputUpdate {
	if now.After(m.now) {
		m.now = now
	}
	m.integrate(now)
	if m.sess != nil && !now.Before(m.sess.Departure) && m.status != "charging" {
		// Past departure with nothing charging: the shadow night is over.
	}
	var outs []modules.OutputUpdate
	if m.cn.On && !now.Before(m.cn.Until) {
		outs = append(outs, m.endChargeNow(now, "timeout", fmt.Sprintf("timeout after %.4g h", m.chargeNowHours().Hours()))...)
	}
	m.trackStatus(now, false)
	o2, rp := m.checkFull(now)
	outs = append(outs, o2...)
	re := rp || m.lastPlanAt.IsZero() || now.Sub(m.lastPlanAt) >= 15*time.Minute
	if re {
		m.replan(now)
	}
	// The guard is also re-evaluated here so a lapsed Equalizer reading
	// falls back to the grid estimate without waiting for an update.
	m.runGuard(now)
	live := m.armedLive()
	m.hub.SetArmed(&live, nil)
	m.control(now)
	return append(outs, m.publishAll(now, re)...)
}

// current plan slot at t.
func (m *Module) slotAt(t time.Time) (Slot, bool) {
	if !m.havePlan {
		return Slot{}, false
	}
	q := t.Truncate(quarter)
	for _, s := range m.plan.Slots {
		if s.Start.Equal(q) {
			return s, true
		}
	}
	return Slot{}, false
}

// disarmedReason is the reason shown while the controller is not live and
// armed.
const disarmedReason = "disarmed: will not start or pause the charger"

// decide returns the controller state, the would-be command and the reason.
// While the controller is not live and armed (ev_mode shadow, or
// input_boolean.ev_controller_armed off) the state is "disarmed" whatever
// the plan says; decide0's answer is then only the would-do information.
func (m *Module) decide(now time.Time) (state, cmd, reason string) {
	state, cmd, reason = m.decide0(now)
	if n := m.pendingNote(now); n != "" {
		reason = n + "; " + reason
	}
	return
}

// disarmed reports the honest state: ok=true when the controller is not
// live and armed.
func (m *Module) disarmed() bool { return !m.armedLive() }

func (m *Module) decide0(now time.Time) (state, cmd, reason string) {
	if !m.plugged() || m.sess == nil {
		return "idle", "none", "car not plugged in"
	}
	if m.cn.On {
		return m.decideChargeNow(now)
	}
	if m.full {
		return "car_full", "none", "car reports charging complete"
	}
	if !now.Before(m.sess.Departure) {
		return "idle", "none", "past departure"
	}
	if len(m.prices) == 0 || !m.havePlan {
		return "degraded", "none", "no prices"
	}
	if m.plan.NeedKWh <= 0 {
		return "idle", "none", "need met"
	}
	slot, in := m.slotAt(now)
	charging := m.status == "charging"
	if in {
		why := fmt.Sprintf("planned slot (~%.0f A, %.1f kW deliverable)", slot.Amps, slot.KW)
		st := "would_charge"
		if m.plan.AwaitingPrices {
			st = "awaiting_prices"
		} else if m.plan.DeadlineMode {
			st = "deadline_mode"
		}
		if !charging {
			return st, "resume", why
		}
		return st, "none", why
	}
	if charging {
		return "would_pause", "pause", "charging outside the planned slots"
	}
	if m.plan.AwaitingPrices {
		return "awaiting_prices", "none", "tomorrow's prices not yet published"
	}
	return "planned", "none", "waiting for a planned slot"
}

// decideChargeNow: the override ignores the plan.
func (m *Module) decideChargeNow(now time.Time) (state, cmd, reason string) {
	why := fmt.Sprintf("charge now until %s; the charger and Equalizer set the current", m.cn.Until.In(m.p.Loc).Format("15:04"))
	if m.status != "charging" {
		return "charge_now", "resume", why
	}
	return "charge_now", "none", why
}

func (m *Module) publishAll(now time.Time, force bool) []modules.OutputUpdate {
	var outs []modules.OutputUpdate
	outs = append(outs, m.execOutputs(now, force)...)
	if m.lastHB.IsZero() || now.Sub(m.lastHB) >= 30*time.Second {
		// Unix seconds; an HA-side watchdog resumes a paused charger if
		// this goes stale (see DOCS.md).
		m.lastHB = now
		outs = append(outs, modules.OutputUpdate{ObjectID: ObjHeartbeat, Time: now, Value: float64(now.Unix()),
			AttributesJSON: jsonStr(map[string]any{"mode": m.modeString(), "armed_live": m.armedLive(), "paused_by_us": m.x.st.Paused})})
	}
	state, cmd, reason := m.decide(now)
	wouldState, wouldReason := state, reason
	if m.disarmed() {
		// Stage B: honest while disarmed. The would-do information stays in
		// the attributes (would_state, would_reason) and in ev_would_command.
		state, reason = "disarmed", disarmedReason
		if n := m.pendingNote(now); n != "" {
			reason = n + "; " + reason
		}
	}
	if force || state != m.lastState || reason != m.lastReason || wouldState != m.lastWouldState {
		m.lastState, m.lastReason, m.lastWouldState = state, reason, wouldState
		attrs := map[string]any{"reason": reason, "shadow": !m.armedLive(), "unplanned_kwh": round(m.plan.UnplannedKWh, 1), "full": m.full, "confirming": m.pendingNote(now) != ""}
		if m.disarmed() {
			attrs["would_state"], attrs["would_reason"] = wouldState, wouldReason
		}
		outs = append(outs, modules.OutputUpdate{ObjectID: ObjState, Time: now, StateString: state, AttributesJSON: jsonStr(attrs)})
	}
	if force || cmd != m.lastWould {
		m.lastWould = cmd
		outs = append(outs, modules.OutputUpdate{ObjectID: ObjWould, Time: now, StateString: cmd,
			AttributesJSON: jsonStr(map[string]any{"reason": wouldReason, "shadow": !m.armedLive()})})
	}
	if o, key := m.chargeNowOutput(now); force || key != m.cnPub {
		m.cnPub = key
		outs = append(outs, o)
	}
	if force {
		outs = append(outs, m.planOutput(now))
		outs = append(outs, m.savingOutput(now))
	}
	if m.haveGuard && (force || m.guard.LimitA != m.lastLimit || now.Sub(m.lastGuardPub) >= time.Minute) {
		m.lastLimit, m.lastGuardPub = m.guard.LimitA, now
		g := m.guard
		outs = append(outs, modules.OutputUpdate{ObjectID: ObjGuard, Time: now, Value: float64(g.LimitA),
			AttributesJSON: jsonStr(map[string]any{
				"phase_a_a": round(g.PhaseA[0], 1), "phase_b_a": round(g.PhaseA[1], 1), "phase_c_a": round(g.PhaseA[2], 1),
				"house_a": round(g.HouseA[0], 1), "house_b": round(g.HouseA[1], 1), "house_c": round(g.HouseA[2], 1),
				"ev_a_per_phase": round(g.EVA, 1), "breach": g.Breach, "shadow": !m.armedLive()})})
		n := 0
		if m.sess != nil {
			n = m.sess.Breaches
		}
		outs = append(outs, modules.OutputUpdate{ObjectID: ObjBreaches, Time: now, Value: float64(n),
			AttributesJSON: jsonStr(map[string]any{"budget_a": m.p.BudgetA})})
	}
	return outs
}

func (m *Module) planOutput(now time.Time) modules.OutputUpdate {
	slots := []any{}
	for _, s := range m.plan.Slots {
		if !m.havePlan {
			break
		}
		slots = append(slots, []any{s.Start.In(m.p.Loc).Format(time.RFC3339), s.Amps, round(s.KW, 2), round(s.PriceOre/100, 3)})
	}
	dep := ""
	if m.sess != nil {
		dep = m.sess.Departure.Format(time.RFC3339)
	}
	v := 0.0
	if m.havePlan {
		v = round(m.plan.PlannedKWh, 1)
	}
	return modules.OutputUpdate{ObjectID: ObjPlan, Time: now, Value: v, AttributesJSON: jsonStr(map[string]any{
		"slots": slots, "slot_fields": []string{"start", "amps", "kw", "price_kr_per_kwh"},
		"cost_kr": round(m.plan.CostKr, 2), "need_kwh": round(m.plan.NeedKWh, 1), "departure": dep,
		"prices_partial": m.plan.PricesPartial, "deadline_mode": m.plan.DeadlineMode, "unplanned_kwh": round(m.plan.UnplannedKWh, 1), "awaiting_prices": m.plan.AwaitingPrices, "feasible": m.plan.Feasible, "shadow": !m.armedLive()})}
}

func (m *Module) savingOutput(now time.Time) modules.OutputUpdate {
	attrs := map[string]any{"sessions": m.totals.Sessions, "cumulative_saving_kr": round(m.totals.SavingKr, 2),
		"cumulative_actual_kr": round(m.totals.ActualKr, 2), "cumulative_plan_kr": round(m.totals.PlanKr, 2)}
	v := 0.0
	if r := m.lastSaving; r != nil {
		v = round(r.SavingKr, 2)
		attrs["last_actual_kr"], attrs["last_plan_kr"] = round(r.ActualKr, 2), round(r.PlanKr, 2)
		attrs["last_delivered_kwh"] = round(r.DeliveredKWh, 2)
		attrs["last_plan_finishes_by_departure"] = r.PlanFinished
	}
	return modules.OutputUpdate{ObjectID: ObjSaving, Time: now, Value: v, AttributesJSON: jsonStr(attrs)}
}

func jsonStr(v any) string { b, _ := json.Marshal(v); return string(b) }
