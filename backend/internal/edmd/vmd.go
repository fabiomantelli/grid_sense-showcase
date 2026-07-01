package edmd

import (
	"math"
	"sort"

	"gonum.org/v1/gonum/dsp/fourier"
)

// VMDConfig controls the Variational Mode Decomposition algorithm.
type VMDConfig struct {
	K       int     `json:"k"`        // number of modes (default 3)
	Alpha   float64 `json:"alpha"`    // bandwidth penalization (default 2000)
	Tau     float64 `json:"tau"`      // Lagrangian step; 0 = noise-robust (default 0)
	MaxIter int     `json:"max_iter"` // ADMM iteration cap (default 500)
	Tol     float64 `json:"tol"`      // convergence threshold (default 1e-7)
}

// DefaultVMDConfig returns VMD defaults.
func DefaultVMDConfig() VMDConfig {
	return VMDConfig{K: 3, Alpha: 2000, Tau: 0, MaxIter: 500, Tol: 1e-7}
}

// VMDResult holds the decomposed modes and their centre frequencies.
type VMDResult struct {
	IMFs        [][]float64 `json:"imfs"`         // [K][N] real-valued time-domain modes
	CenterFreqs []float64   `json:"center_freqs"` // Hz, one per mode, sorted ascending
}

// RunVMD decomposes signal into K intrinsic mode functions via ADMM in the
// frequency domain (Dragomiretskiy & Zosso, IEEE TSP 2014).
func RunVMD(signal []float64, fs float64, cfg VMDConfig) (VMDResult, error) {
	n := len(signal)
	K := cfg.K
	if n < 16 || K < 1 || K > n/4 {
		return VMDResult{}, nil
	}

	fftPlan := fourier.NewFFT(n)
	nF := n/2 + 1 // number of positive-frequency bins

	// Forward DFT of input (unnormalized: X[k] = Σ x[n] e^{-j2πkn/N})
	X := make([]complex128, nF)
	fftPlan.Coefficients(X, signal)

	// Normalized frequency axis f[k] = k/N  ∈ [0, 0.5]
	freq := make([]float64, nF)
	for k := 1; k < nF; k++ {
		freq[k] = float64(k) / float64(n)
	}

	// Mode half-spectra: uHat[k][f]
	uHat := make([][]complex128, K)
	for k := range uHat {
		uHat[k] = make([]complex128, nF)
	}

	// Centre frequencies (normalized ∈ (0, 0.5)); uniformly spaced init
	omega := make([]float64, K)
	for k := range omega {
		omega[k] = float64(k+1) / float64(2*K)
	}

	// Lagrange multiplier (dual variable)
	lambda := make([]complex128, nF)

	// Scratch space for previous iteration (convergence check)
	uHatPrev := make([][]complex128, K)
	for k := range uHatPrev {
		uHatPrev[k] = make([]complex128, nF)
	}

	// Pre-allocate sum-of-others accumulator
	sumOthers := make([]complex128, nF)

	for iter := 0; iter < cfg.MaxIter; iter++ {
		// Save previous values
		for k := 0; k < K; k++ {
			copy(uHatPrev[k], uHat[k])
		}

		// --- Update each mode spectrum ---
		for k := 0; k < K; k++ {
			// Compute sum of all other modes
			for f := 0; f < nF; f++ {
				sumOthers[f] = 0
			}
			for j := 0; j < K; j++ {
				if j == k {
					continue
				}
				for f := 0; f < nF; f++ {
					sumOthers[f] += uHat[j][f]
				}
			}

			ok := omega[k]
			for f := 0; f < nF; f++ {
				numerator := X[f] - sumOthers[f] + lambda[f]/2.0
				diff := freq[f] - ok
				denom := 1.0 + 2.0*cfg.Alpha*diff*diff
				uHat[k][f] = numerator / complex(denom, 0)
			}

			// --- Update centre frequency (weighted mean over positive freqs) ---
			num, den := 0.0, 0.0
			for f := 1; f < nF; f++ { // skip DC
				u := uHat[k][f]
				mag2 := real(u)*real(u) + imag(u)*imag(u)
				num += freq[f] * mag2
				den += mag2
			}
			if den > 1e-30 {
				omega[k] = num / den
			}
		}

		// --- Update Lagrange multiplier ---
		if cfg.Tau != 0 {
			for f := 0; f < nF; f++ {
				var total complex128
				for k := 0; k < K; k++ {
					total += uHat[k][f]
				}
				lambda[f] += complex(cfg.Tau, 0) * (X[f] - total)
			}
		}

		// --- Convergence check ---
		conv, denom2 := 0.0, 0.0
		for k := 0; k < K; k++ {
			for f := 0; f < nF; f++ {
				d := uHat[k][f] - uHatPrev[k][f]
				conv += real(d)*real(d) + imag(d)*imag(d)
				p := uHatPrev[k][f]
				denom2 += real(p)*real(p) + imag(p)*imag(p)
			}
		}
		if denom2 > 1e-30 && conv/denom2 < cfg.Tol {
			break
		}
	}

	// --- Reconstruct time-domain modes via inverse FFT ---
	type modeEntry struct {
		imf  []float64
		freq float64
	}
	modes := make([]modeEntry, K)
	imfBuf := make([]float64, n)

	for k := 0; k < K; k++ {
		// gonum Sequence = normalized IDFT: inverse of Coefficients
		fftPlan.Sequence(imfBuf, uHat[k])
		imf := make([]float64, n)
		copy(imf, imfBuf)
		modes[k] = modeEntry{imf: imf, freq: omega[k] * fs}
	}

	// Sort by centre frequency ascending
	sort.Slice(modes, func(i, j int) bool { return modes[i].freq < modes[j].freq })

	result := VMDResult{
		IMFs:        make([][]float64, K),
		CenterFreqs: make([]float64, K),
	}
	for k := range modes {
		result.IMFs[k] = modes[k].imf
		result.CenterFreqs[k] = modes[k].freq
	}
	return result, nil
}

// AdaptiveVMD selects the number of VMD modes K automatically using a forward
// energy search (A-VMD, MDPI Energies 2025).
//
// Strategy: run VMD for K = 2, 3, …, kMax. Accept K when every in-band mode
// carries ≥ minEnergyFrac of the total reconstructed energy (sum of all mode
// energies). Stop (use K−1) the first time the weakest in-band mode falls below
// the threshold — that mode is spurious and K−1 was optimal.
//
// Using reconstructed energy rather than raw signal energy makes the criterion
// scale-invariant with respect to the IDFT normalization convention.
//
// Defaults: kMax = 6, minEnergyFrac = 0.03 (3 %).
// K = 2 is always accepted (minimum meaningful decomposition).
//
// The returned VMDResult contains only the in-band modes; out-of-band modes are
// stripped so callers can sum IMFs directly without additional filtering.
func AdaptiveVMD(x []float64, fs, fLow, fHigh float64, kMax int, minEnergyFrac float64) VMDResult {
	if kMax <= 0 {
		kMax = 6
	}
	if minEnergyFrac <= 0 {
		minEnergyFrac = 0.03
	}
	if len(x) == 0 {
		return VMDResult{}
	}

	cfg := DefaultVMDConfig()
	var best VMDResult

	for K := 2; K <= kMax; K++ {
		cfg.K = K
		res, err := RunVMD(x, fs, cfg)
		if err != nil || len(res.IMFs) == 0 {
			break
		}

		// Weakest in-band mode fraction relative to total reconstructed energy.
		weakest := vmdWeakestFrac(res, fLow, fHigh)

		// From K=3 onward: if the weakest in-band mode is below threshold,
		// K−1 was optimal — stop without updating best.
		if K > 2 && weakest < minEnergyFrac {
			break
		}

		best = res
	}

	return vmdFilterBand(best, fLow, fHigh)
}

// vmdWeakestFrac returns the minimum energy fraction (mode_energy / total_reconstructed_energy)
// among modes whose centre frequency falls within [fLow, fHigh].
// Compares against total reconstructed energy (sum of all IMF energies) to be
// independent of the IDFT normalization convention.
// Returns 0 if no mode falls in band.
func vmdWeakestFrac(res VMDResult, fLow, fHigh float64) float64 {
	totalE := 0.0
	for _, imf := range res.IMFs {
		for _, v := range imf {
			totalE += v * v
		}
	}
	if totalE < 1e-30 {
		return 0
	}
	weakest := math.MaxFloat64
	found := false
	for k, cf := range res.CenterFreqs {
		if cf < fLow || cf > fHigh {
			continue
		}
		e := 0.0
		for _, v := range res.IMFs[k] {
			e += v * v
		}
		frac := e / totalE
		if frac < weakest {
			weakest = frac
		}
		found = true
	}
	if !found {
		return 0
	}
	return weakest
}

// vmdFilterBand returns a VMDResult containing only the modes within [fLow, fHigh].
func vmdFilterBand(res VMDResult, fLow, fHigh float64) VMDResult {
	var out VMDResult
	for k, cf := range res.CenterFreqs {
		if cf >= fLow && cf <= fHigh {
			out.IMFs = append(out.IMFs, res.IMFs[k])
			out.CenterFreqs = append(out.CenterFreqs, cf)
		}
	}
	return out
}

