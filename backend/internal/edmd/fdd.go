package edmd

import (
	"math"
	"sort"

	"gonum.org/v1/gonum/dsp/fourier"
)

// FDDMode is a natural frequency identified by Frequency Domain Decomposition.
type FDDMode struct {
	FreqHz        float64   `json:"freq_hz"`
	Zeta          float64   `json:"zeta"`           // EFDD half-power bandwidth estimate; -1 if unreliable
	SingularValue float64   `json:"singular_value"` // dominant SV at peak, normalized 0–1
	ModeShape     []float64 `json:"mode_shape"`     // per-channel amplitude, normalized so max=1
	ModePhase     []float64 `json:"mode_phase"`     // per-channel phase relative to ch0 (radians)
}

// ComputeFDD applies Frequency Domain Decomposition (Brincker, Zhang & Andersen,
// Mech. Systems and Signal Processing 2001) to multi-channel PMU ambient data.
//
// Algorithm:
//  1. Build the p×p Hermitian cross-spectral density matrix G(f) at each
//     frequency bin using Welch's averaged periodogram (Hann, 50% overlap).
//  2. Extract the dominant singular value σ₁(f) and left singular vector u₁(f)
//     via power iteration on G(f) — identical cost to a rank-1 SVD.
//  3. Detect natural frequencies as local maxima of σ₁(f) above 5% of global max.
//  4. EFDD (Enhanced FDD): estimate damping from the half-power bandwidth of σ₁(f)
//     around each peak, constrained by MAC(u₁(f), u₁(f₀)) ≥ 0.80.
//     ζ ≈ (f_upper − f_lower) / (2·f₀).
//
// For p=1 this reduces to standard Welch PSD peak-picking.
// Reliable damping estimates require at least 5–10 cycles of the slowest mode.
func ComputeFDD(signal [][]float64, fs, fFloor, fMax float64) []FDDMode {
	p := len(signal)
	if p == 0 || fs <= 0 {
		return nil
	}
	n := len(signal[0])
	for _, ch := range signal {
		if len(ch) < n {
			n = len(ch)
		}
	}

	// ── Welch parameters (same heuristic as computePSDMax) ───────────────────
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
		return nil
	}
	nFFT := nextPow2(segLen)
	nBins := nFFT/2 + 1
	step := segLen / 2
	freqRes := fs / float64(nFFT)

	hann := make([]float64, segLen)
	for i := range hann {
		hann[i] = 0.5 * (1.0 - math.Cos(2*math.Pi*float64(i)/float64(segLen-1)))
	}

	// ── Cross-spectral density matrix G(f) ───────────────────────────────────
	// Stored as flat p×p complex arrays per bin: gRe[k][i*p+j], gIm[k][i*p+j].
	// G is Hermitian PSD: G_ij = conj(G_ji), diag real (= auto-PSD of ch i).
	gRe := make([][]float64, nBins)
	gIm := make([][]float64, nBins)
	for k := range gRe {
		gRe[k] = make([]float64, p*p)
		gIm[k] = make([]float64, p*p)
	}

	fftObj := fourier.NewFFT(nFFT)
	buf := make([]float64, nFFT)

	det := make([][]float64, p)
	for ch := range signal {
		det[ch] = Detrend(signal[ch][:n])
	}

	specRe := make([][]float64, p)
	specIm := make([][]float64, p)
	for ch := range specRe {
		specRe[ch] = make([]float64, nBins)
		specIm[ch] = make([]float64, nBins)
	}

	count := 0
	for start := 0; start+segLen <= n; start += step {
		// FFT all channels for this segment.
		for ch := 0; ch < p; ch++ {
			for i := range buf {
				buf[i] = 0
			}
			for i := 0; i < segLen; i++ {
				buf[i] = det[ch][start+i] * hann[i]
			}
			coeff := fftObj.Coefficients(nil, buf)
			for k := 0; k < nBins; k++ {
				specRe[ch][k] = real(coeff[k])
				specIm[ch][k] = imag(coeff[k])
			}
		}
		// Accumulate outer product G[k] += X[k] · X[k]^H
		// G_ij += X_i · conj(X_j) = (a+ib)(c−id) = (ac+bd) + i(bc−ad)
		for k := 0; k < nBins; k++ {
			for i := 0; i < p; i++ {
				a := specRe[i][k]
				b := specIm[i][k]
				for j := 0; j < p; j++ {
					c := specRe[j][k]
					d := specIm[j][k]
					gRe[k][i*p+j] += a*c + b*d
					gIm[k][i*p+j] += b*c - a*d
				}
			}
		}
		count++
	}
	if count == 0 {
		return nil
	}
	invCount := 1.0 / float64(count)
	for k := range gRe {
		for idx := range gRe[k] {
			gRe[k][idx] *= invCount
			gIm[k][idx] *= invCount
		}
	}

	// ── Power iteration: σ₁(f) and u₁(f) at each in-band bin ────────────────
	sigma1 := make([]float64, nBins)
	u1Re := make([][]float64, nBins)
	u1Im := make([][]float64, nBins)

	for k := 0; k < nBins; k++ {
		fHz := float64(k) * freqRes
		if fHz < fFloor || fHz > fMax {
			continue
		}
		sv, vr, vi := fddDominantEigen(gRe[k], gIm[k], p, 25)
		sigma1[k] = sv
		u1Re[k] = vr
		u1Im[k] = vi
	}

	// Normalize σ₁ so the strongest peak = 1.
	globalMax := 0.0
	for k := 0; k < nBins; k++ {
		if sigma1[k] > globalMax {
			globalMax = sigma1[k]
		}
	}
	if globalMax < 1e-30 {
		return nil
	}
	for k := range sigma1 {
		sigma1[k] /= globalMax
	}

	// ── Peak detection in σ₁ ─────────────────────────────────────────────────
	type peakInfo struct{ bin int; freq, sv float64 }
	var peaks []peakInfo
	for k := 1; k < nBins-1; k++ {
		fHz := float64(k) * freqRes
		if fHz < fFloor || fHz > fMax {
			continue
		}
		if sigma1[k] > sigma1[k-1] && sigma1[k] > sigma1[k+1] && sigma1[k] > 0.05 {
			peaks = append(peaks, peakInfo{k, fHz, sigma1[k]})
		}
	}
	sort.Slice(peaks, func(a, b int) bool { return peaks[a].sv > peaks[b].sv })
	if len(peaks) > 10 {
		peaks = peaks[:10]
	}
	sort.Slice(peaks, func(a, b int) bool { return peaks[a].freq < peaks[b].freq })

	// ── Mode shapes + EFDD damping ────────────────────────────────────────────
	var modes []FDDMode
	for _, pk := range peaks {
		k0 := pk.bin

		// Mode shape: amplitude and phase of u₁(f₀) per channel.
		modeShape := make([]float64, p)
		modePhase := make([]float64, p)
		if u1Re[k0] != nil {
			ref := math.Atan2(u1Im[k0][0], u1Re[k0][0])
			maxAmp := 0.0
			for ch := 0; ch < p; ch++ {
				amp := math.Hypot(u1Re[k0][ch], u1Im[k0][ch])
				modeShape[ch] = amp
				modePhase[ch] = math.Atan2(u1Im[k0][ch], u1Re[k0][ch]) - ref
				if amp > maxAmp {
					maxAmp = amp
				}
			}
			if maxAmp > 1e-30 {
				for ch := range modeShape {
					modeShape[ch] /= maxAmp
				}
			}
		}

		// EFDD: half-power bandwidth method constrained by MAC ≥ 0.80.
		// ζ ≈ (f_upper − f_lower) / (2·f₀)
		halfPow := sigma1[k0] / math.Sqrt2
		kLo, kHi := k0, k0
		for k := k0 - 1; k >= 1; k-- {
			if sigma1[k] < halfPow {
				break
			}
			if u1Re[k] != nil && fddMAC(u1Re[k0], u1Im[k0], u1Re[k], u1Im[k]) >= 0.80 {
				kLo = k
			}
		}
		for k := k0 + 1; k < nBins; k++ {
			if sigma1[k] < halfPow {
				break
			}
			if u1Re[k] != nil && fddMAC(u1Re[k0], u1Im[k0], u1Re[k], u1Im[k]) >= 0.80 {
				kHi = k
			}
		}
		bandwidth := float64(kHi-kLo) * freqRes
		zeta := -1.0
		if pk.freq > 1e-5 && bandwidth > freqRes {
			z := bandwidth / (2.0 * pk.freq)
			if z >= 0.001 && z <= 0.30 {
				zeta = z
			}
		}

		modes = append(modes, FDDMode{
			FreqHz:        pk.freq,
			Zeta:          zeta,
			SingularValue: pk.sv,
			ModeShape:     modeShape,
			ModePhase:     modePhase,
		})
	}
	return modes
}

// fddDominantEigen returns the dominant eigenvalue (= dominant singular value for
// Hermitian PSD G) and eigenvector via power iteration.
// G is the p×p Hermitian matrix in row-major flat arrays gRe/gIm.
func fddDominantEigen(gRe, gIm []float64, p, iters int) (lambda float64, vRe, vIm []float64) {
	if p == 0 {
		return 0, nil, nil
	}
	vRe = make([]float64, p)
	vIm = make([]float64, p)
	vRe[0] = 1.0

	wRe := make([]float64, p)
	wIm := make([]float64, p)

	for iter := 0; iter < iters; iter++ {
		// w = G·v  (complex matrix-vector multiply)
		for i := 0; i < p; i++ {
			wRe[i], wIm[i] = 0, 0
			for j := 0; j < p; j++ {
				gr, gi := gRe[i*p+j], gIm[i*p+j]
				vr, vi := vRe[j], vIm[j]
				wRe[i] += gr*vr - gi*vi
				wIm[i] += gr*vi + gi*vr
			}
		}
		norm := 0.0
		for i := 0; i < p; i++ {
			norm += wRe[i]*wRe[i] + wIm[i]*wIm[i]
		}
		norm = math.Sqrt(norm)
		if norm < 1e-30 {
			return 0, vRe, vIm
		}
		for i := 0; i < p; i++ {
			vRe[i] = wRe[i] / norm
			vIm[i] = wIm[i] / norm
		}
	}

	// Rayleigh quotient λ = Re(v* G v) — real since G is Hermitian.
	for i := 0; i < p; i++ {
		wRe[i], wIm[i] = 0, 0
		for j := 0; j < p; j++ {
			wRe[i] += gRe[i*p+j]*vRe[j] - gIm[i*p+j]*vIm[j]
			wIm[i] += gRe[i*p+j]*vIm[j] + gIm[i*p+j]*vRe[j]
		}
	}
	for i := 0; i < p; i++ {
		lambda += vRe[i]*wRe[i] + vIm[i]*wIm[i] // Re(conj(v)·w)
	}
	if lambda < 0 {
		lambda = 0
	}
	return lambda, vRe, vIm
}

// fddMAC computes the Modal Assurance Criterion between two complex p-vectors.
// Returns [0, 1]; MAC = 1 means identical mode shapes.
func fddMAC(u1Re, u1Im, u2Re, u2Im []float64) float64 {
	p := len(u1Re)
	if p == 0 || len(u2Re) != p {
		return 0
	}
	numRe, numIm, norm1, norm2 := 0.0, 0.0, 0.0, 0.0
	for i := 0; i < p; i++ {
		// u1 · conj(u2)
		numRe += u1Re[i]*u2Re[i] + u1Im[i]*u2Im[i]
		numIm += u1Im[i]*u2Re[i] - u1Re[i]*u2Im[i]
		norm1 += u1Re[i]*u1Re[i] + u1Im[i]*u1Im[i]
		norm2 += u2Re[i]*u2Re[i] + u2Im[i]*u2Im[i]
	}
	denom := norm1 * norm2
	if denom < 1e-30 {
		return 0
	}
	return (numRe*numRe + numIm*numIm) / denom
}
