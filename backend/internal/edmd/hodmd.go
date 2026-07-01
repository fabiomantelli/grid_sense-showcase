package edmd

import (
	"math"
	"math/cmplx"
	"sort"

	"gonum.org/v1/gonum/mat"
)

// HODMDConfig controls Higher-Order DMD analysis.
// HODMD differs from EDMD in three ways that matter for ambient PMU data:
//  1. No polynomial lifting — pure delay embedding only, so d can be much
//     larger for the same memory budget.
//  2. Larger d target (N/3 vs EDMD's N/10–N/4): better frequency resolution
//     for low-frequency inter-area modes and single-PMU scenarios.
//  3. Tighter residual threshold (default 0.25 vs 0.35): the larger signal
//     subspace produced by HODMD allows stricter spurious-mode rejection.
//
// Reference: Le Clainche & Vega, SIAM J. Appl. Dyn. Syst. 2017;
//            arxiv 2502.06186 (power system frequency dynamics, Feb 2025).
type HODMDConfig struct {
	WindowSec  float64 `json:"window_sec"`
	StepSec    float64 `json:"step_sec"`
	FMax       float64 `json:"f_max"`
	FFloor     float64 `json:"f_floor"`
	Delays     int     `json:"delays"`     // 0 = auto (target N/3 for p=1, N/4 for p>1)
	Rank       int     `json:"rank"`       // 0 = auto (Gavish-Donoho + 95% energy)
	ZetaMax    float64 `json:"zeta_max"`
	TrackTol   float64 `json:"track_tol"`
	MinWindows int     `json:"min_windows"`
	UseDetrend bool    `json:"use_detrend"`
	UseButter  bool    `json:"use_butter"`
	ButterOrd  int     `json:"butter_ord"`
	ResThr     float64 `json:"res_thr"` // default 0.25 (tighter than EDMD's 0.35)
}

// DefaultHODMDConfig returns defaults optimized for ambient inter-area analysis.
func DefaultHODMDConfig() HODMDConfig {
	return HODMDConfig{
		WindowSec:  60,
		StepSec:    10,
		FMax:       5.0,
		FFloor:     0.05,
		Delays:     0,
		Rank:       0,
		ZetaMax:    0.30,
		TrackTol:   0.10,
		MinWindows: 3,
		UseDetrend: true,
		UseButter:  true,
		ButterOrd:  4,
		ResThr:     0.25,
	}
}

// RunWindowedHODMD applies HODMD over a sliding window.
func RunWindowedHODMD(signal [][]float64, fs float64, cfg HODMDConfig) ([]WindowResult, error) {
	if len(signal) == 0 {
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
	if nWin < 30 || nStep < 1 || nWin >= nSamples {
		return nil, nil
	}
	nWindows := (nSamples-nWin)/nStep + 1
	if nWindows < 2 {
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
		results[iw] = WindowResult{TimeSec: tCenter, Modes: runHODMDWindow(X, fs, cfg)}
	}
	return results, nil
}

// hodmdDelays auto-selects the delay dimension d for HODMD.
//
// Uses the same frequency-aware logic as AutoDelays but targets 1.5× more
// delays to exploit the larger Hankel state space. The cap maxDims/p prevents
// the Hankel matrix from exceeding 600 rows — same limit as EDMD.
//
// For high-frequency bands (FMax ≥ 1 Hz), AutoDelays already selects a small
// dIdeal (e.g. d=40 for FMax=3 Hz), so HODMD only uses d≈60 — fast.
// For inter-area bands (FMax ≤ 0.7 Hz), d scales up to ~200 — HODMD's main
// advantage.
func hodmdDelays(nWin, p int, fs, fMax float64, dParam int) int {
	if dParam > 0 {
		return dParam
	}
	const maxDims = 600 // same cap as EDMD to bound SVD cost
	dMem := maxDims
	if p > 1 {
		dMem = maxDims / p
	}
	if dMem < 4 {
		dMem = 4
	}
	// Frequency-aware base: same ideal as AutoDelays.
	// nAug=p (no poly lifting), so AutoDelays(fs, fMax, p, nWin, 0).
	dBase := AutoDelays(fs, fMax, p, nWin, 0)
	// HODMD target: 1.5× the EDMD ideal, capped by memory and window.
	dTarget := dBase * 3 / 2
	if dTarget > dMem {
		dTarget = dMem
	}
	if dTarget > nWin/3 {
		dTarget = nWin / 3
	}
	if dTarget < 4 {
		dTarget = 4
	}
	return dTarget
}

// runHODMDWindow runs HODMD on a single window of multi-channel data.
// Implements Le Clainche & Vega (2017) with pure delay embedding (no polynomial
// lifting) and tighter residual filtering.
func runHODMDWindow(X [][]float64, fs float64, cfg HODMDConfig) []Mode {
	dt := 1.0 / fs
	nPMUs := len(X)
	nWin := len(X[0])

	// 1. Detrend
	if cfg.UseDetrend {
		for k := range X {
			X[k] = Detrend(X[k])
		}
	}

	// 2. Bandpass
	if cfg.UseButter {
		nyq := fs / 2.0
		fLo := math.Max(cfg.FFloor, 0.01)
		fHi := math.Min(cfg.FMax, nyq*0.95)
		minLen := 3 * (2*cfg.ButterOrd + 1)
		if fLo < fHi && nWin > minLen {
			for k := range X {
				X[k] = FiltFiltBP(X[k], fs, fLo, fHi, cfg.ButterOrd)
			}
		}
	}

	// 3. Std normalization (channel-wise, same as EDMD)
	X = StdNormalize(X)

	// 4. HODMD delay embedding — pure delays, NO polynomial lifting.
	//    Hankel matrix Psi [p*d × NH], NH = nWin − d + 1.
	d := hodmdDelays(nWin, nPMUs, fs, cfg.FMax, cfg.Delays)
	Psi := HankelEmbed(X, d)
	if Psi == nil {
		return nil
	}
	NH := len(Psi[0])
	if NH < 4 {
		return nil
	}
	dimDict := len(Psi) // = nPMUs * d

	// 5. Build shifted pairs Psi1, Psi2
	PsiX1 := mat.NewDense(dimDict, NH-1, flattenCols(Psi, 0, NH-1))
	PsiX2 := mat.NewDense(dimDict, NH-1, flattenCols(Psi, 1, NH))

	// 6. Thin SVD of Psi1
	var svd mat.SVD
	if ok := svd.Factorize(PsiX1, mat.SVDThin); !ok {
		return nil
	}
	sv := svd.Values(nil)
	// Rank selection: Gavish-Donoho + 95% energy (same as EDMD, no poly cap).
	r := selectRank(sv, cfg.Rank, false, dimDict)

	var U, V mat.Dense
	svd.UTo(&U)
	svd.VTo(&V)

	Ur := U.Slice(0, dimDict, 0, r).(*mat.Dense)
	Vr := V.Slice(0, NH-1, 0, r).(*mat.Dense)

	SrInv := mat.NewDense(r, r, nil)
	for i := 0; i < r; i++ {
		if sv[i] > 1e-14 {
			SrInv.Set(i, i, 1.0/sv[i])
		}
	}

	// 7. Reduced Koopman operator K̃ = Ur' * Psi2 * Vr * Sr^{-1}
	tmp1 := mat.NewDense(r, NH-1, nil)
	tmp1.Mul(Ur.T(), PsiX2)
	tmp2 := mat.NewDense(r, r, nil)
	tmp2.Mul(tmp1, Vr)
	Ktil := mat.NewDense(r, r, nil)
	Ktil.Mul(tmp2, SrInv)

	// 8. Eigendecomposition of K̃
	var eig mat.Eigen
	if ok := eig.Factorize(Ktil, mat.EigenRight); !ok {
		return nil
	}
	lambdaD := eig.Values(nil)
	var W mat.CDense
	eig.VectorsTo(&W)
	rC, _ := W.Dims()

	// 9. Per-mode residual (same formula as EDMD)
	UrTPsiX1 := mat.NewDense(r, NH-1, nil)
	UrTPsiX1.Mul(Ur.T(), PsiX1)
	UrTPsiX2 := mat.NewDense(r, NH-1, nil)
	UrTPsiX2.Mul(Ur.T(), PsiX2)

	projX1 := cdensMulReal(&W, UrTPsiX1, rC, NH-1, true)
	projX2 := cdensMulReal(&W, UrTPsiX2, rC, NH-1, true)

	resAll := computeResiduals(projX1, projX2, lambdaD, rC, NH-1)

	// 10. RMS amplitude across the full window (energy-weighted, better than
	//     initial-condition amplitude for lightly vs. heavily damped modes).
	//     amp_m = sqrt( mean_t |proj_m(t)|² )
	ampRMS := make([]float64, rC)
	for i := 0; i < rC; i++ {
		sumSq := 0.0
		for j := 0; j < NH-1; j++ {
			v := projX1[i][j]
			sumSq += real(v)*real(v) + imag(v)*imag(v)
		}
		if NH > 1 {
			ampRMS[i] = math.Sqrt(sumSq / float64(NH-1))
		}
	}

	// 11. Convert eigenvalues → freq/zeta + mode significance filter.
	resThr := cfg.ResThr
	if resThr <= 0 {
		resThr = 0.25
	}
	modes := make([]Mode, 0, rC)
	for i := 0; i < rC; i++ {
		lam := lambdaD[i]
		if cmplx.Abs(lam) < 1e-12 {
			lam = complex(1e-12, 0)
		}
		omegaC := cmplx.Log(lam) / complex(dt, 0)
		freqHz := imag(omegaC) / (2 * math.Pi)
		sigmaR := real(omegaC)
		omegaAbs := cmplx.Abs(omegaC)
		var zeta float64
		if omegaAbs > 1e-10 {
			zeta = -sigmaR / omegaAbs
		}

		zetaOK := cfg.ZetaMax <= 0 || zeta <= cfg.ZetaMax
		if freqHz > cfg.FFloor && freqHz < cfg.FMax &&
			zeta >= -0.02 && zetaOK && resAll[i] < resThr {
			modes = append(modes, Mode{FreqHz: freqHz, Zeta: zeta, Amp: ampRMS[i]})
		}
	}

	// 12. HODMD companion dealiasing: remove modes that are spectral aliases
	//     introduced by the delay embedding. An alias of a physical mode at f
	//     appears at f + k*(fs/d) for integer k ≠ 0. Keep the copy with the
	//     highest amplitude (most likely the physical one near fs/2 boundary).
	modes = hodmdDealias(modes, fs, d)

	// Cap by amplitude
	if len(modes) > maxModesPerWindow {
		sort.Slice(modes, func(a, b int) bool { return modes[a].Amp > modes[b].Amp })
		modes = modes[:maxModesPerWindow]
	}

	// Deduplicate ±5% (same as EDMD)
	modes = deduplicate(modes, 0.05)
	sort.Slice(modes, func(a, b int) bool { return modes[a].FreqHz < modes[b].FreqHz })
	return modes
}

// hodmdDealias removes eigenvalue aliases introduced by the d-delay Hankel
// embedding. For each mode at frequency f, aliases appear at f ± k*(fs/d)
// for integer k = 1, 2, …. When two modes are separated by exactly fs/d
// (within 5% tolerance), the one with lower amplitude is the alias.
// Only aliases that fall within the analysis band [FFloor, FMax] are removed;
// out-of-band aliases are filtered by the frequency gate already.
func hodmdDealias(modes []Mode, fs float64, d int) []Mode {
	if d <= 0 || len(modes) < 2 {
		return modes
	}
	aliasSep := fs / float64(d) // frequency separation between companions

	keep := make([]bool, len(modes))
	for i := range keep {
		keep[i] = true
	}

	for i := 0; i < len(modes); i++ {
		if !keep[i] {
			continue
		}
		for j := i + 1; j < len(modes); j++ {
			if !keep[j] {
				continue
			}
			diff := math.Abs(modes[i].FreqHz - modes[j].FreqHz)
			// Check if diff ≈ k * aliasSep for some positive integer k (k=1..4).
			for k := 1; k <= 4; k++ {
				sep := float64(k) * aliasSep
				if math.Abs(diff-sep)/sep < 0.05 {
					// These two are alias companions — discard the weaker one.
					if modes[i].Amp >= modes[j].Amp {
						keep[j] = false
					} else {
						keep[i] = false
					}
					break
				}
			}
		}
	}

	out := modes[:0]
	for i, m := range modes {
		if keep[i] {
			out = append(out, m)
		}
	}
	return out
}
