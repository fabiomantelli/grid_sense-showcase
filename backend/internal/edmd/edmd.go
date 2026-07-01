package edmd

import (
	"math"
	"math/cmplx"
	"sort"

	"gonum.org/v1/gonum/mat"
)

// Config mirrors the MATLAB GUI parameters for EDMD_Janelada.
type Config struct {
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
	// ResThr is the EDMD per-mode residual threshold.
	// Simulation/clean data: 0.20; real noisy PMU data: 0.30–0.40.
	// Default 0.35 balances spurious-mode rejection against PMU measurement noise.
	ResThr     float64 `json:"res_thr"`
}

// DefaultConfig returns defaults matching MATLAB GUI defaults.
func DefaultConfig() Config {
	return Config{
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
		ResThr:     0.35,
	}
}

// Mode is one identified oscillatory mode from a single EDMD window.
type Mode struct {
	FreqHz float64 `json:"freq_hz"`
	Zeta   float64 `json:"zeta"`  // positive = stable, negative = unstable
	Amp    float64 `json:"amp"`
	KMSCI  float64 `json:"kmsci"` // Koopman Mode Spectral Coherence Index (EDMD only; 0–1; >0.45 = inter-area)
}

// WindowResult holds modes detected in one sliding window.
type WindowResult struct {
	TimeSec float64 `json:"time_sec"`
	Modes   []Mode  `json:"modes"`
}

const maxModesPerWindow = 6

// RunWindowed is the top-level entry point. signal is [nPMUs][nSamples].
func RunWindowed(signal [][]float64, fs float64, cfg Config) ([]WindowResult, error) {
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
	// Cap windows to bound CPU time; increase step proportionally for long datasets.
	const maxWindows = 300
	if nWindows > maxWindows {
		nStep = (nSamples-nWin)/(maxWindows-1) + 1
		nWindows = (nSamples-nWin)/nStep + 1
	}

	results := make([]WindowResult, nWindows)
	nPMUs := len(signal)
	for iw := 0; iw < nWindows; iw++ {
		i1 := iw * nStep
		i2 := i1 + nWin
		X := make([][]float64, nPMUs)
		for k := 0; k < nPMUs; k++ {
			X[k] = make([]float64, nWin)
			copy(X[k], signal[k][i1:i2])
		}
		tCenter := (float64(i1) + float64(i2-1)) / 2.0 / fs
		results[iw] = WindowResult{TimeSec: tCenter, Modes: RunSingleWindow(X, fs, cfg)}
	}
	return results, nil
}

// RunSingleWindow is the per-window EDMD core (edmd_run_window in MATLAB).
func RunSingleWindow(X [][]float64, fs float64, cfg Config) []Mode {
	dt := 1.0 / fs
	nPMUs := len(X) // original channel count before dictionary augmentation
	nWin := len(X[0])

	// 1. Detrend
	if cfg.UseDetrend {
		for k := range X {
			X[k] = Detrend(X[k])
		}
	}

	// 2. Bandpass filter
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

	// 3. Std normalization
	if cfg.UseNorm {
		X = StdNormalize(X)
	}

	// 4. Dictionary augmentation
	Xaug := X
	if cfg.PolyDeg > 1 {
		Xaug = PolyAugment(X, cfg.PolyDeg)
	}
	nAug := len(Xaug)

	// 5. Auto delays
	d := AutoDelays(fs, cfg.FMax, nAug, nWin, cfg.Delays)

	// 6. Hankel embedding → Psi [nAug*d x NH]
	Psi := HankelEmbed(Xaug, d)
	if Psi == nil {
		return nil
	}
	NH := len(Psi[0])
	if NH < 4 {
		return nil
	}
	dimDict := len(Psi)

	// Build gonum matrices PsiX1 [dimDict x NH-1], PsiX2 [dimDict x NH-1]
	PsiX1 := mat.NewDense(dimDict, NH-1, flattenCols(Psi, 0, NH-1))
	PsiX2 := mat.NewDense(dimDict, NH-1, flattenCols(Psi, 1, NH))

	// 7. SVD of PsiX1 (thin)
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

	// S_reg^-1 = diag(1/(sv[i]+alpha))
	SregInv := mat.NewDense(r, r, nil)
	for i := 0; i < r; i++ {
		SregInv.Set(i, i, 1.0/(sv[i]+alphaReg))
	}

	// 8. K_tilde = Ur' * PsiX2 * Vr * SregInv  [r x r]
	tmp1 := mat.NewDense(r, NH-1, nil)
	tmp1.Mul(Ur.T(), PsiX2)
	tmp2 := mat.NewDense(r, r, nil)
	tmp2.Mul(tmp1, Vr)
	Ktil := mat.NewDense(r, r, nil)
	Ktil.Mul(tmp2, SregInv)

	// 9. Eigendecomposition of K_tilde
	var eig mat.Eigen
	if ok := eig.Factorize(Ktil, mat.EigenRight); !ok {
		return nil
	}
	lambdaD := eig.Values(nil) // []complex128

	// Right eigenvectors W [r x r] complex
	var W mat.CDense
	eig.VectorsTo(&W)
	rC, _ := W.Dims()

	// 10. Residual: Proj = W^H * Ur' * PsiX{1,2}
	UrTPsiX1 := mat.NewDense(r, NH-1, nil)
	UrTPsiX1.Mul(Ur.T(), PsiX1)
	UrTPsiX2 := mat.NewDense(r, NH-1, nil)
	UrTPsiX2.Mul(Ur.T(), PsiX2)

	projX1 := cdensMulReal(&W, UrTPsiX1, rC, NH-1, true)
	projX2 := cdensMulReal(&W, UrTPsiX2, rC, NH-1, true)

	ampIC := make([]float64, rC)
	for i := 0; i < rC; i++ {
		ampIC[i] = cmplx.Abs(projX1[i][0])
	}
	resAll := computeResiduals(projX1, projX2, lambdaD, rC, NH-1)

	// 11. Convert eigenvalues → freq/zeta + filter
	kmsciAll := computeKMSCI(Ur, &W, nPMUs, rC)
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
		resThr := cfg.ResThr
		if resThr <= 0 {
			resThr = 0.35
		}
		if freqHz > cfg.FFloor && freqHz < cfg.FMax &&
			zeta >= -0.02 && zetaOK && resAll[i] < resThr {
			modes = append(modes, Mode{FreqHz: freqHz, Zeta: zeta, Amp: ampIC[i], KMSCI: kmsciAll[i]})
		}
	}

	// Cap by amplitude
	if len(modes) > maxModesPerWindow {
		sort.Slice(modes, func(a, b int) bool { return modes[a].Amp > modes[b].Amp })
		modes = modes[:maxModesPerWindow]
	}

	// 12. Deduplicate ±5%
	modes = deduplicate(modes, 0.05)

	sort.Slice(modes, func(a, b int) bool { return modes[a].FreqHz < modes[b].FreqHz })
	return modes
}

// selectRank implements Gavish-Donoho + 95% energy cap.
func selectRank(sv []float64, rParam int, isPoly bool, dimDict int) int {
	if rParam > 0 {
		if rParam > len(sv) {
			return len(sv)
		}
		return rParam
	}
	n := len(sv)
	m := float64(dimDict)
	nf := float64(n)
	beta := math.Min(m, nf) / math.Max(m, nf)
	omega := 0.56*beta*beta*beta - 0.95*beta*beta + 1.82*beta + 1.43
	medSV := median(sv)
	tauGD := omega * medSV
	rGD := 0
	for _, s := range sv {
		if s > tauGD {
			rGD++
		}
	}
	total := 0.0
	for _, s := range sv {
		total += s * s
	}
	cumE := 0.0
	r95 := n
	for i, s := range sv {
		cumE += s * s
		if cumE/total >= 0.95 {
			r95 = i + 1
			break
		}
	}
	r := rGD
	if r95 > r {
		r = r95
	}
	if r >= n {
		r = n - 1
	}
	if isPoly {
		rCap := dimDict / 8
		if rCap < 8 {
			rCap = 8
		}
		if r > rCap {
			r = rCap
		}
	}
	if r < 2 {
		r = 2
	}
	return r
}

func median(sv []float64) float64 {
	n := len(sv)
	if n == 0 {
		return 0
	}
	sorted := make([]float64, n)
	copy(sorted, sv)
	sort.Float64s(sorted)
	if n%2 == 0 {
		return (sorted[n/2-1] + sorted[n/2]) / 2
	}
	return sorted[n/2]
}

// flattenCols extracts columns [colStart, colEnd) from [][]float64 as row-major slice.
func flattenCols(M [][]float64, colStart, colEnd int) []float64 {
	rows := len(M)
	cols := colEnd - colStart
	out := make([]float64, rows*cols)
	for i, row := range M {
		for j := 0; j < cols; j++ {
			out[i*cols+j] = row[colStart+j]
		}
	}
	return out
}

// cdensMulReal computes W^H * A where W is CDense and A is real Dense.
// If conjugate=true, computes conjugate transpose of W (W^H); otherwise W.
func cdensMulReal(W *mat.CDense, A *mat.Dense, rC, cols int, conjugate bool) [][]complex128 {
	aRows, _ := A.Dims()
	out := make([][]complex128, rC)
	for i := range out {
		out[i] = make([]complex128, cols)
	}
	for i := 0; i < rC; i++ {
		for j := 0; j < cols; j++ {
			var sum complex128
			for k := 0; k < aRows; k++ {
				var wVal complex128
				if conjugate {
					wVal = cmplx.Conj(W.At(k, i)) // W^H[i,k] = conj(W[k,i])
				} else {
					wVal = W.At(i, k)
				}
				sum += wVal * complex(A.At(k, j), 0)
			}
			out[i][j] = sum
		}
	}
	return out
}

// computeResiduals computes per-mode EDMD residual.
func computeResiduals(projX1, projX2 [][]complex128, lambda []complex128, rC, nCols int) []float64 {
	res := make([]float64, rC)
	for i := 0; i < rC; i++ {
		denom, num := 0.0, 0.0
		for j := 0; j < nCols; j++ {
			diff := projX2[i][j] - lambda[i]*projX1[i][j]
			num += real(diff)*real(diff) + imag(diff)*imag(diff)
			denom += real(projX1[i][j])*real(projX1[i][j]) + imag(projX1[i][j])*imag(projX1[i][j])
		}
		if denom > 1e-12 {
			res[i] = math.Sqrt(num) / (math.Sqrt(denom) + 1e-30)
		} else {
			res[i] = 1.0
		}
	}
	return res
}

// deduplicate removes modes within tol relative frequency difference, keeping highest amplitude.
func deduplicate(modes []Mode, tol float64) []Mode {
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
			relDiff := math.Abs(modes[i].FreqHz-modes[j].FreqHz) / (modes[i].FreqHz + 1e-30)
			if relDiff < tol {
				if modes[i].Amp >= modes[j].Amp {
					keep[j] = false
				} else {
					keep[i] = false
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

// computeKMSCI computes the Koopman Mode Spectral Coherence Index for each mode.
// KMSCI_i = |mean(exp(j·∠(Ur @ W[:,i])[0:nPMUs]))| ∈ [0,1].
// Values > 0.45 indicate a coherent inter-area oscillation across PMUs.
// Returns a zero slice when nPMUs < 2 (single-channel input has no cross-PMU phase info).
func computeKMSCI(Ur *mat.Dense, W *mat.CDense, nPMUs, r int) []float64 {
	kmsci := make([]float64, r)
	if nPMUs < 2 {
		return kmsci
	}
	urRows, _ := Ur.Dims()
	nUsed := nPMUs
	if nUsed > urRows {
		nUsed = urRows
	}
	for i := 0; i < r; i++ {
		var sumRe, sumIm float64
		count := 0
		for row := 0; row < nUsed; row++ {
			// Phi[row,i] = Σ_k Ur[row,k] * W[k,i]
			var re, im float64
			for k := 0; k < r; k++ {
				u := Ur.At(row, k)
				re += u * real(W.At(k, i))
				im += u * imag(W.At(k, i))
			}
			mag := math.Sqrt(re*re + im*im)
			if mag > 1e-12 {
				sumRe += re / mag
				sumIm += im / mag
				count++
			}
		}
		if count > 0 {
			f := float64(count)
			kmsci[i] = math.Sqrt((sumRe/f)*(sumRe/f) + (sumIm/f)*(sumIm/f))
		}
	}
	return kmsci
}
