package edmd

import (
	"math"
	"math/cmplx"
	"math/rand"
	"sort"

	"gonum.org/v1/gonum/mat"
)

// MPConfig contains parameters for windowed Matrix Pencil (GPF) analysis.
// Mirrors Config for the fields relevant to this method.
type MPConfig struct {
	WindowSec  float64
	StepSec    float64
	FMax       float64
	FFloor     float64
	ZetaMax    float64
	UseDetrend bool
	UseButter  bool
	ButterOrd  int
	TrackTol   float64
	MinWindows int
}

// DefaultMPConfig returns defaults matching MATLAB Matrix_Pencil.m GUI defaults.
func DefaultMPConfig() MPConfig {
	return MPConfig{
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

// RunWindowedMP applies the Matrix Pencil (Generalized Pencil of Function) method
// in a sliding window, averaging all input channels for a single-channel estimate.
// Returns []WindowResult compatible with TrackModes — the tracker is fully reused.
func RunWindowedMP(signal [][]float64, fs float64, cfg MPConfig) ([]WindowResult, error) {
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

	// Analyse each channel independently and union the detected modes.
	// Channel averaging was removed: anti-phase inter-area modes (ch1=+A·sin(ωt),
	// ch2=−A·sin(ωt)) cancel in the mean and become invisible. Per-channel analysis
	// finds the mode in each channel; deduplication keeps the highest-amplitude copy.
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
			allModes = append(allModes, runWindowMP(win, fs, cfg)...)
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

// runWindowMP applies the Generalized Pencil of Functions to a single window.
// Algorithm: Hua & Sarkar (1990), identical to MATLAB Matrix_Pencil.m.
func runWindowMP(x []float64, fs float64, cfg MPConfig) []Mode {
	n := len(x)

	// 1. Detrend
	if cfg.UseDetrend {
		x = Detrend(x)
	}

	// 2. Zero-phase Butterworth bandpass
	if cfg.UseButter {
		nyq := fs / 2.0
		fLo := math.Max(cfg.FFloor, 0.01)
		fHi := math.Min(cfg.FMax, nyq*0.95)
		minLen := 3 * (2*cfg.ButterOrd + 1)
		if fLo < fHi && n > minLen {
			x = FiltFiltBP(x, fs, fLo, fHi, cfg.ButterOrd)
		}
	}

	// 3. Pencil parameter L = 5N/12 (standard heuristic from Sarkar 1995)
	L := int(math.Round(float64(n) * 5.0 / 12.0))
	if L < 4 || L >= n {
		return nil
	}

	// 4. Build Hankel matrix Y [(n-L) × (L+1)]:  Y[i,j] = x[i+j]
	rows := n - L
	cols := L + 1
	Ydata := make([]float64, rows*cols)
	for i := 0; i < rows; i++ {
		for j := 0; j < cols; j++ {
			Ydata[i*cols+j] = x[i+j]
		}
	}
	Y := mat.NewDense(rows, cols, Ydata)

	// 5. Thin SVD of Y
	var svd mat.SVD
	if ok := svd.Factorize(Y, mat.SVDThin); !ok {
		return nil
	}
	sv := svd.Values(nil)
	if len(sv) == 0 || sv[0] < 1e-12 {
		return nil
	}

	// 6. Keep columns of V where sv[k]/sv[0] > 1e-3 (signal subspace)
	svThresh := sv[0] * 1e-3
	r := 0
	for _, s := range sv {
		if s > svThresh {
			r++
		}
	}
	if r < 1 {
		return nil
	}
	if r > maxModesPerWindow*3 {
		r = maxModesPerWindow * 3
	}

	// V [cols × cols]; select first r columns → V_kept [cols × r]
	var Vfull mat.Dense
	svd.VTo(&Vfull)

	// V1 = V_kept[0:L, :]  →  [L × r]
	// V2 = V_kept[1:L+1,:] →  [L × r]
	V1 := Vfull.Slice(0, L, 0, r)
	V2 := Vfull.Slice(1, L+1, 0, r)

	// 7. A = pinv(V1) * V2  →  [r × r]
	// mat.Dense.Solve(a, b) solves a*receiver = b (least-squares for overdetermined a).
	var A mat.Dense
	if err := A.Solve(V1, V2); err != nil {
		return nil
	}

	// 8. Eigenvalues of A in z-plane
	var eig mat.Eigen
	if ok := eig.Factorize(&A, mat.EigenRight); !ok {
		return nil
	}
	lambdaD := eig.Values(nil)

	// 9. Convert to s-plane → freq / damping
	dt := 1.0 / fs
	amps := mpAmplitudes(lambdaD, x)

	modes := make([]Mode, 0, r)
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

	// Cap by amplitude, deduplicate ±5%, sort by frequency
	if len(modes) > maxModesPerWindow {
		sort.Slice(modes, func(a, b int) bool { return modes[a].Amp > modes[b].Amp })
		modes = modes[:maxModesPerWindow]
	}
	modes = deduplicate(modes, 0.05)
	sort.Slice(modes, func(a, b int) bool { return modes[a].FreqHz < modes[b].FreqHz })
	return modes
}

// RunWindowedMPCI runs Matrix Pencil in each window and then bootstraps per-mode 95% CIs.
// Returns one MethodWindowCI per window, keyed by central-estimate frequency.
func RunWindowedMPCI(signal [][]float64, fs float64, cfg MPConfig, nBoot int, subsampleR float64) []MethodWindowCI {
	nCh := len(signal)
	if nCh == 0 || len(signal[0]) == 0 {
		return nil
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
		return nil
	}
	nWindows := (nSamples-nWin)/nStep + 1
	if nWindows < 2 {
		return nil
	}
	const maxWindows = 300
	if nWindows > maxWindows {
		nStep = (nSamples-nWin)/(maxWindows-1) + 1
		nWindows = (nSamples-nWin)/nStep + 1
	}

	rng := rand.New(rand.NewSource(42))
	result := make([]MethodWindowCI, nWindows)
	for iw := 0; iw < nWindows; iw++ {
		i1 := iw * nStep
		i2 := i1 + nWin
		channels := make([][]float64, nCh)
		for k := 0; k < nCh; k++ {
			channels[k] = signal[k][i1:i2]
		}
		tCenter := (float64(i1) + float64(i2-1)) / 2.0 / fs
		// Central MP estimate: union of per-channel modes (same as RunWindowedMP)
		var centralModes []Mode
		for c := 0; c < nCh; c++ {
			win := make([]float64, nWin)
			copy(win, signal[c][i1:i2])
			centralModes = append(centralModes, runWindowMP(win, fs, cfg)...)
		}
		centralModes = deduplicate(centralModes, 0.05)
		ci := bootstrapWindowCI(channels, centralModes, nBoot, subsampleR, rng,
			func(X [][]float64) []Mode {
				var modes []Mode
				for _, ch := range X {
					modes = append(modes, runWindowMP(ch, fs, cfg)...)
				}
				return deduplicate(modes, 0.05)
			})
		ci.TimeSec = tCenter
		result[iw] = ci
	}
	return result
}

// mpAmplitudes estimates mode amplitudes via single-mode projection onto the signal.
// amp_k = |Σ_t conj(λ_k^t) * x[t]| / sqrt(Σ_t |λ_k|^{2t})
// This is a matched-filter projection — reasonable when modes are well-separated.
func mpAmplitudes(lambdas []complex128, x []float64) []float64 {
	n := len(x)
	amps := make([]float64, len(lambdas))
	for k, lam := range lambdas {
		var dot complex128
		norm2 := 0.0
		pow := complex(1, 0)
		for t := 0; t < n; t++ {
			dot += cmplx.Conj(pow) * complex(x[t], 0)
			re, im := real(pow), imag(pow)
			norm2 += re*re + im*im
			pow *= lam
		}
		if norm2 > 1e-12 {
			amps[k] = cmplx.Abs(dot) / math.Sqrt(norm2)
		}
	}
	return amps
}
