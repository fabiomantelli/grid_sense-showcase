package streaming

import (
	"math"
	"math/cmplx"

	"gonum.org/v1/gonum/dsp/fourier"
)

// SpectrogramResult holds the STFT output for a signal segment.
type SpectrogramResult struct {
	Times   []float64   `json:"times"`
	Freqs   []float64   `json:"freqs"`
	PowerDB [][]float64 `json:"power_db"`
}

// ComputeSpectrogram computes a short-time Fourier transform spectrogram.
// signal: time series samples; fs: sample rate Hz; winSize: FFT window length;
// overlap: fraction of window overlap (0–1).
func ComputeSpectrogram(signal []float64, fs float64, winSize int, overlap float64) SpectrogramResult {
	if winSize < 4 {
		winSize = 64
	}
	step := int(float64(winSize) * (1.0 - overlap))
	if step < 1 {
		step = 1
	}

	// Hann window coefficients
	hann := make([]float64, winSize)
	for i := range hann {
		hann[i] = 0.5 * (1.0 - math.Cos(2*math.Pi*float64(i)/float64(winSize-1)))
	}

	fft := fourier.NewFFT(winSize)
	coeff := make([]complex128, winSize/2+1)

	nFreqs := winSize/2 + 1
	var times []float64
	var powerRows [][]float64

	n := len(signal)
	for start := 0; start+winSize <= n; start += step {
		seg := signal[start : start+winSize]

		// Apply Hann window
		windowed := make([]float64, winSize)
		for i, v := range seg {
			windowed[i] = v * hann[i]
		}

		// FFT
		fft.Coefficients(coeff, windowed)

		// Power in dB
		row := make([]float64, nFreqs)
		for k, c := range coeff {
			pwr := cmplx.Abs(c) * cmplx.Abs(c)
			if pwr < 1e-20 {
				pwr = 1e-20
			}
			row[k] = 10 * math.Log10(pwr)
		}

		centerSample := start + winSize/2
		times = append(times, float64(centerSample)/fs)
		powerRows = append(powerRows, row)
	}

	// Frequency axis
	freqs := make([]float64, nFreqs)
	for k := range freqs {
		freqs[k] = float64(k) * fs / float64(winSize)
	}

	return SpectrogramResult{
		Times:   times,
		Freqs:   freqs,
		PowerDB: powerRows,
	}
}
