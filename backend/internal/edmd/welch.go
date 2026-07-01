package edmd

import (
	"fmt"
	"math"
	"sort"

	"gonum.org/v1/gonum/dsp/fourier"
)

// CoherenceResult holds the magnitude-squared coherence (MSC) between two PMU channels.
// MSC(f) = |S_xy(f)|² / (S_xx(f) · S_yy(f)), range [0, 1].
// MSC ≥ 0.7 at a detected mode frequency indicates spatial coherence → true inter-area mode.
type CoherenceResult struct {
	FreqHz []float64 `json:"freq_hz"`
	MSC    []float64 `json:"msc"`
	SiteA  string    `json:"site_a"`
	SiteB  string    `json:"site_b"`
}

// computeChannelMSC returns the MSC spectrum between two channels using Welch's averaged
// periodogram (Hann window, 50% overlap) — same parameterisation as computePSDMax.
func computeChannelMSC(chA, chB []float64, fs, fFloor, fMax float64) (freqs, msc []float64) {
	n := len(chA)
	if n > len(chB) {
		n = len(chB)
	}
	if n == 0 || fs <= 0 {
		return nil, nil
	}

	safeFFloor := math.Max(fFloor, 0.01)
	idealSegLen := int(math.Round(4.0 / safeFFloor * fs))
	segLen := idealSegLen
	if segLen > n/3 {
		segLen = n / 3
	}
	if segLen < 64 {
		segLen = 64
	}
	if segLen > n {
		return nil, nil
	}

	nFFT := nextPow2(segLen)
	nBins := nFFT/2 + 1
	step := segLen / 2

	hann := make([]float64, segLen)
	for i := range hann {
		hann[i] = 0.5 * (1.0 - math.Cos(2*math.Pi*float64(i)/float64(segLen-1)))
	}

	fft := fourier.NewFFT(nFFT)
	bufA := make([]float64, nFFT)
	bufB := make([]float64, nFFT)

	// Accumulated sums over segments (counts cancel in MSC ratio, so no /= count needed)
	Sxx := make([]float64, nBins)
	Syy := make([]float64, nBins)
	SxyRe := make([]float64, nBins)
	SxyIm := make([]float64, nBins)
	count := 0

	xA := Detrend(chA[:n])
	xB := Detrend(chB[:n])

	for start := 0; start+segLen <= n; start += step {
		for i := range bufA {
			bufA[i] = 0
		}
		for i := range bufB {
			bufB[i] = 0
		}
		for i := 0; i < segLen; i++ {
			bufA[i] = xA[start+i] * hann[i]
			bufB[i] = xB[start+i] * hann[i]
		}
		cA := fft.Coefficients(nil, bufA)
		cB := fft.Coefficients(nil, bufB)
		for k := 0; k < nBins; k++ {
			reA, imA := real(cA[k]), imag(cA[k])
			reB, imB := real(cB[k]), imag(cB[k])
			Sxx[k] += reA*reA + imA*imA
			Syy[k] += reB*reB + imB*imB
			// S_xy += FA · conj(FB)
			SxyRe[k] += reA*reB + imA*imB
			SxyIm[k] += imA*reB - reA*imB
		}
		count++
	}
	if count == 0 {
		return nil, nil
	}

	// MSC(k) = |ΣS_xy|² / (ΣS_xx · ΣS_yy)  — the count² cancels with the denominator
	freqRes := fs / float64(nFFT)
	for k := 0; k < nBins; k++ {
		fHz := float64(k) * freqRes
		if fHz < fFloor || fHz > fMax {
			continue
		}
		denom := Sxx[k] * Syy[k]
		var mscVal float64
		if denom > 1e-30 {
			mscVal = (SxyRe[k]*SxyRe[k] + SxyIm[k]*SxyIm[k]) / denom
		}
		if mscVal > 1.0 {
			mscVal = 1.0 // numerical clamp
		}
		freqs = append(freqs, fHz)
		msc = append(msc, mscVal)
	}
	return freqs, msc
}

// ComputePairwiseCoherence computes MSC for every unique pair of PMU channels.
// siteIds labels the channels; if shorter than signal, "PMU<n>" is used as fallback.
func ComputePairwiseCoherence(signal [][]float64, siteIds []string, fs, fFloor, fMax float64) []CoherenceResult {
	n := len(signal)
	if n < 2 {
		return nil
	}
	var results []CoherenceResult
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			freqs, msc := computeChannelMSC(signal[i], signal[j], fs, fFloor, fMax)
			if freqs == nil {
				continue
			}
			sA := fmt.Sprintf("PMU%d", i+1)
			sB := fmt.Sprintf("PMU%d", j+1)
			if i < len(siteIds) {
				sA = siteIds[i]
			}
			if j < len(siteIds) {
				sB = siteIds[j]
			}
			results = append(results, CoherenceResult{FreqHz: freqs, MSC: msc, SiteA: sA, SiteB: sB})
		}
	}
	return results
}

// WelchPeak is a spectral peak detected by Welch's method (averaged periodogram).
type WelchPeak struct {
	FreqHz float64 `json:"freq_hz"`
	Power  float64 `json:"power"` // normalized 0–1 relative to strongest peak
}

// WelchPSDResult is the full PSD curve for plotting, trimmed to [fFloor, fMax].
type WelchPSDResult struct {
	FreqHz []float64   `json:"freq_hz"` // frequency array (Hz)
	PsdDb  []float64   `json:"psd_db"`  // PSD in dB (10·log₁₀)
	Peaks  []WelchPeak `json:"peaks"`   // detected local maxima
}

// computePSDMax is the shared core: element-wise max PSD across all channels using
// Welch's averaged periodogram (Hann window, 50% overlap).
// Returns (psdMax, freqRes) or nil if the signal is too short.
func computePSDMax(signal [][]float64, fs, fFloor float64) (psdMax []float64, freqRes float64) {
	if len(signal) == 0 || len(signal[0]) == 0 || fs <= 0 {
		return nil, 0
	}
	n := len(signal[0])
	for _, ch := range signal {
		if len(ch) < n {
			n = len(ch)
		}
	}

	// Segment: at least 4 cycles of fFloor, at most n/3 so ≥3 segments for averaging.
	safeFLoor := math.Max(fFloor, 0.01)
	idealSegLen := int(math.Round(4.0 / safeFLoor * fs))
	segLen := idealSegLen
	if segLen > n/3 {
		segLen = n / 3
	}
	if segLen < 64 {
		segLen = 64
	}
	if segLen > n {
		return nil, 0
	}

	nFFT := nextPow2(segLen)
	nBins := nFFT/2 + 1
	step := segLen / 2 // 50% overlap

	hann := make([]float64, segLen)
	hannPow := 0.0
	for i := range hann {
		hann[i] = 0.5 * (1.0 - math.Cos(2*math.Pi*float64(i)/float64(segLen-1)))
		hannPow += hann[i] * hann[i]
	}

	fft := fourier.NewFFT(nFFT)
	buf := make([]float64, nFFT)
	psdMax = make([]float64, nBins)

	for _, ch := range signal {
		x := Detrend(ch)
		psdCh := make([]float64, nBins)
		count := 0
		for start := 0; start+segLen <= n; start += step {
			for i := range buf {
				buf[i] = 0
			}
			for i := 0; i < segLen; i++ {
				buf[i] = x[start+i] * hann[i]
			}
			coeff := fft.Coefficients(nil, buf)
			for k, c := range coeff {
				if k >= nBins {
					break
				}
				re, im := real(c), imag(c)
				psdCh[k] += re*re + im*im
			}
			count++
		}
		if count == 0 {
			continue
		}
		for k := range psdCh {
			psdCh[k] /= float64(count) * hannPow
			if k > 0 && k < nBins-1 {
				psdCh[k] *= 2 // one-sided correction
			}
			if psdCh[k] > psdMax[k] {
				psdMax[k] = psdCh[k]
			}
		}
	}
	return psdMax, fs / float64(nFFT)
}

// ComputeWelchPeaks returns only the local-maxima peaks (used for mode confirmation).
func ComputeWelchPeaks(signal [][]float64, fs, fFloor, fMax float64) []WelchPeak {
	psdMax, freqRes := computePSDMax(signal, fs, fFloor)
	if psdMax == nil {
		return nil
	}
	globalMax := 0.0
	for _, p := range psdMax {
		if p > globalMax {
			globalMax = p
		}
	}
	if globalMax < 1e-30 {
		return nil
	}
	nBins := len(psdMax)
	peaks := make([]WelchPeak, 0)
	for k := 1; k < nBins-1; k++ {
		fHz := float64(k) * freqRes
		if fHz < fFloor || fHz > fMax {
			continue
		}
		if psdMax[k] > psdMax[k-1] && psdMax[k] > psdMax[k+1] &&
			psdMax[k] > 0.10*globalMax {
			peaks = append(peaks, WelchPeak{FreqHz: fHz, Power: psdMax[k] / globalMax})
		}
	}
	sort.Slice(peaks, func(a, b int) bool { return peaks[a].Power > peaks[b].Power })
	if len(peaks) > 20 {
		peaks = peaks[:20]
	}
	sort.Slice(peaks, func(a, b int) bool { return peaks[a].FreqHz < peaks[b].FreqHz })
	return peaks
}

// ComputeWelchPSD returns the full PSD curve in dB for plotting, plus the peaks.
// The freq_hz / psd_db arrays are trimmed to [fFloor, fMax].
func ComputeWelchPSD(signal [][]float64, fs, fFloor, fMax float64) *WelchPSDResult {
	psdMax, freqRes := computePSDMax(signal, fs, fFloor)
	if psdMax == nil {
		return nil
	}
	globalMax := 0.0
	for _, p := range psdMax {
		if p > globalMax {
			globalMax = p
		}
	}
	if globalMax < 1e-30 {
		return nil
	}

	nBins := len(psdMax)
	freqs := make([]float64, 0, nBins)
	psdDb := make([]float64, 0, nBins)
	for k := 0; k < nBins; k++ {
		fHz := float64(k) * freqRes
		if fHz < fFloor || fHz > fMax {
			continue
		}
		freqs = append(freqs, fHz)
		psdDb = append(psdDb, 10.0*math.Log10(math.Max(psdMax[k], 1e-30)))
	}

	// Peaks (same logic as ComputeWelchPeaks)
	peaks := make([]WelchPeak, 0)
	for k := 1; k < nBins-1; k++ {
		fHz := float64(k) * freqRes
		if fHz < fFloor || fHz > fMax {
			continue
		}
		if psdMax[k] > psdMax[k-1] && psdMax[k] > psdMax[k+1] &&
			psdMax[k] > 0.10*globalMax {
			peaks = append(peaks, WelchPeak{FreqHz: fHz, Power: psdMax[k] / globalMax})
		}
	}
	sort.Slice(peaks, func(a, b int) bool { return peaks[a].Power > peaks[b].Power })
	if len(peaks) > 20 {
		peaks = peaks[:20]
	}
	sort.Slice(peaks, func(a, b int) bool { return peaks[a].FreqHz < peaks[b].FreqHz })

	return &WelchPSDResult{FreqHz: freqs, PsdDb: psdDb, Peaks: peaks}
}
