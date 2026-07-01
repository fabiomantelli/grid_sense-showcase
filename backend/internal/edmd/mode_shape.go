package edmd

import (
	"fmt"
	"math"
)

// ModeShapeEntry describes one PMU site's contribution to a mode.
type ModeShapeEntry struct {
	SiteID   string  `json:"site_id"`
	AmpNorm  float64 `json:"amp_norm"`  // normalized amplitude (0–1, ref = max channel)
	PhaseRad float64 `json:"phase_rad"` // phase relative to reference channel (−π to π)
	InPhase  bool    `json:"in_phase"`  // |phase| < π/2
}

// ModeShape describes the spatial distribution of a mode across PMU sites.
type ModeShape struct {
	FreqHz       float64          `json:"freq_hz"`
	Sites        []ModeShapeEntry `json:"sites"`
	ForcingIndex float64          `json:"forcing_index"` // [0,1]: 1=forced/sustained, 0=natural/decaying
	ForcingType  string           `json:"forcing_type"`  // "natural" | "forced" | "unknown"
}

// extractModalPhasor computes the amplitude and phase of signal x at freqHz using
// a Hann-windowed DFT evaluated at the exact (possibly fractional) bin k = freqHz/fs*n.
func extractModalPhasor(x []float64, fs, freqHz float64) (amp, phaseRad float64) {
	n := len(x)
	if n < 4 || fs <= 0 || freqHz <= 0 {
		return 0, 0
	}
	k := freqHz / fs * float64(n)
	var re, im, norm float64
	for i, xi := range x {
		w := 0.5 * (1.0 - math.Cos(2*math.Pi*float64(i)/float64(n-1)))
		phase := 2 * math.Pi * k * float64(i) / float64(n)
		re += xi * w * math.Cos(phase)
		im -= xi * w * math.Sin(phase)
		norm += w
	}
	if norm > 0 {
		re /= norm
		im /= norm
	}
	amp = math.Sqrt(re*re + im*im)
	phaseRad = math.Atan2(im, re)
	return
}

func wrapPI(a float64) float64 {
	for a > math.Pi {
		a -= 2 * math.Pi
	}
	for a < -math.Pi {
		a += 2 * math.Pi
	}
	return a
}

// forcingIdx returns a [0,1] score:
//   - ~1 = amplitude sustained in second half → forced oscillation
//   - ~0 = amplitude decays in second half → natural (free) oscillation
func forcingIdx(x []float64, fs, freqHz float64) float64 {
	n := len(x)
	if n < 8 {
		return 0.5
	}
	half := n / 2
	a1, _ := extractModalPhasor(x[:half], fs, freqHz)
	a2, _ := extractModalPhasor(x[half:], fs, freqHz)
	if a1 < 1e-10 {
		return 0.5
	}
	return math.Min(math.Max(a2/a1, 0), 1.0)
}

// ExtractModeShapes computes per-mode spatial shape from multi-channel signal.
// freqs is typically the Welch peak frequencies.
// len(siteIDs) must equal len(signal); generic labels are used if they don't match.
func ExtractModeShapes(signal [][]float64, siteIDs []string, fs float64, freqs []float64) []ModeShape {
	nCh := len(signal)
	if nCh == 0 || len(freqs) == 0 {
		return nil
	}
	if len(siteIDs) != nCh {
		siteIDs = make([]string, nCh)
		for i := range siteIDs {
			siteIDs[i] = fmt.Sprintf("ch%d", i+1)
		}
	}

	shapes := make([]ModeShape, 0, len(freqs))
	for _, fHz := range freqs {
		amps := make([]float64, nCh)
		phases := make([]float64, nCh)
		for c, ch := range signal {
			amps[c], phases[c] = extractModalPhasor(ch, fs, fHz)
		}

		refIdx := 0
		maxAmp := amps[0]
		for i, a := range amps {
			if a > maxAmp {
				maxAmp = a
				refIdx = i
			}
		}
		if maxAmp < 1e-10 {
			continue
		}

		sites := make([]ModeShapeEntry, nCh)
		for c := range amps {
			relPhase := wrapPI(phases[c] - phases[refIdx])
			sites[c] = ModeShapeEntry{
				SiteID:   siteIDs[c],
				AmpNorm:  amps[c] / maxAmp,
				PhaseRad: relPhase,
				InPhase:  math.Abs(relPhase) < math.Pi/2,
			}
		}

		fi := forcingIdx(signal[refIdx], fs, fHz)
		fType := "unknown"
		switch {
		case fi >= 0.75:
			fType = "forced"
		case fi < 0.55:
			fType = "natural"
		}

		shapes = append(shapes, ModeShape{
			FreqHz:       fHz,
			Sites:        sites,
			ForcingIndex: fi,
			ForcingType:  fType,
		})
	}
	return shapes
}
