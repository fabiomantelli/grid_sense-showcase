package edmd

import (
	"math"

	"gonum.org/v1/gonum/dsp/fourier"
)

// butterworthBPResponse returns the squared Butterworth bandpass frequency response
// at normalized frequency w (0..1, where 1 = Nyquist).
// Squared for zero-phase (filtfilt equivalent: forward + backward pass).
func butterworthBPResponse(w, wLow, wHigh float64, order int) float64 {
	if w <= 0 {
		return 0
	}
	lpVal := 1.0 / (1.0 + math.Pow(w/wHigh, float64(2*order)))
	hpVal := 1.0 / (1.0 + math.Pow(wLow/w, float64(2*order)))
	h := lpVal * hpVal
	return h * h // squared = zero-phase
}

// FiltFiltBP applies a zero-phase Butterworth bandpass filter via FFT.
// fLow and fHigh are in Hz; fs is sampling frequency in Hz.
func FiltFiltBP(signal []float64, fs, fLow, fHigh float64, order int) []float64 {
	n := len(signal)
	if n < 4 {
		return signal
	}

	nFFT := nextPow2(2*n - 1) // linear convolution: avoids circular wraparound artifacts
	padded := make([]float64, nFFT)
	copy(padded, signal)

	fft := fourier.NewFFT(nFFT)
	coeff := fft.Coefficients(nil, padded) // []complex128, len = nFFT/2+1

	nyq := fs / 2.0
	for k := range coeff {
		freqHz := float64(k) * fs / float64(nFFT)
		wNorm := freqHz / nyq
		h := butterworthBPResponse(wNorm, fLow/nyq, fHigh/nyq, order)
		coeff[k] = complex(real(coeff[k])*h, imag(coeff[k])*h)
	}

	out := fft.Sequence(nil, coeff) // []float64, len = nFFT
	result := make([]float64, n)
	copy(result, out[:n])
	return result
}

func nextPow2(n int) int {
	p := 1
	for p < n {
		p <<= 1
	}
	return p
}

// Detrend removes a linear trend from a signal (equivalent to MATLAB detrend).
func Detrend(x []float64) []float64 {
	n := len(x)
	if n < 2 {
		return x
	}
	sumT, sumX, sumT2, sumTX := 0.0, 0.0, 0.0, 0.0
	for i, v := range x {
		t := float64(i)
		sumT += t
		sumX += v
		sumT2 += t * t
		sumTX += t * v
	}
	fn := float64(n)
	denom := fn*sumT2 - sumT*sumT
	if math.Abs(denom) < 1e-12 {
		return x
	}
	b := (fn*sumTX - sumT*sumX) / denom
	a := (sumX - b*sumT) / fn
	out := make([]float64, n)
	for i, v := range x {
		out[i] = v - (a + b*float64(i))
	}
	return out
}

// StdNormalize divides each row of X by its standard deviation.
func StdNormalize(X [][]float64) [][]float64 {
	out := make([][]float64, len(X))
	for i, row := range X {
		n := len(row)
		mean := 0.0
		for _, v := range row {
			mean += v
		}
		mean /= float64(n)
		variance := 0.0
		for _, v := range row {
			d := v - mean
			variance += d * d
		}
		std := math.Sqrt(variance / float64(n))
		if std < 1e-12 {
			std = 1.0
		}
		out[i] = make([]float64, n)
		for j, v := range row {
			out[i][j] = v / std
		}
	}
	return out
}
