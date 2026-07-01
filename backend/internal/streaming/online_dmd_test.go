package streaming

import (
	"math"
	"testing"
)

// ── newOnlineDMD ───────────────────────────────────────────────────────────────

func TestNewOnlineDMD_StartsAsIdentity(t *testing.T) {
	n := 4
	od := newOnlineDMD(n)
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			want := 0.0
			if i == j {
				want = 1.0
			}
			got := od.aFlat[i*n+j]
			if math.Abs(got-want) > 1e-12 {
				t.Errorf("A[%d,%d] = %.6f, want %.6f", i, j, got, want)
			}
		}
	}
}

// ── update() ──────────────────────────────────────────────────────────────────

func TestUpdate_IncrementsCounter(t *testing.T) {
	od := newOnlineDMD(2)
	x := []float64{1.0, 0.0}
	xNext := []float64{0.0, 1.0}
	od.update(x, xNext)
	if od.t != 1 {
		t.Errorf("after 1 update: t = %d, want 1", od.t)
	}
	od.update(x, xNext)
	if od.t != 2 {
		t.Errorf("after 2 updates: t = %d, want 2", od.t)
	}
}

func TestUpdate_ZeroInput_NoChange(t *testing.T) {
	// x = 0 → denominator = γ + 0 = γ, numerator r = xNext[i]/γ is non-zero,
	// but row[j] += r * x[j] = r * 0 = 0 → A unchanged.
	n := 2
	od := newOnlineDMD(n)
	before := append([]float64(nil), od.aFlat...)
	od.update([]float64{0, 0}, []float64{1, 0})
	for i, v := range od.aFlat {
		if math.Abs(v-before[i]) > 1e-12 {
			t.Errorf("aFlat[%d] changed with zero input: %.6f → %.6f", i, before[i], v)
		}
	}
}

// ── modes() ───────────────────────────────────────────────────────────────────

func TestModes_InitialIdentity_NoPhysicalModes(t *testing.T) {
	// The identity matrix has all eigenvalues = 1+0i → log(1) = 0 → freq = 0,
	// which is below odmFMin (0.05 Hz), so modes() should return nothing.
	od := newOnlineDMD(4)
	modes := od.modes(50.0)
	if len(modes) != 0 {
		t.Errorf("identity A: want 0 modes, got %d", len(modes))
	}
}

func TestModes_AllWithinPhysicalBounds(t *testing.T) {
	// After feeding arbitrary data, every returned mode must satisfy the
	// physical bounds filter [odmFMin, odmFMax] and [odmZetaMin, odmZetaMax].
	n := 4
	od := newOnlineDMD(n)
	fs := 30.0

	for step := range 500 {
		x := make([]float64, n)
		xNext := make([]float64, n)
		for k := range n {
			x[k] = math.Sin(0.1*float64(step+k)) + 0.5*math.Cos(0.07*float64(step+k))
			xNext[k] = math.Sin(0.1*float64(step+k+1)) + 0.5*math.Cos(0.07*float64(step+k+1))
		}
		od.update(x, xNext)
	}

	for _, m := range od.modes(fs) {
		if m.FreqHz < odmFMin || m.FreqHz > odmFMax {
			t.Errorf("mode %.4f Hz outside [%.2f, %.2f]", m.FreqHz, odmFMin, odmFMax)
		}
		if m.Zeta < odmZetaMin || m.Zeta > odmZetaMax {
			t.Errorf("mode ζ = %.4f outside [%.2f, %.2f]", m.Zeta, odmZetaMin, odmZetaMax)
		}
	}
}

func TestModes_PureSine_RecoversFrequency(t *testing.T) {
	// A clean 0.5 Hz sine wave; Online DMD should converge to approximately
	// that frequency after sufficient updates.
	n := 4
	od := newOnlineDMD(n)
	const fs = 50.0
	const target = 0.5 // Hz
	omega := 2 * math.Pi * target / fs

	for step := range 1000 {
		x := make([]float64, n)
		xNext := make([]float64, n)
		for k := range n {
			x[k] = math.Sin(omega * float64(step+k))
			xNext[k] = math.Sin(omega * float64(step+k+1))
		}
		od.update(x, xNext)
	}

	modes := od.modes(fs)
	if len(modes) == 0 {
		t.Fatal("expected at least one mode after 1000 sine updates")
	}
	best := math.MaxFloat64
	for _, m := range modes {
		if d := math.Abs(m.FreqHz - target); d < best {
			best = d
		}
	}
	if best > 0.05 {
		t.Errorf("closest mode to %.2f Hz is off by %.4f Hz (want ≤ 0.05)", target, best)
	}
}

func TestModes_DampedSine_PositiveZeta(t *testing.T) {
	// Exponentially decaying sine → eigenvalue magnitude < 1 → ζ > 0.
	n := 4
	od := newOnlineDMD(n)
	const fs = 50.0
	omega := 2 * math.Pi * 0.4 / fs
	const decay = 0.995 // per-sample amplitude decay

	for step := range 800 {
		x := make([]float64, n)
		xNext := make([]float64, n)
		for k := range n {
			ampX := math.Pow(decay, float64(step+k))
			ampXN := math.Pow(decay, float64(step+k+1))
			x[k] = ampX * math.Sin(omega*float64(step+k))
			xNext[k] = ampXN * math.Sin(omega*float64(step+k+1))
		}
		od.update(x, xNext)
	}

	for _, m := range od.modes(fs) {
		if m.Zeta < 0 {
			t.Errorf("damped sine should give ζ ≥ 0, got %.4f at %.3f Hz", m.Zeta, m.FreqHz)
		}
	}
}

func TestModes_SortedByFrequency(t *testing.T) {
	// modes() must return results in ascending frequency order.
	n := 8
	od := newOnlineDMD(n)
	const fs = 60.0
	// Two distinct tones
	o1 := 2 * math.Pi * 0.3 / fs
	o2 := 2 * math.Pi * 1.1 / fs

	for step := range 1000 {
		x := make([]float64, n)
		xNext := make([]float64, n)
		for k := range n {
			x[k] = math.Sin(o1*float64(step+k)) + math.Sin(o2*float64(step+k))
			xNext[k] = math.Sin(o1*float64(step+k+1)) + math.Sin(o2*float64(step+k+1))
		}
		od.update(x, xNext)
	}

	modes := od.modes(fs)
	for i := 1; i < len(modes); i++ {
		if modes[i].FreqHz < modes[i-1].FreqHz {
			t.Errorf("modes not sorted: modes[%d]=%.4f < modes[%d]=%.4f",
				i, modes[i].FreqHz, i-1, modes[i-1].FreqHz)
		}
	}
}
