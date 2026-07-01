package edmd

import "math"

// Track holds the temporal evolution of a single oscillatory mode.
type Track struct {
	Times    []float64
	Freqs    []float64
	Zetas    []float64
	Amps     []float64
	KMSCIs   []float64 // Koopman Mode Spectral Coherence Index per window (EDMD only)
	FreqBand string    // "inter-area" | "local-inter" | "local"
	Trend    string    // "stable" | "degrading" | "improving"
	MinZeta  float64
	active   bool
	gap      int
}

// Alert returns the alert level for this track.
//
// UNSTABLE requires >50 % of windows with ζ < 0 AND minimum ζ < –2 %.
// Prony and Matrix Pencil applied to ambient (stochastic) PMU data naturally
// produce some poles with slightly negative damping as numerical noise.
// The 50 % majority rule and –2 % floor follow the IEEE Task Force on
// Identification of Electromechanical Modes (2012) statistical approach,
// requiring sustained evidence rather than a handful of noisy windows.
//
// LOW_DAMP uses mean ζ (not minimum) so a single noisy window cannot
// depress an otherwise well-damped track below the 5 % threshold.
func (t *Track) Alert() string {
	if len(t.Zetas) == 0 {
		return ""
	}
	negCount := 0
	sumZ := 0.0
	minZ := t.Zetas[0]
	for _, z := range t.Zetas {
		if z < 0 {
			negCount++
		}
		if z < minZ {
			minZ = z
		}
		sumZ += z
	}
	meanZ := sumZ / float64(len(t.Zetas))
	negFrac := float64(negCount) / float64(len(t.Zetas))
	if negFrac > 0.50 && minZ < -0.02 {
		return "UNSTABLE"
	}
	if meanZ*100 < 3.0 {
		return "MARGINAL"
	}
	if meanZ*100 < 5.0 {
		return "LOW_DAMP"
	}
	return ""
}

// MeanFreq returns the mean frequency of the track.
func (t *Track) MeanFreq() float64 {
	sum := 0.0
	for _, f := range t.Freqs {
		sum += f
	}
	return sum / float64(len(t.Freqs))
}

// classifyBand maps a median frequency to an oscillatory band name.
func classifyBand(freqHz float64) string {
	switch {
	case freqHz >= 0.1 && freqHz < 0.8:
		return "inter-area"
	case freqHz >= 0.8 && freqHz < 3.0:
		return "local"
	case freqHz >= 3.0:
		return "sub-sync"
	default:
		return "local"
	}
}

// TrackModes is a simplified reference implementation of window-to-window
// mode tracking: each mode is linked to the closest existing track within
// cfg.TrackTol, or starts a new track otherwise. Tracks shorter than
// cfg.MinWindows are dropped.
//
// Simplified for the public release — production version (gap-tolerant
// greedy bipartite matching + track merging) available under commercial
// license. See LICENSE.
func TrackModes(results []WindowResult, cfg Config) []*Track {
	var tracks []*Track

	for _, wr := range results {
		for _, m := range wr.Modes {
			best := -1
			bestDist := cfg.TrackTol
			for i, tr := range tracks {
				last := tr.Freqs[len(tr.Freqs)-1]
				d := math.Abs(m.FreqHz-last) / (last + 1e-30)
				if d < bestDist {
					bestDist = d
					best = i
				}
			}
			if best >= 0 {
				tracks[best].Times = append(tracks[best].Times, wr.TimeSec)
				tracks[best].Freqs = append(tracks[best].Freqs, m.FreqHz)
				tracks[best].Zetas = append(tracks[best].Zetas, m.Zeta)
				tracks[best].Amps = append(tracks[best].Amps, m.Amp)
				tracks[best].KMSCIs = append(tracks[best].KMSCIs, m.KMSCI)
				continue
			}
			tracks = append(tracks, &Track{
				Times:  []float64{wr.TimeSec},
				Freqs:  []float64{m.FreqHz},
				Zetas:  []float64{m.Zeta},
				Amps:   []float64{m.Amp},
				KMSCIs: []float64{m.KMSCI},
			})
		}
	}

	var kept []*Track
	for _, tr := range tracks {
		if len(tr.Freqs) < cfg.MinWindows {
			continue
		}
		sumF := 0.0
		minZ := tr.Zetas[0]
		for i, f := range tr.Freqs {
			sumF += f
			if tr.Zetas[i] < minZ {
				minZ = tr.Zetas[i]
			}
		}
		tr.FreqBand = classifyBand(sumF / float64(len(tr.Freqs)))
		tr.MinZeta = minZ
		switch {
		case tr.Zetas[len(tr.Zetas)-1] < tr.Zetas[0]-1e-3:
			tr.Trend = "degrading"
		case tr.Zetas[len(tr.Zetas)-1] > tr.Zetas[0]+1e-3:
			tr.Trend = "improving"
		default:
			tr.Trend = "stable"
		}
		kept = append(kept, tr)
	}
	return kept
}
