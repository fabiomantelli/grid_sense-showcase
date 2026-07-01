package streaming

import (
	"encoding/json"
	"log"
	"math"
	"os"
	"sort"
	"time"

	"github.com/gorilla/websocket"
)

const (
	odmSiteMin       = 2    // minimum sites needed before Online DMD runs
	odmEmitEvery     = 30   // emit modes every N rank-1 updates
	odmWarmupUpdates = 120  // skip alert callback until estimator has warmed up
	odmConcerningZeta = 0.05 // ζ below this → fire onConcerning callback
)

// odmState holds per-connection Online DMD runtime data.
type odmState struct {
	estimator   *onlineDMD
	activeSites []string             // sorted; defines state-vector layout
	delays      map[string][]float64 // per-site circular deque of odmEmbedDepth Δfreq values
	prevX       []float64            // state vector from previous call (nil until ready)
	updateCnt   int
	lastModes   []onlineMode
	nominalHz   float64 // 50 or 60, estimated from first frames
	fsEst       float64 // sampling rate estimate (Hz), updated via EMA
	lastTs      float64 // Unix timestamp of last frame

	// onConcerning is called when a mode with ζ < odmConcerningZeta is detected.
	// nil = disabled. Called at most once per odmEmitEvery frames to avoid spam.
	onConcerning func(minZeta float64, sites []string, ts float64)
}

// BrokerClient connects to the Rust grid-sense-broker WebSocket and fans out
// frames to registered sinks.  When broadcast is non-nil it also runs the
// Online DMD engine and emits "online_mode_update" messages.
type BrokerClient struct {
	url       string
	sinks     []func(TelemetryFrame)
	buffers   map[string]*RollingBuffer
	broadcast func([]byte) // nil disables Online DMD
	odm       *odmState
}

// NewBrokerClient creates a BrokerClient.  broadcast receives raw JSON messages
// (pass hub.Broadcast); pass nil to disable Online DMD.
func NewBrokerClient(broadcast func([]byte), sinks ...func(TelemetryFrame)) *BrokerClient {
	url := os.Getenv("BROKER_WS_URL")
	if url == "" {
		url = "ws://localhost:7071/ws/stream"
	}
	var odm *odmState
	if broadcast != nil {
		odm = &odmState{
			delays:    make(map[string][]float64),
			nominalHz: 60,
			fsEst:     30,
		}
	}
	return &BrokerClient{
		url:       url,
		sinks:     sinks,
		buffers:   make(map[string]*RollingBuffer),
		broadcast: broadcast,
		odm:       odm,
	}
}

// Run connects to the broker and reads frames forever, reconnecting on error.
func (c *BrokerClient) Run() {
	backoff := time.Second
	for {
		start := time.Now()
		if err := c.connect(); err != nil {
			log.Printf("[broker_client] disconnected: %v — reconnecting in %s", err, backoff)
		}
		// Reset backoff after a stable connection (>10 s) so transient drops
		// don't permanently inflate the reconnect delay.
		if time.Since(start) > 10*time.Second {
			backoff = time.Second
		}
		time.Sleep(backoff)
		backoff = minDuration(backoff*2, 30*time.Second)
	}
}

func (c *BrokerClient) connect() error {
	conn, _, err := websocket.DefaultDialer.Dial(c.url, nil)
	if err != nil {
		return err
	}
	defer conn.Close()
	log.Printf("[broker_client] connected to %s", c.url)

	// Run Online DMD in a dedicated goroutine so eigenvalue decompositions
	// never stall the frame-reading hot path.
	var odmCh chan TelemetryFrame
	if c.odm != nil {
		odmCh = make(chan TelemetryFrame, 512)
		go func() {
			for f := range odmCh {
				c.processODM(f)
			}
		}()
	}

	for {
		_, msg, err := conn.ReadMessage()
		if err != nil {
			if odmCh != nil {
				close(odmCh)
			}
			return err
		}
		var f TelemetryFrame
		if err := json.Unmarshal(msg, &f); err != nil {
			continue
		}
		for _, sink := range c.sinks {
			sink(f)
		}
		if odmCh != nil {
			select {
			case odmCh <- f:
			default:
				// ODM worker busy — drop this frame for mode estimation only,
				// telemetry broadcast above is unaffected.
			}
		}
	}
}

// processODM feeds one telemetry frame into the Online DMD engine.
func (c *BrokerClient) processODM(f TelemetryFrame) {
	processODMFrameState(c.odm, f, c.broadcast)
}

func (c *BrokerClient) broadcastModes(modes []onlineMode, ts float64, nUpdates int) {
	broadcastODMModes(modes, ts, nUpdates, c.broadcast)
}

// processODMFrameState is the standalone core of Online DMD processing — shared
// by BrokerClient (Rust broker path) and NewODMSink (STTP path).
func processODMFrameState(s *odmState, f TelemetryFrame, broadcast func([]byte)) {
	// Estimate nominal Hz from the observed frequency values.
	if math.Abs(f.Freq-50) < math.Abs(f.Freq-60) {
		s.nominalHz = 50
	} else {
		s.nominalHz = 60
	}

	// EMA estimate of sampling rate from inter-frame timestamps.
	if s.lastTs > 0 && f.Ts > s.lastTs {
		dt := f.Ts - s.lastTs
		if dt > 0 && dt < 10 {
			const alpha = 0.05
			s.fsEst = s.fsEst*(1-alpha) + (1/dt)*alpha
		}
	}
	s.lastTs = f.Ts

	// Append Δfreq to this site's delay buffer, keep last odmEmbedDepth values.
	deltaFreq := f.Freq - s.nominalHz
	buf := s.delays[f.SiteID]
	buf = append(buf, deltaFreq)
	if len(buf) > odmEmbedDepth {
		buf = buf[len(buf)-odmEmbedDepth:]
	}
	s.delays[f.SiteID] = buf

	// Collect sites whose delay buffers are full.
	var readySites []string
	for siteID, d := range s.delays {
		if len(d) == odmEmbedDepth {
			readySites = append(readySites, siteID)
		}
	}
	sort.Strings(readySites)
	if len(readySites) < odmSiteMin {
		return
	}

	// Reset estimator when the active site set changes.
	if !siteSlicesEqual(readySites, s.activeSites) {
		s.activeSites = readySites
		dim := len(readySites) * odmEmbedDepth
		s.estimator = newOnlineDMD(dim)
		s.prevX = nil
		log.Printf("[online_dmd] reset: %d sites, state_dim=%d", len(readySites), dim)
	}

	// Build state vector: [newest…oldest] Δfreq per site, sites in alphabetical order.
	dim := len(s.activeSites) * odmEmbedDepth
	currX := make([]float64, dim)
	for i, siteID := range s.activeSites {
		d := s.delays[siteID] // d[0]=oldest … d[odmEmbedDepth-1]=newest
		for k := 0; k < odmEmbedDepth; k++ {
			currX[i*odmEmbedDepth+k] = d[odmEmbedDepth-1-k]
		}
	}

	// Rank-1 update requires a previous state vector.
	if s.prevX != nil {
		s.estimator.update(s.prevX, currX)
		s.updateCnt++

		if s.updateCnt%odmEmitEvery == 0 {
			modes := s.estimator.modes(s.fsEst)
			if modesDiffer(modes, s.lastModes) {
				s.lastModes = modes
				broadcastODMModes(modes, f.Ts, s.updateCnt, broadcast)
			}
			// Alert callback: fire when a low-damping mode is detected after warmup.
			// Runs in its own goroutine so the ODM loop is never stalled by analysis.
			if s.onConcerning != nil && s.updateCnt >= odmWarmupUpdates {
				for _, m := range modes {
					if m.Zeta < odmConcerningZeta {
						sites := append([]string(nil), s.activeSites...)
						go s.onConcerning(m.Zeta, sites, f.Ts)
						break
					}
				}
			}
		}
	}
	s.prevX = currX
}

func broadcastODMModes(modes []onlineMode, ts float64, nUpdates int, broadcast func([]byte)) {
	msg, err := json.Marshal(map[string]interface{}{
		"type":      "online_mode_update",
		"modes":     modes,
		"t":         ts,
		"n_updates": nUpdates,
	})
	if err == nil {
		broadcast(msg)
	}
}

// SetODMConcerningCallback wires an alert callback on the BrokerClient's ODM state.
// fn is called (in its own goroutine) whenever a mode with ζ < odmConcerningZeta is
// detected after warmup. Pass nil to disable. Safe to call before Run().
func (c *BrokerClient) SetODMConcerningCallback(fn func(minZeta float64, sites []string, ts float64)) {
	if c.odm != nil {
		c.odm.onConcerning = fn
	}
}

// NewODMSink returns a TelemetryFrame sink that runs Online DMD on incoming frames
// and broadcasts "online_mode_update" WebSocket messages whenever modes change.
// onConcerning (may be nil) is called in a fresh goroutine whenever a mode with
// ζ < odmConcerningZeta is detected after warmup — used to trigger autonomous
// batch analysis and close the "no browser open" event-recording gap.
func NewODMSink(broadcast func([]byte), onConcerning func(minZeta float64, sites []string, ts float64)) func(TelemetryFrame) {
	s := &odmState{
		delays:       make(map[string][]float64),
		nominalHz:    60,
		fsEst:        30,
		onConcerning: onConcerning,
	}
	// ODM processing is CPU-light per frame but eigenvalue decompositions every
	// odmEmitEvery frames can take ~1 ms. Run in a dedicated goroutine so it
	// never stalls the STTP frame-reading hot path.
	ch := make(chan TelemetryFrame, 512)
	go func() {
		for f := range ch {
			processODMFrameState(s, f, broadcast)
		}
	}()
	return func(f TelemetryFrame) {
		select {
		case ch <- f:
		default:
			// ODM worker busy — skip this frame for mode estimation only.
		}
	}
}

func siteSlicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func modesDiffer(a, b []onlineMode) bool {
	if len(a) != len(b) {
		return true
	}
	for i := range a {
		fRef := math.Max(math.Abs(a[i].FreqHz), 1e-9)
		if math.Abs(a[i].FreqHz-b[i].FreqHz)/fRef > 0.05 {
			return true
		}
		if math.Abs(a[i].Zeta-b[i].Zeta) > 0.02 {
			return true
		}
	}
	return false
}

func minDuration(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}

// RollingBuffer maintains the last N frequency samples for a site.
type RollingBuffer struct {
	samples []float64
	cap     int
	head    int
	full    bool
}

func NewRollingBuffer(capacity int) *RollingBuffer {
	return &RollingBuffer{samples: make([]float64, capacity), cap: capacity}
}

func (b *RollingBuffer) Push(v float64) {
	b.samples[b.head] = v
	b.head = (b.head + 1) % b.cap
	if b.head == 0 {
		b.full = true
	}
}

// Len returns the number of valid samples.
func (b *RollingBuffer) Len() int {
	if b.full {
		return b.cap
	}
	return b.head
}

// Snapshot returns a copy of samples in chronological order.
func (b *RollingBuffer) Snapshot() []float64 {
	n := b.Len()
	out := make([]float64, n)
	if b.full {
		copy(out, b.samples[b.head:])
		copy(out[b.cap-b.head:], b.samples[:b.head])
	} else {
		copy(out, b.samples[:n])
	}
	return out
}

// RMS returns root-mean-square of the buffer contents.
func (b *RollingBuffer) RMS() float64 {
	n := b.Len()
	if n == 0 {
		return 0
	}
	var sum float64
	snap := b.Snapshot()
	for _, v := range snap {
		sum += v * v
	}
	return math.Sqrt(sum / float64(n))
}
