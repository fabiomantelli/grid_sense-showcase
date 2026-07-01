package api

import (
	"math"
	"sync"
	"time"
)

// modePhase is the lifecycle state of a detected oscillatory mode.
type modePhase int

const (
	phaseCandidate modePhase = iota // seen in 1 analysis call, not yet confirmed
	phaseActive                      // confirmed, DB event exists
	phaseClearing                    // absent for 1-2 calls, may return
)

// modeKey identifies a mode by its frequency bin at 0.05 Hz resolution.
// Bins absorb small drift between consecutive analysis windows without
// fragmenting a persistent mode into multiple records.
type modeKey struct{ bin int }

func keyFor(hz float64) modeKey      { return modeKey{int(math.Round(hz / 0.05))} }
func (k modeKey) centerHz() float64 { return float64(k.bin) * 0.05 }

type modeRecord struct {
	key         modeKey
	phase       modePhase
	onsetAt     time.Time
	lastSeenAt  time.Time
	lastSavedAt time.Time

	freqHz  float64
	minZeta float64
	alert   string

	confirmCount int // consecutive calls detected (CANDIDATE threshold)
	clearCount   int // consecutive calls absent  (CLEARING threshold)
	eventID      *int
}

// modeAction describes what the state machine decided.
type modeAction int

const (
	actionCreateEvent modeAction = iota + 1 // CANDIDATE→ACTIVE: create DB event
	actionUpdateEvent                        // significant change while ACTIVE (unused by the simplified public version)
	actionHeartbeat                          // periodic snapshot refresh while ACTIVE
	actionClearEvent                         // ACTIVE→CLEARED: close event
)

type modeDecision struct {
	action modeAction
	record *modeRecord
	key    modeKey
}

// ── Tuning constants ─────────────────────────────────────────────────────────
// These match NERC Forced Oscillation Monitoring guidance (2024 update):
//   - 2 consecutive confirmed batches ≈ 2–4 min debounce before alarming
//   - 3 absent batches ≈ 3–6 min before declaring cleared (avoids false clear
//     from a transient data gap)
//   - 10 min heartbeat aligns with SCADA analogue-periodic convention
const (
	smConfirmN  = 2                // analysis calls with confirmed track → ACTIVE
	smClearN    = 3                // absent calls → CLEARED
	smHeartbeat = 10 * time.Minute // max time without a snapshot refresh
	smSigFreq   = 0.05             // 5% relative freq shift (unused by the simplified public version)
	smSigZeta   = 0.02             // 2 pp damping change (unused by the simplified public version)
)

// modeSM is the in-process state machine for live modal event tracking.
// One instance lives on the Handlers struct for the lifetime of the process.
// It is safe for concurrent use.
type modeSM struct {
	mu      sync.Mutex
	records map[modeKey]*modeRecord
}

func newModeSM() *modeSM { return &modeSM{records: make(map[modeKey]*modeRecord)} }

// process evaluates confirmed tracks from the current analysis batch against the
// stored state and returns a list of decisions the handler should act on.
// confirmed contains only tracks that passed the confirmation gates (Welch
// anchor + persistence window).
//
// Simplified for the public release — production version additionally emits
// actionUpdateEvent on significant frequency/damping shift while ACTIVE
// (smSigFreq / smSigZeta above); this version only creates, heartbeats, and
// clears. Full implementation available under commercial license. See LICENSE.
func (sm *modeSM) process(confirmed []trackDTO, now time.Time) []modeDecision {
	sm.mu.Lock()
	defer sm.mu.Unlock()

	seen := make(map[modeKey]bool, len(confirmed))
	var out []modeDecision

	// ── Process modes present in this batch ──────────────────────────────────
	for _, tr := range confirmed {
		f := dtoMeanFreq(tr)
		if f <= 0 {
			continue
		}
		k := keyFor(f)
		seen[k] = true

		rec, ok := sm.records[k]
		if !ok {
			// First time we see this mode — start candidate debounce.
			sm.records[k] = &modeRecord{
				key: k, phase: phaseCandidate,
				onsetAt: now, lastSeenAt: now,
				freqHz: f, minZeta: tr.MinZeta, alert: tr.Alert,
				confirmCount: 1,
			}
			continue
		}

		rec.lastSeenAt = now
		rec.clearCount = 0 // reset clearance counter on re-appearance

		switch rec.phase {
		case phaseCandidate:
			rec.confirmCount++
			if rec.confirmCount >= smConfirmN {
				rec.phase = phaseActive
				rec.freqHz, rec.minZeta, rec.alert = f, tr.MinZeta, tr.Alert
				rec.lastSavedAt = now
				out = append(out, modeDecision{actionCreateEvent, rec, k})
			}

		case phaseActive, phaseClearing:
			rec.phase = phaseActive // return from clearing if mode came back
			rec.freqHz, rec.minZeta, rec.alert = f, tr.MinZeta, tr.Alert
			if now.Sub(rec.lastSavedAt) >= smHeartbeat {
				rec.lastSavedAt = now
				out = append(out, modeDecision{actionHeartbeat, rec, k})
			}
		}
	}

	// ── Process modes absent from this batch ─────────────────────────────────
	for k, rec := range sm.records {
		if seen[k] {
			continue
		}
		switch rec.phase {
		case phaseCandidate:
			// Disappeared before confirmation — discard, no event was created.
			delete(sm.records, k)
		case phaseActive:
			rec.phase = phaseClearing
			rec.clearCount = 1
		case phaseClearing:
			rec.clearCount++
			if rec.clearCount >= smClearN {
				out = append(out, modeDecision{actionClearEvent, rec, k})
				delete(sm.records, k)
			}
		}
	}

	return out
}

// setEventID binds a DB event ID to the mode record after a successful
// actionCreateEvent. Must be called while the record is still in ACTIVE phase.
func (sm *modeSM) setEventID(k modeKey, id int) {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	if rec, ok := sm.records[k]; ok {
		rec.eventID = &id
	}
}
