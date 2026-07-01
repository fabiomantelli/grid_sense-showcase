package edmd

import (
	"testing"
)

// ── Track.Alert() ──────────────────────────────────────────────────────────────

func TestAlert_Empty(t *testing.T) {
	tr := &Track{}
	if got := tr.Alert(); got != "" {
		t.Errorf("empty Zetas: want \"\", got %q", got)
	}
}

func TestAlert_Normal(t *testing.T) {
	tr := &Track{Zetas: []float64{0.08, 0.09, 0.10, 0.07}}
	if got := tr.Alert(); got != "" {
		t.Errorf("well-damped track: want \"\", got %q", got)
	}
}

func TestAlert_UNSTABLE_MajorityNegativeAndBelowFloor(t *testing.T) {
	// 3/5 = 60 % negative, min = -0.05 < -0.02 → UNSTABLE
	tr := &Track{Zetas: []float64{-0.05, -0.03, -0.01, 0.02, 0.10}}
	if got := tr.Alert(); got != "UNSTABLE" {
		t.Errorf("want UNSTABLE, got %q", got)
	}
}

func TestAlert_UNSTABLE_ExactFiftyOnePercent(t *testing.T) {
	// 51/100 negative, min = -0.05 < -0.02 → majority rule fires
	zetas := make([]float64, 100)
	for i := 0; i < 51; i++ {
		zetas[i] = -0.05
	}
	for i := 51; i < 100; i++ {
		zetas[i] = 0.10
	}
	tr := &Track{Zetas: zetas}
	if got := tr.Alert(); got != "UNSTABLE" {
		t.Errorf("51 %% negative: want UNSTABLE, got %q", got)
	}
}

func TestAlert_NotUNSTABLE_MinAboveFloor(t *testing.T) {
	// >50 % negative BUT min = -0.01 (above -0.02 floor) → must NOT be UNSTABLE
	tr := &Track{Zetas: []float64{-0.01, -0.01, -0.01, 0.02}}
	got := tr.Alert()
	if got == "UNSTABLE" {
		t.Errorf("min -0.01 > floor -0.02: should not be UNSTABLE, got %q", got)
	}
}

func TestAlert_NotUNSTABLE_NotMajority(t *testing.T) {
	// Only 1/4 negative (25 %) even though min < -0.02
	tr := &Track{Zetas: []float64{-0.05, 0.06, 0.07, 0.08}}
	got := tr.Alert()
	if got == "UNSTABLE" {
		t.Errorf("only 25 %% negative: should not be UNSTABLE, got %q", got)
	}
}

func TestAlert_LOW_DAMP(t *testing.T) {
	// mean = 0.035 → 3.5 % < 5 % threshold
	tr := &Track{Zetas: []float64{0.03, 0.04, 0.04, 0.03}}
	if got := tr.Alert(); got != "LOW_DAMP" {
		t.Errorf("mean 3.5 %%: want LOW_DAMP, got %q", got)
	}
}

func TestAlert_LOW_DAMP_ExactBoundary(t *testing.T) {
	// mean = 0.05 → meanZ*100 = 5.0, NOT < 5.0 → should be ""
	tr := &Track{Zetas: []float64{0.05, 0.05}}
	if got := tr.Alert(); got != "" {
		t.Errorf("exact 5 %% boundary: want \"\", got %q", got)
	}
}

// UNSTABLE takes precedence over LOW_DAMP (negative mean also < 5 %).
func TestAlert_MARGINAL(t *testing.T) {
	// mean = 0.02 → 2.0 % < 3 % threshold
	tr := &Track{Zetas: []float64{0.018, 0.022, 0.019, 0.021}}
	if got := tr.Alert(); got != "MARGINAL" {
		t.Errorf("mean 2.0 %%: want MARGINAL, got %q", got)
	}
}

func TestAlert_MARGINAL_ExactBoundary(t *testing.T) {
	// mean = 0.03 → meanZ*100 = 3.0, NOT < 3.0 → should be LOW_DAMP (between 3 and 5)
	tr := &Track{Zetas: []float64{0.03, 0.03}}
	if got := tr.Alert(); got != "LOW_DAMP" {
		t.Errorf("exact 3 %% boundary: want LOW_DAMP, got %q", got)
	}
}

func TestAlert_MARGINAL_NotOverriddenByUNSTABLE(t *testing.T) {
	// UNSTABLE rule (majority negative + minZ < -0.02) takes precedence over MARGINAL
	tr := &Track{Zetas: []float64{-0.05, -0.04, -0.03, 0.01, 0.01}}
	if got := tr.Alert(); got != "UNSTABLE" {
		t.Errorf("unstable majority: want UNSTABLE, got %q", got)
	}
}

func TestAlert_UNSTABLE_TakesPrecedence(t *testing.T) {
	// All negative: >50 % negative AND min < -0.02 → UNSTABLE (not LOW_DAMP)
	tr := &Track{Zetas: []float64{-0.03, -0.04, -0.05}}
	if got := tr.Alert(); got != "UNSTABLE" {
		t.Errorf("all negative: want UNSTABLE, got %q", got)
	}
}

// ── classifyBand() ─────────────────────────────────────────────────────────────

func TestClassifyBand(t *testing.T) {
	cases := []struct {
		hz   float64
		want string
	}{
		{0.10, "inter-area"},
		{0.50, "inter-area"},
		{0.799, "inter-area"},
		{0.80, "local"},
		{1.50, "local"},
		{2.999, "local"},
		{3.00, "sub-sync"},
		{5.00, "sub-sync"},
		{0.05, "local"}, // below 0.1 Hz range
		{0.00, "local"},
	}
	for _, tc := range cases {
		got := classifyBand(tc.hz)
		if got != tc.want {
			t.Errorf("classifyBand(%.3f) = %q, want %q", tc.hz, got, tc.want)
		}
	}
}

// ── TrackModes() ──────────────────────────────────────────────────────────────

func TestTrackModes_NilInput(t *testing.T) {
	if got := TrackModes(nil, DefaultConfig()); got != nil {
		t.Errorf("nil input: want nil, got %v", got)
	}
}

func TestTrackModes_PersistentMode_OneTrack(t *testing.T) {
	// 0.5 Hz mode present in every window → exactly 1 inter-area track.
	const nWindows = 20
	results := make([]WindowResult, nWindows)
	for i := range results {
		results[i] = WindowResult{
			TimeSec: float64(i) * 5,
			Modes:   []Mode{{FreqHz: 0.5, Zeta: 0.06, Amp: 1.0}},
		}
	}
	cfg := DefaultConfig()
	cfg.MinWindows = 3
	tracks := TrackModes(results, cfg)
	if len(tracks) != 1 {
		t.Fatalf("want 1 track, got %d", len(tracks))
	}
	if tracks[0].FreqBand != "inter-area" {
		t.Errorf("0.5 Hz → want inter-area, got %q", tracks[0].FreqBand)
	}
}

func TestTrackModes_TwoDistinctModes(t *testing.T) {
	// Two well-separated modes (0.3 Hz and 1.2 Hz) → two separate tracks.
	const nWindows = 20
	results := make([]WindowResult, nWindows)
	for i := range results {
		results[i] = WindowResult{
			TimeSec: float64(i) * 5,
			Modes: []Mode{
				{FreqHz: 0.3, Zeta: 0.07, Amp: 1.0},
				{FreqHz: 1.2, Zeta: 0.08, Amp: 0.5},
			},
		}
	}
	cfg := DefaultConfig()
	cfg.MinWindows = 3
	tracks := TrackModes(results, cfg)
	if len(tracks) != 2 {
		t.Fatalf("want 2 tracks, got %d", len(tracks))
	}
}

func TestTrackModes_ShortLivedMode_Filtered(t *testing.T) {
	// Mode appears only in 2 windows out of 20 → filtered out by minWindows.
	const nWindows = 20
	results := make([]WindowResult, nWindows)
	for i := range results {
		modes := []Mode{}
		if i < 2 {
			modes = append(modes, Mode{FreqHz: 0.4, Zeta: 0.06, Amp: 1.0})
		}
		results[i] = WindowResult{TimeSec: float64(i) * 5, Modes: modes}
	}
	cfg := DefaultConfig()
	cfg.MinWindows = 5
	tracks := TrackModes(results, cfg)
	if len(tracks) != 0 {
		t.Errorf("2-window mode should be filtered out, got %d tracks", len(tracks))
	}
}

func TestTrackModes_UNSTABLE_AlertPropagated(t *testing.T) {
	// All windows with ζ = -0.03 → track's Alert() should be UNSTABLE.
	const nWindows = 20
	results := make([]WindowResult, nWindows)
	for i := range results {
		results[i] = WindowResult{
			TimeSec: float64(i) * 5,
			Modes:   []Mode{{FreqHz: 0.4, Zeta: -0.03, Amp: 1.0}},
		}
	}
	cfg := DefaultConfig()
	cfg.MinWindows = 3
	tracks := TrackModes(results, cfg)
	if len(tracks) == 0 {
		t.Fatal("expected at least 1 track")
	}
	if got := tracks[0].Alert(); got != "UNSTABLE" {
		t.Errorf("all-negative ζ: want UNSTABLE, got %q", got)
	}
}
