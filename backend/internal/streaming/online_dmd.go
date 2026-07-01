package streaming

import (
	"math"
	"math/cmplx"
	"sort"
	"sync"

	"gonum.org/v1/gonum/mat"
)

const (
	odmEmbedDepth = 4    // delay-embedding dimension per site
	odmGamma      = 0.98 // forgetting factor for rank-1 update
	odmFMin       = 0.05 // Hz — minimum physical oscillation frequency
	odmFMax       = 2.0  // Hz — maximum physical oscillation frequency
	odmZetaMax    = 0.50 // drop modes with excessive damping
	odmZetaMin    = -0.5 // drop modes that are wildly growing
)

// onlineMode is one oscillatory mode identified by Online DMD in real-time.
type onlineMode struct {
	FreqHz float64 `json:"freq_hz"`
	Zeta   float64 `json:"zeta"`  // positive = stable, negative = growing
	Amp    float64 `json:"amp"`
}

// onlineDMD maintains a Koopman operator updated online via rank-1 streaming updates.
// All exported methods are safe to call concurrently.
type onlineDMD struct {
	n     int
	aFlat []float64 // row-major [n×n] Koopman operator
	mu    sync.Mutex
	t     int // total update count
}

func newOnlineDMD(n int) *onlineDMD {
	a := make([]float64, n*n)
	for i := 0; i < n; i++ {
		a[i*n+i] = 1.0 // start as identity
	}
	return &onlineDMD{n: n, aFlat: a}
}

// update applies one rank-1 streaming update:
//
//	A ← A + (xNext − A·x)·xᵀ / (γ + x·x)
func (od *onlineDMD) update(x, xNext []float64) {
	od.mu.Lock()
	defer od.mu.Unlock()

	n := od.n
	ax := make([]float64, n)
	for i := 0; i < n; i++ {
		row := od.aFlat[i*n : i*n+n]
		for j, v := range x {
			ax[i] += row[j] * v
		}
	}
	var xNorm2 float64
	for _, v := range x {
		xNorm2 += v * v
	}
	denom := odmGamma + xNorm2
	for i := 0; i < n; i++ {
		r := (xNext[i] - ax[i]) / denom
		row := od.aFlat[i*n : i*n+n]
		for j, v := range x {
			row[j] += r * v
		}
	}
	od.t++
}

// modes extracts physical oscillatory modes from the eigenvalues of the current A.
// fs is the sampling rate (Hz) used to convert discrete eigenvalues to physical frequencies.
func (od *onlineDMD) modes(fs float64) []onlineMode {
	od.mu.Lock()
	aCopy := append([]float64(nil), od.aFlat...)
	od.mu.Unlock()

	n := od.n
	A := mat.NewDense(n, n, aCopy)
	var eig mat.Eigen
	if ok := eig.Factorize(A, mat.EigenRight); !ok {
		return nil
	}
	vals := eig.Values(nil)

	// Mark conjugate pairs so we emit each physical mode only once.
	skip := make([]bool, len(vals))
	var modes []onlineMode

	for i, lam := range vals {
		if skip[i] {
			continue
		}
		// Map discrete eigenvalue to continuous modal parameter: μ = log(λ)·fs
		muC := cmplx.Log(lam) * complex(fs, 0)
		freqHz := math.Abs(imag(muC)) / (2 * math.Pi)
		if freqHz < odmFMin || freqHz > odmFMax {
			continue
		}
		magMu := cmplx.Abs(muC)
		if magMu < 1e-12 {
			continue
		}
		zeta := -real(muC) / magMu
		if zeta > odmZetaMax || zeta < odmZetaMin {
			continue
		}
		amp := cmplx.Abs(lam)
		modes = append(modes, onlineMode{FreqHz: freqHz, Zeta: zeta, Amp: amp})

		// Mark conjugate partner
		for j := i + 1; j < len(vals); j++ {
			if math.Abs(real(vals[j])-real(lam)) < 1e-9 &&
				math.Abs(imag(vals[j])+imag(lam)) < 1e-9 {
				skip[j] = true
				break
			}
		}
	}

	sort.Slice(modes, func(i, j int) bool { return modes[i].FreqHz < modes[j].FreqHz })
	return modes
}
