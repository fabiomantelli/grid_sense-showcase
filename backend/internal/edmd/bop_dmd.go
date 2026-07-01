package edmd

import (
	"math"
	"math/rand"
	"sort"
)

// BOPConfig extends EDMD settings with bootstrap parameters.
type BOPConfig struct {
	WindowSec  float64 `json:"window_sec"`
	StepSec    float64 `json:"step_sec"`
	FMax       float64 `json:"f_max"`
	FFloor     float64 `json:"f_floor"`
	Delays     int     `json:"delays"`
	PolyDeg    int     `json:"poly_deg"`
	Rank       int     `json:"rank"`
	ZetaMax    float64 `json:"zeta_max"`
	TrackTol   float64 `json:"track_tol"`
	MinWindows int     `json:"min_windows"`
	UseDetrend bool    `json:"use_detrend"`
	UseNorm    bool    `json:"use_norm"`
	UseButter  bool    `json:"use_butter"`
	ButterOrd  int     `json:"butter_ord"`
	ResThr     float64 `json:"res_thr"`
	NBootstrap int     `json:"n_bootstrap"`  // number of bootstrap runs (default 50)
	SubsampleR float64 `json:"subsample_r"`  // fraction of columns to subsample (default 0.8)
}

// DefaultBOPConfig returns sensible BOP-DMD defaults derived from EDMD defaults.
func DefaultBOPConfig() BOPConfig {
	d := DefaultConfig()
	return BOPConfig{
		WindowSec:  d.WindowSec,
		StepSec:    d.StepSec,
		FMax:       d.FMax,
		FFloor:     d.FFloor,
		Delays:     d.Delays,
		PolyDeg:    d.PolyDeg,
		Rank:       d.Rank,
		ZetaMax:    d.ZetaMax,
		TrackTol:   d.TrackTol,
		MinWindows: d.MinWindows,
		UseDetrend: d.UseDetrend,
		UseNorm:    d.UseNorm,
		UseButter:  d.UseButter,
		ButterOrd:  d.ButterOrd,
		ResThr:     d.ResThr,
		NBootstrap: 50,
		SubsampleR: 0.8,
	}
}

func (bc BOPConfig) toEdmdConfig() Config {
	return Config{
		WindowSec:  bc.WindowSec,
		StepSec:    bc.StepSec,
		FMax:       bc.FMax,
		FFloor:     bc.FFloor,
		Delays:     bc.Delays,
		PolyDeg:    bc.PolyDeg,
		Rank:       bc.Rank,
		ZetaMax:    bc.ZetaMax,
		TrackTol:   bc.TrackTol,
		MinWindows: bc.MinWindows,
		UseDetrend: bc.UseDetrend,
		UseNorm:    bc.UseNorm,
		UseButter:  bc.UseButter,
		ButterOrd:  bc.ButterOrd,
		ResThr:     bc.ResThr,
	}
}

// BOPMode is a mode estimate with 95% bootstrap confidence intervals.
type BOPMode struct {
	FreqHz   float64 `json:"freq_hz"`
	FreqLo   float64 `json:"freq_lo"`   // 2.5th percentile
	FreqHi   float64 `json:"freq_hi"`   // 97.5th percentile
	Zeta     float64 `json:"zeta"`
	ZetaLo   float64 `json:"zeta_lo"`
	ZetaHi   float64 `json:"zeta_hi"`
	Amp      float64 `json:"amp"`
	NSamples int     `json:"n_samples"` // bootstrap runs that matched this mode
	KMSCI    float64 `json:"kmsci"`
}

// BOPWindowResult holds BOP-DMD modes (with CIs) for one sliding window.
type BOPWindowResult struct {
	TimeSec float64   `json:"time_sec"`
	Modes   []BOPMode `json:"modes"`
}

// RunWindowedBOP runs BOP-DMD on signal and returns window results with 95% CIs
// alongside a []WindowResult (central estimates) compatible with TrackModes.
func RunWindowedBOP(signal [][]float64, fs float64, cfg BOPConfig) ([]BOPWindowResult, []WindowResult, error) {
	if len(signal) == 0 {
		return nil, nil, nil
	}
	nSamples := len(signal[0])
	for _, ch := range signal {
		if len(ch) < nSamples {
			nSamples = len(ch)
		}
	}
	edmdCfg := cfg.toEdmdConfig()
	nWin := int(math.Round(cfg.WindowSec * fs))
	nStep := int(math.Round(cfg.StepSec * fs))
	if nWin < 30 || nStep < 1 || nWin >= nSamples {
		return nil, nil, nil
	}
	nWindows := (nSamples-nWin)/nStep + 1
	if nWindows < 2 {
		return nil, nil, nil
	}
	const maxWindows = 300
	if nWindows > maxWindows {
		nStep = (nSamples-nWin)/(maxWindows-1) + 1
		nWindows = (nSamples-nWin)/nStep + 1
	}

	nPMUs := len(signal)
	bopResults := make([]BOPWindowResult, nWindows)
	winResults := make([]WindowResult, nWindows)
	rng := rand.New(rand.NewSource(42))

	for iw := 0; iw < nWindows; iw++ {
		i1 := iw * nStep
		i2 := i1 + nWin
		X := make([][]float64, nPMUs)
		for k := 0; k < nPMUs; k++ {
			X[k] = make([]float64, nWin)
			copy(X[k], signal[k][i1:i2])
		}
		tCenter := (float64(i1) + float64(i2-1)) / 2.0 / fs

		centralModes := RunSingleWindow(X, fs, edmdCfg)
		winResults[iw] = WindowResult{TimeSec: tCenter, Modes: centralModes}
		bopResults[iw] = BOPWindowResult{
			TimeSec: tCenter,
			Modes:   runWindowBOP(X, fs, edmdCfg, centralModes, cfg.NBootstrap, cfg.SubsampleR, rng),
		}
	}
	return bopResults, winResults, nil
}

func runWindowBOP(X [][]float64, fs float64, cfg Config, centralModes []Mode, nBoot int, subsampleR float64, rng *rand.Rand) []BOPMode {
	if len(centralModes) == 0 {
		return nil
	}
	nCols := len(X[0])
	nPMUs := len(X)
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

		Xboot := make([][]float64, nPMUs)
		for k := 0; k < nPMUs; k++ {
			Xboot[k] = make([]float64, M)
			for j, idx := range indices {
				Xboot[k][j] = X[k][idx]
			}
		}

		bootModes := RunSingleWindow(Xboot, fs, cfg)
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

	result := make([]BOPMode, nModes)
	for i, cm := range centralModes {
		bm := BOPMode{
			FreqHz: cm.FreqHz, Zeta: cm.Zeta, Amp: cm.Amp, KMSCI: cm.KMSCI,
		}
		fs2 := freqSamples[i]
		zs := zetaSamples[i]
		bm.NSamples = len(fs2)
		if len(fs2) >= 4 {
			sort.Float64s(fs2)
			sort.Float64s(zs)
			bm.FreqLo = bopPercentile(fs2, 2.5)
			bm.FreqHi = bopPercentile(fs2, 97.5)
			bm.ZetaLo = bopPercentile(zs, 2.5)
			bm.ZetaHi = bopPercentile(zs, 97.5)
		} else {
			bm.FreqLo = cm.FreqHz
			bm.FreqHi = cm.FreqHz
			bm.ZetaLo = cm.Zeta
			bm.ZetaHi = cm.Zeta
		}
		result[i] = bm
	}
	return result
}

// bopPercentile computes the p-th percentile (0–100) of a sorted slice.
func bopPercentile(sorted []float64, p float64) float64 {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	idx := p / 100.0 * float64(n-1)
	lo := int(idx)
	hi := lo + 1
	if hi >= n {
		return sorted[n-1]
	}
	frac := idx - float64(lo)
	return sorted[lo]*(1-frac) + sorted[hi]*frac
}
