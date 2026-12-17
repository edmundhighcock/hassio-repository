package hpcontrol

// Boost now (0.7.1): button.hp_boost_now starts a timed override
// (hp_boost_hours, default 2) in which the controller drives the heat pump
// to heat / hp_boost_setpoint_c (30) / fan "high" (the pump's top mode) and
// the Dyson to 100 %, ignoring the plan. It follows evcontrol's Charge now:
// refused while the controller is not live and armed, state persisted across
// restarts, Logbook entries at start and end, Stop (or the timeout, or a
// restart past the end time) hands back to the planner with a replan and a
// control pass at once.
//
// How it yields: the override lives INSIDE the executor's target (see
// baseTarget). Because the boost is the controller's own target, every
// command goes through the same send-on-change path (no redundant IR beeps),
// the same grace window (the Dyson's ~156 ms bounce back is ours, not a
// manual change) and the same retry limits. Safety rules that stay in force
// while boosting: arming (hp_mode live AND input_boolean.hp_controller_armed
// on; disarming ends the boost), TV quiet (last press wins, 0.7.2: a boost press ends TV quiet
// through script.tv_quiet_yield, a TV quiet press ends the boost), the house budget cap (a phase overload still caps the pump at
// hold, then off), the night bedroom cap (bedroom above hp_bedroom_cap at
// night: off), the manual-override hold-off (a change by hand stops the
// controller sending), the command retry/give-up limits and the unknown-state
// rule (a device in unknown/unavailable is not commanded).

import (
	"fmt"
	"log"
	"time"

	"virtual_sensors/internal/modules"
)

// boostPersist is the boost override's restart state.
type boostPersist struct {
	On          bool      `json:"on"`
	Since       time.Time `json:"since"`
	Until       time.Time `json:"until"`
	EndedReason string    `json:"ended_reason,omitempty"`
	EndedAt     time.Time `json:"ended_at,omitempty"`
	Note        string    `json:"note,omitempty"`
}

func (m *Module) boostHours() time.Duration {
	if m.boostFor <= 0 {
		return time.Duration(DefaultBoostHours * float64(time.Hour))
	}
	return m.boostFor
}

// logbookOnly writes a Logbook entry (no phone push) against sensor.hp_boost.
func (m *Module) logbookOnly(code, title, text string) {
	e := &m.ex
	e.nextCorr++
	e.effects = append(e.effects, modules.Effect{Kind: modules.EffectCallService, Domain: "logbook", Service: "log",
		Data:   map[string]any{"name": title, "message": text, "entity_id": "sensor." + ObjBoost},
		CorrID: notifyCorr + e.nextCorr, Tag: "hp_controller_" + code})
}

// startBoost turns the override on (or extends it). Refused, with a truthful
// state and a Logbook entry, unless the controller is live and armed.
func (m *Module) startBoost(now time.Time) {
	e := &m.ex
	if !e.active(m) {
		why := "controller disarmed (input_boolean.hp_controller_armed is not on)"
		if !m.live {
			why = "hp_mode is shadow"
		}
		log.Printf("%s: boost pressed while not live and armed: nothing started (%s)", Name, why)
		m.boost.Note = "not started: " + why
		m.logbookOnly("boost_refused", "Heat pump boost not started",
			"Boost now did nothing: the heat pump controller is "+why+". Arm it or use the heat pump's own remote.")
		return
	}
	// Last press wins (0.7.2): a boost press ends TV quiet. The YAML script
	// switches tv_quiet_active off BEFORE cancelling the timer, so the
	// package's restore automation does not run and nothing fights the boost.
	yielded := e.timerActive || e.tvBool
	if yielded {
		m.yieldTVQuiet(now)
	}
	e.quietEnded = time.Time{} // an explicit press does not wait out the settle period
	was := m.boost.On
	m.boost.On = true
	m.boost.Until = now.Add(m.boostHours())
	m.boost.Note = "boost active"
	if !was {
		m.boost.Since = now
		m.boost.EndedReason, m.boost.EndedAt = "", time.Time{}
		// The press is an explicit wish: a manual-override hold-off from an
		// earlier hand change no longer blocks the controller.
		e.overrideUntil, e.overrideWhy = time.Time{}, ""
		log.Printf("%s: boost ON until %s", Name, m.boost.Until.In(m.p.Loc).Format(time.RFC3339))
		m.logbookOnly("boost", "Heat pump boost started", fmt.Sprintf(
			"Boost is on until %s: heat %.0f C, fan high, Dyson 100%%; the plan is ignored. TV quiet, the house budget cap and the night bedroom cap still apply.",
			m.boost.Until.In(m.p.Loc).Format("15:04"), m.boostSet))
	} else {
		log.Printf("%s: boost pressed while on: end extended to %s", Name, m.boost.Until.In(m.p.Loc).Format(time.RFC3339))
	}
	m.replan(now)
	m.act(now)
}

// yieldTVQuiet asks Home Assistant to end TV quiet without its restore step
// (script.tv_quiet_yield) and takes the end as read locally, so the boost
// acts at once. If the call failed, TV quiet is still active and the next
// control pass ends the boost again (quiet wins; see tvQuietTakesOver).
func (m *Module) yieldTVQuiet(now time.Time) {
	e := &m.ex
	e.nextCorr++
	e.effects = append(e.effects, modules.Effect{Kind: modules.EffectCallService, Domain: "script", Service: "tv_quiet_yield",
		CorrID: notifyCorr + e.nextCorr, Tag: "hp_controller_boost_yield"})
	e.timerActive, e.tvBool = false, false
	e.forgetSent()
	m.logbookOnly("boost_yield", "TV quiet ended by boost", "Boost now ended TV quiet (last press wins); the TV quiet restore step is skipped.")
}

// forgetSent drops the send records so the planner resends what it wants once
// the devices have been changed behind its back (by the TV quiet package).
func (e *executor) forgetSent() {
	e.sent = map[string]*sentRec{}
	e.grace = map[string]*graceRec{}
}

// tvQuietTakesOver ends a running boost when TV quiet becomes active (last
// press wins). No replan commands go out: quiet() holds act() back, and the
// package turns the devices off. Also covers a restart that finds both on
// (quiet is the safe, silent side). Called at the top of act().
func (m *Module) tvQuietTakesOver(now time.Time) {
	e := &m.ex
	if !m.boost.On || !(e.timerActive || e.tvBool) {
		return
	}
	m.endBoost(now, "tv_quiet", "TV quiet was pressed (last press wins)")
	e.forgetSent()
}

// endBoost turns the override off with a Logbook entry; callers replan.
func (m *Module) endBoost(now time.Time, code, text string) {
	if !m.boost.On {
		return
	}
	m.boost.On = false
	m.boost.EndedReason, m.boost.EndedAt, m.boost.Note = code, now, "ended: "+text
	log.Printf("%s: boost ended (%s)", Name, code)
	m.logbookOnly("boost", "Heat pump boost ended", fmt.Sprintf("Boost ended: %s. Normal planning resumes.", text))
	m.replan(now)
}

// stopBoost is the Stop button: always hands back to the planner.
func (m *Module) stopBoost(now time.Time) {
	e := &m.ex
	if m.boost.On {
		m.endBoost(now, "stopped", "Stop pressed")
		e.overrideUntil, e.overrideWhy = time.Time{}, ""
	} else {
		log.Printf("%s: boost stop pressed with the boost already off; replanning", Name)
		m.boost.Note = "stop pressed; boost was already off, planning re-run"
	}
	m.replan(now)
	m.act(now)
}

// boostExpired ends a boost whose time has come, or came while the add-on was
// down. The caller runs the control pass.
func (m *Module) boostExpired(now time.Time) {
	if now.Sub(m.boost.Until) > 2*time.Minute {
		m.endBoost(now, "expired_while_down", fmt.Sprintf("it ran out at %s while the add-on was not running", m.boost.Until.In(m.p.Loc).Format("15:04")))
		return
	}
	m.endBoost(now, "timeout", fmt.Sprintf("timeout after %.4g h", m.boostHours().Hours()))
}

func (m *Module) boostOutput() (string, map[string]any) {
	f := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.In(m.p.Loc).Format(time.RFC3339)
	}
	st := "off"
	if m.boost.On {
		st = "on"
	}
	since, until := f(m.boost.Since), f(m.boost.Until)
	if !m.boost.On && m.boost.EndedReason == "" {
		since, until = "", ""
	}
	attrs := map[string]any{"since": since, "until": until, "reason": m.boost.Note,
		"reason_ended": m.boost.EndedReason, "ended_at": f(m.boost.EndedAt),
		"timeout_h": round(m.boostHours().Hours(), 2), "remaining_min": 0, "remaining": ""}
	if m.boost.On && !m.now.IsZero() {
		left := m.boost.Until.Sub(m.now)
		if left < 0 {
			left = 0
		}
		mins := int((left + time.Minute - 1) / time.Minute)
		attrs["remaining_min"] = mins
		attrs["remaining"] = fmt.Sprintf("%d h %02d min", mins/60, mins%60)
	}
	return st, attrs
}
