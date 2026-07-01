package edmd

// DenoiseVMD decomposes signal into VMD modes and returns the sum of those
// whose centre frequency falls within [fLow, fHigh] Hz.
//
// K controls mode count:
//   K == 0  → Adaptive VMD (A-VMD, MDPI Energies 2025): forward search K=2…6,
//              stops when the weakest in-band mode < 3% of total energy.
//              Best choice for historical windows ≥ 30 s.
//   K > 0   → Fixed-K VMD with exactly K modes (legacy behaviour).
//
// Falls back to the original signal if no mode lands in the band, so callers
// always receive a valid output (never zero-valued).
func DenoiseVMD(x []float64, fs, fLow, fHigh float64, K int) []float64 {
	var res VMDResult

	if K <= 0 {
		// Adaptive VMD: let the energy criterion choose K.
		res = AdaptiveVMD(x, fs, fLow, fHigh, 0, 0)
	} else {
		cfg := DefaultVMDConfig()
		cfg.K = K
		var err error
		res, err = RunVMD(x, fs, cfg)
		if err != nil {
			return x
		}
	}

	if len(res.IMFs) == 0 {
		return x
	}

	out := make([]float64, len(x))
	nInBand := 0
	for k, cf := range res.CenterFreqs {
		if cf >= fLow && cf <= fHigh {
			for i, v := range res.IMFs[k] {
				out[i] += v
			}
			nInBand++
		}
	}
	if nInBand == 0 {
		return x
	}
	return out
}
