package streaming

import (
	"math"

	"gonum.org/v1/gonum/dsp/fourier"
)

// ComputeSST computes a Synchrosqueezing Transform spectrogram.
// Power from each STFT bin (t, k) is reassigned to the instantaneous-frequency
// bin k' estimated via the derivative-window trick (Daubechies et al., 2011).
// The output format is identical to SpectrogramResult so it can replace STFT.
func ComputeSST(signal []float64, fs float64, winSize int, overlap float64) SpectrogramResult {
	if winSize < 4 {
		winSize = 64
	}
	step := int(float64(winSize) * (1.0 - overlap))
	if step < 1 {
		step = 1
	}

	// Standard Hann window
	hann := make([]float64, winSize)
	for i := range hann {
		hann[i] = 0.5 * (1.0 - math.Cos(2*math.Pi*float64(i)/float64(winSize-1)))
	}

	// Derivative of Hann window: g'(n) = π/(N-1) * sin(2πn/(N-1))
	// Used to estimate instantaneous frequency per bin.
	hannDeriv := make([]float64, winSize)
	for i := range hannDeriv {
		hannDeriv[i] = (math.Pi / float64(winSize-1)) * math.Sin(2*math.Pi*float64(i)/float64(winSize-1))
	}

	fft := fourier.NewFFT(winSize)
	nFreqs := winSize/2 + 1
	coeffW := make([]complex128, nFreqs)
	coeffDW := make([]complex128, nFreqs)
	windowed := make([]float64, winSize)
	windowedD := make([]float64, winSize)

	n := len(signal)
	var times []float64
	// SST accumulator per frame; allocated per frame to avoid reuse across frames
	var sstRows [][]float64

	deltaF := fs / float64(winSize) // Hz per bin

	// Adaptive threshold: 1e-6 of mean signal power
	sigPwr := 0.0
	for _, v := range signal {
		sigPwr += v * v
	}
	sigPwr /= float64(len(signal))
	threshold := 1e-6 * sigPwr
	if threshold < 1e-20 {
		threshold = 1e-20
	}

	for start := 0; start+winSize <= n; start += step {
		seg := signal[start : start+winSize]

		// Apply windows
		for i, v := range seg {
			windowed[i] = v * hann[i]
			windowedD[i] = v * hannDeriv[i]
		}

		// FFT of windowed signal and derivative-windowed signal
		fft.Coefficients(coeffW, windowed)
		fft.Coefficients(coeffDW, windowedD)

		// SST row: accumulated power at reassigned bins
		row := make([]float64, nFreqs)

		for k := 0; k < nFreqs; k++ {
			w := coeffW[k]
			wMag2 := real(w)*real(w) + imag(w)*imag(w)
			if wMag2 < threshold {
				continue
			}

			// Instantaneous frequency: ω(t,k) = Im[DW[k] * conj(W[k])] * fs / (2π * |W[k]|²)
			dw := coeffDW[k]
			// DW * conj(W)
			crossR := real(dw)*real(w) + imag(dw)*imag(w)
			crossI := imag(dw)*real(w) - real(dw)*imag(w)
			_ = crossR
			instFreq := crossI * fs / (2 * math.Pi * wMag2)

			// Reassign to nearest bin
			kPrime := int(math.Round(instFreq / deltaF))
			if kPrime < 0 {
				kPrime = 0
			}
			if kPrime >= nFreqs {
				kPrime = nFreqs - 1
			}
			row[kPrime] += wMag2
		}

		// Convert to dB
		for k := range row {
			if row[k] < 1e-20 {
				row[k] = 1e-20
			}
			row[k] = 10 * math.Log10(row[k])
		}

		centerSample := start + winSize/2
		times = append(times, float64(centerSample)/fs)
		sstRows = append(sstRows, row)
	}

	// Frequency axis (same as STFT)
	freqs := make([]float64, nFreqs)
	for k := range freqs {
		freqs[k] = float64(k) * fs / float64(winSize)
	}

	return SpectrogramResult{
		Times:   times,
		Freqs:   freqs,
		PowerDB: sstRows,
	}
}

