package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/contrib/websocket"
	"github.com/gofiber/fiber/v2"

	"github.com/american-project/pmu-monitor/internal/edmd"
	"github.com/american-project/pmu-monitor/internal/store"
	"github.com/american-project/pmu-monitor/internal/streaming"
)

type Handlers struct {
	store      *store.Store
	hub        *WSHub
	brokerHTTP string
	brokerWSURL string             // original broker WebSocket URL (for config endpoint)
	sttpClient *streaming.SttpClient // nil when STTP is disabled
	modeSM     *modeSM               // live modal event state machine

	// analysisMu prevents concurrent heavy analyses from piling up.
	// When Auto-analyze is ON the frontend can re-fire every 15 s; if the
	// previous backend run is still in progress (5 SVD-heavy goroutines) a
	// second concurrent run doubles CPU load and starves the STTP goroutine.
	// TryLock returns false immediately so we return 409 instead of spawning
	// more goroutines. The frontend treats 409 as "busy, skip this cycle".
	analysisMu sync.Mutex

	// autoAnalysisMu + lastAutoAnalysisAt enforce the 5-minute cooldown between
	// ODM-triggered autonomous analyses (RunAutoAnalysis). Separate from analysisMu
	// so the cooldown check is race-free while analysisMu can still TryLock.
	autoAnalysisMu    sync.Mutex
	lastAutoAnalysisAt time.Time
}

func NewHandlers(st *store.Store, sttpClient *streaming.SttpClient) *Handlers {
	h := &Handlers{
		store:       st,
		hub:         NewWSHub(),
		brokerHTTP:  brokerHTTPURL(),
		brokerWSURL: os.Getenv("BROKER_WS_URL"),
		sttpClient:  sttpClient,
		modeSM:      newModeSM(),
	}
	go h.hub.Run()
	return h
}

// Hub exposes the WebSocket hub so the broker client goroutine can broadcast.
func (h *Handlers) Hub() *WSHub { return h.hub }

// brokerHTTPURL derives the broker HTTP base URL from BROKER_WS_URL env var.
func brokerHTTPURL() string {
	wsURL := os.Getenv("BROKER_WS_URL")
	if wsURL == "" {
		return "http://localhost:7071"
	}
	wsURL = strings.TrimSuffix(wsURL, "/ws/stream")
	wsURL = strings.TrimSuffix(wsURL, "/stream")
	wsURL = strings.Replace(wsURL, "wss://", "https://", 1)
	wsURL = strings.Replace(wsURL, "ws://", "http://", 1)
	return wsURL
}

// ─── STTP filter handler ─────────────────────────────────────────────────────

// PatchSttpSites updates the STTP subscription so phasor signals (VPHM/VPHA/PM/PA)
// are streamed only for the listed site IDs. FREQ remains active for all PMUs.
func (h *Handlers) PatchSttpSites(c *fiber.Ctx) error {
	var req struct {
		Sites []string `json:"sites"`
	}
	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid body"})
	}
	if h.sttpClient != nil {
		h.sttpClient.UpdateSelectedSites(req.Sites)
	}
	return c.JSON(fiber.Map{"ok": true, "sites": req.Sites})
}

// GetRecentFreq returns the last N seconds of freq+vmag frames from the
// in-memory ring buffer for the requested sites. Used by the WebSocket
// reconnect gap-healing path to backfill the frontend liveBuffer.
func (h *Handlers) GetRecentFreq(c *fiber.Ctx) error {
	sitesStr := c.Query("sites")
	if sitesStr == "" {
		return c.Status(400).JSON(fiber.Map{"error": "sites query param required"})
	}
	seconds := c.QueryInt("seconds", 150)
	if seconds <= 0 || seconds > 600 {
		seconds = 150
	}
	sites := strings.Split(sitesStr, ",")
	since := time.Now().Add(-time.Duration(seconds) * time.Second)

	if h.sttpClient == nil {
		return c.JSON([]struct{}{})
	}
	recs := h.sttpClient.GetRecentFrames(sites, since)

	type frameDTO struct {
		StationID string  `json:"station_id"`
		Ts        float64 `json:"ts"`
		FreqHz    float64 `json:"freq_hz"`
		VMag      float64 `json:"vmag"`
	}
	out := make([]frameDTO, len(recs))
	for i, r := range recs {
		out[i] = frameDTO{
			StationID: r.SiteID,
			Ts:        r.Ts,
			FreqHz:    r.Freq,
			VMag:      r.VMag,
		}
	}
	return c.JSON(out)
}

// ─── Event handlers ──────────────────────────────────────────────────────────

func (h *Handlers) ListEvents(c *fiber.Ctx) error {
	limit := 200
	if l := c.QueryInt("limit", 200); l > 0 && l <= 2000 {
		limit = l
	}

	filter := store.ListEventsFilter{Limit: limit}

	// from / to — accept ISO 8601 date ("2006-01-02") or datetime ("2006-01-02T15:04")
	const fmtDate = "2006-01-02"
	const fmtDT = "2006-01-02T15:04"
	if s := c.Query("from"); s != "" {
		if t, err := time.Parse(fmtDT, s); err == nil {
			filter.From = &t
		} else if t, err := time.Parse(fmtDate, s); err == nil {
			filter.From = &t
		}
	}
	if s := c.Query("to"); s != "" {
		if t, err := time.Parse(fmtDT, s); err == nil {
			// end of minute is inclusive
			t = t.Add(59 * time.Second)
			filter.To = &t
		} else if t, err := time.Parse(fmtDate, s); err == nil {
			// end of day is inclusive
			t = t.Add(24*time.Hour - time.Second)
			filter.To = &t
		}
	}

	if sev := c.Query("severity"); sev == "LOW_DAMP" || sev == "UNSTABLE" {
		filter.Severity = sev
	}

	events, err := h.store.ListEventsFiltered(c.Context(), filter)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(events)
}

// GetEventTracks returns the full analysis snapshot for an event.
// If a JSONB snapshot exists (events saved with the current pipeline) it is
// returned directly — preserving all methods, CI bounds, Welch peaks and mode
// shapes. For older events that pre-date the snapshot feature the response is
// reconstructed by clustering the flat mode_tracks rows by frequency proximity.
func (h *Handlers) GetEventTracks(c *fiber.Ctx) error {
	id, err := strconv.Atoi(c.Params("id"))
	if err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid id"})
	}

	// ── Try rich JSONB snapshot first ────────────────────────────────────────
	if snapBytes, err := h.store.GetAnalysisSnapshot(c.Context(), id); err == nil && len(snapBytes) > 0 {
		var snap snapshotDTO
		if err := json.Unmarshal(snapBytes, &snap); err == nil {
			if snap.WelchPeaks == nil {
				snap.WelchPeaks = []edmd.WelchPeak{}
			}
			if snap.ModeShapes == nil {
				snap.ModeShapes = []edmd.ModeShape{}
			}
			// Normalise any tracks that were stored before nil-slice sanitisation
			// was added — prevents "zetas: null" from reaching the frontend.
			for i, t := range snap.Tracks {
				snap.Tracks[i] = normTrack(t)
			}
			return c.JSON(snap)
		}
	}

	// ── Fallback: cluster mode_tracks (legacy events) ────────────────────────
	rows, err := h.store.ListModeTracks(c.Context(), id)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}

	type cluster struct {
		sumFreq float64
		n       int
		rows    []store.ModeTrack
	}
	var clusters []*cluster
	for _, r := range rows {
		placed := false
		for _, cl := range clusters {
			mean := cl.sumFreq / float64(cl.n)
			if math.Abs(r.FreqHz-mean)/mean < 0.10 {
				cl.rows = append(cl.rows, r)
				cl.sumFreq += r.FreqHz
				cl.n++
				placed = true
				break
			}
		}
		if !placed {
			clusters = append(clusters, &cluster{sumFreq: r.FreqHz, n: 1, rows: []store.ModeTrack{r}})
		}
	}

	dtos := make([]trackDTO, 0, len(clusters))
	for _, cl := range clusters {
		dto := trackDTO{
			Method: "edmd", Alert: cl.rows[0].Alert,
			FreqBand: "saved", NumWindows: len(cl.rows),
		}
		minZeta := math.MaxFloat64
		for _, r := range cl.rows {
			dto.Times = append(dto.Times, r.TimeSec)
			dto.Freqs = append(dto.Freqs, r.FreqHz)
			dto.Zetas = append(dto.Zetas, r.Zeta)
			dto.Amps = append(dto.Amps, r.Amplitude)
			dto.KMSCIs = append(dto.KMSCIs, 0)
			if r.Zeta < minZeta {
				minZeta = r.Zeta
			}
			if r.Alert == "UNSTABLE" {
				dto.Alert = "UNSTABLE"
			}
		}
		dto.MinZeta = minZeta
		dtos = append(dtos, dto)
	}
	return c.JSON(snapshotDTO{
		Tracks:     dtos,
		WelchPeaks: []edmd.WelchPeak{},
		ModeShapes: []edmd.ModeShape{},
	})
}


func (h *Handlers) ListStations(c *fiber.Ctx) error {
	stations, err := h.store.ListStations(c.Context())
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(stations)
}

// ─── EDMD analysis ───────────────────────────────────────────────────────────

type AnalyzeRequest struct {
	Signal          [][]float64  `json:"signal"`
	Fs              float64      `json:"fs"`
	Config          *edmd.Config `json:"config,omitempty"`
	EventID         *int         `json:"event_id,omitempty"`
	Method          string       `json:"method,omitempty"`    // "edmd" | "mp" | ... | "all"
	Methods         []string     `json:"methods,omitempty"`   // when method="all", restrict to this subset
	SiteIDs         []string     `json:"site_ids,omitempty"`
	AnalysisStartTs *float64     `json:"analysis_start_ts,omitempty"` // Unix epoch (s); triggers auto-event creation
}

type AnalyzeResponse struct {
	Windows        []edmd.WindowResult     `json:"windows"`
	Tracks         []trackDTO              `json:"tracks"`
	WelchPeaks     []edmd.WelchPeak        `json:"welch_peaks,omitempty"`
	WelchPSD       *edmd.WelchPSDResult    `json:"welch_psd,omitempty"`
	ModeShapes     []edmd.ModeShape        `json:"mode_shapes,omitempty"`
	Coherence      []edmd.CoherenceResult  `json:"coherence,omitempty"`
	FDDModes       []edmd.FDDMode          `json:"fdd_modes,omitempty"`
	SavedEventID   *int                    `json:"saved_event_id,omitempty"`
	SkippedMethods []string                `json:"skipped_methods,omitempty"`
}

// selectViableMethods returns which analysis methods are viable given the band
// configuration and which are skipped — with rationale based on required oscillation
// cycles at f_floor in the effective window.
//
// Rules:
//   - MP, Prony (parametric): always viable — fit the AR spectrum directly and
//     do not require a Hankel matrix spanning multiple cycles.
//   - EDMD, BOPDMD (matrix): need ≥2 cycles of the lowest mode in the heavy window.
//     Heavy window = max(30 s, cfg.WindowSec) — the clamp already applied in Analyze().
//   - SSI (covariance-driven): needs ≥3 cycles; most demanding of the matrix methods.
//
// Example — Full band (f_floor=0.05 Hz, window=10 s):
//   heavyWindow = 30 s  →  cycles = 30 × 0.05 = 1.5  →  EDMD/SSI/BOPDMD skipped ✓
//   MP, Prony can still detect high-frequency local modes reliably in 10 s.
func selectViableMethods(all []string, fFloor, windowSec float64) (viable, skipped []string) {
	heavyWindow := math.Max(30, windowSec)
	cyclesHeavy := heavyWindow * fFloor
	for _, m := range all {
		var ok bool
		switch m {
		case "mp", "prony":
			ok = true // parametric: viable for any window length
		case "edmd", "bopdmd", "esprit", "hodmd", "spdmd":
			ok = cyclesHeavy >= 2.0
		case "ssi":
			ok = cyclesHeavy >= 3.0
		case "era":
			// ERA always runs with min 60 s window (cross-correlation stability requirement).
			// Evaluate viability against that effective window, not the raw heavy window.
			ok = math.Max(60, heavyWindow)*fFloor >= 3.0
		default:
			ok = true
		}
		if ok {
			viable = append(viable, m)
		} else {
			skipped = append(skipped, m)
		}
	}
	return
}

// runBandMethods launches one goroutine per method in the provided set, collects
// trackDTOs into *out, and signals completion via wg. Called once per frequency
// band by the "all_bands" dispatcher. When clampWindow is true, matrix methods
// (edmd/ssi/bopdmd) use a minimum 30 s window so they can resolve the band's
// lowest mode; set false for sub-sync where short windows are intentional.
func runBandMethods(
	signal [][]float64, fs float64, cfg edmd.Config,
	methods map[string]bool, clampWindow bool,
	wg *sync.WaitGroup, mu *sync.Mutex, out *[]trackDTO,
	useVMD bool,
) {
	heavyWindowSec := cfg.WindowSec
	heavyStepSec := cfg.StepSec
	if clampWindow {
		if heavyWindowSec < 30 {
			heavyWindowSec = 30
		}
		if heavyStepSec < 5 {
			heavyStepSec = 5
		}
	}

	push := func(ds []trackDTO) {
		if len(ds) == 0 {
			return
		}
		mu.Lock()
		*out = append(*out, ds...)
		mu.Unlock()
	}

	// Pre-filter the full signal once for this band.
	// FiltFiltBP is a linear time-invariant zero-phase filter; applying it to the
	// full signal and slicing per-window is equivalent to per-window filtering but
	// eliminates 7 × nWindows redundant FFT passes. Per-window detrending (local
	// linear-trend removal) is kept inside each method as it must reflect each
	// window's own content.
	filtered := signal
	if cfg.UseButter {
		nyq := fs / 2.0
		fLo := math.Max(cfg.FFloor, 0.01)
		fHi := math.Min(cfg.FMax, nyq*0.95)
		minLen := 3 * (2*cfg.ButterOrd + 1)
		if fLo < fHi && len(signal) > 0 && len(signal[0]) > minLen {
			prefilt := make([][]float64, len(signal))
			for c, ch := range signal {
				prefilt[c] = edmd.FiltFiltBP(ch, fs, fLo, fHi, cfg.ButterOrd)
			}
			filtered = prefilt
		}
	}

	if methods["edmd"] {
		wg.Add(1)
		go func() {
			defer func() {
				if r := recover(); r != nil {
					log.Printf("[all_bands] edmd panic: %v", r)
				}
				wg.Done()
			}()
			ecfg := cfg
			ecfg.WindowSec = heavyWindowSec
			ecfg.StepSec = heavyStepSec
			ecfg.UseButter = false
			w, err := edmd.RunWindowed(filtered, fs, ecfg)
			if err != nil || len(w) == 0 {
				return
			}
			var ds []trackDTO
			for _, tr := range edmd.TrackModes(w, ecfg) {
				ds = append(ds, trackDTO{
					Times: tr.Times, Freqs: tr.Freqs, Zetas: tr.Zetas, Amps: tr.Amps,
					KMSCIs: tr.KMSCIs, Alert: tr.Alert(), Method: "edmd",
					FreqBand: tr.FreqBand, Trend: tr.Trend, MinZeta: tr.MinZeta,
					NumWindows: len(tr.Times),
				})
			}
			push(ds)
		}()
	}

	if methods["mp"] {
		wg.Add(1)
		go func() {
			defer func() {
				if r := recover(); r != nil {
					log.Printf("[all_bands] mp panic: %v", r)
				}
				wg.Done()
			}()
			mpCfg := edmd.DefaultMPConfig()
			mpCfg.WindowSec = cfg.WindowSec
			mpCfg.StepSec = cfg.StepSec
			mpCfg.FMax = cfg.FMax
			mpCfg.FFloor = cfg.FFloor
			mpCfg.ZetaMax = cfg.ZetaMax
			mpCfg.TrackTol = cfg.TrackTol
			mpCfg.MinWindows = cfg.MinWindows
			mpCfg.UseButter = false
			w, err := edmd.RunWindowedMP(filtered, fs, mpCfg)
			if err != nil || len(w) == 0 {
				return
			}
			var ds []trackDTO
			for _, tr := range edmd.TrackModes(w, cfg) {
				ds = append(ds, trackDTO{
					Times: tr.Times, Freqs: tr.Freqs, Zetas: tr.Zetas, Amps: tr.Amps,
					KMSCIs: tr.KMSCIs, Alert: tr.Alert(), Method: "mp",
					FreqBand: tr.FreqBand, Trend: tr.Trend, MinZeta: tr.MinZeta,
					NumWindows: len(tr.Times),
				})
			}
			push(ds)
		}()
	}

	if methods["ssi"] {
		wg.Add(1)
		go func() {
			defer func() {
				if r := recover(); r != nil {
					log.Printf("[all_bands] ssi panic: %v", r)
				}
				wg.Done()
			}()
			ssiCfg := edmd.DefaultSSIConfig()
			ssiCfg.WindowSec = heavyWindowSec
			ssiCfg.StepSec = heavyStepSec
			ssiCfg.FMax = cfg.FMax
			ssiCfg.FFloor = cfg.FFloor
			ssiCfg.ZetaMax = cfg.ZetaMax
			ssiCfg.TrackTol = cfg.TrackTol
			ssiCfg.MinWindows = cfg.MinWindows
			ssiCfg.UseButter = false
			// For inter-area ambient windows ≥120 s, enforce BlockRows≥100 so SSI can
			// capture at least one full oscillation cycle of the 0.30 Hz North-South mode
			// (period = 3.33 s; k=100 at 30 Hz = 3.33 s). Default cap of 40 is insufficient.
			if cfg.FFloor < 0.5 && heavyWindowSec >= 120 {
				ssiCfg.BlockRows = 100
			} else {
				ssiCfg.BlockRows = 0
			}
			w, err := edmd.RunWindowedSSI(filtered, fs, ssiCfg)
			if err != nil || len(w) == 0 {
				return
			}
			ssiTrackCfg := cfg
			ssiTrackCfg.WindowSec = heavyWindowSec
			ssiTrackCfg.StepSec = heavyStepSec
			var ds []trackDTO
			for _, tr := range edmd.TrackModes(w, ssiTrackCfg) {
				ds = append(ds, trackDTO{
					Times: tr.Times, Freqs: tr.Freqs, Zetas: tr.Zetas, Amps: tr.Amps,
					KMSCIs: tr.KMSCIs, Alert: tr.Alert(), Method: "ssi",
					FreqBand: tr.FreqBand, Trend: tr.Trend, MinZeta: tr.MinZeta,
					NumWindows: len(tr.Times),
				})
			}
			push(ds)
		}()
	}

	if methods["prony"] {
		wg.Add(1)
		go func() {
			defer func() {
				if r := recover(); r != nil {
					log.Printf("[all_bands] prony panic: %v", r)
				}
				wg.Done()
			}()
			pronyCfg := edmd.DefaultPronyConfig()
			pronyCfg.WindowSec = cfg.WindowSec
			pronyCfg.StepSec = cfg.StepSec
			pronyCfg.FMax = cfg.FMax
			pronyCfg.FFloor = cfg.FFloor
			pronyCfg.ZetaMax = cfg.ZetaMax
			pronyCfg.TrackTol = cfg.TrackTol
			pronyCfg.MinWindows = cfg.MinWindows
			pronyCfg.UseButter = false
			pronyCfg.UseVMD = useVMD
			w, err := edmd.RunWindowedProny(filtered, fs, pronyCfg)
			if err != nil || len(w) == 0 {
				return
			}
			var ds []trackDTO
			for _, tr := range edmd.TrackModes(w, cfg) {
				ds = append(ds, trackDTO{
					Times: tr.Times, Freqs: tr.Freqs, Zetas: tr.Zetas, Amps: tr.Amps,
					KMSCIs: tr.KMSCIs, Alert: tr.Alert(), Method: "prony",
					FreqBand: tr.FreqBand, Trend: tr.Trend, MinZeta: tr.MinZeta,
					NumWindows: len(tr.Times),
				})
			}
			push(ds)
		}()
	}

	if methods["bopdmd"] {
		wg.Add(1)
		go func() {
			defer func() {
				if r := recover(); r != nil {
					log.Printf("[all_bands] bopdmd panic: %v", r)
				}
				wg.Done()
			}()
			bopCfg := edmd.BOPConfig{
				WindowSec: heavyWindowSec, StepSec: heavyStepSec,
				FMax: cfg.FMax, FFloor: cfg.FFloor, Delays: cfg.Delays,
				PolyDeg: cfg.PolyDeg, Rank: cfg.Rank, ZetaMax: cfg.ZetaMax,
				TrackTol: cfg.TrackTol, MinWindows: cfg.MinWindows,
				UseDetrend: cfg.UseDetrend, UseNorm: cfg.UseNorm,
				UseButter: false, ButterOrd: cfg.ButterOrd,
				ResThr: cfg.ResThr, NBootstrap: 15, SubsampleR: 0.8,
			}
			bopRes, winRes, err := edmd.RunWindowedBOP(filtered, fs, bopCfg)
			if err != nil || len(winRes) == 0 {
				return
			}
			bopByTime := make(map[float64][]edmd.BOPMode, len(bopRes))
			for _, r := range bopRes {
				bopByTime[r.TimeSec] = r.Modes
			}
			bopTrackCfg := cfg
			bopTrackCfg.WindowSec = heavyWindowSec
			bopTrackCfg.StepSec = heavyStepSec
			var ds []trackDTO
			for _, tr := range edmd.TrackModes(winRes, bopTrackCfg) {
				dto := trackDTO{
					Times: tr.Times, Freqs: tr.Freqs, Zetas: tr.Zetas, Amps: tr.Amps,
					KMSCIs: tr.KMSCIs, Alert: tr.Alert(), Method: "bopdmd",
					FreqBand: tr.FreqBand, Trend: tr.Trend, MinZeta: tr.MinZeta,
					NumWindows: len(tr.Times),
				}
				dto = attachBOPCI(dto, tr.Times, tr.Freqs, tr.Zetas, bopByTime)
				ds = append(ds, dto)
			}
			push(ds)
		}()
	}

	if methods["era"] {
		wg.Add(1)
		go func() {
			defer func() {
				if r := recover(); r != nil {
					log.Printf("[all_bands] era panic: %v", r)
				}
				wg.Done()
			}()
			eraCfg := edmd.DefaultERAConfig()
			// ERA requires ≥60 s to stabilise cross-correlations; clamp upward if the
			// band config specifies a shorter heavy window (e.g. local band uses 30 s).
			eraWin := heavyWindowSec
			if eraWin < 60 {
				eraWin = 60
			}
			eraCfg.WindowSec = eraWin
			eraCfg.StepSec = heavyStepSec
			eraCfg.FMax = cfg.FMax
			eraCfg.FFloor = cfg.FFloor
			eraCfg.ZetaMax = cfg.ZetaMax
			eraCfg.TrackTol = cfg.TrackTol
			eraCfg.MinWindows = cfg.MinWindows
			eraCfg.UseButter = false
			w, err := edmd.RunWindowedERA(filtered, fs, eraCfg)
			if err != nil || len(w) == 0 {
				return
			}
			eraTrackCfg := cfg
			eraTrackCfg.WindowSec = eraWin
			eraTrackCfg.StepSec = heavyStepSec
			var ds []trackDTO
			for _, tr := range edmd.TrackModes(w, eraTrackCfg) {
				ds = append(ds, trackDTO{
					Times: tr.Times, Freqs: tr.Freqs, Zetas: tr.Zetas, Amps: tr.Amps,
					KMSCIs: tr.KMSCIs, Alert: tr.Alert(), Method: "era",
					FreqBand: tr.FreqBand, Trend: tr.Trend, MinZeta: tr.MinZeta,
					NumWindows: len(tr.Times),
				})
			}
			push(ds)
		}()
	}

	if methods["esprit"] {
		wg.Add(1)
		go func() {
			defer func() {
				if r := recover(); r != nil {
					log.Printf("[all_bands] esprit panic: %v", r)
				}
				wg.Done()
			}()
			espCfg := edmd.DefaultESPRITConfig()
			espCfg.WindowSec = cfg.WindowSec
			espCfg.StepSec = cfg.StepSec
			espCfg.FMax = cfg.FMax
			espCfg.FFloor = cfg.FFloor
			espCfg.ZetaMax = cfg.ZetaMax
			espCfg.TrackTol = cfg.TrackTol
			espCfg.MinWindows = cfg.MinWindows
			espCfg.UseButter = false
			espCfg.UseVMD = useVMD
			espCfg.UseFB = useVMD // FB averaging only for historical (same gate as VMD)
			w, err := edmd.RunWindowedESPRIT(filtered, fs, espCfg)
			if err != nil || len(w) == 0 {
				return
			}
			var ds []trackDTO
			for _, tr := range edmd.TrackModes(w, cfg) {
				ds = append(ds, trackDTO{
					Times: tr.Times, Freqs: tr.Freqs, Zetas: tr.Zetas, Amps: tr.Amps,
					Alert: tr.Alert(), Method: "esprit",
					FreqBand: tr.FreqBand, Trend: tr.Trend, MinZeta: tr.MinZeta,
					NumWindows: len(tr.Times),
				})
			}
			push(ds)
		}()
	}

	if methods["hodmd"] {
		wg.Add(1)
		go func() {
			defer func() {
				if r := recover(); r != nil {
					log.Printf("[all_bands] hodmd panic: %v", r)
				}
				wg.Done()
			}()
			hodCfg := edmd.DefaultHODMDConfig()
			hodCfg.WindowSec = heavyWindowSec
			hodCfg.StepSec = heavyStepSec
			hodCfg.FMax = cfg.FMax
			hodCfg.FFloor = cfg.FFloor
			hodCfg.ZetaMax = cfg.ZetaMax
			hodCfg.TrackTol = cfg.TrackTol
			hodCfg.MinWindows = cfg.MinWindows
			hodCfg.UseButter = false
			w, err := edmd.RunWindowedHODMD(filtered, fs, hodCfg)
			if err != nil || len(w) == 0 {
				return
			}
			hodTrackCfg := cfg
			hodTrackCfg.WindowSec = heavyWindowSec
			hodTrackCfg.StepSec = heavyStepSec
			var ds []trackDTO
			for _, tr := range edmd.TrackModes(w, hodTrackCfg) {
				ds = append(ds, trackDTO{
					Times: tr.Times, Freqs: tr.Freqs, Zetas: tr.Zetas, Amps: tr.Amps,
					Alert: tr.Alert(), Method: "hodmd",
					FreqBand: tr.FreqBand, Trend: tr.Trend, MinZeta: tr.MinZeta,
					NumWindows: len(tr.Times),
				})
			}
			push(ds)
		}()
	}

	if methods["spdmd"] {
		wg.Add(1)
		go func() {
			defer func() {
				if r := recover(); r != nil {
					log.Printf("[all_bands] spdmd panic: %v", r)
				}
				wg.Done()
			}()
			spCfg := edmd.DefaultSPDMDConfig()
			spCfg.WindowSec = heavyWindowSec
			spCfg.StepSec = heavyStepSec
			spCfg.FMax = cfg.FMax
			spCfg.FFloor = cfg.FFloor
			spCfg.ZetaMax = cfg.ZetaMax
			spCfg.TrackTol = cfg.TrackTol
			spCfg.MinWindows = cfg.MinWindows
			spCfg.UseButter = false
			w, err := edmd.RunWindowedSPDMD(filtered, fs, spCfg)
			if err != nil || len(w) == 0 {
				return
			}
			spTrackCfg := cfg
			spTrackCfg.WindowSec = heavyWindowSec
			spTrackCfg.StepSec = heavyStepSec
			var ds []trackDTO
			for _, tr := range edmd.TrackModes(w, spTrackCfg) {
				ds = append(ds, trackDTO{
					Times: tr.Times, Freqs: tr.Freqs, Zetas: tr.Zetas, Amps: tr.Amps,
					KMSCIs: tr.KMSCIs, Alert: tr.Alert(), Method: "spdmd",
					FreqBand: tr.FreqBand, Trend: tr.Trend, MinZeta: tr.MinZeta,
					NumWindows: len(tr.Times),
				})
			}
			push(ds)
		}()
	}
}

type trackDTO struct {
	Times      []float64 `json:"times"`
	Freqs      []float64 `json:"freqs"`
	Zetas      []float64 `json:"zetas"`
	Amps       []float64 `json:"amps"`
	KMSCIs     []float64 `json:"kmscis"`
	Alert      string    `json:"alert"`
	Method     string    `json:"method"`
	FreqBand   string    `json:"freq_band"`
	Trend      string    `json:"trend"`
	MinZeta    float64   `json:"min_zeta"`
	NumWindows int       `json:"num_windows"`
	FreqCILo   []float64 `json:"freq_ci_lo,omitempty"`
	FreqCIHi   []float64 `json:"freq_ci_hi,omitempty"`
	ZetaCILo   []float64 `json:"zeta_ci_lo,omitempty"`
	ZetaCIHi   []float64 `json:"zeta_ci_hi,omitempty"`
}

// normTrack ensures nil slices serialize as [] rather than null in JSON.
// A null slice for Times/Freqs/Zetas/Amps would cause the frontend filter
// to reject the track from the mode table while the scatter plot still
// renders it (using min_zeta as fallback), creating a visual inconsistency.
func normTrack(d trackDTO) trackDTO {
	if d.Times == nil { d.Times = []float64{} }
	if d.Freqs == nil { d.Freqs = []float64{} }
	if d.Zetas == nil { d.Zetas = []float64{} }
	if d.Amps  == nil { d.Amps  = []float64{} }
	if d.KMSCIs == nil { d.KMSCIs = []float64{} }
	return d
}

func (h *Handlers) Analyze(c *fiber.Ctx) error {
	// Prevent concurrent heavy analyses from piling up. Auto-analyze fires every
	// 15 s; if the previous run is still going (5 SVD goroutines) a second run
	// doubles CPU and can starve the STTP goroutine, causing visible waveform gaps.
	if !h.analysisMu.TryLock() {
		return c.Status(409).JSON(fiber.Map{
			"error":           "analysis already in progress",
			"retry_after_sec": 30,
		})
	}
	defer h.analysisMu.Unlock()

	var req AnalyzeRequest
	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	if len(req.Signal) == 0 || req.Fs <= 0 {
		return c.Status(400).JSON(fiber.Map{"error": "signal and fs are required"})
	}

	method := req.Method
	if method == "" {
		method = "edmd"
	}

	cfg := edmd.DefaultConfig()
	if req.Config != nil {
		rc := req.Config
		if rc.WindowSec > 0 {
			cfg.WindowSec = rc.WindowSec
		}
		if rc.StepSec > 0 {
			cfg.StepSec = rc.StepSec
		}
		if rc.FMax > 0 {
			cfg.FMax = rc.FMax
		}
		if rc.FFloor > 0 {
			cfg.FFloor = rc.FFloor
		}
		if rc.Delays > 0 {
			cfg.Delays = rc.Delays
		}
		if rc.PolyDeg > 0 {
			cfg.PolyDeg = rc.PolyDeg
		}
		if rc.Rank > 0 {
			cfg.Rank = rc.Rank
		}
		if rc.ZetaMax > 0 {
			cfg.ZetaMax = rc.ZetaMax
		}
		if rc.TrackTol > 0 {
			cfg.TrackTol = rc.TrackTol
		}
		if rc.MinWindows > 0 {
			cfg.MinWindows = rc.MinWindows
		}
		if rc.ButterOrd > 0 {
			cfg.ButterOrd = rc.ButterOrd
		}
		if rc.ResThr > 0 {
			cfg.ResThr = rc.ResThr
		}
	}

	// Adaptive decimation: down-sample to ~4× f_max before analysis.
	// Keeps Hankel/SVD matrices small for high-rate recordings (e.g. 50 fps MEDFASEE).
	// The per-method Butterworth bandpass runs on the decimated signal, so no aliasing
	// for content below f_max (which is all that survives the bandpass anyway).
	// Minimum effective rate = 12 Hz so short-window methods (SSI k=40, window=30s)
	// still form valid Hankel matrices (n_eff=360 >> 2k=80).
	{
		targetFs := math.Max(4.0*cfg.FMax, 12.0)
		if req.Fs > targetFs+0.5 {
			step := int(math.Round(req.Fs / targetFs))
			if step >= 2 {
				dec := make([][]float64, len(req.Signal))
				for c, ch := range req.Signal {
					dLen := (len(ch) + step - 1) / step
					d := make([]float64, dLen)
					for i := range d {
						s, e := i*step, i*step+step
						if e > len(ch) {
							e = len(ch)
						}
						sum := 0.0
						for _, v := range ch[s:e] {
							sum += v
						}
						d[i] = sum / float64(e-s)
					}
					dec[c] = d
				}
				req.Signal = dec
				req.Fs = math.Round(req.Fs / float64(step))
				log.Printf("[analyze] decimated %d→%d Hz (step=%d, f_max=%.1f)", int(math.Round(req.Fs*float64(step))), int(req.Fs), step, cfg.FMax)
			}
		}
	}

	// Welch PSD + FDD: spectral ground truth and ambient modal identification (all bands).
	welchPeaks := edmd.ComputeWelchPeaks(req.Signal, req.Fs, cfg.FFloor, cfg.FMax)
	welchPSD := edmd.ComputeWelchPSD(req.Signal, req.Fs, cfg.FFloor, cfg.FMax)
	fddModes := edmd.ComputeFDD(req.Signal, req.Fs, cfg.FFloor, cfg.FMax)

	// Pairwise cross-spectral coherence: MSC(f) = |S_xy|²/(S_xx·S_yy).
	// MSC ≥ 0.7 at a mode frequency indicates spatial coherence across sites.
	coherence := edmd.ComputePairwiseCoherence(req.Signal, req.SiteIDs, req.Fs, cfg.FFloor, cfg.FMax)

	// Mode shape: phasor extraction at Welch peak frequencies for all channels.
	var modeShapes []edmd.ModeShape
	if len(welchPeaks) > 0 {
		freqs := make([]float64, len(welchPeaks))
		for i, p := range welchPeaks {
			freqs[i] = p.FreqHz
		}
		modeShapes = edmd.ExtractModeShapes(req.Signal, req.SiteIDs, req.Fs, freqs)
	}

	var dtos []trackDTO
	var windows []edmd.WindowResult
	var edmdTracks []*edmd.Track

	if method == "all_bands" {
		// All Bands (Option B): three non-overlapping frequency bands, each with the
		// appropriate method set and window length. Runs in parallel; shares a single
		// WaitGroup so the 90 s timeout covers the entire dispatch.
		//
		// Method selection follows the IEEE Task Force on Electromechanical Modes (2012):
		//   Live ambient streaming → EDMD + SSI-COV + BOP-DMD only (stochastic methods).
		//   Historical event re-analysis → all 5 methods; sub-sync also uses MP+Prony
		//     which excel at short-window deterministic ringdown identification.
		//   Sub-sync band (3–30 Hz) is inherently event-driven (SSCI, torsional
		//     transients) — skipped entirely for ambient streaming.
		isHistorical := req.EventID != nil || len(req.Methods) > 0
		// ERA+NExT and ESPRIT are added to ambient: ERA excels for short noisy windows
		// (ORNL/FNET practice); ESPRIT resolves closely-spaced inter-area modes.
		// HODMD excluded from ambient: the large Hankel matrix (600×1649) per window
		// exceeds the 90 s live budget when multiple PMUs are active. It runs only
		// in historical mode where the 180 s budget and longer windows amortise the cost.
		ambientMethods := map[string]bool{"edmd": true, "ssi": true, "bopdmd": true, "era": true, "esprit": true, "spdmd": true}
		eventMethods   := map[string]bool{"edmd": true, "mp": true, "ssi": true, "prony": true, "bopdmd": true, "era": true, "esprit": true, "hodmd": true, "spdmd": true}
		ssMethods      := map[string]bool{"mp": true, "prony": true, "esprit": true}

		iaCfg := edmd.DefaultConfig()
		iaCfg.FFloor = 0.10; iaCfg.FMax = 0.70
		iaCfg.ZetaMax = cfg.ZetaMax; iaCfg.TrackTol = cfg.TrackTol; iaCfg.MinWindows = cfg.MinWindows
		if isHistorical {
			// 5-min ambient windows align with the PNNL/BPA standard for inter-area
			// modal analysis (SSI/EDMD/ERA need ≥5 oscillation cycles of the slowest
			// mode; at 0.10 Hz that requires ≥50 s minimum, 300 s optimal).
			iaCfg.WindowSec = 300; iaCfg.StepSec = 60
		} else {
			iaCfg.WindowSec = 60; iaCfg.StepSec = 10 // live: constrained by 5-min buffer
		}

		lcCfg := edmd.DefaultConfig()
		lcCfg.FFloor = 0.70; lcCfg.FMax = 3.0
		lcCfg.ZetaMax = cfg.ZetaMax; lcCfg.TrackTol = cfg.TrackTol; lcCfg.MinWindows = cfg.MinWindows
		if isHistorical {
			lcCfg.WindowSec = 120; lcCfg.StepSec = 30
		} else {
			lcCfg.WindowSec = 30; lcCfg.StepSec = 5
		}

		ssCfg := edmd.DefaultConfig()
		ssCfg.FFloor = 3.0; ssCfg.FMax = 30.0; ssCfg.WindowSec = 4; ssCfg.StepSec = 1
		ssCfg.ZetaMax = cfg.ZetaMax; ssCfg.TrackTol = cfg.TrackTol; ssCfg.MinWindows = cfg.MinWindows

		var bandMu sync.Mutex
		var allDtos []trackDTO
		var bandWG sync.WaitGroup

		bandMethods := ambientMethods
		if isHistorical {
			bandMethods = eventMethods
		}
		runBandMethods(req.Signal, req.Fs, iaCfg, bandMethods, true, &bandWG, &bandMu, &allDtos, isHistorical)
		runBandMethods(req.Signal, req.Fs, lcCfg, bandMethods, true, &bandWG, &bandMu, &allDtos, isHistorical)
		if isHistorical {
			runBandMethods(req.Signal, req.Fs, ssCfg, ssMethods, false, &bandWG, &bandMu, &allDtos, true)
		}

		// Historical analyses use 5-min windows → allow more time to complete.
		budget := 90 * time.Second
		if isHistorical {
			budget = 180 * time.Second
		}
		waitDone := make(chan struct{})
		go func() { bandWG.Wait(); close(waitDone) }()
		select {
		case <-waitDone:
		case <-time.After(budget):
			log.Printf("[all_bands] analysis budget (%v) exceeded — returning partial results", budget)
		}

		bandMu.Lock()
		if allDtos == nil {
			allDtos = []trackDTO{}
		}
		// Convert FDD modes to single-window trackDTOs so they appear in ZetaTrend
		// and StabilityDiagram alongside the parametric methods.
		// midTime is the centre of the analysis window in seconds.
		midTime := float64(len(req.Signal[0])) / (2.0 * req.Fs)
		for _, fm := range fddModes {
			// Include all FDD modes regardless of EFDD reliability.
			// EFDD damping (Zeta=-1) is unreliable for narrow spectral peaks in real PMU data;
			// frequency and mode shape are still valid. Use Zeta=0 as sentinel when unreliable
			// so the mode appears in charts without triggering false LOW_DAMP alerts.
			zeta := fm.Zeta
			if zeta <= 0 {
				zeta = 0 // EFDD unreliable — show mode at ζ=0 (frequency-only detection)
			}
			band := "inter_area"
			if fm.FreqHz >= 0.70 {
				band = "local"
			}
			alert := "HEALTHY"
			if zeta > 0 && zeta < 0.05 {
				alert = "LOW_DAMP"
			}
			allDtos = append(allDtos, trackDTO{
				Times: []float64{midTime}, Freqs: []float64{fm.FreqHz},
				Zetas: []float64{zeta}, Amps: []float64{fm.SingularValue},
				KMSCIs: []float64{0}, Alert: alert, Method: "fdd",
				FreqBand: band, MinZeta: zeta, NumWindows: 1,
			})
		}
		finalDtos := make([]trackDTO, len(allDtos))
		copy(finalDtos, allDtos)
		bandMu.Unlock()

		resp := AnalyzeResponse{
			Windows: []edmd.WindowResult{}, Tracks: finalDtos,
			WelchPeaks: welchPeaks, WelchPSD: welchPSD, ModeShapes: modeShapes,
			Coherence: coherence, FDDModes: fddModes,
		}
		confirmed := confirmationGates(finalDtos, welchPeaks)
		snap := snapshotDTO{Tracks: finalDtos, WelchPeaks: welchPeaks, WelchPSD: welchPSD,
			ModeShapes: modeShapes, Coherence: coherence, FDDModes: fddModes}
		snapBytes, _ := json.Marshal(snap)

		if req.EventID != nil && len(confirmed) > 0 {
			var rows []store.ModeTrack
			for _, dto := range confirmed {
				for i := range dto.Times {
					rows = append(rows, store.ModeTrack{
						EventID: *req.EventID, TimeSec: dto.Times[i],
						FreqHz: dto.Freqs[i], Zeta: dto.Zetas[i],
						Amplitude: dto.Amps[i], Alert: dto.Alert,
					})
				}
			}
			if err := h.store.ReplaceModeTracks(c.Context(), *req.EventID, rows); err != nil {
				log.Printf("[all_bands] re-analyze: failed to persist tracks for event %d: %v", *req.EventID, err)
			}
			if err := h.store.SaveAnalysisSnapshot(c.Context(), *req.EventID, snapBytes); err != nil {
				log.Printf("[all_bands] re-analyze: failed to save snapshot for event %d: %v", *req.EventID, err)
			}
		} else if req.AnalysisStartTs != nil {
			decisions := h.modeSM.process(confirmed, time.Now())
			bgCtx := context.Background()
			for _, d := range decisions {
				if eid := h.actOnDecision(bgCtx, d, snapBytes, req); eid != nil && resp.SavedEventID == nil {
					resp.SavedEventID = eid
				}
			}
		}

		return c.JSON(resp)
	}

	if method == "all" {
		var (
			mu      sync.Mutex
			allDtos []trackDTO
			allWin  []edmd.WindowResult
		)

		// EDMD, SSI-COV, and BOP-DMD require a minimum window to form valid
		// Hankel / covariance matrices and to resolve at least 5 cycles of the
		// lowest mode in the band. When the band config sends a short window
		// (e.g. full=10 s, sub-sync=4 s), these methods silently return empty
		// tracks. Clamp to 30 s so all methods can contribute cross-validated
		// results across all bands.
		// MP and Prony are short-record methods — they keep the original window.
		heavyWindowSec := cfg.WindowSec
		if heavyWindowSec < 30 {
			heavyWindowSec = 30
		}
		heavyStepSec := cfg.StepSec
		if heavyStepSec < 5 {
			heavyStepSec = 5
		}

		// shouldRun returns true when req.Methods is empty (run all) or contains m.
		userFilter := func(m string) bool {
			if len(req.Methods) == 0 {
				return true
			}
			for _, allowed := range req.Methods {
				if allowed == m {
					return true
				}
			}
			return false
		}

		// Prony and Matrix Pencil assume a deterministic sum-of-damped-sinusoids model
		// (IEEE Task Force 2012: "ringdown methods"). Applied to ambient stochastic PMU
		// data they produce spurious poles with slightly negative damping.
		// Restrict them to historical event re-analysis where ringdown data may be present;
		// for live ambient streaming, only ambient-appropriate methods are used.
		// Exception: if the caller explicitly passes req.Methods, honour their choice.
		isHistorical := req.EventID != nil
		methodList := []string{"edmd", "mp", "ssi", "prony", "bopdmd", "era", "esprit"}
		if !isHistorical && len(req.Methods) == 0 {
			methodList = []string{"edmd", "ssi", "bopdmd", "era", "esprit"}
		}
		viable, skippedMethods := selectViableMethods(methodList, cfg.FFloor, cfg.WindowSec)
		if len(skippedMethods) > 0 {
			log.Printf("[analyze] band f_floor=%.2f Hz window=%.0f s → skipping %v (heavyWindow×f_floor<threshold), running %v",
				cfg.FFloor, cfg.WindowSec, skippedMethods, viable)
		}
		viableSet := make(map[string]bool, len(viable))
		for _, m := range viable {
			viableSet[m] = true
		}
		shouldRun := func(m string) bool {
			return viableSet[m] && userFilter(m)
		}

		// Count how many methods will actually run so wg is sized correctly.
		runCount := 0
		for _, m := range methodList {
			if shouldRun(m) {
				runCount++
			}
		}
		if runCount == 0 {
			runCount = 1 // safety: wg.Add(0) would panic; fallback log below covers it
			log.Printf("[analyze] all methods filtered — f_floor=%.2f window=%.0f; returning empty tracks", cfg.FFloor, cfg.WindowSec)
		}

		var wg sync.WaitGroup
		wg.Add(runCount)

		if shouldRun("edmd") {
		go func() {
			defer func() {
				if r := recover(); r != nil {
					log.Printf("[analyze] all/edmd panic: %v", r)
				}
				wg.Done()
			}()
			edmdCfg := cfg
			edmdCfg.WindowSec = heavyWindowSec
			edmdCfg.StepSec = heavyStepSec
			w, err := edmd.RunWindowed(req.Signal, req.Fs, edmdCfg)
			if err != nil {
				log.Printf("[analyze] all/edmd error: %v", err)
				return
			}
			if w == nil {
				w = []edmd.WindowResult{}
			}
			trks := edmd.TrackModes(w, edmdCfg)
			var ds []trackDTO
			for _, tr := range trks {
				ds = append(ds, trackDTO{
					Times: tr.Times, Freqs: tr.Freqs, Zetas: tr.Zetas, Amps: tr.Amps,
					KMSCIs: tr.KMSCIs, Alert: tr.Alert(), Method: "edmd",
					FreqBand: tr.FreqBand, Trend: tr.Trend, MinZeta: tr.MinZeta,
					NumWindows: len(tr.Times),
				})
			}
			mu.Lock()
			allDtos = append(allDtos, ds...)
			allWin = w
			mu.Unlock()
		}()
		} // end shouldRun("edmd")

		if shouldRun("mp") {
		go func() {
			defer func() {
				if r := recover(); r != nil {
					log.Printf("[analyze] all/mp panic: %v", r)
				}
				wg.Done()
			}()
			mpCfg := edmd.DefaultMPConfig()
			mpCfg.WindowSec = cfg.WindowSec
			mpCfg.StepSec = cfg.StepSec
			mpCfg.FMax = cfg.FMax
			mpCfg.FFloor = cfg.FFloor
			mpCfg.ZetaMax = cfg.ZetaMax
			mpCfg.TrackTol = cfg.TrackTol
			mpCfg.MinWindows = cfg.MinWindows
			w, err := edmd.RunWindowedMP(req.Signal, req.Fs, mpCfg)
			if err != nil || len(w) == 0 {
				if err != nil {
					log.Printf("[analyze] all/mp error: %v", err)
				}
				return
			}
			mpCIs := edmd.RunWindowedMPCI(req.Signal, req.Fs, mpCfg, 15, 0.8)
			mpCIByTime := make(map[float64]edmd.MethodWindowCI, len(mpCIs))
			for _, ci := range mpCIs {
				mpCIByTime[ci.TimeSec] = ci
			}
			var ds []trackDTO
			for _, tr := range edmd.TrackModes(w, cfg) {
				dto := trackDTO{
					Times: tr.Times, Freqs: tr.Freqs, Zetas: tr.Zetas, Amps: tr.Amps,
					KMSCIs: tr.KMSCIs, Alert: tr.Alert(), Method: "mp",
					FreqBand: tr.FreqBand, Trend: tr.Trend, MinZeta: tr.MinZeta,
					NumWindows: len(tr.Times),
				}
				dto = attachMethodCI(dto, tr.Times, tr.Freqs, tr.Zetas, mpCIByTime)
				ds = append(ds, dto)
			}
			mu.Lock()
			allDtos = append(allDtos, ds...)
			if allWin == nil {
				allWin = w
			}
			mu.Unlock()
		}()
		} // end shouldRun("mp")

		if shouldRun("ssi") {
		go func() {
			defer func() {
				if r := recover(); r != nil {
					log.Printf("[analyze] all/ssi panic: %v", r)
				}
				wg.Done()
			}()
			ssiCfg := edmd.DefaultSSIConfig()
			ssiCfg.WindowSec = heavyWindowSec
			ssiCfg.StepSec = heavyStepSec
			ssiCfg.FMax = cfg.FMax
			ssiCfg.FFloor = cfg.FFloor
			ssiCfg.ZetaMax = cfg.ZetaMax
			ssiCfg.TrackTol = cfg.TrackTol
			ssiCfg.MinWindows = cfg.MinWindows
			ssiCfg.BlockRows = 0 // auto-adapt k to window: min(nWin/20, 40)
			w, err := edmd.RunWindowedSSI(req.Signal, req.Fs, ssiCfg)
			if err != nil || len(w) == 0 {
				if err != nil {
					log.Printf("[analyze] all/ssi error: %v", err)
				}
				return
			}
			ssiTrackCfg := cfg
			ssiTrackCfg.WindowSec = heavyWindowSec
			ssiTrackCfg.StepSec = heavyStepSec
			var ds []trackDTO
			for _, tr := range edmd.TrackModes(w, ssiTrackCfg) {
				ds = append(ds, trackDTO{
					Times: tr.Times, Freqs: tr.Freqs, Zetas: tr.Zetas, Amps: tr.Amps,
					KMSCIs: tr.KMSCIs, Alert: tr.Alert(), Method: "ssi",
					FreqBand: tr.FreqBand, Trend: tr.Trend, MinZeta: tr.MinZeta,
					NumWindows: len(tr.Times),
				})
			}
			mu.Lock()
			allDtos = append(allDtos, ds...)
			if allWin == nil {
				allWin = w
			}
			mu.Unlock()
		}()
		} // end shouldRun("ssi")

		if shouldRun("prony") {
		go func() {
			defer func() {
				if r := recover(); r != nil {
					log.Printf("[analyze] all/prony panic: %v", r)
				}
				wg.Done()
			}()
			pronyCfg := edmd.DefaultPronyConfig()
			pronyCfg.WindowSec = cfg.WindowSec
			pronyCfg.StepSec = cfg.StepSec
			pronyCfg.FMax = cfg.FMax
			pronyCfg.FFloor = cfg.FFloor
			pronyCfg.ZetaMax = cfg.ZetaMax
			pronyCfg.TrackTol = cfg.TrackTol
			pronyCfg.MinWindows = cfg.MinWindows
			w, err := edmd.RunWindowedProny(req.Signal, req.Fs, pronyCfg)
			if err != nil || len(w) == 0 {
				if err != nil {
					log.Printf("[analyze] all/prony error: %v", err)
				}
				return
			}
			pronyCIs := edmd.RunWindowedPronyCI(req.Signal, req.Fs, pronyCfg, 15, 0.8)
			pronyCIByTime := make(map[float64]edmd.MethodWindowCI, len(pronyCIs))
			for _, ci := range pronyCIs {
				pronyCIByTime[ci.TimeSec] = ci
			}
			var ds []trackDTO
			for _, tr := range edmd.TrackModes(w, cfg) {
				dto := trackDTO{
					Times: tr.Times, Freqs: tr.Freqs, Zetas: tr.Zetas, Amps: tr.Amps,
					KMSCIs: tr.KMSCIs, Alert: tr.Alert(), Method: "prony",
					FreqBand: tr.FreqBand, Trend: tr.Trend, MinZeta: tr.MinZeta,
					NumWindows: len(tr.Times),
				}
				dto = attachMethodCI(dto, tr.Times, tr.Freqs, tr.Zetas, pronyCIByTime)
				ds = append(ds, dto)
			}
			mu.Lock()
			allDtos = append(allDtos, ds...)
			if allWin == nil {
				allWin = w
			}
			mu.Unlock()
		}()
		} // end shouldRun("prony")

		if shouldRun("bopdmd") {
		go func() {
			defer func() {
				if r := recover(); r != nil {
					log.Printf("[analyze] all/bopdmd panic: %v", r)
				}
				wg.Done()
			}()
			bopCfg := edmd.BOPConfig{
				WindowSec: heavyWindowSec, StepSec: heavyStepSec,
				FMax: cfg.FMax, FFloor: cfg.FFloor, Delays: cfg.Delays,
				PolyDeg: cfg.PolyDeg, Rank: cfg.Rank, ZetaMax: cfg.ZetaMax,
				TrackTol: cfg.TrackTol, MinWindows: cfg.MinWindows,
				UseDetrend: cfg.UseDetrend, UseNorm: cfg.UseNorm,
				UseButter: cfg.UseButter, ButterOrd: cfg.ButterOrd,
				ResThr: cfg.ResThr, NBootstrap: 15, SubsampleR: 0.8,
			}
			bopRes, winRes, err := edmd.RunWindowedBOP(req.Signal, req.Fs, bopCfg)
			if err != nil || len(winRes) == 0 {
				if err != nil {
					log.Printf("[analyze] all/bopdmd error: %v", err)
				}
				return
			}
			bopByTime := make(map[float64][]edmd.BOPMode, len(bopRes))
			for _, r := range bopRes {
				bopByTime[r.TimeSec] = r.Modes
			}
			bopTrackCfg := cfg
			bopTrackCfg.WindowSec = heavyWindowSec
			bopTrackCfg.StepSec = heavyStepSec
			var ds []trackDTO
			for _, tr := range edmd.TrackModes(winRes, bopTrackCfg) {
				dto := trackDTO{
					Times: tr.Times, Freqs: tr.Freqs, Zetas: tr.Zetas, Amps: tr.Amps,
					KMSCIs: tr.KMSCIs, Alert: tr.Alert(), Method: "bopdmd",
					FreqBand: tr.FreqBand, Trend: tr.Trend, MinZeta: tr.MinZeta,
					NumWindows: len(tr.Times),
				}
				dto = attachBOPCI(dto, tr.Times, tr.Freqs, tr.Zetas, bopByTime)
				ds = append(ds, dto)
			}
			mu.Lock()
			allDtos = append(allDtos, ds...)
			if allWin == nil {
				allWin = winRes
			}
			mu.Unlock()
		}()
		} // end shouldRun("bopdmd")

		if shouldRun("era") {
		go func() {
			defer func() {
				if r := recover(); r != nil {
					log.Printf("[analyze] all/era panic: %v", r)
				}
				wg.Done()
			}()
			eraCfg := edmd.DefaultERAConfig()
			// ERA cross-correlations need ≥60 s to stabilise; clamp upward.
			eraWin := heavyWindowSec
			if eraWin < 60 {
				eraWin = 60
			}
			eraCfg.WindowSec = eraWin
			eraCfg.StepSec = heavyStepSec
			eraCfg.FMax = cfg.FMax
			eraCfg.FFloor = cfg.FFloor
			eraCfg.ZetaMax = cfg.ZetaMax
			eraCfg.TrackTol = cfg.TrackTol
			eraCfg.MinWindows = cfg.MinWindows
			w, err := edmd.RunWindowedERA(req.Signal, req.Fs, eraCfg)
			if err != nil {
				log.Printf("[analyze] all/era error: %v", err)
				return
			}
			if len(w) == 0 {
				return
			}
			eraTrackCfg := cfg
			eraTrackCfg.WindowSec = eraWin
			eraTrackCfg.StepSec = heavyStepSec
			var ds []trackDTO
			for _, tr := range edmd.TrackModes(w, eraTrackCfg) {
				ds = append(ds, trackDTO{
					Times: tr.Times, Freqs: tr.Freqs, Zetas: tr.Zetas, Amps: tr.Amps,
					KMSCIs: tr.KMSCIs, Alert: tr.Alert(), Method: "era",
					FreqBand: tr.FreqBand, Trend: tr.Trend, MinZeta: tr.MinZeta,
					NumWindows: len(tr.Times),
				})
			}
			mu.Lock()
			allDtos = append(allDtos, ds...)
			if allWin == nil {
				allWin = w
			}
			mu.Unlock()
		}()
		} // end shouldRun("era")

		if shouldRun("esprit") {
		go func() {
			defer func() {
				if r := recover(); r != nil {
					log.Printf("[analyze] all/esprit panic: %v", r)
				}
				wg.Done()
			}()
			espCfg := edmd.DefaultESPRITConfig()
			espCfg.WindowSec = cfg.WindowSec
			espCfg.StepSec = cfg.StepSec
			espCfg.FMax = cfg.FMax
			espCfg.FFloor = cfg.FFloor
			espCfg.ZetaMax = cfg.ZetaMax
			espCfg.TrackTol = cfg.TrackTol
			espCfg.MinWindows = cfg.MinWindows
			w, err := edmd.RunWindowedESPRIT(req.Signal, req.Fs, espCfg)
			if err != nil {
				log.Printf("[analyze] all/esprit error: %v", err)
				return
			}
			if len(w) == 0 {
				return
			}
			var ds []trackDTO
			for _, tr := range edmd.TrackModes(w, cfg) {
				ds = append(ds, trackDTO{
					Times: tr.Times, Freqs: tr.Freqs, Zetas: tr.Zetas, Amps: tr.Amps,
					KMSCIs: tr.KMSCIs, Alert: tr.Alert(), Method: "esprit",
					FreqBand: tr.FreqBand, Trend: tr.Trend, MinZeta: tr.MinZeta,
					NumWindows: len(tr.Times),
				})
			}
			mu.Lock()
			allDtos = append(allDtos, ds...)
			if allWin == nil {
				allWin = w
			}
			mu.Unlock()
		}()
		} // end shouldRun("esprit")

		// Wait for all methods with a hard budget so a runaway method (e.g. BOPDMD
		// on a slow host) never blocks the HTTP goroutine — and by extension the
		// Fiber worker pool — indefinitely. Goroutines that are still running after
		// the timeout continue to completion in the background and call wg.Done();
		// we simply return whatever results completed in time.
		waitDone := make(chan struct{})
		go func() { wg.Wait(); close(waitDone) }()
		select {
		case <-waitDone:
		case <-time.After(90 * time.Second):
			log.Printf("[analyze] analysis budget (90 s) exceeded — returning partial results")
		}

		mu.Lock()
		if allDtos == nil {
			allDtos = []trackDTO{}
		}
		if allWin == nil {
			allWin = []edmd.WindowResult{}
		}
		// Snapshot under lock so we don't race with goroutines still appending.
		finalDtos := make([]trackDTO, len(allDtos))
		copy(finalDtos, allDtos)
		finalWin := make([]edmd.WindowResult, len(allWin))
		copy(finalWin, allWin)
		mu.Unlock()
		allDtos = finalDtos
		allWin = finalWin

		resp := AnalyzeResponse{Windows: allWin, Tracks: allDtos, WelchPeaks: welchPeaks, WelchPSD: welchPSD, ModeShapes: modeShapes, Coherence: coherence, SkippedMethods: skippedMethods}

		// Snapshot captures ALL tracks so the operator sees the complete
		// multi-method picture when re-opening the event.
		confirmed := confirmationGates(allDtos, welchPeaks)
		for i, t := range allDtos { allDtos[i] = normTrack(t) }
		snap := snapshotDTO{Tracks: allDtos, WelchPeaks: welchPeaks, WelchPSD: welchPSD, ModeShapes: modeShapes, Coherence: coherence}
		snapBytes, _ := json.Marshal(snap)

		if req.EventID != nil && len(confirmed) > 0 {
			// Historical re-analysis: replace tracks + snapshot for existing event.
			var rows []store.ModeTrack
			for _, dto := range confirmed {
				for i := range dto.Times {
					rows = append(rows, store.ModeTrack{
						EventID: *req.EventID, TimeSec: dto.Times[i],
						FreqHz: dto.Freqs[i], Zeta: dto.Zetas[i],
						Amplitude: dto.Amps[i], Alert: dto.Alert,
					})
				}
			}
			if err := h.store.ReplaceModeTracks(c.Context(), *req.EventID, rows); err != nil {
				log.Printf("[edmd] re-analyze: failed to persist tracks for event %d: %v", *req.EventID, err)
			}
			if err := h.store.SaveAnalysisSnapshot(c.Context(), *req.EventID, snapBytes); err != nil {
				log.Printf("[edmd] re-analyze: failed to save snapshot for event %d: %v", *req.EventID, err)
			}
		} else if req.AnalysisStartTs != nil {
			// Live mode: route all decisions through the state machine.
			// The SM de-duplicates persistent modes, fires ONSET/CHANGE/HEARTBEAT/
			// CLEAR events, and suppresses DB writes when nothing meaningful changed.
			decisions := h.modeSM.process(confirmed, time.Now())
			bgCtx := context.Background()
			for _, d := range decisions {
				if eid := h.actOnDecision(bgCtx, d, snapBytes, req); eid != nil && resp.SavedEventID == nil {
					resp.SavedEventID = eid
				}
			}
		}

		return c.JSON(resp)
	}

	if method == "edmd" {
		w, err := edmd.RunWindowed(req.Signal, req.Fs, cfg)
		if err != nil {
			return c.Status(500).JSON(fiber.Map{"error": err.Error()})
		}
		if w == nil {
			w = []edmd.WindowResult{}
		}
		windows = w
		edmdTracks = edmd.TrackModes(w, cfg)
		for _, tr := range edmdTracks {
			dtos = append(dtos, trackDTO{
				Times: tr.Times, Freqs: tr.Freqs, Zetas: tr.Zetas, Amps: tr.Amps,
				KMSCIs: tr.KMSCIs, Alert: tr.Alert(), Method: "edmd",
				FreqBand: tr.FreqBand, Trend: tr.Trend, MinZeta: tr.MinZeta,
				NumWindows: len(tr.Times),
			})
		}
	}

	if method == "mp" {
		mpCfg := edmd.DefaultMPConfig()
		mpCfg.WindowSec = cfg.WindowSec
		mpCfg.StepSec = cfg.StepSec
		mpCfg.FMax = cfg.FMax
		mpCfg.FFloor = cfg.FFloor
		mpCfg.ZetaMax = cfg.ZetaMax
		mpCfg.TrackTol = cfg.TrackTol
		mpCfg.MinWindows = cfg.MinWindows
		mpWindows, err := edmd.RunWindowedMP(req.Signal, req.Fs, mpCfg)
		if err != nil {
			log.Printf("[analyze] mp error: %v", err)
		} else if len(mpWindows) > 0 {
			if windows == nil {
				windows = mpWindows
			}
			mpTracks := edmd.TrackModes(mpWindows, cfg)
			for _, tr := range mpTracks {
				dtos = append(dtos, trackDTO{
					Times: tr.Times, Freqs: tr.Freqs, Zetas: tr.Zetas, Amps: tr.Amps,
					KMSCIs: tr.KMSCIs, Alert: tr.Alert(), Method: "mp",
					FreqBand: tr.FreqBand, Trend: tr.Trend, MinZeta: tr.MinZeta,
					NumWindows: len(tr.Times),
				})
			}
		}
	}

	if method == "ssi" {
		ssiCfg := edmd.DefaultSSIConfig()
		ssiCfg.WindowSec = cfg.WindowSec
		ssiCfg.StepSec = cfg.StepSec
		ssiCfg.FMax = cfg.FMax
		ssiCfg.FFloor = cfg.FFloor
		ssiCfg.ZetaMax = cfg.ZetaMax
		ssiCfg.TrackTol = cfg.TrackTol
		ssiCfg.MinWindows = cfg.MinWindows
		ssiWindows, err := edmd.RunWindowedSSI(req.Signal, req.Fs, ssiCfg)
		if err != nil {
			log.Printf("[analyze] ssi error: %v", err)
		} else if len(ssiWindows) > 0 {
			if windows == nil {
				windows = ssiWindows
			}
			ssiTracks := edmd.TrackModes(ssiWindows, cfg)
			for _, tr := range ssiTracks {
				dtos = append(dtos, trackDTO{
					Times: tr.Times, Freqs: tr.Freqs, Zetas: tr.Zetas, Amps: tr.Amps,
					KMSCIs: tr.KMSCIs, Alert: tr.Alert(), Method: "ssi",
					FreqBand: tr.FreqBand, Trend: tr.Trend, MinZeta: tr.MinZeta,
					NumWindows: len(tr.Times),
				})
			}
		}
	}

	if method == "prony" {
		pronyCfg := edmd.DefaultPronyConfig()
		pronyCfg.WindowSec = cfg.WindowSec
		pronyCfg.StepSec = cfg.StepSec
		pronyCfg.FMax = cfg.FMax
		pronyCfg.FFloor = cfg.FFloor
		pronyCfg.ZetaMax = cfg.ZetaMax
		pronyCfg.TrackTol = cfg.TrackTol
		pronyCfg.MinWindows = cfg.MinWindows
		pronyWindows, err := edmd.RunWindowedProny(req.Signal, req.Fs, pronyCfg)
		if err != nil {
			log.Printf("[analyze] prony error: %v", err)
		} else if len(pronyWindows) > 0 {
			if windows == nil {
				windows = pronyWindows
			}
			pronyTracks := edmd.TrackModes(pronyWindows, cfg)
			for _, tr := range pronyTracks {
				dtos = append(dtos, trackDTO{
					Times: tr.Times, Freqs: tr.Freqs, Zetas: tr.Zetas, Amps: tr.Amps,
					KMSCIs: tr.KMSCIs, Alert: tr.Alert(), Method: "prony",
					FreqBand: tr.FreqBand, Trend: tr.Trend, MinZeta: tr.MinZeta,
					NumWindows: len(tr.Times),
				})
			}
		}
	}

	if method == "bopdmd" {
		bopCfg := edmd.BOPConfig{
			WindowSec: cfg.WindowSec, StepSec: cfg.StepSec,
			FMax: cfg.FMax, FFloor: cfg.FFloor, Delays: cfg.Delays,
			PolyDeg: cfg.PolyDeg, Rank: cfg.Rank, ZetaMax: cfg.ZetaMax,
			TrackTol: cfg.TrackTol, MinWindows: cfg.MinWindows,
			UseDetrend: cfg.UseDetrend, UseNorm: cfg.UseNorm,
			UseButter: cfg.UseButter, ButterOrd: cfg.ButterOrd,
			ResThr: cfg.ResThr, NBootstrap: 50, SubsampleR: 0.8,
		}
		bopRes, winRes, err := edmd.RunWindowedBOP(req.Signal, req.Fs, bopCfg)
		if err != nil {
			log.Printf("[analyze] bopdmd error: %v", err)
		} else if len(winRes) > 0 {
			if windows == nil {
				windows = winRes
			}
			bopByTime := make(map[float64][]edmd.BOPMode, len(bopRes))
			for _, r := range bopRes {
				bopByTime[r.TimeSec] = r.Modes
			}
			for _, tr := range edmd.TrackModes(winRes, cfg) {
				dto := trackDTO{
					Times: tr.Times, Freqs: tr.Freqs, Zetas: tr.Zetas, Amps: tr.Amps,
					KMSCIs: tr.KMSCIs, Alert: tr.Alert(), Method: "bopdmd",
					FreqBand: tr.FreqBand, Trend: tr.Trend, MinZeta: tr.MinZeta,
					NumWindows: len(tr.Times),
				}
				dto = attachBOPCI(dto, tr.Times, tr.Freqs, tr.Zetas, bopByTime)
				dtos = append(dtos, dto)
			}
		}
	}

	if method == "era" {
		eraCfg := edmd.DefaultERAConfig()
		eraWin := cfg.WindowSec
		if eraWin < 60 {
			eraWin = 60
		}
		eraCfg.WindowSec = eraWin
		eraCfg.StepSec = cfg.StepSec
		eraCfg.FMax = cfg.FMax
		eraCfg.FFloor = cfg.FFloor
		eraCfg.ZetaMax = cfg.ZetaMax
		eraCfg.TrackTol = cfg.TrackTol
		eraCfg.MinWindows = cfg.MinWindows
		eraWindows, err := edmd.RunWindowedERA(req.Signal, req.Fs, eraCfg)
		if err != nil {
			log.Printf("[analyze] era error: %v", err)
		} else if len(eraWindows) > 0 {
			if windows == nil {
				windows = eraWindows
			}
			eraCfgTrack := cfg
			eraCfgTrack.WindowSec = eraWin
			for _, tr := range edmd.TrackModes(eraWindows, eraCfgTrack) {
				dtos = append(dtos, trackDTO{
					Times: tr.Times, Freqs: tr.Freqs, Zetas: tr.Zetas, Amps: tr.Amps,
					KMSCIs: tr.KMSCIs, Alert: tr.Alert(), Method: "era",
					FreqBand: tr.FreqBand, Trend: tr.Trend, MinZeta: tr.MinZeta,
					NumWindows: len(tr.Times),
				})
			}
		}
	}

	if method == "esprit" {
		espCfg := edmd.DefaultESPRITConfig()
		espCfg.WindowSec = cfg.WindowSec
		espCfg.StepSec = cfg.StepSec
		espCfg.FMax = cfg.FMax
		espCfg.FFloor = cfg.FFloor
		espCfg.ZetaMax = cfg.ZetaMax
		espCfg.TrackTol = cfg.TrackTol
		espCfg.MinWindows = cfg.MinWindows
		espWindows, err := edmd.RunWindowedESPRIT(req.Signal, req.Fs, espCfg)
		if err != nil {
			log.Printf("[analyze] esprit error: %v", err)
		} else if len(espWindows) > 0 {
			if windows == nil {
				windows = espWindows
			}
			for _, tr := range edmd.TrackModes(espWindows, cfg) {
				dtos = append(dtos, trackDTO{
					Times: tr.Times, Freqs: tr.Freqs, Zetas: tr.Zetas, Amps: tr.Amps,
					KMSCIs: tr.KMSCIs, Alert: tr.Alert(), Method: "esprit",
					FreqBand: tr.FreqBand, Trend: tr.Trend, MinZeta: tr.MinZeta,
					NumWindows: len(tr.Times),
				})
			}
		}
	}

	if dtos == nil {
		dtos = []trackDTO{}
	}
	if windows == nil {
		windows = []edmd.WindowResult{}
	}

	if req.EventID != nil && len(edmdTracks) > 0 {
		var rows []store.ModeTrack
		for _, tr := range edmdTracks {
			alert := tr.Alert()
			for i := range tr.Times {
				rows = append(rows, store.ModeTrack{
					EventID:   *req.EventID,
					TimeSec:   tr.Times[i],
					FreqHz:    tr.Freqs[i],
					Zeta:      tr.Zetas[i],
					Amplitude: tr.Amps[i],
					Alert:     alert,
				})
			}
		}
		if err := h.store.ReplaceModeTracks(c.Context(), *req.EventID, rows); err != nil {
			log.Printf("[edmd] failed to persist tracks for event %d: %v", *req.EventID, err)
		}
	}

	return c.JSON(AnalyzeResponse{Windows: windows, Tracks: dtos, WelchPeaks: welchPeaks, WelchPSD: welchPSD, ModeShapes: modeShapes, Coherence: coherence})
	// Note: single-method paths (edmd/mp/ssi/prony/bopdmd) bypass selectViableMethods
	// intentionally — the user explicitly requested that method, so run it regardless.
}

// actOnDecision executes a single state-machine decision against the DB.
// Returns the new event ID for actionCreateEvent; nil for all other actions.
func (h *Handlers) actOnDecision(ctx context.Context, d modeDecision, snapBytes []byte, req AnalyzeRequest) *int {
	switch d.action {
	case actionCreateEvent:
		var startTime time.Time
		if req.AnalysisStartTs != nil {
			s := *req.AnalysisStartTs
			startTime = time.Unix(int64(s), int64((s-math.Floor(s))*1e9)).UTC()
		} else {
			startTime = d.record.onsetAt
		}
		stationID := ""
		if len(req.SiteIDs) > 0 {
			stationID = req.SiteIDs[0]
		}
		eventID, err := h.store.InsertEvent(ctx, store.Event{
			StartTime: startTime,
			EndTime:   time.Now(),
			StationID: stationID,
			Source:    "live",
			Label:     fmt.Sprintf("%.2f Hz %s", d.record.freqHz, d.record.alert),
			Severity:  d.record.alert,
		})
		if err != nil {
			log.Printf("[modeSM] ONSET create failed: %v", err)
			return nil
		}
		h.modeSM.setEventID(d.key, eventID)
		if err := h.store.SaveAnalysisSnapshot(ctx, eventID, snapBytes); err != nil {
			log.Printf("[modeSM] ONSET snapshot failed: %v", err)
		}
		log.Printf("[modeSM] ONSET event %d: %.3f Hz ζ=%.1f%% %s",
			eventID, d.record.freqHz, d.record.minZeta*100, d.record.alert)
		return &eventID

	case actionUpdateEvent:
		if d.record.eventID == nil {
			return nil
		}
		if err := h.store.UpdateEventEndTime(ctx, *d.record.eventID, time.Now()); err != nil {
			log.Printf("[modeSM] CHANGE end_time failed: %v", err)
		}
		if d.record.alert == "UNSTABLE" {
			if err := h.store.EscalateEventSeverity(ctx, *d.record.eventID); err != nil {
				log.Printf("[modeSM] CHANGE escalate failed: %v", err)
			}
		}
		if err := h.store.SaveAnalysisSnapshot(ctx, *d.record.eventID, snapBytes); err != nil {
			log.Printf("[modeSM] CHANGE snapshot failed: %v", err)
		}
		log.Printf("[modeSM] CHANGE event %d: %.3f Hz ζ=%.1f%% %s",
			*d.record.eventID, d.record.freqHz, d.record.minZeta*100, d.record.alert)

	case actionHeartbeat:
		if d.record.eventID == nil {
			return nil
		}
		if err := h.store.UpdateEventEndTime(ctx, *d.record.eventID, time.Now()); err != nil {
			log.Printf("[modeSM] HEARTBEAT end_time failed: %v", err)
		}
		if err := h.store.SaveAnalysisSnapshot(ctx, *d.record.eventID, snapBytes); err != nil {
			log.Printf("[modeSM] HEARTBEAT snapshot failed: %v", err)
		}
		log.Printf("[modeSM] HEARTBEAT event %d: %.3f Hz still active", *d.record.eventID, d.record.freqHz)

	case actionClearEvent:
		if d.record.eventID == nil {
			return nil
		}
		dur := time.Since(d.record.onsetAt)
		label := fmt.Sprintf("%.2f Hz %s (%s)", d.record.freqHz, d.record.alert, smFormatDuration(dur))
		if err := h.store.CloseEvent(ctx, *d.record.eventID, time.Now(), label); err != nil {
			log.Printf("[modeSM] CLEARED close failed: %v", err)
		}
		log.Printf("[modeSM] CLEARED event %d: %.3f Hz after %s",
			*d.record.eventID, d.record.freqHz, smFormatDuration(dur))
	}
	return nil
}

func smFormatDuration(d time.Duration) string {
	h := int(d.Hours())
	m := int(d.Minutes()) % 60
	if h > 0 {
		return fmt.Sprintf("%dh%02dm", h, m)
	}
	return fmt.Sprintf("%dm", int(d.Minutes()))
}

// attachMethodCI fills per-point 95% bootstrap CIs on a trackDTO using a MethodWindowCI index.
// ciByTime maps window centre-time → MethodWindowCI; freqs[i] is the track freq at window i.
func attachMethodCI(dto trackDTO, times, freqs, zetas []float64, ciByTime map[float64]edmd.MethodWindowCI) trackDTO {
	n := len(times)
	dto.FreqCILo = make([]float64, n)
	dto.FreqCIHi = make([]float64, n)
	dto.ZetaCILo = make([]float64, n)
	dto.ZetaCIHi = make([]float64, n)
	for i, t := range times {
		f := freqs[i]
		fKey := math.Round(f*1e6) / 1e6
		ci := ciByTime[t]
		if v, ok := ci.FreqCILo[fKey]; ok {
			dto.FreqCILo[i] = v
			dto.FreqCIHi[i] = ci.FreqCIHi[fKey]
			dto.ZetaCILo[i] = ci.ZetaCILo[fKey]
			dto.ZetaCIHi[i] = ci.ZetaCIHi[fKey]
		} else {
			dto.FreqCILo[i] = f
			dto.FreqCIHi[i] = f
			dto.ZetaCILo[i] = zetas[i]
			dto.ZetaCIHi[i] = zetas[i]
		}
	}
	return dto
}

// attachBOPCI fills per-point confidence intervals on a BOP-DMD trackDTO
// by looking up each (time, freq) point in the bopByTime index.
func attachBOPCI(dto trackDTO, times, freqs, zetas []float64, bopByTime map[float64][]edmd.BOPMode) trackDTO {
	n := len(times)
	dto.FreqCILo = make([]float64, n)
	dto.FreqCIHi = make([]float64, n)
	dto.ZetaCILo = make([]float64, n)
	dto.ZetaCIHi = make([]float64, n)
	for i, t := range times {
		f := freqs[i]
		bopModes := bopByTime[t]
		best := -1
		bestDiff := math.MaxFloat64
		for k, bm := range bopModes {
			diff := math.Abs(bm.FreqHz-f) / (f + 1e-30)
			if diff < 0.10 && diff < bestDiff {
				bestDiff = diff
				best = k
			}
		}
		if best >= 0 {
			dto.FreqCILo[i] = bopModes[best].FreqLo
			dto.FreqCIHi[i] = bopModes[best].FreqHi
			dto.ZetaCILo[i] = bopModes[best].ZetaLo
			dto.ZetaCIHi[i] = bopModes[best].ZetaHi
		} else {
			dto.FreqCILo[i] = f
			dto.FreqCIHi[i] = f
			dto.ZetaCILo[i] = zetas[i]
			dto.ZetaCIHi[i] = zetas[i]
		}
	}
	return dto
}

// snapshotDTO is serialised as JSONB in events.analysis_snapshot.
// It stores the complete multi-method analysis result so it can be
// reconstructed with full fidelity when the operator re-opens the event.
type snapshotDTO struct {
	Tracks     []trackDTO              `json:"tracks"`
	WelchPeaks []edmd.WelchPeak        `json:"welch_peaks"`
	WelchPSD   *edmd.WelchPSDResult    `json:"welch_psd,omitempty"`
	ModeShapes []edmd.ModeShape        `json:"mode_shapes"`
	Coherence  []edmd.CoherenceResult  `json:"coherence,omitempty"`
	FDDModes   []edmd.FDDMode          `json:"fdd_modes,omitempty"`
}

// ─── 3-gate event confirmation ─────────────────────────────────────────────

// dtoMeanFreq returns the mean frequency across all windows of a track.
func dtoMeanFreq(dto trackDTO) float64 {
	if len(dto.Freqs) == 0 {
		return 0
	}
	sum := 0.0
	for _, f := range dto.Freqs {
		sum += f
	}
	return sum / float64(len(dto.Freqs))
}

// confirmationGates returns only the tracks that satisfy two gates:
//   Gate 1 — Welch anchor: mean freq within ±15% of a Welch peak with power ≥ 0.25.
//   Gate 3 — Persistence: track spans ≥5 analysis windows.
// Only tracks carrying a LOW_DAMP or UNSTABLE alert are considered for saving.
//
// Simplified for the public release — production version additionally
// requires independent multi-method frequency consensus (Gate 2: ≥1 other
// method within ±10%) before a track is confirmed. Full implementation
// available under commercial license. See LICENSE.
func confirmationGates(tracks []trackDTO, peaks []edmd.WelchPeak) []trackDTO {
	var confirmed []trackDTO
	for _, dto := range tracks {
		if dto.Alert != "LOW_DAMP" && dto.Alert != "UNSTABLE" {
			continue
		}
		// Gate 3
		if dto.NumWindows < 5 {
			continue
		}
		f := dtoMeanFreq(dto)
		if f <= 0 {
			continue
		}
		// Gate 1: Welch anchor
		anchored := false
		for _, p := range peaks {
			if p.Power >= 0.25 && math.Abs(p.FreqHz-f)/f < 0.15 {
				anchored = true
				break
			}
		}
		if !anchored {
			continue
		}
		confirmed = append(confirmed, dto)
	}
	return confirmed
}

func autoSeverity(tracks []trackDTO) string {
	for _, dto := range tracks {
		if dto.Alert == "UNSTABLE" {
			return "UNSTABLE"
		}
	}
	return "LOW_DAMP"
}

func autoLabel(tracks []trackDTO) string {
	freqSet := map[string]struct{}{}
	methodSet := map[string]struct{}{}
	alert := "LOW_DAMP"
	for _, dto := range tracks {
		freqSet[fmt.Sprintf("%.2fHz", dtoMeanFreq(dto))] = struct{}{}
		methodSet[dto.Method] = struct{}{}
		if dto.Alert == "UNSTABLE" {
			alert = "UNSTABLE"
		}
	}
	freqParts := make([]string, 0, len(freqSet))
	for k := range freqSet {
		freqParts = append(freqParts, k)
	}
	sort.Strings(freqParts)
	methodParts := make([]string, 0, len(methodSet))
	for k := range methodSet {
		methodParts = append(methodParts, k)
	}
	sort.Strings(methodParts)
	return fmt.Sprintf("Auto: %s %s [%s]", strings.Join(freqParts, ","), alert, strings.Join(methodParts, ","))
}

// ─── STTP historical fetch ───────────────────────────────────────────────────

// SttpHistorical fetches a historical time range from the openHistorian via STTP.
// The response is a set of per-site frequency time series suitable for modal analysis.
func (h *Handlers) SttpHistorical(c *fiber.Ctx) error {
	var req struct {
		Sites     []string `json:"sites"`
		StartTime string   `json:"start_time"` // "2024-01-15 14:00:00"
		StopTime  string   `json:"stop_time"`
	}
	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "invalid body"})
	}
	if req.StartTime == "" || req.StopTime == "" {
		return c.Status(400).JSON(fiber.Map{"error": "start_time and stop_time are required"})
	}
	if h.sttpClient == nil {
		return c.Status(503).JSON(fiber.Map{"error": "STTP not configured"})
	}

	frames, err := h.sttpClient.FetchHistorical(c.Context(), req.Sites, req.StartTime, req.StopTime, 90*time.Second)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if len(frames) == 0 {
		return c.Status(404).JSON(fiber.Map{
			"error": fmt.Sprintf(
				"no measurements in openHistorian archive for %s → %s. "+
					"The temporal subscription succeeded but the archive returned 0 samples. "+
					"Verify the UTC time range is correct and that data was being collected during that period.",
				req.StartTime, req.StopTime,
			),
		})
	}

	// Pivot frames into per-site channels keyed by site ID.
	type siteData struct {
		Times []float64 `json:"times"`
		Freqs []float64 `json:"freqs"`
		VMags []float64 `json:"vmags"`
	}
	channels := make(map[string]*siteData)
	for _, f := range frames {
		if channels[f.SiteID] == nil {
			channels[f.SiteID] = &siteData{}
		}
		d := channels[f.SiteID]
		d.Times = append(d.Times, f.Ts)
		d.Freqs = append(d.Freqs, f.Freq)
		d.VMags = append(d.VMags, f.VMag)
	}

	return c.JSON(fiber.Map{
		"start_time": req.StartTime,
		"stop_time":  req.StopTime,
		"sites":      req.Sites,
		"channels":   channels,
		"total":      len(frames),
	})
}

// ─── Phase Lead Source Location ──────────────────────────────────────────────

type plslSiteData struct {
	SiteID string    `json:"site_id"`
	Lat    float64   `json:"lat"`
	Lon    float64   `json:"lon"`
	Freq   []float64 `json:"freq"`
}

type plslRequest struct {
	Sites      []plslSiteData `json:"sites"`
	Fs         float64        `json:"fs"`
	OscFreqHz  float64        `json:"osc_freq_hz"`
	HalfBandHz float64        `json:"half_band_hz"`
}

type plslResponse struct {
	Scores    []edmd.PLSLScore `json:"scores"`
	OscFreqHz float64          `json:"osc_freq_hz"`
	NSites    int              `json:"n_sites"`
}

func (h *Handlers) SourceLocation(c *fiber.Ctx) error {
	var req plslRequest
	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	if len(req.Sites) < 2 {
		return c.Status(400).JSON(fiber.Map{"error": "at least 2 sites are required"})
	}
	if req.Fs <= 0 || req.OscFreqHz <= 0 {
		return c.Status(400).JSON(fiber.Map{"error": "fs and osc_freq_hz must be positive"})
	}
	halfBand := req.HalfBandHz
	if halfBand <= 0 {
		halfBand = 0.05
	}

	inputs := make([]edmd.PLSLSiteInput, len(req.Sites))
	for i, s := range req.Sites {
		inputs[i] = edmd.PLSLSiteInput{
			SiteID: s.SiteID,
			Lat:    s.Lat,
			Lon:    s.Lon,
			Freq:   s.Freq,
		}
	}

	scores := edmd.ComputePLSL(inputs, req.Fs, req.OscFreqHz, halfBand)
	if scores == nil {
		return c.Status(422).JSON(fiber.Map{
			"error": "insufficient data: need at least 4 oscillation cycles per site",
		})
	}
	return c.JSON(plslResponse{
		Scores:    scores,
		OscFreqHz: req.OscFreqHz,
		NSites:    len(req.Sites),
	})
}

// ─── VMD ─────────────────────────────────────────────────────────────────────

type vmdRequest struct {
	Signal []float64       `json:"signal"`
	Fs     float64         `json:"fs"`
	Config *edmd.VMDConfig `json:"config,omitempty"`
}

type vmdResponse struct {
	IMFs        [][]float64 `json:"imfs"`
	CenterFreqs []float64   `json:"center_freqs"`
}

func (h *Handlers) VMD(c *fiber.Ctx) error {
	var req vmdRequest
	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	if len(req.Signal) == 0 || req.Fs <= 0 {
		return c.Status(400).JSON(fiber.Map{"error": "signal and fs are required"})
	}
	cfg := edmd.DefaultVMDConfig()
	if req.Config != nil {
		rc := req.Config
		if rc.K > 0 {
			cfg.K = rc.K
		}
		if rc.Alpha > 0 {
			cfg.Alpha = rc.Alpha
		}
		if rc.Tau >= 0 {
			cfg.Tau = rc.Tau
		}
		if rc.MaxIter > 0 {
			cfg.MaxIter = rc.MaxIter
		}
		if rc.Tol > 0 {
			cfg.Tol = rc.Tol
		}
	}
	result, err := edmd.RunVMD(req.Signal, req.Fs, cfg)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(vmdResponse{IMFs: result.IMFs, CenterFreqs: result.CenterFreqs})
}

// ─── Spectrogram ─────────────────────────────────────────────────────────────

type SpectrogramRequest struct {
	Signal     []float64 `json:"signal"`
	Fs         float64   `json:"fs"`
	WindowSize int       `json:"window_size"`
	Overlap    float64   `json:"overlap"`
	Method     string    `json:"method"` // "stft" (default) or "sst"
}

func (h *Handlers) Spectrogram(c *fiber.Ctx) error {
	var req SpectrogramRequest
	if err := c.BodyParser(&req); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": err.Error()})
	}
	if len(req.Signal) == 0 || req.Fs <= 0 {
		return c.Status(400).JSON(fiber.Map{"error": "signal and fs are required"})
	}
	winSize := req.WindowSize
	if winSize <= 0 {
		winSize = 128
	}
	overlap := req.Overlap
	if overlap <= 0 || overlap >= 1 {
		overlap = 0.5
	}
	var result streaming.SpectrogramResult
	if req.Method == "sst" {
		result = streaming.ComputeSST(req.Signal, req.Fs, winSize, overlap)
	} else {
		result = streaming.ComputeSpectrogram(req.Signal, req.Fs, winSize, overlap)
	}
	return c.JSON(result)
}

// ─── Live sites proxy ─────────────────────────────────────────────────────────

func (h *Handlers) ListSites(c *fiber.Ctx) error {
	var result []interface{}
	seen := make(map[string]struct{})

	// 1. Try Rust broker /sites (has live stats: frame_count, connected_since_secs)
	url := fmt.Sprintf("%s/sites", h.brokerHTTP)
	if resp, err := http.Get(url); err == nil { //nolint:noctx
		defer resp.Body.Close()
		var raw []json.RawMessage
		if body, readErr := io.ReadAll(resp.Body); readErr == nil {
			if json.Unmarshal(body, &raw) == nil {
				for _, r := range raw {
					var s struct {
						SiteID string `json:"site_id"`
					}
					_ = json.Unmarshal(r, &s)
					seen[s.SiteID] = struct{}{}
					result = append(result, r)
				}
			}
		}
	}

	// 2. Merge DB stations not already covered by broker (e.g., STTP devices)
	if stations, err := h.store.ListStations(c.Context()); err == nil {
		for _, st := range stations {
			if _, ok := seen[st.ID]; ok {
				continue
			}
			result = append(result, map[string]interface{}{
				"site_id":              st.ID,
				"lat":                  st.Lat,
				"lon":                  st.Lon,
				"region":               st.Region,
				"last_freq":            60.0, // nominal; WS freq_update overrides within one cycle
				"frame_count":          0,
				"connected_since_secs": 0,
			})
		}
	}

	if result == nil {
		return c.JSON([]struct{}{})
	}
	return c.JSON(result)
}

// ─── Autonomous ODM-triggered analysis ───────────────────────────────────────

// RunAutoAnalysis is called (in a goroutine) by the Online DMD onConcerning
// callback when a low-damping mode (ζ < odmConcerningZeta) is detected after
// warmup. It fetches the last 120 s of signal from the DB, runs the full
// inter-area modal analysis pipeline, and records a historical event via the
// modal state machine — even when no browser is open and Auto-analyze is off.
func (h *Handlers) RunAutoAnalysis(sites []string, odmTs float64) {
	const cooldown = 5 * time.Minute

	h.autoAnalysisMu.Lock()
	if time.Since(h.lastAutoAnalysisAt) < cooldown {
		h.autoAnalysisMu.Unlock()
		return
	}
	h.lastAutoAnalysisAt = time.Now()
	h.autoAnalysisMu.Unlock()

	if !h.analysisMu.TryLock() {
		log.Printf("[auto_analysis] skipped: analysis already in progress")
		return
	}
	defer h.analysisMu.Unlock()

	ctx := context.Background()
	frames := h.sttpClient.GetRecentFrames(sites, time.Now().Add(-120*time.Second))
	signal, siteIDs, fs, startTs := buildSignalFromFrames(frames)
	if len(signal) == 0 {
		log.Printf("[auto_analysis] no signal for sites %v", sites)
		return
	}
	durSec := float64(len(signal[0])) / fs
	if durSec < 60 {
		log.Printf("[auto_analysis] signal too short (%.0f s < 60 s required)", durSec)
		return
	}
	log.Printf("[auto_analysis] ODM triggered: %d sites, fs=%.0f Hz, %.0f s", len(siteIDs), fs, durSec)

	cfg := edmd.DefaultConfig()
	cfg.FFloor = 0.10
	cfg.FMax = 2.0
	cfg.WindowSec = 60
	cfg.StepSec = 10

	welchPeaks := edmd.ComputeWelchPeaks(signal, fs, cfg.FFloor, cfg.FMax)
	welchPSD := edmd.ComputeWelchPSD(signal, fs, cfg.FFloor, cfg.FMax)
	coherence := edmd.ComputePairwiseCoherence(signal, siteIDs, fs, cfg.FFloor, cfg.FMax)
	var modeShapes []edmd.ModeShape
	if len(welchPeaks) > 0 {
		freqs := make([]float64, len(welchPeaks))
		for i, p := range welchPeaks {
			freqs[i] = p.FreqHz
		}
		modeShapes = edmd.ExtractModeShapes(signal, siteIDs, fs, freqs)
	}

	var (
		mu2     sync.Mutex
		allDtos []trackDTO
		wg      sync.WaitGroup
	)
	heavyWindowSec := math.Max(30, cfg.WindowSec)
	heavyStepSec := math.Max(5, cfg.StepSec)

	wg.Add(7) // edmd, mp, ssi, prony, bopdmd, era, esprit

	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("[auto_analysis] edmd panic: %v", r)
			}
			wg.Done()
		}()
		ecfg := cfg
		ecfg.WindowSec = heavyWindowSec
		ecfg.StepSec = heavyStepSec
		w, err := edmd.RunWindowed(signal, fs, ecfg)
		if err != nil || len(w) == 0 {
			return
		}
		var ds []trackDTO
		for _, tr := range edmd.TrackModes(w, ecfg) {
			ds = append(ds, trackDTO{
				Times: tr.Times, Freqs: tr.Freqs, Zetas: tr.Zetas, Amps: tr.Amps,
				KMSCIs: tr.KMSCIs, Alert: tr.Alert(), Method: "edmd",
				FreqBand: tr.FreqBand, Trend: tr.Trend, MinZeta: tr.MinZeta,
				NumWindows: len(tr.Times),
			})
		}
		mu2.Lock()
		allDtos = append(allDtos, ds...)
		mu2.Unlock()
	}()

	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("[auto_analysis] mp panic: %v", r)
			}
			wg.Done()
		}()
		mpCfg := edmd.DefaultMPConfig()
		mpCfg.WindowSec = cfg.WindowSec
		mpCfg.StepSec = cfg.StepSec
		mpCfg.FMax = cfg.FMax
		mpCfg.FFloor = cfg.FFloor
		mpCfg.ZetaMax = cfg.ZetaMax
		mpCfg.TrackTol = cfg.TrackTol
		mpCfg.MinWindows = cfg.MinWindows
		w, err := edmd.RunWindowedMP(signal, fs, mpCfg)
		if err != nil || len(w) == 0 {
			return
		}
		var ds []trackDTO
		for _, tr := range edmd.TrackModes(w, cfg) {
			ds = append(ds, trackDTO{
				Times: tr.Times, Freqs: tr.Freqs, Zetas: tr.Zetas, Amps: tr.Amps,
				KMSCIs: tr.KMSCIs, Alert: tr.Alert(), Method: "mp",
				FreqBand: tr.FreqBand, Trend: tr.Trend, MinZeta: tr.MinZeta,
				NumWindows: len(tr.Times),
			})
		}
		mu2.Lock()
		allDtos = append(allDtos, ds...)
		mu2.Unlock()
	}()

	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("[auto_analysis] ssi panic: %v", r)
			}
			wg.Done()
		}()
		ssiCfg := edmd.DefaultSSIConfig()
		ssiCfg.WindowSec = heavyWindowSec
		ssiCfg.StepSec = heavyStepSec
		ssiCfg.FMax = cfg.FMax
		ssiCfg.FFloor = cfg.FFloor
		ssiCfg.ZetaMax = cfg.ZetaMax
		ssiCfg.TrackTol = cfg.TrackTol
		ssiCfg.MinWindows = cfg.MinWindows
		ssiCfg.BlockRows = 0
		w, err := edmd.RunWindowedSSI(signal, fs, ssiCfg)
		if err != nil || len(w) == 0 {
			return
		}
		ssiTrackCfg := cfg
		ssiTrackCfg.WindowSec = heavyWindowSec
		ssiTrackCfg.StepSec = heavyStepSec
		var ds []trackDTO
		for _, tr := range edmd.TrackModes(w, ssiTrackCfg) {
			ds = append(ds, trackDTO{
				Times: tr.Times, Freqs: tr.Freqs, Zetas: tr.Zetas, Amps: tr.Amps,
				KMSCIs: tr.KMSCIs, Alert: tr.Alert(), Method: "ssi",
				FreqBand: tr.FreqBand, Trend: tr.Trend, MinZeta: tr.MinZeta,
				NumWindows: len(tr.Times),
			})
		}
		mu2.Lock()
		allDtos = append(allDtos, ds...)
		mu2.Unlock()
	}()

	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("[auto_analysis] prony panic: %v", r)
			}
			wg.Done()
		}()
		pronyCfg := edmd.DefaultPronyConfig()
		pronyCfg.WindowSec = cfg.WindowSec
		pronyCfg.StepSec = cfg.StepSec
		pronyCfg.FMax = cfg.FMax
		pronyCfg.FFloor = cfg.FFloor
		pronyCfg.ZetaMax = cfg.ZetaMax
		pronyCfg.TrackTol = cfg.TrackTol
		pronyCfg.MinWindows = cfg.MinWindows
		w, err := edmd.RunWindowedProny(signal, fs, pronyCfg)
		if err != nil || len(w) == 0 {
			return
		}
		var ds []trackDTO
		for _, tr := range edmd.TrackModes(w, cfg) {
			ds = append(ds, trackDTO{
				Times: tr.Times, Freqs: tr.Freqs, Zetas: tr.Zetas, Amps: tr.Amps,
				KMSCIs: tr.KMSCIs, Alert: tr.Alert(), Method: "prony",
				FreqBand: tr.FreqBand, Trend: tr.Trend, MinZeta: tr.MinZeta,
				NumWindows: len(tr.Times),
			})
		}
		mu2.Lock()
		allDtos = append(allDtos, ds...)
		mu2.Unlock()
	}()

	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("[auto_analysis] bopdmd panic: %v", r)
			}
			wg.Done()
		}()
		bopCfg := edmd.BOPConfig{
			WindowSec: heavyWindowSec, StepSec: heavyStepSec,
			FMax: cfg.FMax, FFloor: cfg.FFloor, Delays: cfg.Delays,
			PolyDeg: cfg.PolyDeg, Rank: cfg.Rank, ZetaMax: cfg.ZetaMax,
			TrackTol: cfg.TrackTol, MinWindows: cfg.MinWindows,
			UseDetrend: cfg.UseDetrend, UseNorm: cfg.UseNorm,
			UseButter: cfg.UseButter, ButterOrd: cfg.ButterOrd,
			ResThr: cfg.ResThr, NBootstrap: 15, SubsampleR: 0.8,
		}
		bopRes, winRes, err := edmd.RunWindowedBOP(signal, fs, bopCfg)
		if err != nil || len(winRes) == 0 {
			return
		}
		bopByTime := make(map[float64][]edmd.BOPMode, len(bopRes))
		for _, r := range bopRes {
			bopByTime[r.TimeSec] = r.Modes
		}
		bopTrackCfg := cfg
		bopTrackCfg.WindowSec = heavyWindowSec
		bopTrackCfg.StepSec = heavyStepSec
		var ds []trackDTO
		for _, tr := range edmd.TrackModes(winRes, bopTrackCfg) {
			dto := trackDTO{
				Times: tr.Times, Freqs: tr.Freqs, Zetas: tr.Zetas, Amps: tr.Amps,
				KMSCIs: tr.KMSCIs, Alert: tr.Alert(), Method: "bopdmd",
				FreqBand: tr.FreqBand, Trend: tr.Trend, MinZeta: tr.MinZeta,
				NumWindows: len(tr.Times),
			}
			dto = attachBOPCI(dto, tr.Times, tr.Freqs, tr.Zetas, bopByTime)
			ds = append(ds, dto)
		}
		mu2.Lock()
		allDtos = append(allDtos, ds...)
		mu2.Unlock()
	}()

	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("[auto_analysis] era panic: %v", r)
			}
			wg.Done()
		}()
		eraCfg := edmd.DefaultERAConfig()
		eraCfg.WindowSec = heavyWindowSec
		eraCfg.StepSec = heavyStepSec
		eraCfg.FMax = cfg.FMax
		eraCfg.FFloor = cfg.FFloor
		eraCfg.ZetaMax = cfg.ZetaMax
		eraCfg.TrackTol = cfg.TrackTol
		eraCfg.MinWindows = cfg.MinWindows
		w, err := edmd.RunWindowedERA(signal, fs, eraCfg)
		if err != nil || len(w) == 0 {
			return
		}
		eraTrackCfg := cfg
		eraTrackCfg.WindowSec = heavyWindowSec
		eraTrackCfg.StepSec = heavyStepSec
		var ds []trackDTO
		for _, tr := range edmd.TrackModes(w, eraTrackCfg) {
			ds = append(ds, trackDTO{
				Times: tr.Times, Freqs: tr.Freqs, Zetas: tr.Zetas, Amps: tr.Amps,
				KMSCIs: tr.KMSCIs, Alert: tr.Alert(), Method: "era",
				FreqBand: tr.FreqBand, Trend: tr.Trend, MinZeta: tr.MinZeta,
				NumWindows: len(tr.Times),
			})
		}
		mu2.Lock()
		allDtos = append(allDtos, ds...)
		mu2.Unlock()
	}()

	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("[auto_analysis] esprit panic: %v", r)
			}
			wg.Done()
		}()
		espCfg := edmd.DefaultESPRITConfig()
		espCfg.WindowSec = cfg.WindowSec
		espCfg.StepSec = cfg.StepSec
		espCfg.FMax = cfg.FMax
		espCfg.FFloor = cfg.FFloor
		espCfg.ZetaMax = cfg.ZetaMax
		espCfg.TrackTol = cfg.TrackTol
		espCfg.MinWindows = cfg.MinWindows
		w, err := edmd.RunWindowedESPRIT(signal, fs, espCfg)
		if err != nil || len(w) == 0 {
			return
		}
		var ds []trackDTO
		for _, tr := range edmd.TrackModes(w, cfg) {
			ds = append(ds, trackDTO{
				Times: tr.Times, Freqs: tr.Freqs, Zetas: tr.Zetas, Amps: tr.Amps,
				Alert: tr.Alert(), Method: "esprit",
				FreqBand: tr.FreqBand, Trend: tr.Trend, MinZeta: tr.MinZeta,
				NumWindows: len(tr.Times),
			})
		}
		mu2.Lock()
		allDtos = append(allDtos, ds...)
		mu2.Unlock()
	}()

	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(90 * time.Second):
		log.Printf("[auto_analysis] 90 s budget exceeded — using partial results")
	}

	mu2.Lock()
	finalDtos := make([]trackDTO, len(allDtos))
	copy(finalDtos, allDtos)
	mu2.Unlock()

	confirmed := confirmationGates(finalDtos, welchPeaks)
	if len(confirmed) == 0 {
		log.Printf("[auto_analysis] no confirmed modes — no event written")
		return
	}
	log.Printf("[auto_analysis] %d confirmed tracks — running state machine", len(confirmed))

	for i, t := range finalDtos { finalDtos[i] = normTrack(t) }
	snap := snapshotDTO{
		Tracks: finalDtos, WelchPeaks: welchPeaks, WelchPSD: welchPSD,
		ModeShapes: modeShapes, Coherence: coherence,
	}
	snapBytes, _ := json.Marshal(snap)
	req := AnalyzeRequest{Signal: signal, Fs: fs, SiteIDs: siteIDs, AnalysisStartTs: &startTs}
	decisions := h.modeSM.process(confirmed, time.Now())
	for _, d := range decisions {
		h.actOnDecision(ctx, d, snapBytes, req)
	}
}

// buildSignalFromFrames converts in-memory RecentFrames into a (channels × samples)
// signal matrix. Frames are already in chronological order from the ring buffer.
// Returns an empty signal slice when records are insufficient (< 2 samples per site).
func buildSignalFromFrames(frames []streaming.RecentFrame) (signal [][]float64, siteIDs []string, fs float64, startTs float64) {
	if len(frames) == 0 {
		return
	}
	bysite := make(map[string][]streaming.RecentFrame)
	for _, f := range frames {
		bysite[f.SiteID] = append(bysite[f.SiteID], f)
	}
	for sid := range bysite {
		siteIDs = append(siteIDs, sid)
	}
	sort.Strings(siteIDs)

	ref := bysite[siteIDs[0]]
	if len(ref) < 2 {
		return
	}
	dts := make([]float64, 0, len(ref)-1)
	for i := 1; i < len(ref); i++ {
		if dt := ref[i].Ts - ref[i-1].Ts; dt > 0 {
			dts = append(dts, dt)
		}
	}
	if len(dts) == 0 {
		return
	}
	sort.Float64s(dts)
	medDt := dts[len(dts)/2]
	if medDt <= 0 {
		return
	}
	fs = math.Round(1.0 / medDt)
	if fs < 1 || fs > 200 {
		fs = 30
	}

	startTs = ref[0].Ts
	nSamples := len(ref)
	for _, sid := range siteIDs {
		if n := len(bysite[sid]); n < nSamples {
			nSamples = n
		}
	}

	signal = make([][]float64, len(siteIDs))
	for i, sid := range siteIDs {
		ch := make([]float64, nSamples)
		for j, f := range bysite[sid][:nSamples] {
			ch[j] = f.Freq
		}
		signal[i] = ch
	}
	return
}

// ─── WebSocket handlers ───────────────────────────────────────────────────────

func (h *Handlers) RealtimeWS(c *websocket.Conn) {
	addr := c.RemoteAddr().String()
	log.Printf("[ws] client %s connected", addr)
	h.hub.Register(c)
	defer func() {
		h.hub.Unregister(c)
		c.Close() // belt-and-suspenders alongside writePump's defer c.Close()
		log.Printf("[ws] client %s disconnected", addr)
	}()

	// 90-second read deadline. Renewed by:
	//   1. Any data frame from the browser (application-level heartbeat every 25 s).
	//   2. A WebSocket Pong control frame (may not arrive through nginx proxies).
	// If neither arrives within 90 s the connection is stale: ReadMessage returns
	// an error, the defer closes the connection, browser gets a close frame and
	// reconnects immediately (gap healing from DB kicks in on ws.onopen).
	const readDeadline = 90 * time.Second
	c.SetReadDeadline(time.Now().Add(readDeadline))
	c.SetPongHandler(func(_ string) error {
		c.SetReadDeadline(time.Now().Add(readDeadline))
		return nil
	})

	for {
		if _, _, err := c.ReadMessage(); err != nil {
			log.Printf("[ws] client %s read error: %v", addr, err)
			return
		}
		// Any data frame (e.g. application-level {"type":"ping"} heartbeat)
		// also resets the deadline, regardless of the message content.
		c.SetReadDeadline(time.Now().Add(readDeadline))
	}
}

// ─── Data Source Configuration ───────────────────────────────────────────────

// GetConfig returns the current data source configuration and connection status.
func (h *Handlers) GetConfig(c *fiber.Ctx) error {
	sttpAddr := ""
	sttpConnected := false
	sttpEnabled := false
	if h.sttpClient != nil {
		sttpAddr = h.sttpClient.GetAddr()
		sttpConnected = h.sttpClient.IsConnected()
		sttpEnabled = sttpAddr != ""
	}
	brokerEnabled := h.brokerWSURL != ""

	return c.JSON(fiber.Map{
		"sttp_addr":      sttpAddr,
		"sttp_enabled":   sttpEnabled,
		"sttp_connected": sttpConnected,
		"broker_ws_url":  h.brokerWSURL,
		"broker_enabled": brokerEnabled,
	})
}

// ReconnectSttp changes the STTP address and triggers a live reconnect without
// restarting the process. The frontend can poll GET /api/config to watch
// sttp_connected flip to true once the new session is established.
func (h *Handlers) ReconnectSttp(c *fiber.Ctx) error {
	if h.sttpClient == nil {
		return c.Status(503).JSON(fiber.Map{"error": "STTP client not initialized"})
	}
	var req struct {
		Addr string `json:"addr"`
	}
	if err := c.BodyParser(&req); err != nil || req.Addr == "" {
		return c.Status(400).JSON(fiber.Map{"error": "addr required"})
	}
	go h.sttpClient.Reconnect(req.Addr)
	return c.JSON(fiber.Map{"ok": true, "addr": req.Addr})
}

// TestDataSource attempts a TCP dial to the given address to verify reachability.
func (h *Handlers) TestDataSource(c *fiber.Ctx) error {
	var req struct {
		Addr string `json:"addr"`
	}
	if err := c.BodyParser(&req); err != nil || req.Addr == "" {
		return c.Status(400).JSON(fiber.Map{"error": "addr required"})
	}
	// Strip ws:// or wss:// prefix for TCP dial.
	dialAddr := req.Addr
	dialAddr = strings.TrimPrefix(dialAddr, "wss://")
	dialAddr = strings.TrimPrefix(dialAddr, "ws://")
	// Strip path (e.g. /ws/stream).
	if idx := strings.Index(dialAddr, "/"); idx != -1 {
		dialAddr = dialAddr[:idx]
	}

	conn, err := net.DialTimeout("tcp", dialAddr, 4*time.Second)
	if err != nil {
		return c.JSON(fiber.Map{"ok": false, "error": err.Error(), "addr": dialAddr})
	}
	conn.Close()
	return c.JSON(fiber.Map{"ok": true, "addr": dialAddr})
}

