package edmd

// SIN (Sistema Interligado Nacional) Regression Test Suite
//
// Validates that every modal analysis method can detect the well-documented
// oscillatory modes of the Brazilian grid, using synthetic signals that match
// the amplitude, damping, and frequency characteristics reported in the
// MEDFASEE/UFSC literature (PMC9049883, CBA2024).
//
// Assertion policy:
//   - Each method test: FAIL if zero modes found; WARN (t.Logf) if partial.
//   - ConsensusAtLeastOne: FAIL if any SIN mode is missed by ALL methods.
//
// Run with: go test ./internal/edmd/ -run TestSINRegression -v

import (
	"math"
	"math/rand"
	"testing"
)

// ── SIN Mode Definitions ─────────────────────────────────────────────────────

type sinModeSpec struct {
	name   string
	freqHz float64
	zeta   float64
	ampHz  float64 // peak frequency deviation (Hz) — realistic for MEDFASEE PMUs
}

// interAreaModes: North-South (0.30 Hz) and Regional (0.55 Hz) — from PMC9049883.
var sinInterArea = []sinModeSpec{
	{"North-South", 0.30, 0.060, 0.040},
	{"Regional",    0.55, 0.080, 0.025},
}

// localModeSIN: Local SE oscillation (~1.1 Hz) documented in the SIN.
var sinLocal = sinModeSpec{"Local-SE", 1.10, 0.100, 0.015}

// ringdownTestMode: higher amplitude, lower damping than sinLocal so the
// signal remains visible throughout the Prony/MP analysis window.
var ringdownTestMode = sinModeSpec{"Ringdown-Test", 1.10, 0.050, 0.100}

const (
	sinFS        = 30.0  // MEDFASEE reporting rate (samples/s)
	sinNCh       = 4     // 4 virtual PMU sites
	sinFreqTol   = 0.035 // ±3.5% relative frequency tolerance
	sinNoiseSigma = 0.005 // 5 mHz ambient noise floor (realistic for MEDFASEE)
)

// ── Signal Generators ────────────────────────────────────────────────────────

// syntheticAmbient returns a [sinNCh][n] signal of persistent (non-decaying)
// sinusoidal modes with spatially phase-shifted channels plus Gaussian white
// noise. Appropriate for ambient methods (EDMD, SSI, ERA, ESPRIT).
func syntheticAmbient(modes []sinModeSpec, durationSec float64) [][]float64 {
	n := int(sinFS * durationSec)
	dt := 1.0 / sinFS
	rng := rand.New(rand.NewSource(42))

	sig := make([][]float64, sinNCh)
	for c := range sig {
		sig[c] = make([]float64, n)
	}
	for c := 0; c < sinNCh; c++ {
		// Spatial phase offset: 0, π/4, π/2, 3π/4 (simplified mode shape)
		phi0 := float64(c) * math.Pi / float64(sinNCh)
		for _, m := range modes {
			omega := 2 * math.Pi * m.freqHz
			for i := 0; i < n; i++ {
				sig[c][i] += m.ampHz * math.Cos(omega*float64(i)*dt+phi0)
			}
		}
		for i := 0; i < n; i++ {
			sig[c][i] += rng.NormFloat64() * sinNoiseSigma
		}
	}
	return sig
}

// syntheticRingdown returns a [sinNCh][n] signal of damped sinusoids decaying
// from t=0. Appropriate for Prony and Matrix Pencil ringdown analysis.
// Uses a lower noise level (transient event scenario).
func syntheticRingdown(modes []sinModeSpec, durationSec float64) [][]float64 {
	n := int(sinFS * durationSec)
	dt := 1.0 / sinFS
	rng := rand.New(rand.NewSource(99))

	sig := make([][]float64, sinNCh)
	for c := range sig {
		sig[c] = make([]float64, n)
	}
	for c := 0; c < sinNCh; c++ {
		phi0 := float64(c) * math.Pi / float64(sinNCh)
		for _, m := range modes {
			omega := 2 * math.Pi * m.freqHz
			decay := m.zeta * omega // σ = ζ·ωn
			for i := 0; i < n; i++ {
				t := float64(i) * dt
				sig[c][i] += m.ampHz * math.Exp(-decay*t) * math.Cos(omega*t+phi0)
			}
		}
		for i := 0; i < n; i++ {
			sig[c][i] += rng.NormFloat64() * 0.002
		}
	}
	return sig
}

// ── Helpers ──────────────────────────────────────────────────────────────────

func collectAllModesSIN(windows []WindowResult) []Mode {
	var all []Mode
	for _, w := range windows {
		all = append(all, w.Modes...)
	}
	return all
}

func sinModeFound(modes []Mode, wantFreq, tol float64) bool {
	for _, m := range modes {
		if math.Abs(m.FreqHz-wantFreq)/wantFreq <= tol {
			return true
		}
	}
	return false
}

// checkSINModes asserts the method found at least one of the target modes.
// Logs a failure if none found; logs a warning if only some found.
func checkSINModes(t *testing.T, method string, modes []Mode, want []sinModeSpec) {
	t.Helper()
	found := 0
	for _, m := range want {
		if sinModeFound(modes, m.freqHz, sinFreqTol) {
			found++
			t.Logf("[%s] ✓ found %q (%.2f Hz)", method, m.name, m.freqHz)
		} else {
			t.Logf("[%s] ✗ missed %q (%.2f Hz) — detected freqs: %v",
				method, m.name, m.freqHz, roundedFreqs(modes))
		}
	}
	if found == 0 {
		t.Errorf("[%s] found 0/%d SIN modes — method appears broken", method, len(want))
	}
}

func roundedFreqs(modes []Mode) []float64 {
	out := make([]float64, len(modes))
	for i, m := range modes {
		out[i] = math.Round(m.FreqHz*100) / 100
	}
	return out
}

// ── EDMD ─────────────────────────────────────────────────────────────────────

func TestSINRegression_EDMD_InterArea(t *testing.T) {
	sig := syntheticAmbient(sinInterArea, 300)

	cfg := DefaultConfig()
	cfg.FFloor = 0.10; cfg.FMax = 0.70
	cfg.WindowSec = 60; cfg.StepSec = 10

	windows, err := RunWindowed(sig, sinFS, cfg)
	if err != nil {
		t.Fatalf("EDMD: %v", err)
	}
	checkSINModes(t, "EDMD", collectAllModesSIN(windows), sinInterArea)
}

func TestSINRegression_EDMD_Local(t *testing.T) {
	sig := syntheticAmbient([]sinModeSpec{sinLocal}, 120)

	cfg := DefaultConfig()
	cfg.FFloor = 0.70; cfg.FMax = 3.0
	cfg.WindowSec = 30; cfg.StepSec = 5

	windows, err := RunWindowed(sig, sinFS, cfg)
	if err != nil {
		t.Fatalf("EDMD local: %v", err)
	}
	checkSINModes(t, "EDMD-local", collectAllModesSIN(windows), []sinModeSpec{sinLocal})
}

// ── SSI ──────────────────────────────────────────────────────────────────────

func TestSINRegression_SSI_InterArea(t *testing.T) {
	// SSI-COV requires BlockRows ≥ fs/fLow = 30/0.30 = 100 to capture at least
	// one full cycle of the 0.30 Hz North-South mode. Default BlockRows=40 is
	// sufficient for local modes but not for deep inter-area analysis.
	sig := syntheticAmbient(sinInterArea, 600) // 17 × 120 s windows

	cfg := DefaultSSIConfig()
	cfg.FFloor = 0.10; cfg.FMax = 0.70
	cfg.WindowSec = 120; cfg.StepSec = 30
	cfg.BlockRows = 100; cfg.ModelOrder = 50

	windows, err := RunWindowedSSI(sig, sinFS, cfg)
	if err != nil {
		t.Fatalf("SSI: %v", err)
	}
	checkSINModes(t, "SSI", collectAllModesSIN(windows), sinInterArea)
}

// ── Matrix Pencil ─────────────────────────────────────────────────────────────

func TestSINRegression_MP_Local(t *testing.T) {
	// MP excels at ringdown; use the dedicated ringdown mode with lower damping
	// so oscillation remains visible throughout the 10 s analysis window.
	sig := syntheticRingdown([]sinModeSpec{ringdownTestMode}, 30)

	cfg := DefaultMPConfig()
	cfg.FFloor = 0.70; cfg.FMax = 3.0
	cfg.WindowSec = 10; cfg.StepSec = 2

	windows, err := RunWindowedMP(sig, sinFS, cfg)
	if err != nil {
		t.Fatalf("MP: %v", err)
	}
	checkSINModes(t, "MatrixPencil", collectAllModesSIN(windows), []sinModeSpec{ringdownTestMode})
}

// ── Prony ─────────────────────────────────────────────────────────────────────

func TestSINRegression_Prony_Local(t *testing.T) {
	sig := syntheticRingdown([]sinModeSpec{ringdownTestMode}, 30)

	cfg := DefaultPronyConfig()
	cfg.FFloor = 0.70; cfg.FMax = 3.0
	cfg.WindowSec = 10; cfg.StepSec = 2

	windows, err := RunWindowedProny(sig, sinFS, cfg)
	if err != nil {
		t.Fatalf("Prony: %v", err)
	}
	checkSINModes(t, "Prony", collectAllModesSIN(windows), []sinModeSpec{ringdownTestMode})
}

// ── ERA+NExT ──────────────────────────────────────────────────────────────────

func TestSINRegression_ERA_InterArea(t *testing.T) {
	// ERA needs longer windows for cross-correlations to stabilise.
	sig := syntheticAmbient(sinInterArea, 600)

	cfg := DefaultERAConfig()
	cfg.FFloor = 0.10; cfg.FMax = 0.70
	cfg.WindowSec = 120; cfg.StepSec = 30

	windows, err := RunWindowedERA(sig, sinFS, cfg)
	if err != nil {
		t.Fatalf("ERA: %v", err)
	}
	checkSINModes(t, "ERA", collectAllModesSIN(windows), sinInterArea)
}

// ── ESPRIT ────────────────────────────────────────────────────────────────────

func TestSINRegression_ESPRIT_InterArea(t *testing.T) {
	sig := syntheticAmbient(sinInterArea, 300)

	cfg := DefaultESPRITConfig()
	cfg.FFloor = 0.10; cfg.FMax = 0.70
	cfg.WindowSec = 60; cfg.StepSec = 10

	windows, err := RunWindowedESPRIT(sig, sinFS, cfg)
	if err != nil {
		t.Fatalf("ESPRIT: %v", err)
	}
	checkSINModes(t, "ESPRIT", collectAllModesSIN(windows), sinInterArea)
}

// ── BOP-DMD ───────────────────────────────────────────────────────────────────

func TestSINRegression_BOP_InterArea(t *testing.T) {
	// BOP-DMD is expensive (NBootstrap full EDMD runs per window). Use a minimal
	// configuration: 3 windows × 2 bootstraps = 6 EDMD calls, ~5 s on typical hardware.
	sig := syntheticAmbient(sinInterArea, 180) // 3 × 60 s windows

	cfg := DefaultBOPConfig()
	cfg.FFloor = 0.10; cfg.FMax = 0.70
	cfg.WindowSec = 60; cfg.StepSec = 60
	cfg.UseButter = false // pre-filtered by syntheticAmbient bandlimited signal
	cfg.NBootstrap = 2; cfg.MinWindows = 2

	_, windows, err := RunWindowedBOP(sig, sinFS, cfg)
	if err != nil {
		t.Fatalf("BOP-DMD: %v", err)
	}
	checkSINModes(t, "BOP-DMD", collectAllModesSIN(windows), sinInterArea)
}

// ── Consensus Gate ────────────────────────────────────────────────────────────
// Gold-standard: run all ambient inter-area methods on the same signal and
// assert that EVERY documented SIN mode is detected by AT LEAST ONE method.
// If this test fails, an algorithm change has broken the detection consensus.

func TestSINRegression_ConsensusAtLeastOne(t *testing.T) {
	sig := syntheticAmbient(sinInterArea, 300)

	type methodResult struct {
		modes []Mode
	}
	results := map[string]methodResult{}

	iaCfg := DefaultConfig()
	iaCfg.FFloor = 0.10; iaCfg.FMax = 0.70
	iaCfg.WindowSec = 60; iaCfg.StepSec = 10

	if w, err := RunWindowed(sig, sinFS, iaCfg); err == nil {
		results["EDMD"] = methodResult{collectAllModesSIN(w)}
	}
	sigLong600 := syntheticAmbient(sinInterArea, 600)
	if w, err := RunWindowedSSI(sigLong600, sinFS, func() SSIConfig {
		c := DefaultSSIConfig()
		c.FFloor = 0.10; c.FMax = 0.70; c.WindowSec = 120; c.StepSec = 30
		c.BlockRows = 100; c.ModelOrder = 50
		return c
	}()); err == nil {
		results["SSI"] = methodResult{collectAllModesSIN(w)}
	}
	if w, err := RunWindowedESPRIT(sig, sinFS, func() ESPRITConfig {
		c := DefaultESPRITConfig()
		c.FFloor = 0.10; c.FMax = 0.70; c.WindowSec = 60; c.StepSec = 10
		return c
	}()); err == nil {
		results["ESPRIT"] = methodResult{collectAllModesSIN(w)}
	}

	// ERA needs longer signal (already generated as sigLong600 above).
	if w, err := RunWindowedERA(sigLong600, sinFS, func() ERAConfig {
		c := DefaultERAConfig()
		c.FFloor = 0.10; c.FMax = 0.70; c.WindowSec = 120; c.StepSec = 30
		return c
	}()); err == nil {
		results["ERA"] = methodResult{collectAllModesSIN(w)}
	}

	for _, m := range sinInterArea {
		var foundBy []string
		for method, res := range results {
			if sinModeFound(res.modes, m.freqHz, sinFreqTol) {
				foundBy = append(foundBy, method)
			}
		}
		if len(foundBy) == 0 {
			t.Errorf("SIN mode %q (%.2f Hz) NOT found by any method — consensus broken", m.name, m.freqHz)
		} else {
			t.Logf("SIN mode %q (%.2f Hz): detected by %v", m.name, m.freqHz, foundBy)
		}
	}
}
