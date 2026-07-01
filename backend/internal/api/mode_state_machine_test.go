package api

import (
	"testing"
	"time"
)

var smT0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// makeDTO builds a minimal trackDTO for state machine tests.
func makeDTO(freqHz, minZeta float64, alert string) trackDTO {
	return trackDTO{
		Freqs:   []float64{freqHz, freqHz},
		Zetas:   []float64{minZeta, minZeta},
		Alert:   alert,
		MinZeta: minZeta,
	}
}

// ── keyFor / centerHz ─────────────────────────────────────────────────────────

func TestKeyFor_Bins(t *testing.T) {
	cases := []struct {
		hz  float64
		bin int
	}{
		{0.30, 6},
		{0.32, 6}, // 0.32/0.05 = 6.4 → rounds to 6
		{0.33, 7}, // 0.33/0.05 = 6.6 → rounds to 7
		{0.50, 10},
		{1.00, 20},
		{0.025, 1}, // 0.025/0.05 = 0.5 → rounds to 1 (Go math.Round rounds half away from 0)
	}
	for _, tc := range cases {
		k := keyFor(tc.hz)
		if k.bin != tc.bin {
			t.Errorf("keyFor(%.3f).bin = %d, want %d", tc.hz, k.bin, tc.bin)
		}
	}
}

func TestCenterHz_RoundTrip(t *testing.T) {
	for _, hz := range []float64{0.10, 0.50, 1.00, 1.50} {
		k := keyFor(hz)
		center := k.centerHz()
		if diff := center - hz; diff < -1e-9 || diff > 0.05 {
			t.Errorf("centerHz for %.2f Hz = %.3f, outside its own bin", hz, center)
		}
	}
}

// ── Candidate phase ───────────────────────────────────────────────────────────

func TestSM_FirstAppearance_Candidate(t *testing.T) {
	sm := newModeSM()
	decisions := sm.process([]trackDTO{makeDTO(0.5, 0.06, "")}, smT0)
	if len(decisions) != 0 {
		t.Errorf("first appearance: want 0 decisions, got %d", len(decisions))
	}
	k := keyFor(0.5)
	rec := sm.records[k]
	if rec == nil {
		t.Fatal("record should exist after first appearance")
	}
	if rec.phase != phaseCandidate {
		t.Errorf("want phaseCandidate, got %d", rec.phase)
	}
	if rec.confirmCount != 1 {
		t.Errorf("confirmCount: want 1, got %d", rec.confirmCount)
	}
}

func TestSM_CandidateConfirmed_CreateEvent(t *testing.T) {
	sm := newModeSM()
	dto := makeDTO(0.5, 0.06, "")

	sm.process([]trackDTO{dto}, smT0)
	decisions := sm.process([]trackDTO{dto}, smT0.Add(time.Minute))

	if len(decisions) != 1 {
		t.Fatalf("after %d confirmations: want 1 decision, got %d", smConfirmN, len(decisions))
	}
	if decisions[0].action != actionCreateEvent {
		t.Errorf("want actionCreateEvent, got %v", decisions[0].action)
	}
	k := keyFor(0.5)
	if sm.records[k].phase != phaseActive {
		t.Errorf("want phaseActive after confirmation, got %d", sm.records[k].phase)
	}
}

func TestSM_CandidateDisappears_DeletedNoDecision(t *testing.T) {
	sm := newModeSM()
	sm.process([]trackDTO{makeDTO(0.5, 0.06, "")}, smT0)
	// Mode absent → candidate purged, no DB event was created
	decisions := sm.process([]trackDTO{}, smT0.Add(time.Minute))
	if len(decisions) != 0 {
		t.Errorf("disappearing candidate: want 0 decisions, got %d", len(decisions))
	}
	if len(sm.records) != 0 {
		t.Errorf("purged candidate should leave no record, got %d", len(sm.records))
	}
}

// ── Active → Clearing → Cleared ───────────────────────────────────────────────

func confirmMode(sm *modeSM, dto trackDTO) {
	for i := 0; i < smConfirmN; i++ {
		sm.process([]trackDTO{dto}, smT0.Add(time.Duration(i)*time.Minute))
	}
}

func TestSM_ActiveToClearEvent(t *testing.T) {
	sm := newModeSM()
	dto := makeDTO(0.5, 0.06, "")
	confirmMode(sm, dto)

	var last []modeDecision
	for i := 0; i < smClearN; i++ {
		last = sm.process([]trackDTO{}, smT0.Add(time.Duration(smConfirmN+i)*time.Minute))
	}

	hasClear := false
	for _, d := range last {
		if d.action == actionClearEvent {
			hasClear = true
		}
	}
	if !hasClear {
		t.Errorf("after %d absent calls: want actionClearEvent", smClearN)
	}
	if len(sm.records) != 0 {
		t.Errorf("cleared mode: want 0 records, got %d", len(sm.records))
	}
}

func TestSM_ClearingCounter_ResetOnReturn(t *testing.T) {
	sm := newModeSM()
	dto := makeDTO(0.5, 0.06, "")
	confirmMode(sm, dto)

	// One absent call → clearing, clearCount = 1
	sm.process([]trackDTO{}, smT0.Add(3*time.Minute))
	// Mode returns before smClearN → back to active
	sm.process([]trackDTO{dto}, smT0.Add(4*time.Minute))

	k := keyFor(0.5)
	rec := sm.records[k]
	if rec.phase != phaseActive {
		t.Errorf("mode returned: want phaseActive, got %d", rec.phase)
	}
	if rec.clearCount != 0 {
		t.Errorf("clearCount should reset to 0 on return, got %d", rec.clearCount)
	}
}

// ── No-change / heartbeat ─────────────────────────────────────────────────────
//
// The simplified public build does not emit actionUpdateEvent on significant
// frequency/damping shift (see mode_state_machine.go); those cases are covered
// only in the production test suite.

func TestSM_NoChange_NoDecision(t *testing.T) {
	sm := newModeSM()
	dto := makeDTO(0.5, 0.06, "")
	confirmMode(sm, dto)

	// Same characteristics, no heartbeat period elapsed → no decision
	decisions := sm.process(
		[]trackDTO{dto},
		smT0.Add(time.Duration(smConfirmN)*time.Minute+30*time.Second),
	)
	if len(decisions) != 0 {
		t.Errorf("no-change within heartbeat window: want 0 decisions, got %d", len(decisions))
	}
}

// ── Heartbeat ─────────────────────────────────────────────────────────────────

func TestSM_Heartbeat_AfterSmHeartbeatPeriod(t *testing.T) {
	sm := newModeSM()
	dto := makeDTO(0.5, 0.06, "")
	confirmMode(sm, dto)
	// confirmMode fires smConfirmN calls; the last one sets lastSavedAt = smT0+(smConfirmN-1)*min.
	// Heartbeat fires when now - lastSavedAt >= smHeartbeat.
	lastSaved := smT0.Add(time.Duration(smConfirmN-1) * time.Minute)
	tickAt := lastSaved.Add(smHeartbeat + time.Second)

	decisions := sm.process([]trackDTO{dto}, tickAt)
	hasHeartbeat := false
	for _, d := range decisions {
		if d.action == actionHeartbeat {
			hasHeartbeat = true
		}
	}
	if !hasHeartbeat {
		t.Errorf("after %v want actionHeartbeat, got none", smHeartbeat)
	}
}

// ── setEventID ────────────────────────────────────────────────────────────────

func TestSM_SetEventID(t *testing.T) {
	sm := newModeSM()
	dto := makeDTO(0.5, 0.06, "")
	confirmMode(sm, dto)

	k := keyFor(0.5)
	sm.setEventID(k, 42)
	rec := sm.records[k]
	if rec.eventID == nil {
		t.Fatal("eventID should be set")
	}
	if *rec.eventID != 42 {
		t.Errorf("eventID: want 42, got %d", *rec.eventID)
	}
}

// ── Multiple independent modes ─────────────────────────────────────────────────

func TestSM_TwoModes_Independent(t *testing.T) {
	sm := newModeSM()
	mode1 := makeDTO(0.5, 0.06, "")
	mode2 := makeDTO(1.2, 0.08, "")

	sm.process([]trackDTO{mode1, mode2}, smT0)
	decisions := sm.process([]trackDTO{mode1, mode2}, smT0.Add(time.Minute))

	creates := 0
	for _, d := range decisions {
		if d.action == actionCreateEvent {
			creates++
		}
	}
	if creates != 2 {
		t.Errorf("two modes confirmed together: want 2 actionCreateEvent, got %d", creates)
	}
}
