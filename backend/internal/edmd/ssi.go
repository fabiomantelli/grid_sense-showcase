package edmd

// SSI-COV (Stochastic Subspace Identification — Covariance-driven)
// Ported from APMedFasee/RBE.m (Van Overschee & De Moor, 1996, Algorithm 4.1).
// Best suited for ambient/continuous PMU data — this is the stochastic complement to EDMD.

import (
	"math"
	"math/cmplx"
	"sort"

	"gonum.org/v1/gonum/mat"
)

// SSIConfig mirrors Config/MPConfig for the SSI-COV method.
type SSIConfig struct {
	WindowSec  float64
	StepSec    float64
	BlockRows  int // k — Hankel block rows; auto if 0 (min(nWin/20, 40))
	ModelOrder int // n — state-space order retained after SVD; auto if 0 (BlockRows/2)
	FMax       float64
	FFloor     float64
	ZetaMax    float64
	UseDetrend bool
	UseButter  bool
	ButterOrd  int
	TrackTol   float64
	MinWindows int
}

// DefaultSSIConfig returns defaults matching APMedFasee/RBE.m GUI defaults.
// k=40 and n=20 balance accuracy against the typical 30s-60s windows we use.
func DefaultSSIConfig() SSIConfig {
	return SSIConfig{
		WindowSec:  60,
		StepSec:    10,
		BlockRows:  40,
		ModelOrder: 20,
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

// RunWindowedSSI applies SSI-COV in a sliding window using all input channels.
// Each channel is filtered independently; a stacked block-Hankel matrix preserves
// cross-channel phase information so anti-phase inter-area modes are not cancelled.
// Returns []WindowResult compatible with TrackModes — the tracker is fully reused.
func RunWindowedSSI(signal [][]float64, fs float64, cfg SSIConfig) ([]WindowResult, error) {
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
	if nWin < 60 || nStep < 1 || nWin >= nSamples {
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
		// Pass all channels for this window — no pre-averaging.
		channels := make([][]float64, nCh)
		for c := 0; c < nCh; c++ {
			win := make([]float64, nWin)
			copy(win, signal[c][i1:i2])
			channels[c] = win
		}
		tCenter := (float64(i1) + float64(i2-1)) / 2.0 / fs
		results[iw] = WindowResult{TimeSec: tCenter, Modes: runWindowSSI(channels, fs, cfg)}
	}
	return results, nil
}

// runWindowSSI applies SSI (CCA-based variant) to a multi-channel window.
//
// Each channel is filtered independently; the block-Hankel matrix Y is built by
// stacking each channel's [2k×N] sub-Hankel vertically → Y [2k·nCh × N].
// This preserves cross-channel phase so anti-phase inter-area modes are not cancelled.
//
// Algorithm:
//  1. Detrend + bandpass each channel
//  2. Build stacked Hankel Y [2k·nCh × N]
//  3. Split Yp=Y[0:k·nCh,:], Yf=Y[k·nCh:2k·nCh,:]
//  4. Covariances Rpp, Rff, Rfp [k·nCh × k·nCh]
//  5. Whiten: OC = Rff^{-½}·Rfp·Rpp^{-½T}
//  6. SVD of OC → observability matrix Ok
//  7. A = Ok[0:k·nCh-1,:]⁺·Ok[1:k·nCh,:]
//  8. eig(A) → freq/zeta; amp = max across channels
func runWindowSSI(signal [][]float64, fs float64, cfg SSIConfig) []Mode {
	nCh := len(signal)
	if nCh == 0 {
		return nil
	}
	n := len(signal[0])

	// 1. Detrend + bandpass each channel independently.
	nyq := fs / 2.0
	fLo := math.Max(cfg.FFloor, 0.01)
	fHi := math.Min(cfg.FMax, nyq*0.95)
	minLen := 3 * (2*cfg.ButterOrd + 1)
	processed := make([][]float64, nCh)
	for c, ch := range signal {
		proc := make([]float64, n)
		copy(proc, ch)
		if cfg.UseDetrend {
			proc = Detrend(proc)
		}
		if cfg.UseButter && fLo < fHi && n > minLen {
			proc = FiltFiltBP(proc, fs, fLo, fHi, cfg.ButterOrd)
		}
		processed[c] = proc
	}

	k := cfg.BlockRows
	if k <= 0 {
		k = n / 20
		if k > 40 {
			k = 40
		}
	}
	modelN := cfg.ModelOrder
	if modelN <= 0 {
		modelN = k / 2
	}
	// modelN must be < k·nCh (observability matrix rows) and reasonable.
	if modelN < 2 || modelN >= k*nCh {
		return nil
	}

	N := n - 2*k
	if N < 2*k {
		return nil
	}

	// 2. Build stacked block-Hankel Y [2k·nCh × N].
	// Row c*2k+i, col j = processed[c][i+j].
	// This interleaves all channels so cross-channel covariances are captured.
	rows2k := 2 * k * nCh
	Ydata := make([]float64, rows2k*N)
	for c := 0; c < nCh; c++ {
		for i := 0; i < 2*k; i++ {
			for j := 0; j < N; j++ {
				Ydata[(c*2*k+i)*N+j] = processed[c][i+j]
			}
		}
	}
	Y := mat.NewDense(rows2k, N, Ydata)

	// 3. Past and future blocks — each has k·nCh rows.
	kCh := k * nCh
	Yp := mat.DenseCopyOf(Y.Slice(0, kCh, 0, N))
	Yf := mat.DenseCopyOf(Y.Slice(kCh, 2*kCh, 0, N))

	// 4. Covariance matrices [k·nCh × k·nCh]
	scaleN := 1.0 / float64(N)
	var Rpp, Rff, Rfp mat.Dense
	Rpp.Mul(Yp, Yp.T())
	Rpp.Scale(scaleN, &Rpp)
	Rff.Mul(Yf, Yf.T())
	Rff.Scale(scaleN, &Rff)
	Rfp.Mul(Yf, Yp.T())
	Rfp.Scale(scaleN, &Rfp)

	// 4. SVD of Rff and Rpp → square-root inverses
	var svdF mat.SVD
	if ok := svdF.Factorize(&Rff, mat.SVDThin); !ok {
		return nil
	}
	svF := svdF.Values(nil)
	if len(svF) == 0 || svF[0] < 1e-14 {
		return nil
	}
	var Uf, Vf mat.Dense
	svdF.UTo(&Uf)
	svdF.VTo(&Vf)

	var svdP mat.SVD
	if ok := svdP.Factorize(&Rpp, mat.SVDThin); !ok {
		return nil
	}
	svP := svdP.Values(nil)
	if len(svP) == 0 || svP[0] < 1e-14 {
		return nil
	}
	var Up, Vp mat.Dense
	svdP.UTo(&Up)
	svdP.VTo(&Vp)

	sqrtSf, invSqrtSf := sqrtDiag(svF)
	_, invSqrtSp := sqrtDiag(svP)

	// Rff^{-½} = Vf · diag(invSqrtSf) · Uf'
	// Rpp^{-½} = Vp · diag(invSqrtSp) · Up'
	var Linv, Minv mat.Dense
	Linv.Mul(scaleCols(&Vf, invSqrtSf), Uf.T())
	Minv.Mul(scaleCols(&Vp, invSqrtSp), Up.T())

	// 5. OC = Linv · Rfp · Minv'   [k×k]
	var tmp, OC mat.Dense
	tmp.Mul(&Linv, &Rfp)
	OC.Mul(&tmp, Minv.T())

	// 6. SVD of OC
	var svdOC mat.SVD
	if ok := svdOC.Factorize(&OC, mat.SVDThin); !ok {
		return nil
	}
	svOC := svdOC.Values(nil)
	if len(svOC) < modelN {
		modelN = len(svOC)
	}
	if modelN < 2 {
		return nil
	}

	var UU mat.Dense
	svdOC.UTo(&UU)
	UUsub := mat.DenseCopyOf(UU.Slice(0, kCh, 0, modelN))

	// sqrtSvOC[i] = sqrt(svOC[i]) for the top modelN values
	sqrtSvOC := make([]float64, modelN)
	for i := 0; i < modelN; i++ {
		if svOC[i] > 0 {
			sqrtSvOC[i] = math.Sqrt(svOC[i])
		}
	}

	// Rff^{½} = Uf · diag(sqrtSf) · Vf'
	var sqrtRff mat.Dense
	sqrtRff.Mul(scaleCols(&Uf, sqrtSf), Vf.T())

	// Ok = sqrtRff · UUsub · diag(sqrtSvOC)   [k·nCh × modelN]
	var Ok mat.Dense
	Ok.Mul(&sqrtRff, scaleCols(UUsub, sqrtSvOC))

	// 7. A = Ok[0:k·nCh-1,:]⁺ · Ok[1:k·nCh,:]  — least-squares shift solve
	ok1 := mat.DenseCopyOf(Ok.Slice(0, kCh-1, 0, modelN))
	ok2 := mat.DenseCopyOf(Ok.Slice(1, kCh, 0, modelN))
	var A mat.Dense
	if err := A.Solve(ok1, ok2); err != nil {
		return nil
	}

	// 8. Eigenvalues + eigenvectors → s-plane → filter
	var eig mat.Eigen
	if ok := eig.Factorize(&A, mat.EigenRight); !ok {
		return nil
	}
	lambdaD := eig.Values(nil)

	// Amplitudes from the observability matrix — physically correct for SSI-CVA.
	// Ok = [C; C·A; C·A²; ...] [k·nCh × modelN]; the first nCh rows give the
	// output matrix C mapping state space → measurement space.
	// For each eigenvalue λ_m with eigenvector v_m:
	//   mode shape φ_m = C · v_m ∈ ℂ^nCh
	//   amplitude     = ||φ_m||₂  (Frobenius norm across sensors)
	// This replaces the previous mpAmplitudes() call which applied a Matrix Pencil
	// Vandermonde fit to SSI poles — mathematically inconsistent.
	// Reference: Van Overschee & De Moor (1996) §4.3, eq. 4.14.
	var eigVecs mat.CDense
	eig.VectorsTo(&eigVecs)
	rE, _ := eigVecs.Dims()

	// C = Ok[0:nCh, :] (nCh rows of the observability matrix at lag 0)
	outRows := nCh
	if outRows > kCh {
		outRows = kCh
	}
	dt := 1.0 / fs
	amps := make([]float64, len(lambdaD))
	for m := 0; m < len(lambdaD) && m < rE; m++ {
		var normSq float64
		for i := 0; i < outRows; i++ {
			var reSum, imSum float64
			for j := 0; j < rE; j++ {
				reSum += Ok.At(i, j) * real(eigVecs.At(j, m))
				imSum += Ok.At(i, j) * imag(eigVecs.At(j, m))
			}
			normSq += reSum*reSum + imSum*imSum
		}
		amps[m] = math.Sqrt(normSq)
	}

	modes := make([]Mode, 0, modelN/2)
	for i, lam := range lambdaD {
		if cmplx.Abs(lam) < 1e-12 {
			continue
		}
		omegaC := cmplx.Log(lam) / complex(dt, 0)
		freqHz := imag(omegaC) / (2 * math.Pi)
		if freqHz <= cfg.FFloor || freqHz >= cfg.FMax {
			continue
		}
		sigmaR := real(omegaC)
		omegaAbs := cmplx.Abs(omegaC)
		var zeta float64
		if omegaAbs > 1e-10 {
			zeta = -sigmaR / omegaAbs
		}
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

// sqrtDiag returns element-wise sqrt and 1/sqrt of a diagonal vector.
// Zero/near-zero entries produce 0 in both outputs (regularization).
func sqrtDiag(sv []float64) (sqrtV, invSqrtV []float64) {
	sqrtV = make([]float64, len(sv))
	invSqrtV = make([]float64, len(sv))
	for i, s := range sv {
		if s > 1e-14 {
			sqrtV[i] = math.Sqrt(s)
			invSqrtV[i] = 1.0 / sqrtV[i]
		}
	}
	return
}

// scaleCols returns a new Dense [r×c] where column j is m's column j scaled by factors[j].
func scaleCols(m mat.Matrix, factors []float64) *mat.Dense {
	r, c := m.Dims()
	result := mat.NewDense(r, c, nil)
	for j := 0; j < c && j < len(factors); j++ {
		for i := 0; i < r; i++ {
			result.Set(i, j, m.At(i, j)*factors[j])
		}
	}
	return result
}
