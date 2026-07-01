package edmd

// ESPRIT — Estimation of Signal Parameters via Rotational Invariance Techniques.
//
// Roy & Kailath, IEEE TASSP 37(7), 1989. LS-ESPRIT variant.
//
// Unlike EDMD (which reconstructs the full Koopman operator K: X' ≈ K·X) or
// Matrix Pencil (which uses right singular vectors of the Hankel), ESPRIT directly
// exploits the rotational-invariance between two overlapping sub-arrays of the
// signal subspace (left singular vectors U of the data matrix). The rotation
// operator Φ is found by least-squares without ever forming K explicitly — this
// gives superior numerical conditioning and higher frequency resolution for
// closely-spaced modes (separation < 0.05 Hz) where EDMD/MP tend to merge two
// poles into one.
//
// Per-channel analysis (same approach as Matrix Pencil): anti-phase inter-area
// modes visible in individual channels are preserved; deduplication retains the
// highest-amplitude copy when two channels detect the same mode.

import (
	"math"
	"math/cmplx"
	"sort"

	"gonum.org/v1/gonum/mat"
)

// forwardBackwardCov computes the FB-averaged spatial covariance matrix via
// R_fb = (R + J·R·J) / 2  where R = D·D' and J is the exchange matrix.
//
// Returns *mat.SymDense (implements mat.Symmetric) for direct use with
// mat.EigenSym. Cost: O(rows²·cols) for D·D' + O(rows²) for FB averaging,
// then O(rows³) for the eigendecomposition — about 1.5× the original SVD.
func forwardBackwardCov(D *mat.Dense) *mat.SymDense {
	rows, _ := D.Dims()
	var Rdense mat.Dense
	Rdense.Mul(D, D.T())
	Rfb := mat.NewSymDense(rows, nil)
	for i := 0; i < rows; i++ {
		for j := i; j < rows; j++ {
			v := (Rdense.At(i, j) + Rdense.At(rows-1-i, rows-1-j)) * 0.5
			Rfb.SetSym(i, j, v)
		}
	}
	return Rfb
}

// tlsESPRIT solves the rotation operator Φ via Total Least Squares (Roy & Kailath
// 1989, TLS variant). Compared to LS (Φ = pinv(E1)·E2), TLS accounts for noise
// in both shift sub-arrays and produces an unbiased estimate at moderate SNR.
//
// C = [E1 | E2] (L × 2r) → SVD → partition V into noise subspace V_n (last r cols)
// Φ_TLS = -V_n1 · inv(V_n2)  where V_n1 = V_n[0:r,:], V_n2 = V_n[r:2r,:]
//
// Falls back to LS when the system is underdetermined (L ≤ 2r) or when V22
// is singular, so callers never need to handle the error specially.
func tlsESPRIT(E1, E2 *mat.Dense) *mat.Dense {
	L, r := E1.Dims()

	// Underdetermined: fall back to LS.
	if L <= 2*r {
		var Phi mat.Dense
		if err := Phi.Solve(E1, E2); err != nil {
			return nil
		}
		return &Phi
	}

	// C = [E1 | E2]  (L × 2r)
	C := mat.NewDense(L, 2*r, nil)
	for i := 0; i < L; i++ {
		for j := 0; j < r; j++ {
			C.Set(i, j, E1.At(i, j))
			C.Set(i, r+j, E2.At(i, j))
		}
	}

	var svd mat.SVD
	if ok := svd.Factorize(C, mat.SVDThin); !ok {
		return nil
	}
	var V mat.Dense
	svd.VTo(&V) // V is 2r × 2r

	// Noise subspace = last r columns of V (smallest singular values).
	Vn1 := mat.DenseCopyOf(V.Slice(0, r, r, 2*r))   // top-right   r × r
	Vn2 := mat.DenseCopyOf(V.Slice(r, 2*r, r, 2*r)) // bottom-right r × r

	// Φ_TLS = -Vn1 · inv(Vn2); fall back to LS if Vn2 is singular.
	var Vn2inv mat.Dense
	if err := Vn2inv.Inverse(Vn2); err != nil {
		var Phi mat.Dense
		if err2 := Phi.Solve(E1, E2); err2 != nil {
			return nil
		}
		return &Phi
	}
	Phi := mat.NewDense(r, r, nil)
	Phi.Mul(Vn1, &Vn2inv)
	Phi.Scale(-1, Phi)
	return Phi
}

// ESPRITConfig holds parameters for windowed ESPRIT analysis.
type ESPRITConfig struct {
	WindowSec  float64
	StepSec    float64
	ModelOrder int // signal subspace dimension p; 0 = auto (SVD threshold 1e-3)
	FMax       float64
	FFloor     float64
	ZetaMax    float64
	UseDetrend bool
	UseButter  bool
	ButterOrd  int
	TrackTol   float64
	MinWindows int
	UseVMD     bool // pre-denoise each channel with VMD before subspace estimation
	VMDK       int  // number of VMD modes; 0 → auto (4)
	UseFB      bool // forward-backward covariance averaging (historical analysis only)
}

// DefaultESPRITConfig returns defaults matching the inter-area / local-mode bands.
func DefaultESPRITConfig() ESPRITConfig {
	return ESPRITConfig{
		WindowSec:  30,
		StepSec:    5,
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

// RunWindowedESPRIT applies ESPRIT per-channel in a sliding window.
// Returns []WindowResult compatible with TrackModes — the tracker is fully reused.
func RunWindowedESPRIT(signal [][]float64, fs float64, cfg ESPRITConfig) ([]WindowResult, error) {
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
	if nWin < 30 || nStep < 1 || nWin > nSamples {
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

	nCh := len(signal)
	results := make([]WindowResult, nWindows)
	for iw := 0; iw < nWindows; iw++ {
		i1 := iw * nStep
		i2 := i1 + nWin
		tCenter := (float64(i1) + float64(i2-1)) / 2.0 / fs
		var allModes []Mode
		for c := 0; c < nCh; c++ {
			win := make([]float64, nWin)
			copy(win, signal[c][i1:i2])
			allModes = append(allModes, runESPRITChannel(win, fs, cfg)...)
		}
		allModes = deduplicate(allModes, 0.05)
		if len(allModes) > maxModesPerWindow {
			sort.Slice(allModes, func(a, b int) bool { return allModes[a].Amp > allModes[b].Amp })
			allModes = allModes[:maxModesPerWindow]
		}
		sort.Slice(allModes, func(a, b int) bool { return allModes[a].FreqHz < allModes[b].FreqHz })
		results[iw] = WindowResult{TimeSec: tCenter, Modes: allModes}
	}
	return results, nil
}

// runESPRITChannel applies TLS-ESPRIT with forward-backward averaging to a single channel.
//
// Algorithm (improvements over classic LS-ESPRIT):
//  1. Detrend + bandpass; optional VMD pre-denoising.
//  2. Build data matrix D [(L+1) × (N-L)]: D[i,j] = x[i+j], L = N/3.
//  3. Forward-backward averaging: D_fb = [D; J·D·J] (doubles snapshots).
//  4. Thin SVD of D_fb → U [(2L+2) × r] (signal subspace, more stable).
//  5. Sub-arrays E_1 = U[0:L,:], E_2 = U[1:L+1,:] (shift-invariance pair).
//  6. TLS-ESPRIT: Φ via noise-subspace of [E1|E2]; falls back to LS if needed.
//  7. Eigenvalues of Φ → discrete poles → physical modes.
func runESPRITChannel(x []float64, fs float64, cfg ESPRITConfig) []Mode {
	n := len(x)

	// ── 1. Preprocess ────────────────────────────────────────────────────────
	if cfg.UseDetrend {
		x = Detrend(x)
	}
	nyq := fs / 2.0
	fLo := math.Max(cfg.FFloor, 0.01)
	fHi := math.Min(cfg.FMax, nyq*0.95)
	if cfg.UseButter {
		minLen := 3 * (2*cfg.ButterOrd + 1)
		if fLo < fHi && n > minLen {
			x = FiltFiltBP(x, fs, fLo, fHi, cfg.ButterOrd)
		}
	}
	if cfg.UseVMD {
		x = DenoiseVMD(x, fs, fLo, fHi, cfg.VMDK)
	}

	// ── 2. Data matrix D [(L+1) × (N-L)] ─────────────────────────────────────
	// Pencil parameter L = N/3 (Sarkar 1995).
	L := n / 3
	if L < 4 || L >= n {
		return nil
	}
	cols := n - L
	if cols < L+1 {
		return nil
	}

	Ddata := make([]float64, (L+1)*cols)
	for i := 0; i <= L; i++ {
		for j := 0; j < cols; j++ {
			Ddata[i*cols+j] = x[i+j]
		}
	}
	D := mat.NewDense(L+1, cols, Ddata)

	// ── 3 & 4. Signal subspace U [(L+1) × r] ─────────────────────────────────
	// Two paths depending on UseFB:
	//   Live (UseFB=false): thin SVD of D — O(L²·cols), same as original.
	//   Historical (UseFB=true): eigendecomposition of R_fb = (D·D' + J·D·D'·J)/2
	//     — O(L²·cols) for D·D' + O(L³) for eig, ≈2× original but far cheaper
	//     than building [D; J·D·J] and doing a 2× larger SVD.
	var sv []float64
	var Ufull mat.Dense

	if cfg.UseFB {
		Rfb := forwardBackwardCov(D)
		var eigSym mat.EigenSym
		if ok := eigSym.Factorize(Rfb, true); !ok {
			return nil
		}
		eigenvals := eigSym.Values(nil) // ascending order
		if len(eigenvals) == 0 || eigenvals[len(eigenvals)-1] < 1e-24 {
			return nil
		}
		// Convert eigenvalues to pseudo-singular-values and reverse to descending.
		sv = make([]float64, len(eigenvals))
		for i, ev := range eigenvals {
			if ev < 0 {
				ev = 0
			}
			sv[len(eigenvals)-1-i] = math.Sqrt(ev)
		}
		var Utmp mat.Dense
		eigSym.VectorsTo(&Utmp)
		// Reverse columns (ascending eigenvalue → descending singular value order).
		rows, cols2 := Utmp.Dims()
		Ufull = *mat.NewDense(rows, cols2, nil)
		for j := 0; j < cols2; j++ {
			for i := 0; i < rows; i++ {
				Ufull.Set(i, j, Utmp.At(i, cols2-1-j))
			}
		}
	} else {
		var svd mat.SVD
		if ok := svd.Factorize(D, mat.SVDThin); !ok {
			return nil
		}
		sv = svd.Values(nil)
		svd.UTo(&Ufull)
	}

	if len(sv) == 0 || sv[0] < 1e-12 {
		return nil
	}

	// Signal subspace dimension: SVs above threshold 1e-3 × max, or configured.
	r := cfg.ModelOrder
	if r <= 0 {
		svThr := sv[0] * 1e-3
		for _, s := range sv {
			if s > svThr {
				r++
			}
		}
		if r > maxModesPerWindow*3 {
			r = maxModesPerWindow * 3
		}
	}
	if r < 1 || r > len(sv) {
		return nil
	}

	// ── 5. Shift sub-arrays ───────────────────────────────────────────────────
	// E_1 = U[0:L, :r]  size L × r
	// E_2 = U[1:L+1, :r] size L × r
	E1 := mat.DenseCopyOf(Ufull.Slice(0, L, 0, r))
	E2 := mat.DenseCopyOf(Ufull.Slice(1, L+1, 0, r))

	// ── 6. TLS-ESPRIT: Φ via noise subspace of [E1 | E2] ─────────────────────
	PhiPtr := tlsESPRIT(E1, E2)
	if PhiPtr == nil {
		return nil
	}
	Phi := *PhiPtr

	// ── 7. Eigenvalues of Φ → discrete poles ─────────────────────────────────
	var eig mat.Eigen
	if ok := eig.Factorize(&Phi, mat.EigenRight); !ok {
		return nil
	}
	lambdas := eig.Values(nil)
	amps := mpAmplitudes(lambdas, x)

	dt := 1.0 / fs
	modes := make([]Mode, 0, r)
	for i, lam := range lambdas {
		if imag(lam) <= 1e-10 {
			continue // keep positive-frequency half only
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
	return modes
}
