package edmd

import (
	"math"
	"math/cmplx"
	"sort"

	"gonum.org/v1/gonum/mat"
)

// SPDMDConfig controls Sparsity-Promoting DMD analysis.
// SP-DMD (Jovanović, Schmid & Nichols, Physics of Fluids 2014) adds an L1
// penalty on mode amplitudes to the standard DMD least-squares problem:
//
//	min_{a} ||X_proj − W·diag(a)·V||²_F  +  γ · ||a||₁
//
// where W are DMD eigenvectors, V is the Vandermonde matrix of eigenvalues,
// and X_proj is the data projected into the reduced subspace. The L1 penalty
// drives spurious-mode amplitudes to zero, leaving only the K most dynamically
// significant modes — without relying on residual thresholds or heuristic caps.
//
// Gamma controls sparsity: 0 = auto (0.1 × max|b|, typically keeps 3–8 modes).
// Larger Gamma → fewer modes.
type SPDMDConfig struct {
	WindowSec  float64 `json:"window_sec"`
	StepSec    float64 `json:"step_sec"`
	FMax       float64 `json:"f_max"`
	FFloor     float64 `json:"f_floor"`
	Delays     int     `json:"delays"`
	PolyDeg    int     `json:"poly_deg"`
	Rank       int     `json:"rank"`
	ZetaMax    float64 `json:"zeta_max"`
	TrackTol   float64 `json:"track_tol"`
	MinWindows int     `json:"min_windows"`
	UseDetrend bool    `json:"use_detrend"`
	UseNorm    bool    `json:"use_norm"`
	UseButter  bool    `json:"use_butter"`
	ButterOrd  int     `json:"butter_ord"`
	Gamma      float64 `json:"gamma"`       // L1 sparsity weight; 0 = auto
	ADMMIter   int     `json:"admm_iter"`   // ADMM iterations; 0 = default 80
	ADMMRho    float64 `json:"admm_rho"`    // ADMM penalty parameter; 0 = default 1.0
}

// DefaultSPDMDConfig returns defaults tuned for ambient PMU modal analysis.
func DefaultSPDMDConfig() SPDMDConfig {
	return SPDMDConfig{
		WindowSec:  30,
		StepSec:    5,
		FMax:       5.0,
		FFloor:     0.05,
		Delays:     0,
		PolyDeg:    1,
		Rank:       0,
		ZetaMax:    0.30,
		TrackTol:   0.10,
		MinWindows: 3,
		UseDetrend: true,
		UseNorm:    true,
		UseButter:  true,
		ButterOrd:  4,
		Gamma:      0,   // auto: 0.1 × max|b|
		ADMMIter:   80,
		ADMMRho:    1.0,
	}
}

// RunWindowedSPDMD applies SP-DMD over a sliding window.
func RunWindowedSPDMD(signal [][]float64, fs float64, cfg SPDMDConfig) ([]WindowResult, error) {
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
		results[iw] = WindowResult{TimeSec: tCenter, Modes: runSPDMDWindow(X, fs, cfg)}
	}
	return results, nil
}

// runSPDMDWindow runs SP-DMD on a single window.
// Follows the standard DMD pipeline up to eigendecomposition, then replaces
// the amplitude estimate with the ADMM-LASSO solution.
func runSPDMDWindow(X [][]float64, fs float64, cfg SPDMDConfig) []Mode {
	dt := 1.0 / fs
	nPMUs := len(X)
	nWin := len(X[0])

	// ── Preprocessing (identical to EDMD) ─────────────────────────────────────
	if cfg.UseDetrend {
		for k := range X {
			X[k] = Detrend(X[k])
		}
	}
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
	if cfg.UseNorm {
		X = StdNormalize(X)
	}

	// ── Dictionary + Hankel embedding (identical to EDMD) ─────────────────────
	Xaug := X
	if cfg.PolyDeg > 1 {
		Xaug = PolyAugment(X, cfg.PolyDeg)
	}
	nAug := len(Xaug)
	d := AutoDelays(fs, cfg.FMax, nAug, nWin, cfg.Delays)
	Psi := HankelEmbed(Xaug, d)
	if Psi == nil {
		return nil
	}
	NH := len(Psi[0])
	if NH < 4 {
		return nil
	}
	dimDict := len(Psi)

	PsiX1 := mat.NewDense(dimDict, NH-1, flattenCols(Psi, 0, NH-1))
	PsiX2 := mat.NewDense(dimDict, NH-1, flattenCols(Psi, 1, NH))

	// ── SVD + reduced operator (identical to EDMD) ─────────────────────────────
	var svd mat.SVD
	if ok := svd.Factorize(PsiX1, mat.SVDThin); !ok {
		return nil
	}
	sv := svd.Values(nil)
	r := selectRank(sv, cfg.Rank, cfg.PolyDeg > 1, dimDict)

	alphaReg := 0.0
	if cfg.PolyDeg > 1 {
		alphaReg = math.Sqrt(math.SmallestNonzeroFloat64) * sv[0] * sv[0] / float64(r)
	}

	var U, V mat.Dense
	svd.UTo(&U)
	svd.VTo(&V)
	Ur := U.Slice(0, dimDict, 0, r).(*mat.Dense)
	Vr := V.Slice(0, NH-1, 0, r).(*mat.Dense)

	SregInv := mat.NewDense(r, r, nil)
	for i := 0; i < r; i++ {
		SregInv.Set(i, i, 1.0/(sv[i]+alphaReg))
	}

	tmp1 := mat.NewDense(r, NH-1, nil)
	tmp1.Mul(Ur.T(), PsiX2)
	tmp2 := mat.NewDense(r, r, nil)
	tmp2.Mul(tmp1, Vr)
	Ktil := mat.NewDense(r, r, nil)
	Ktil.Mul(tmp2, SregInv)

	// ── Eigendecomposition ─────────────────────────────────────────────────────
	var eig mat.Eigen
	if ok := eig.Factorize(Ktil, mat.EigenRight); !ok {
		return nil
	}
	lambdaD := eig.Values(nil)
	var W mat.CDense
	eig.VectorsTo(&W)
	rC, _ := W.Dims()

	// Projected data in the reduced eigenvector basis.
	UrTPsiX1 := mat.NewDense(r, NH-1, nil)
	UrTPsiX1.Mul(Ur.T(), PsiX1)
	UrTPsiX2 := mat.NewDense(r, NH-1, nil)
	UrTPsiX2.Mul(Ur.T(), PsiX2)
	projX1 := cdensMulReal(&W, UrTPsiX1, rC, NH-1, true)
	projX2 := cdensMulReal(&W, UrTPsiX2, rC, NH-1, true)
	resAll := computeResiduals(projX1, projX2, lambdaD, rC, NH-1)
	kmsciAll := computeKMSCI(Ur, &W, nPMUs, rC)

	// ── Stage 1: EDMD-style pre-filter (freq / zeta / residual) ──────────────
	// The LASSO is applied only to the K pre-filtered modes (typically K ≤ 8).
	// Working with r=36+ modes causes ill-conditioned Gram matrices; restricting
	// to in-band, physically plausible candidates stabilises the ADMM.
	resThr := 0.35 // permissive first pass; LASSO does the fine selection
	type candidate struct {
		idx    int
		freqHz float64
		zeta   float64
		kmsci  float64
	}
	var cands []candidate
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
		if freqHz > cfg.FFloor && freqHz < cfg.FMax && zeta >= -0.02 && zetaOK && resAll[i] < resThr {
			cands = append(cands, candidate{i, freqHz, zeta, kmsciAll[i]})
		}
	}
	if len(cands) == 0 {
		return nil
	}

	// ── Stage 2: LASSO on the K pre-filtered candidates ──────────────────────
	K := len(cands)
	candLambda := make([]complex128, K)
	candProjX1 := make([][]complex128, K)
	for ci, c := range cands {
		candLambda[ci] = lambdaD[c.idx]
		candProjX1[ci] = projX1[c.idx]
	}

	rho := cfg.ADMMRho
	if rho <= 0 {
		rho = 1.0
	}
	maxIter := cfg.ADMMIter
	if maxIter <= 0 {
		maxIter = 80
	}
	// Sub-matrix of W for candidate indices only (K×K sub-CDense).
	Wsub := mat.NewCDense(rC, K, nil)
	for k := 0; k < K; k++ {
		for row := 0; row < rC; row++ {
			Wsub.Set(row, k, W.At(row, cands[k].idx))
		}
	}
	sparseAmp := sparsifyAmplitudes(candLambda, candProjX1, Wsub, K, NH-1, cfg.Gamma, rho, maxIter)

	// ── Build mode list from nonzero LASSO amplitudes ─────────────────────────
	modes := make([]Mode, 0, K)
	for ci, c := range cands {
		if sparseAmp[ci] < 1e-10 {
			continue
		}
		modes = append(modes, Mode{
			FreqHz: c.freqHz, Zeta: c.zeta,
			Amp: sparseAmp[ci], KMSCI: c.kmsci,
		})
	}

	if len(modes) > maxModesPerWindow {
		sort.Slice(modes, func(a, b int) bool { return modes[a].Amp > modes[b].Amp })
		modes = modes[:maxModesPerWindow]
	}
	modes = deduplicate(modes, 0.05)
	sort.Slice(modes, func(a, b int) bool { return modes[a].FreqHz < modes[b].FreqHz })
	return modes
}

// sparsifyAmplitudes solves the ADMM-LASSO for sparse DMD mode amplitudes.
//
// Objective: min_a ||X_proj − W·diag(a)·V||²_F + γ·||a||₁
//
// where:
//   - X_proj = projX1 [rC × T] — data in the reduced eigenvector basis
//   - W [rC × rC] — eigenvectors (columns = modes)
//   - V [rC × T] — Vandermonde of eigenvalues: V[m,t] = λ_m^t
//
// The objective has the normal-equations form:
//
//	G a = b   plus L1 regularisation
//
// where G = (W^H W) ⊙ (V V^H)^T   [Hadamard, rC×rC Hermitian PSD]
//
//	b[m] = diag(W^H · projX1 · V^H)[m]
//
// Solved via ADMM with variable splitting a = z:
//
//	a-update : (G + ρI) a  = b + ρ(z − u)   [complex linear system, size 2rC×2rC real]
//	z-update : z = S_{γ/ρ}(a + u)            [complex soft-threshold]
//	u-update : u = u + a − z
//
// Returns |a_m| for each mode (zero for modes driven to zero by the L1 penalty).
func sparsifyAmplitudes(
	lambdaD []complex128,
	projX1 [][]complex128,
	W *mat.CDense,
	rC, T int,
	gamma, rho float64,
	maxIter int,
) []float64 {
	if rC == 0 || T == 0 {
		return make([]float64, rC)
	}

	// ── Build Vandermonde V[m][t] = λ_m^t  (incremental, avoids cmplx.Pow) ──
	vand := make([][]complex128, rC)
	for m := 0; m < rC; m++ {
		vand[m] = make([]complex128, T)
		vand[m][0] = 1
		for t := 1; t < T; t++ {
			vand[m][t] = vand[m][t-1] * lambdaD[m]
		}
	}

	// ── G = (W^H W) ⊙ (V V^H)^T  ─────────────────────────────────────────────
	// WHW[m][n] = Σ_k conj(W[k,m]) * W[k,n]
	wRows, _ := W.Dims()
	whw := make([][]complex128, rC)
	vvh := make([][]complex128, rC)
	for m := 0; m < rC; m++ {
		whw[m] = make([]complex128, rC)
		vvh[m] = make([]complex128, rC)
	}
	for m := 0; m < rC; m++ {
		for n := 0; n < rC; n++ {
			var s1, s2 complex128
			for k := 0; k < wRows; k++ {
				s1 += cmplx.Conj(W.At(k, m)) * W.At(k, n)
			}
			for t := 0; t < T; t++ {
				s2 += vand[m][t] * cmplx.Conj(vand[n][t])
			}
			whw[m][n] = s1
			vvh[m][n] = s2
		}
	}
	// G[m][n] = WHW[m][n] * VVH[n][m]  (Hadamard with transposed VVH)
	gMat := make([][]complex128, rC)
	for m := 0; m < rC; m++ {
		gMat[m] = make([]complex128, rC)
		for n := 0; n < rC; n++ {
			gMat[m][n] = whw[m][n] * vvh[n][m]
		}
	}

	// ── b[m] = diag(W^H · projX1 · V^H)[m] ──────────────────────────────────
	// projX1_VH[k][n] = Σ_t projX1[k][t] * conj(vand[n][t])
	// b[m] = Σ_k conj(W[k,m]) * projX1_VH[k][m]
	b := make([]complex128, rC)
	for m := 0; m < rC; m++ {
		for k := 0; k < rC; k++ {
			// projX1_VH[k][m] = Σ_t projX1[k][t] * conj(vand[m][t])
			var pvh complex128
			for t := 0; t < T; t++ {
				pvh += projX1[k][t] * cmplx.Conj(vand[m][t])
			}
			b[m] += cmplx.Conj(W.At(k, m)) * pvh
		}
	}

	// Normalize G and b by T so amplitudes are in per-snapshot units.
	// Without this, b = O(T) while a (solved from (G+ρI)a=b) is O(1),
	// making the auto γ = 0.1·max|b| = O(T) drive all amplitudes to zero.
	invT := 1.0 / float64(T)
	for m := 0; m < rC; m++ {
		b[m] *= complex(invT, 0)
		for n := 0; n < rC; n++ {
			gMat[m][n] *= complex(invT, 0)
		}
	}

	// ── Auto-select γ if not specified ─────────────────────────────────────────
	if gamma <= 0 {
		maxB := 0.0
		for _, v := range b {
			if a := cmplx.Abs(v); a > maxB {
				maxB = a
			}
		}
		gamma = 0.1 * maxB
	}

	// ── Adaptive ρ: scale ADMM penalty by max diagonal of G ──────────────────
	// When G has large norm (non-orthogonal eigenvectors, rC large), ρ=1 leads
	// to ||(G+ρI)^{-1}b|| ≪ γ/ρ, zeroing all modes. Setting ρ = max_diag(G)
	// normalizes G toward the identity, making ADMM numerically stable.
	if rho <= 0 {
		rho = 1.0
	}
	maxDiagG := 0.0
	for m := 0; m < rC; m++ {
		if d := real(gMat[m][m]); d > maxDiagG {
			maxDiagG = d
		}
	}
	if maxDiagG > rho {
		rho = maxDiagG
	}

	// ── Build real 2rC × 2rC system for (G + ρI) ─────────────────────────────
	// [G_re + ρI,  -G_im ] [a_re]   [rhs_re]
	// [G_im,        G_re + ρI] [a_im] = [rhs_im]
	sz := 2 * rC
	GR := mat.NewDense(sz, sz, nil)
	for m := 0; m < rC; m++ {
		for n := 0; n < rC; n++ {
			re := real(gMat[m][n])
			im := imag(gMat[m][n])
			GR.Set(m, n, re)
			GR.Set(m, rC+n, -im)
			GR.Set(rC+m, n, im)
			GR.Set(rC+m, rC+n, re)
		}
		GR.Set(m, m, GR.At(m, m)+rho)
		GR.Set(rC+m, rC+m, GR.At(rC+m, rC+m)+rho)
	}

	// Precompute GRInv = inv(G + ρI) once; used every ADMM iteration.
	var GRInv mat.Dense
	if err := GRInv.Inverse(GR); err != nil {
		// Fallback: return initial-condition amplitudes (|projX1[:,0]|)
		out := make([]float64, rC)
		for i := 0; i < rC; i++ {
			out[i] = cmplx.Abs(projX1[i][0])
		}
		return out
	}

	// ── ADMM loop ─────────────────────────────────────────────────────────────
	a := make([]complex128, rC) // primal variable
	z := make([]complex128, rC) // auxiliary
	u := make([]complex128, rC) // scaled dual

	tau := gamma / rho // soft-threshold level

	rhs := mat.NewDense(sz, 1, nil)
	sol := mat.NewDense(sz, 1, nil)

	for iter := 0; iter < maxIter; iter++ {
		// a-update: a = GRInv * (b + ρ(z-u))
		for m := 0; m < rC; m++ {
			v := b[m] + complex(rho, 0)*(z[m]-u[m])
			rhs.Set(m, 0, real(v))
			rhs.Set(rC+m, 0, imag(v))
		}
		sol.Mul(&GRInv, rhs)
		for m := 0; m < rC; m++ {
			a[m] = complex(sol.At(m, 0), sol.At(rC+m, 0))
		}

		// z-update: complex soft-threshold S_τ(a + u)
		for m := 0; m < rC; m++ {
			v := a[m] + u[m]
			mag := cmplx.Abs(v)
			if mag > tau {
				z[m] = complex((mag-tau)/mag, 0) * v
			} else {
				z[m] = 0
			}
		}

		// u-update
		for m := 0; m < rC; m++ {
			u[m] += a[m] - z[m]
		}
	}

	// Return |z_m| as sparse amplitudes (z = the L1-regularised amplitude vector)
	out := make([]float64, rC)
	for m := 0; m < rC; m++ {
		out[m] = cmplx.Abs(z[m])
	}
	return out
}
