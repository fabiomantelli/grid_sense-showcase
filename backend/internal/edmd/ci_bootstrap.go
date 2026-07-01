package edmd

import (
	"math"
	"math/rand"
	"sort"
)

// MethodWindowCI holds per-mode 95% bootstrap confidence intervals for one sliding window.
// Keyed by the central-estimate frequency (rounded to 6 decimal places for lookup).
type MethodWindowCI struct {
	TimeSec  float64
	FreqCILo map[float64]float64 // 2.5th-percentile of freq samples
	FreqCIHi map[float64]float64 // 97.5th-percentile
	ZetaCILo map[float64]float64
	ZetaCIHi map[float64]float64
}

// bootstrapWindowCI runs nBoot column-subsampled resamples of the multi-channel signal
// for a single window, matching bootstrap modes back to the centralModes by relative
// frequency proximity (< 10%). Returns per-mode CIs.
//
// runWindow is any single-window analysis function (Prony, MP, …).
func bootstrapWindowCI(
	signal [][]float64,
	centralModes []Mode,
	nBoot int,
	subsampleR float64,
	rng *rand.Rand,
	runWindow func([][]float64) []Mode,
) MethodWindowCI {
	nCh := len(signal)
	if nCh == 0 || len(centralModes) == 0 {
		return MethodWindowCI{}
	}
	nCols := len(signal[0])
	M := int(math.Round(float64(nCols) * subsampleR))
	if M < 10 {
		M = 10
	}
	if M >= nCols {
		M = nCols - 1
	}

	nModes := len(centralModes)
	freqSamples := make([][]float64, nModes)
	zetaSamples := make([][]float64, nModes)
	for i := range freqSamples {
		freqSamples[i] = make([]float64, 0, nBoot)
		zetaSamples[i] = make([]float64, 0, nBoot)
	}

	indices := make([]int, M)
	for b := 0; b < nBoot; b++ {
		for j := range indices {
			indices[j] = rng.Intn(nCols)
		}
		sort.Ints(indices)

		Xboot := make([][]float64, nCh)
		for k := 0; k < nCh; k++ {
			Xboot[k] = make([]float64, M)
			for j, idx := range indices {
				Xboot[k][j] = signal[k][idx]
			}
		}

		bootModes := runWindow(Xboot)
		for _, bm := range bootModes {
			bestIdx := -1
			bestDiff := math.MaxFloat64
			for i, cm := range centralModes {
				relDiff := math.Abs(bm.FreqHz-cm.FreqHz) / (cm.FreqHz + 1e-30)
				if relDiff < 0.10 && relDiff < bestDiff {
					bestDiff = relDiff
					bestIdx = i
				}
			}
			if bestIdx >= 0 {
				freqSamples[bestIdx] = append(freqSamples[bestIdx], bm.FreqHz)
				zetaSamples[bestIdx] = append(zetaSamples[bestIdx], bm.Zeta)
			}
		}
	}

	ci := MethodWindowCI{
		FreqCILo: make(map[float64]float64, nModes),
		FreqCIHi: make(map[float64]float64, nModes),
		ZetaCILo: make(map[float64]float64, nModes),
		ZetaCIHi: make(map[float64]float64, nModes),
	}

	for i, cm := range centralModes {
		key := math.Round(cm.FreqHz*1e6) / 1e6
		fs2 := freqSamples[i]
		zs := zetaSamples[i]
		if len(fs2) >= 4 {
			sort.Float64s(fs2)
			sort.Float64s(zs)
			ci.FreqCILo[key] = bopPercentile(fs2, 2.5)
			ci.FreqCIHi[key] = bopPercentile(fs2, 97.5)
			ci.ZetaCILo[key] = bopPercentile(zs, 2.5)
			ci.ZetaCIHi[key] = bopPercentile(zs, 97.5)
		} else {
			ci.FreqCILo[key] = cm.FreqHz
			ci.FreqCIHi[key] = cm.FreqHz
			ci.ZetaCILo[key] = cm.Zeta
			ci.ZetaCIHi[key] = cm.Zeta
		}
	}
	return ci
}
