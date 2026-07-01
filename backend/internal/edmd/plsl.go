package edmd

import (
	"math"
	"sort"

	"gonum.org/v1/gonum/dsp/fourier"
)

// PLSLSiteInput holds frequency time-series data for one PMU site.
type PLSLSiteInput struct {
	SiteID string
	Lat    float64
	Lon    float64
	Freq   []float64 // raw frequency in Hz
}

// PLSLScore is the phase-lead result for one site.
// Score > 0 means the site leads all others in phase → likely oscillation source.
type PLSLScore struct {
	SiteID   string  `json:"site_id"`
	Score    float64 `json:"score"`     // normalised to [-1, 1]; +1 = strong source
	Type     string  `json:"type"`      // "source" | "sink" | "neutral"
	Lat      float64 `json:"lat"`
	Lon      float64 `json:"lon"`
	PhaseDeg float64 `json:"phase_deg"` // mean phase lead over all pairs, in degrees
}

// ComputePLSL identifies the forced-oscillation source using the Cross-Power Spectral
// Density (CPSD) phase method (NERC 2017, Liu et al. IEEE TPWRS 2011).
//
// Principle: during a forced oscillation at oscFreqHz, the generating site leads
// all consumers in phase. The phase of S_{ij}(f₀) = X_i·conj(X_j) is positive
// when site i leads site j. Summing over all pairs gives each site a phase-lead
// score; the highest score → source, the lowest → sink.
func ComputePLSL(sites []PLSLSiteInput, fs, oscFreqHz, halfBandHz float64) []PLSLScore {
	n := len(sites)
	if n < 2 {
		return nil
	}

	// Guard band limits
	if halfBandHz < 0.02 {
		halfBandHz = 0.02
	}
	fLow := math.Max(oscFreqHz-halfBandHz, 0.01)
	fHigh := math.Min(oscFreqHz+halfBandHz, fs/2.0*0.95)
	if fLow >= fHigh || oscFreqHz <= 0 || oscFreqHz >= fs/2 {
		return nil
	}

	// Use the shortest common signal length across all sites
	minLen := len(sites[0].Freq)
	for _, s := range sites[1:] {
		if len(s.Freq) < minLen {
			minLen = len(s.Freq)
		}
	}
	// Need at least 4 complete oscillation cycles for a reliable CPSD phase estimate
	minRequired := int(math.Ceil(4.0 * fs / oscFreqHz))
	if minLen < minRequired || minLen < 16 {
		return nil
	}

	// Bandpass each signal after removing the median (robust DC removal)
	filtered := make([][]float64, n)
	for i, s := range sites {
		sig := s.Freq[:minLen]
		dc := sliceMedian(sig)
		demeaned := make([]float64, minLen)
		for j, v := range sig {
			demeaned[j] = v - dc
		}
		filtered[i] = FiltFiltBP(demeaned, fs, fLow, fHigh, 4)
	}

	// FFT each signal with a Hann window to reduce spectral leakage
	nFFT := nextPow2(minLen)
	fftObj := fourier.NewFFT(nFFT)

	spectra := make([][]complex128, n)
	for i, sig := range filtered {
		padded := make([]float64, nFFT)
		for j, v := range sig {
			w := 0.5 * (1.0 - math.Cos(2.0*math.Pi*float64(j)/float64(minLen-1)))
			padded[j] = v * w
		}
		spectra[i] = fftObj.Coefficients(nil, padded)
	}

	// Locate FFT bin k₀ closest to oscFreqHz
	freqRes := fs / float64(nFFT)
	k0 := int(math.Round(oscFreqHz / freqRes))
	nBins := nFFT/2 + 1
	if k0 < 1 {
		k0 = 1
	}
	if k0 >= nBins {
		k0 = nBins - 1
	}

	// Accumulate phase-lead scores across all ordered pairs (i, j), i ≠ j
	rawScores := make([]float64, n)   // Σ_j φ_{ij}
	phaseLeadSum := make([]float64, n) // same values, kept separate for mean phase

	for i := 0; i < n; i++ {
		xi := spectra[i][k0]
		xiR, xiI := real(xi), imag(xi)
		for j := 0; j < n; j++ {
			if i == j {
				continue
			}
			xj := spectra[j][k0]
			xjR, xjI := real(xj), imag(xj)
			// S_{ij} = X_i · conj(X_j)
			// conj(X_j) = (xjR, -xjI)
			sijR := xiR*xjR + xiI*xjI
			sijI := xiI*xjR - xiR*xjI
			phi := math.Atan2(sijI, sijR) // radians; > 0 means i leads j
			rawScores[i] += phi
			phaseLeadSum[i] += phi
		}
	}

	// Normalise scores to [-1, 1]
	maxAbs := 0.0
	for _, sc := range rawScores {
		if a := math.Abs(sc); a > maxAbs {
			maxAbs = a
		}
	}

	const neutralThreshold = 0.15
	result := make([]PLSLScore, n)
	for i, s := range sites {
		norm := 0.0
		if maxAbs > 1e-10 {
			norm = rawScores[i] / maxAbs
		}
		avgPhaseDeg := phaseLeadSum[i] / float64(n-1) * 180.0 / math.Pi

		typ := "neutral"
		if norm > neutralThreshold {
			typ = "source"
		} else if norm < -neutralThreshold {
			typ = "sink"
		}

		result[i] = PLSLScore{
			SiteID:   s.SiteID,
			Score:    math.Round(norm*1000) / 1000,
			Type:     typ,
			Lat:      s.Lat,
			Lon:      s.Lon,
			PhaseDeg: math.Round(avgPhaseDeg*10) / 10,
		}
	}

	// Sort descending by score (sources first)
	sort.Slice(result, func(i, j int) bool {
		return result[i].Score > result[j].Score
	})
	return result
}

// sliceMedian returns the median of x without modifying the original slice.
func sliceMedian(x []float64) float64 {
	if len(x) == 0 {
		return 0
	}
	cp := make([]float64, len(x))
	copy(cp, x)
	sort.Float64s(cp)
	mid := len(cp) / 2
	if len(cp)%2 == 0 {
		return (cp[mid-1] + cp[mid]) / 2
	}
	return cp[mid]
}
