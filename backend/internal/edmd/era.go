package edmd

// ERA+NExT — Eigensystem Realization Algorithm with Natural Excitation Technique.
//
// NExT (James, Carne & Lauffer, SAND-92-1666, 1992) converts ambient broadband-excited
// PMU recordings to synthetic free-decay responses via cross-correlation. ERA
// (Juang & Pappa, J. Guidance 8(5), 1985) then extracts modal parameters by
// building a block-Hankel matrix from those correlation functions, performing an SVD
// to identify the observability matrix, and extracting the discrete system matrix A
// whose eigenvalues are the oscillatory modes.
//
// Multi-reference NExT (Juang, Phan et al., AIAA J. 1993): instead of choosing a
// single reference channel, all channels serve as references simultaneously. The
// full cross-correlation matrix R(τ) = E[x(t+τ)·x(t)'] [nPMUs×nPMUs] is computed
// at each lag τ, and the block-Hankel uses all reference-output combinations. This
// is critical when a mode has near-zero participation in the reference channel — the
// single-reference NExT would miss it entirely.
//
// Amplitude correction: uses the observability matrix C (first nPMUs rows of the
// ERA observability factor) instead of mpAmplitudes(), giving physically correct
// output-space mode norms: amp_m = ||C·v_m||₂ where v_m is A's eigenvector.

import (
	"math"
	"math/cmplx"
	"sort"

	"gonum.org/v1/gonum/mat"
)

// ERAConfig holds parameters for ERA+NExT modal analysis.
type ERAConfig struct {
	WindowSec  float64
	StepSec    float64
	NLags      int // correlation lags; 0 = auto (nWin/5, max 300)
	BlockRows  int // Hankel block rows p; 0 = auto (NLags/5, max 40)
	ModelOrder int // state-space order; 0 = auto (SVD singular-value threshold)
	FMax       float64
	FFloor     float64
	ZetaMax    float64
	UseDetrend bool
	UseButter  bool
	ButterOrd  int
	TrackTol   float64
	MinWindows int
}

// DefaultERAConfig returns defaults tuned for ambient PMU monitoring (60 s window,
// matching FNET/GridEye inter-area band analysis practice).
func DefaultERAConfig() ERAConfig {
	return ERAConfig{
		WindowSec:  60,
		StepSec:    10,
		FMax:       5.0,
		FFloor:     0.05,
		ZetaMax:    0.30,
		UseDetrend: true,
		UseButter:  true,
		ButterOrd:  4,
		TrackTol:   0.10,
		MinWindows: 3,
	}
}

// RunWindowedERA applies ERA+NExT in a sliding window over all input channels.
// Returns []WindowResult compatible with TrackModes — the tracker is fully reused.
func RunWindowedERA(signal [][]float64, fs float64, cfg ERAConfig) ([]WindowResult, error) {
	if len(signal) == 0 || len(signal[0]) == 0 {
		return nil, nil
	}
	nSamples := len(signal[0])
	for _, ch := range signal {
		if len(ch) < nSamples {
			nSamples = len(ch)
		}
	}
	nWin := int(math.Round(cfg.WindowSec * fs))
	nStep := int(math.Round(cfg.StepSec * fs))
	if nWin < 60 || nStep < 1 || nWin > nSamples {
		return nil, nil
	}
	nWindows := (nSamples-nWin)/nStep + 1
	if nWindows < 1 {
		return nil, nil
	}
	const maxWindows = 300
	if nWindows > maxWindows {
		nStep = (nSamples-nWin)/(maxWindows-1) + 1
		nWindows = (nSamples-nWin)/nStep + 1
	}

	nPMUs := len(signal)
	results := make([]WindowResult, nWindows)
	for iw := 0; iw < nWindows; iw++ {
		i1 := iw * nStep
		i2 := i1 + nWin
		X := make([][]float64, nPMUs)
		for k := 0; k < nPMUs; k++ {
			X[k] = make([]float64, nWin)
			copy(X[k], signal[k][i1:i2])
		}
		tCenter := (float64(i1) + float64(i2-1)) / 2.0 / fs
		results[iw] = WindowResult{TimeSec: tCenter, Modes: runERAWindow(X, fs, cfg)}
	}
	return results, nil
}

// runERAWindow is the per-window ERA+NExT core with multi-reference NExT.
func runERAWindow(X [][]float64, fs float64, cfg ERAConfig) []Mode {
	nPMUs := len(X)
	nWin := len(X[0])

	// ── 1. Preprocess ────────────────────────────────────────────────────────
	nyq := fs / 2.0
	fLo := math.Max(cfg.FFloor, 0.01)
	fHi := math.Min(cfg.FMax, nyq*0.95)
	minFiltLen := 3 * (2*cfg.ButterOrd + 1)
	for k := range X {
		if cfg.UseDetrend {
			X[k] = Detrend(X[k])
		}
		if cfg.UseButter && fLo < fHi && nWin > minFiltLen {
			X[k] = FiltFiltBP(X[k], fs, fLo, fHi, cfg.ButterOrd)
		}
	}

	nLags := cfg.NLags
	if nLags <= 0 {
		nLags = nWin / 5
		if nLags > 300 {
			nLags = 300
		}
	}
	if nLags < 20 {
		return nil
	}

	// ── 2. Multi-reference NExT ───────────────────────────────────────────────
	// Compute the full cross-correlation matrix R(τ) = E[x(t+τ)·x(t)'] at each
	// lag τ = 0, 1, …, nLags. R(τ) is nPMUs×nPMUs; element [i,j] = E[x_i(t+τ)·x_j(t)].
	// Using ALL channels as references (vs. a single reference) prevents missing modes
	// whose participation factor is near zero on any particular channel.
	// Reference: Juang, Phan et al., "Identification of observer/Kalman filter Markov
	// parameters — theory and experiment", AIAA J. Guidance 16(2), 1993.
	Rlags := make([][][]float64, nLags+1) // Rlags[τ][out][ref]
	for tau := 0; tau <= nLags; tau++ {
		Rlags[tau] = make([][]float64, nPMUs)
		count := nWin - tau
		if count <= 0 {
			break
		}
		for out := 0; out < nPMUs; out++ {
			Rlags[tau][out] = make([]float64, nPMUs)
			for ref := 0; ref < nPMUs; ref++ {
				var s float64
				for t := 0; t < count; t++ {
					s += X[out][t+tau] * X[ref][t]
				}
				Rlags[tau][out][ref] = s / float64(count)
			}
		}
	}

	// ── 3. Block-Hankel H(0) and H(1) ────────────────────────────────────────
	// H(s)[i·nPMUs+out, j·nPMUs+ref] = R(i+j+s)[out][ref]
	// Dimensions: [p·nPMUs × q·nPMUs]
	p := cfg.BlockRows
	if p <= 0 {
		p = nLags / 5
		if p > 40 {
			p = 40
		}
		if p < 2 {
			p = 2
		}
	}
	q := nLags - p + 1
	if q < 2 {
		return nil
	}
	if q > 200 {
		q = 200
	}

	hRows := p * nPMUs
	hCols := q * nPMUs
	H0 := mat.NewDense(hRows, hCols, nil)
	H1 := mat.NewDense(hRows, hCols, nil)
	for i := 0; i < p; i++ {
		for out := 0; out < nPMUs; out++ {
			row := i*nPMUs + out
			for j := 0; j < q; j++ {
				for ref := 0; ref < nPMUs; ref++ {
					col := j*nPMUs + ref
					H0.Set(row, col, Rlags[i+j][out][ref])
					H1.Set(row, col, Rlags[i+j+1][out][ref])
				}
			}
		}
	}

	// ── 4. SVD of H(0) ───────────────────────────────────────────────────────
	var svd mat.SVD
	if ok := svd.Factorize(H0, mat.SVDThin); !ok {
		return nil
	}
	sv := svd.Values(nil)
	if len(sv) == 0 || sv[0] < 1e-14 {
		return nil
	}

	nOrder := cfg.ModelOrder
	if nOrder <= 0 {
		svThr := sv[0] * 0.01
		for _, s := range sv {
			if s >= svThr {
				nOrder++
			}
		}
		if nOrder > 2*p {
			nOrder = 2 * p
		}
		if nOrder > 60 {
			nOrder = 60
		}
	}
	if nOrder < 2 || nOrder > len(sv) {
		return nil
	}

	var Ufull, Vfull mat.Dense
	svd.UTo(&Ufull)
	svd.VTo(&Vfull)
	Un := Ufull.Slice(0, hRows, 0, nOrder)
	Vn := Vfull.Slice(0, hCols, 0, nOrder)

	sigSqrtInv := make([]float64, nOrder)
	sigSqrtFwd := make([]float64, nOrder)
	for i := 0; i < nOrder; i++ {
		if sv[i] > 1e-14 {
			sigSqrtInv[i] = 1.0 / math.Sqrt(sv[i])
			sigSqrtFwd[i] = math.Sqrt(sv[i])
		}
	}

	// A = Σ^{-½} · Uₙᵀ · H(1) · Vₙ · Σ^{-½}
	var t1, t2 mat.Dense
	t1.Mul(Un.T(), H1)
	t2.Mul(&t1, Vn)
	A := mat.NewDense(nOrder, nOrder, nil)
	for i := 0; i < nOrder; i++ {
		for j := 0; j < nOrder; j++ {
			A.Set(i, j, sigSqrtInv[i]*t2.At(i, j)*sigSqrtInv[j])
		}
	}

	// ── 5. Eigendecompose A → discrete poles ─────────────────────────────────
	var eig mat.Eigen
	if ok := eig.Factorize(A, mat.EigenRight); !ok {
		return nil
	}
	lambdas := eig.Values(nil)

	// ── 6. Amplitude from observability matrix ────────────────────────────────
	// Observability factor O = Uₙ · diag(sqrtSV) [p·nPMUs × nOrder].
	// Output matrix C = O[0:nPMUs, :] (first nPMUs rows, lag-0 block).
	// For each mode m with A-eigenvector v_m:
	//   φ_m = C · v_m  [nPMUs]    (mode shape in sensor space)
	//   amp_m = ||φ_m||₂           (physical output amplitude norm)
	// Replaces mpAmplitudes() which fits a Vandermonde to an averaged signal —
	// inconsistent with the ERA state-space formulation.
	var eigVecs mat.CDense
	eig.VectorsTo(&eigVecs)
	rE, _ := eigVecs.Dims()

	amps := make([]float64, len(lambdas))
	for m := 0; m < len(lambdas) && m < rE; m++ {
		var normSq float64
		for i := 0; i < nPMUs; i++ { // C = first nPMUs rows of O
			var reSum, imSum float64
			for j := 0; j < rE; j++ {
				// O[i,j] = Ufull[i,j] * sigSqrtFwd[j]
				oij := Ufull.At(i, j) * sigSqrtFwd[j]
				reSum += oij * real(eigVecs.At(j, m))
				imSum += oij * imag(eigVecs.At(j, m))
			}
			normSq += reSum*reSum + imSum*imSum
		}
		amps[m] = math.Sqrt(normSq)
	}

	// ── 7. Physical modes ─────────────────────────────────────────────────────
	dt := 1.0 / fs
	modes := make([]Mode, 0, nOrder/2)
	for i, lam := range lambdas {
		if imag(lam) <= 1e-10 {
			continue
		}
		if cmplx.Abs(lam) < 1e-12 {
			continue
		}
		omegaC := cmplx.Log(lam) / complex(dt, 0)
		freqHz := imag(omegaC) / (2 * math.Pi)
		if freqHz <= cfg.FFloor || freqHz >= cfg.FMax {
			continue
		}
		omegaAbs := cmplx.Abs(omegaC)
		if omegaAbs < 1e-10 {
			continue
		}
		zeta := -real(omegaC) / omegaAbs
		if zeta < -0.02 || (cfg.ZetaMax > 0 && zeta > cfg.ZetaMax) {
			continue
		}
		modes = append(modes, Mode{FreqHz: freqHz, Zeta: zeta, Amp: amps[i]})
	}

	if len(modes) > maxModesPerWindow {
		sort.Slice(modes, func(a, b int) bool { return modes[a].Amp > modes[b].Amp })
		modes = modes[:maxModesPerWindow]
	}
	modes = deduplicate(modes, 0.05)
	sort.Slice(modes, func(a, b int) bool { return modes[a].FreqHz < modes[b].FreqHz })
	return modes
}
