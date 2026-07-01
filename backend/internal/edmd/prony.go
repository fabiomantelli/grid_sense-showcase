package edmd

import (
	"math"
	"math/cmplx"
	"math/rand"
	"sort"

	"gonum.org/v1/gonum/mat"
)

// PronyConfig mirrors Config/MPConfig for the Prony method.
// Prony is best suited for ringdown (transient) events, not ambient streaming.
type PronyConfig struct {
	WindowSec  float64
	StepSec    float64
	ModelOrder int // AR model order p; 0 = auto (min(N/4, 40))
	FMax       float64
	FFloor     float64
	ZetaMax    float64
	UseDetrend bool
	UseButter  bool
	ButterOrd  int
	TrackTol   float64
	MinWindows int
	UseVMD     bool // pre-denoise each channel with VMD before AR fitting
	VMDK       int  // number of VMD modes; 0 → auto (4)
}

// DefaultPronyConfig returns defaults matching APMedFasee/Prony.m GUI defaults.
func DefaultPronyConfig() PronyConfig {
	return PronyConfig{
		WindowSec:  30,
		StepSec:    5,
		ModelOrder: 0, // auto: min(N/4, 40)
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

// RunWindowedProny applies the Prony method in a sliding window.
// All input channels are passed per window and stacked into the joint Hankel
// system (multi-signal Prony, matching APMedFasee/Prony.m by Valmor Zimmer).
func RunWindowedProny(signal [][]float64, fs float64, cfg PronyConfig) ([]WindowResult, error) {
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

	nCh := len(signal)
	results := make([]WindowResult, nWindows)
	for iw := 0; iw < nWindows; iw++ {
		i1 := iw * nStep
		i2 := i1 + nWin
		// Pass all channels for the current window — no pre-averaging.
		channels := make([][]float64, nCh)
		for k := 0; k < nCh; k++ {
			ch := make([]float64, nWin)
			copy(ch, signal[k][i1:i2])
			channels[k] = ch
		}
		tCenter := (float64(i1) + float64(i2-1)) / 2.0 / fs
		results[iw] = WindowResult{TimeSec: tCenter, Modes: runWindowProny(channels, fs, cfg)}
	}
	return results, nil
}

// runWindowProny applies the multi-signal Prony method to a single window.
//
// Algorithm matches APMedFasee/Prony.m (Valmor Zimmer, 2014):
//   1. Detrend + bandpass filter each channel independently.
//   2. Build the stacked linear-prediction (Hankel) system:
//      H is the vertical concatenation of per-channel Hankel matrices
//      [nCh*(nWin-p) × p]; b is the corresponding stacked RHS.
//      H·a = b  forces the SAME AR coefficients to explain all channels
//      simultaneously — the key advantage over single-channel averaging.
//   3. Solve H·a = b by least-squares (matches MATLAB's pinv(H)*x).
//   4. Eigenvalues of companion matrix → z-plane poles → freq / damping.
func runWindowProny(channels [][]float64, fs float64, cfg PronyConfig) []Mode {
	nCh := len(channels)
	if nCh == 0 {
		return nil
	}
	n := len(channels[0])

	// 1. Detrend + bandpass (+ optional VMD denoising) each channel individually.
	nyq := fs / 2.0
	fLo := math.Max(cfg.FFloor, 0.01)
	fHi := math.Min(cfg.FMax, nyq*0.95)
	processed := make([][]float64, nCh)
	for k, ch := range channels {
		proc := make([]float64, len(ch))
		copy(proc, ch)
		if cfg.UseDetrend {
			proc = Detrend(proc)
		}
		if cfg.UseButter {
			minLen := 3 * (2*cfg.ButterOrd + 1)
			if fLo < fHi && n > minLen {
				proc = FiltFiltBP(proc, fs, fLo, fHi, cfg.ButterOrd)
			}
		}
		if cfg.UseVMD {
			proc = DenoiseVMD(proc, fs, fLo, fHi, cfg.VMDK)
		}
		processed[k] = proc
	}

	// 2. Model order p — default: min(N/4, 40), rounded up to even (conjugate pairs).
	p := cfg.ModelOrder
	if p <= 0 {
		p = n / 4
		if p > 40 {
			p = 40
		}
	}
	// Cap at n/6: for short sub-sync windows (e.g. n=240) the LS system H·a=b
	// becomes numerically unstable when N/p < 6.
	if cap6 := n / 6; p > cap6 && cap6 >= 4 {
		p = cap6
	}
	if p%2 != 0 {
		p++
	}
	if p < 4 || p >= n/2 {
		return nil
	}

	rows := n - p
	if rows < p {
		return nil
	}

	// 3. Build stacked multi-signal Hankel system [nCh*rows × p].
	//
	//    For channel k, row i (0-indexed), col j (0-indexed):
	//      H[k*rows + i, j] = x_k[p + i - j - 1]   (matches MATLAB: sinalP(k, p+ii-iii))
	//      b[k*rows + i]     = x_k[p + i]            (matches MATLAB: sinalP(k, p+jj))
	totalRows := nCh * rows
	Hdata := make([]float64, totalRows*p)
	bdata := make([]float64, totalRows)
	for k, ch := range processed {
		base := k * rows
		for i := 0; i < rows; i++ {
			for j := 0; j < p; j++ {
				Hdata[(base+i)*p+j] = ch[p+i-j-1]
			}
			bdata[base+i] = ch[p+i]
		}
	}
	H := mat.NewDense(totalRows, p, Hdata)
	bMat := mat.NewDense(totalRows, 1, bdata)

	// 4. Solve H · a = b (least-squares; matches MATLAB's pinv(H)*x).
	var amat mat.Dense
	if err := amat.Solve(H, bMat); err != nil {
		return nil
	}
	a := make([]float64, p)
	for j := 0; j < p; j++ {
		a[j] = amat.At(j, 0)
	}

	// 5. Companion matrix C [p × p] → eigenvalues = z-plane poles.
	//    Polynomial: z^p - a[0]*z^{p-1} - ... - a[p-1] = 0
	//    C[0, j] = a[j]   (first row = AR coefficients)
	//    C[i, i-1] = 1    (sub-diagonal shift)
	Cdata := make([]float64, p*p)
	for j := 0; j < p; j++ {
		Cdata[j] = a[j]
	}
	for i := 1; i < p; i++ {
		Cdata[i*p+(i-1)] = 1.0
	}
	C := mat.NewDense(p, p, Cdata)

	var eig mat.Eigen
	if ok := eig.Factorize(C, mat.EigenRight); !ok {
		return nil
	}
	lambdaD := eig.Values(nil)

	// 6. Amplitudes via matched-filter projection: max across all channels.
	// Poles were estimated from all channels jointly; reporting only channel-0
	// amplitude is inconsistent — take the per-channel max instead.
	dt := 1.0 / fs
	amps := make([]float64, len(lambdaD))
	for _, ch := range processed {
		chAmps := mpAmplitudes(lambdaD, ch)
		for i, a := range chAmps {
			if a > amps[i] {
				amps[i] = a
			}
		}
	}

	// 7. Convert to s-plane, apply frequency + damping filters.
	modes := make([]Mode, 0, p/2)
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

// RunWindowedPronyCI runs Prony in each window and then bootstraps per-mode 95% CIs.
// Returns one MethodWindowCI per window, keyed by central-estimate frequency.
// nBoot = 30 and subsampleR = 0.8 match BOP-DMD defaults.
func RunWindowedPronyCI(signal [][]float64, fs float64, cfg PronyConfig, nBoot int, subsampleR float64) []MethodWindowCI {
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
		central := runWindowProny(channels, fs, cfg)
		ci := bootstrapWindowCI(channels, central, nBoot, subsampleR, rng,
			func(X [][]float64) []Mode { return runWindowProny(X, fs, cfg) })
		ci.TimeSec = tCenter
		result[iw] = ci
	}
	return result
}
