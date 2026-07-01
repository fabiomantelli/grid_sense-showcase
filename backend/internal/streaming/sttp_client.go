package streaming

import (
	"context"
	"fmt"
	"log"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sttp/goapi/sttp"
	"github.com/sttp/goapi/sttp/data"
	"github.com/sttp/goapi/sttp/transport"

	"github.com/american-project/pmu-monitor/internal/store"
)

// deviceState caches the most recent signal values for one PMU device.
type deviceState struct {
	lastFreq   float64
	lastVMag   float64
	lastVAng   float64
	lastTs     time.Time
	lastSeenAt time.Time // monotonic — when the last real FREQ frame arrived in-process
	lat        float64
	lon        float64
	region     string
}

// signalMeta holds the per-measurement info derived from MeasurementDetail.
type signalMeta struct {
	DeviceAcronym string // actual PMU device (e.g., "UFPA")
	SignalType    string // "FREQ", "VPHM", "VPHA", "PM", "PA", "STAT", …
}

// frameCacheSize is the number of frames kept per device in the in-memory ring
// buffer (~10 min at 30 Hz). Serves both WebSocket reconnect backfill and
// auto-analysis signal building — replacing the removed pmu_measurements table.
const frameCacheSize = 18_000

// InMemFrame is a single timestamped PMU measurement held in the frame cache.
type InMemFrame struct {
	Ts   float64 // Unix epoch seconds
	Freq float64
	VMag float64
}

// frameBuf is a fixed-capacity ring buffer for InMemFrame values.
type frameBuf struct {
	data [frameCacheSize]InMemFrame
	head int
	size int
}

func (b *frameBuf) push(f InMemFrame) {
	b.data[b.head] = f
	b.head = (b.head + 1) % frameCacheSize
	if b.size < frameCacheSize {
		b.size++
	}
}

// since returns all frames with Ts >= minTs in chronological order.
func (b *frameBuf) since(minTs float64) []InMemFrame {
	if b.size == 0 {
		return nil
	}
	start := 0
	if b.size == frameCacheSize {
		start = b.head
	}
	out := make([]InMemFrame, 0, b.size)
	for i := 0; i < b.size; i++ {
		f := b.data[(start+i)%frameCacheSize]
		if f.Ts >= minTs {
			out = append(out, f)
		}
	}
	return out
}

// SttpClient connects to an STTP publisher (openHistorian) and fans out
// TelemetryFrames to registered sinks.
type SttpClient struct {
	addr  string
	store *store.Store
	sinks []func(TelemetryFrame)

	mu            sync.RWMutex
	sub           *sttp.Subscriber                 // kept alive so we can re-subscribe dynamically
	selectedSites []string                          // sites whose phasor data the user wants
	devices       map[string]*deviceState           // keyed by device acronym
	sigInfo       map[string]map[uint64]signalMeta  // [source][metaID] → signalMeta

	bufMu      sync.Mutex
	frameCache map[string]*frameBuf  // in-memory ring buffer per device (replaces pmu_measurements)
	frameCount uint64
	freqCount  uint64

	// freqBufs holds rolling Δfreq windows per device for spectral event detection.
	// Access is guarded by bufMu.
	freqBufs map[string]*RollingBuffer

	// eventCooldown is the minimum interval between spectral event callbacks.
	// lastEventAt tracks when the most recent event was fired.
	lastEventAt   time.Time
	eventCooldown time.Duration

	// nominalHz is the expected grid frequency (50 or 60 Hz) for Δfreq computation.
	nominalHz float64

	// onEvent is called when sustained frequency deviation exceeds the threshold.
	// nil = disabled. Set via SetEventCallback before Run().
	onEvent func(rmsHz float64, sites []string)

	// connected tracks whether the STTP subscriber currently has an active session.
	connected atomic.Bool

	// metadataLoaded tracks whether sigInfo has been populated for the current server.
	// Promoted from local-var to field so Reconnect() can reset it for a new server.
	metadataLoaded atomic.Bool

	// siCache caches the sigInfo map per STTP address so that reconnecting to a
	// previously-visited server restores metadata instantly instead of waiting for
	// the full 3+ minute exchange on openHistorian for MEDFASEE-scale networks.
	siCache map[string]map[string]map[uint64]signalMeta

	// connCancel cancels the current runConnection context so Reconnect() can stop it.
	connCancel context.CancelFunc
	connMu     sync.Mutex // serialises concurrent Reconnect() calls

	// periodicOnce ensures runPeriodicTasks starts exactly once across reconnects.
	periodicOnce sync.Once
}

// NewSttpClient creates an STTP client. The STTP_ADDR environment variable
// controls the openHistorian address (e.g., "203.0.113.10:7175"). When
// STTP_ADDR is empty the client is disabled and Run() is a no-op.
// Use AddSink to register frame callbacks after construction.
func NewSttpClient(st *store.Store) *SttpClient {
	nominalHz := 60.0
	if os.Getenv("NOMINAL_HZ") == "50" {
		nominalHz = 50.0
	}
	return &SttpClient{
		addr:          os.Getenv("STTP_ADDR"),
		store:         st,
		devices:       make(map[string]*deviceState),
		sigInfo:       make(map[string]map[uint64]signalMeta),
		siCache:       make(map[string]map[string]map[uint64]signalMeta),
		frameCache:    make(map[string]*frameBuf),
		freqBufs:      make(map[string]*RollingBuffer),
		eventCooldown: 60 * time.Second,
		nominalHz:     nominalHz,
	}
}

// AddSink registers a callback that receives every TelemetryFrame.
// Must be called before Run().
func (c *SttpClient) AddSink(sink func(TelemetryFrame)) {
	c.sinks = append(c.sinks, sink)
}

// SetEventCallback registers a callback that fires when sustained frequency
// deviation (RMS of Δfreq over ~20 s) exceeds the threshold.
// The callback receives the RMS value and the list of sites that exceeded it.
// Must be called before Run(). Pass nil to disable.
func (c *SttpClient) SetEventCallback(cb func(rmsHz float64, sites []string)) {
	c.onEvent = cb
}

// buildFilter returns the STTP subscription filter.
// We always use a broad SignalType='FREQ' filter so openHistorian never needs
// to restart a stream when sites are added or removed. The app-level gate in
// handleMeasurements and emitLiveFrames ensures only selected sites reach the
// WebSocket. A Device-level re-subscribe has 30–60 s startup latency per PMU
// in openHistorian, which causes newly-added sites to appear late and leaves a
// gap in the oldest minute of the waveform window when all 5 minutes fill up.
func (c *SttpClient) buildFilter() string {
	return "FILTER ActiveMeasurements WHERE SignalType = 'FREQ'"
}

// UpdateSelectedSites updates the in-memory set of sites whose data is forwarded
// to the WebSocket. The STTP subscription filter is intentionally NOT changed so
// openHistorian keeps streaming all PMUs without per-device startup latency.
func (c *SttpClient) UpdateSelectedSites(sites []string) {
	c.mu.Lock()
	c.selectedSites = sites
	c.mu.Unlock()
	log.Printf("[sttp_client] selected sites updated (%d) — no STTP re-subscribe needed", len(sites))
}

// IsConnected returns true when the STTP subscriber has an active connection.
func (c *SttpClient) IsConnected() bool { return c.connected.Load() }

// GetAddr returns the configured STTP address (may be empty if disabled).
func (c *SttpClient) GetAddr() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.addr
}

// Run starts the periodic flush goroutine, then connects to the configured
// openHistorian address (if set) and blocks indefinitely. Call Reconnect() at
// any time to switch to a different address without restarting the process.
func (c *SttpClient) Run() {
	c.periodicOnce.Do(func() { go c.runPeriodicTasks() })

	if c.addr != "" {
		ctx, cancel := context.WithCancel(context.Background())
		c.connMu.Lock()
		c.connCancel = cancel
		c.connMu.Unlock()
		go c.runConnection(ctx)
	} else {
		log.Println("[sttp_client] STTP_ADDR not set — STTP source disabled; call Reconnect() to connect later")
	}

	select {} // block so the goroutine stays alive for Reconnect() calls
}

// Reconnect disconnects from the current STTP address and dials newAddr.
// Safe to call from any goroutine (e.g. an HTTP handler). The previous
// connection is cancelled before the new one starts. Returns immediately;
// the new connection is established asynchronously.
//
// If newAddr was connected before (sigInfo cached), metadata is restored
// instantly and the STTP session is live within seconds. Otherwise the full
// metadata exchange runs on first connect (3+ min on large networks like MEDFASEE).
func (c *SttpClient) Reconnect(newAddr string) {
	if newAddr == "" {
		log.Println("[sttp_client] Reconnect: empty addr ignored")
		return
	}
	log.Printf("[sttp_client] Reconnect: %q → %q", c.GetAddr(), newAddr)

	c.connMu.Lock()
	defer c.connMu.Unlock()

	c.mu.Lock()
	c.addr = newAddr

	// Restore cached sigInfo for this address, if available — this allows
	// switching back to a previously-visited server to reconnect instantly
	// without the full metadata exchange.
	if cached, ok := c.siCache[newAddr]; ok {
		c.sigInfo = cached
		log.Printf("[sttp_client] Reconnect: restored cached sigInfo for %s (%d sources)", newAddr, len(cached))
		c.mu.Unlock()
		c.metadataLoaded.Store(true) // skip metadata request on first connect
	} else {
		c.sigInfo = make(map[string]map[uint64]signalMeta)
		c.mu.Unlock()
		c.metadataLoaded.Store(false) // request metadata on first connect
	}

	// Clear device state so emitLiveFrames stops heartbeating stale devices from
	// the previous server. Without this, the frontend keeps seeing the old sites
	// even while the new server is loading metadata.
	c.mu.Lock()
	c.devices = make(map[string]*deviceState)
	c.mu.Unlock()
	c.bufMu.Lock()
	c.freqBufs = make(map[string]*RollingBuffer)
	c.frameCache = make(map[string]*frameBuf)
	c.bufMu.Unlock()

	c.connected.Store(false)

	if c.connCancel != nil {
		c.connCancel()
	}

	ctx, cancel := context.WithCancel(context.Background())
	c.connCancel = cancel
	c.periodicOnce.Do(func() { go c.runPeriodicTasks() })
	go c.runConnection(ctx)
}

// runConnection dials addr and drives the STTP session until ctx is cancelled.
// On context cancellation it disconnects cleanly so the library stops its
// background threads before a new Reconnect() goroutine starts.
func (c *SttpClient) runConnection(ctx context.Context) {
	c.mu.RLock()
	addr := c.addr
	c.mu.RUnlock()

	sub := sttp.NewSubscriber()
	c.mu.Lock()
	c.sub = sub
	c.mu.Unlock()

	sub.SetStatusMessageLogger(func(msg string) { log.Printf("[sttp] %s", msg) })
	sub.SetErrorMessageLogger(func(msg string) { log.Printf("[sttp] ERROR: %s", msg) })
	sub.SetConnectionTerminatedReceiver(func() {
		c.connected.Store(false)
		log.Printf("[sttp_client] connection to %s terminated — AutoReconnect will retry", addr)
	})

	// metadataLoaded (struct field) tracks whether sigInfo has been populated for
	// this connection. First connect requests metadata; every subsequent AutoReconnect
	// skips the expensive exchange (3+ min on MEDFASEE openHistorian) and subscribes
	// directly — making reconnects near-instant. Reconnect() resets it to false so a
	// new server always goes through the full first-connect path.
	sub.SetConnectionEstablishedReceiver(func() {
		c.connected.Store(true)
		if c.metadataLoaded.Load() {
			log.Printf("[sttp_client] reconnected to %s — subscribing immediately (cached sigInfo)", addr)
			sub.Subscribe(c.buildFilter(), nil)
		} else {
			log.Printf("[sttp_client] first connect to %s — requesting metadata (FREQ filter)", addr)
			sub.RequestMetadata()
		}
	})
	sub.SetMetadataReceiver(func(dataSet *data.DataSet) {
		tables := dataSet.TableNames()
		log.Printf("[sttp_client] metadata received — tables: %v", tables)
		c.handleMetadata(dataSet)
		c.metadataLoaded.Store(true)
		sub.Subscribe(c.buildFilter(), nil)
	})
	sub.SetNewMeasurementsReceiver(func(measurements []transport.Measurement) {
		c.handleMeasurements(sub, measurements)
	})

	cfg := sttp.NewConfig()
	cfg.Version = 1 // openHistorian uses STTP v1
	cfg.AutoRequestMetadata = false
	cfg.AutoSubscribe = false
	cfg.MetadataFilters = "FILTER ActiveMeasurements WHERE SignalType = 'FREQ'"

	log.Printf("[sttp_client] dialing %s (STTP v%d, AutoReconnect=true)", addr, cfg.Version)
	if err := sub.Dial(addr, cfg); err != nil {
		log.Printf("[sttp_client] Dial error: %v", err)
		return
	}

	<-ctx.Done()
	log.Printf("[sttp_client] runConnection: context cancelled — disconnecting from %s", addr)
	sub.Disconnect()
}

// sigInfoFor resolves signal type and actual device acronym for a measurement.
// meta.SignalType and meta.Source are unreliable for this openHistorian server:
// SignalType is empty, and Source is the server-level prefix ("PPA"), not the PMU name.
func (c *SttpClient) sigInfoFor(meta *transport.MeasurementMetadata) (sigType, deviceAcronym string) {
	c.mu.RLock()
	info := c.sigInfo[meta.Source][meta.ID]
	c.mu.RUnlock()
	if info.SignalType != "" {
		return info.SignalType, info.DeviceAcronym
	}
	// Fallback when map not yet populated or for unknown sources.
	return meta.SignalType, deviceIDFromMeta(meta)
}

// handleMeasurements groups incoming signals by device and emits a TelemetryFrame
// on every FREQ measurement. Phasor measurements update the cached VMag/VAng.
func (c *SttpClient) handleMeasurements(sub *sttp.Subscriber, measurements []transport.Measurement) {
	n := atomic.AddUint64(&c.frameCount, uint64(len(measurements)))

	if n <= uint64(len(measurements)) || n%500 == 0 {
		var byType [5]int
		var noMeta int
		for i := range measurements {
			meta := sub.Metadata(&measurements[i])
			if meta == nil {
				noMeta++
				continue
			}
			sigType, _ := c.sigInfoFor(meta)
			switch sigType {
			case "FREQ":
				byType[0]++
			case "VPHM":
				byType[1]++
			case "PM":
				byType[2]++
			case "VPHA":
				byType[3]++
			case "PA":
				byType[4]++
			}
		}
		log.Printf("[sttp_client] total=%d batch=%d nil-meta=%d FREQ=%d VPHM=%d PM=%d VPHA=%d PA=%d",
			n, len(measurements), noMeta, byType[0], byType[1], byType[2], byType[3], byType[4])
	}

	for i := range measurements {
		m := &measurements[i]
		meta := sub.Metadata(m)
		if meta == nil {
			continue
		}

		sigType, deviceID := c.sigInfoFor(meta)
		if deviceID == "" {
			continue
		}

		c.mu.Lock()
		state, ok := c.devices[deviceID]
		if !ok {
			state = &deviceState{}
			c.devices[deviceID] = state
		}

		switch sigType {
		case "VPHM", "PM":
			state.lastVMag = m.Value
			c.mu.Unlock()
		case "VPHA", "PA":
			state.lastVAng = m.Value
			c.mu.Unlock()
		case "FREQ":
			state.lastFreq = m.Value
			state.lastTs = m.DateTime()
			state.lastSeenAt = time.Now() // monotonic anchor for heartbeat timestamps
			fc := atomic.AddUint64(&c.freqCount, 1)
			frame := TelemetryFrame{
				SiteID: deviceID,
				Lat:    state.lat,
				Lon:    state.lon,
				Region: state.region,
				Ts:     float64(state.lastTs.UnixNano()) / 1e9,
				Freq:   state.lastFreq,
				VMag:   state.lastVMag,
				VAng:   state.lastVAng,
			}
			c.mu.Unlock()

			if fc <= 3 || fc%100 == 0 {
				lag := time.Since(state.lastTs)
				log.Printf("[sttp_client] FREQ frame #%d: device=%s freq=%.4f Hz ts=%s lag=%v", fc, deviceID, frame.Freq, state.lastTs.UTC().Format("15:04:05"), lag)
			}

			for _, sink := range c.sinks {
				sink(frame)
			}

			c.bufMu.Lock()
			// Push to in-memory ring buffer (replaces pmu_measurements DB writes).
			fb := c.frameCache[deviceID]
			if fb == nil {
				fb = &frameBuf{}
				c.frameCache[deviceID] = fb
			}
			fb.push(InMemFrame{Ts: frame.Ts, Freq: frame.Freq, VMag: frame.VMag})
			// Push Δfreq to the rolling event-detection buffer.
			evBuf := c.freqBufs[deviceID]
			if evBuf == nil {
				evBuf = NewRollingBuffer(600) // ~20 s at 30 Hz per device
				c.freqBufs[deviceID] = evBuf
			}
			evBuf.Push(frame.Freq - c.nominalHz)
			c.bufMu.Unlock()
		default:
			c.mu.Unlock()
		}
	}
}

// handleMetadata parses the STTP metadata DataSet to extract device
// coordinates and upsert stations into TimescaleDB.
func (c *SttpClient) handleMetadata(dataSet *data.DataSet) {
	// Build our own signal-info lookup map from MeasurementDetail.
	// meta.SignalType is empty (goapi reads "SignalAcronym" which is only populated for
	// STAT signals), and meta.Source is the openHistorian server prefix ("PPA"), not the
	// individual PMU device acronym. We derive both from MeasurementDetail ourselves.
	if mdt := dataSet.Table("MeasurementDetail"); mdt != nil {
		infoMap := make(map[string]map[uint64]signalMeta)
		for i := 0; i < mdt.RowCount(); i++ {
			row := mdt.Row(i)
			id, _, _ := row.StringValueByName("ID")
			sigAcronym, _, _ := row.StringValueByName("SignalAcronym")
			deviceAcronym, _, _ := row.StringValueByName("DeviceAcronym")
			if sigAcronym == "" || id == "" {
				continue
			}
			idx := strings.IndexByte(id, ':')
			if idx <= 0 {
				continue
			}
			source := id[:idx]
			num, err := strconv.ParseUint(id[idx+1:], 10, 64)
			if err != nil {
				continue
			}
			if infoMap[source] == nil {
				infoMap[source] = make(map[uint64]signalMeta)
			}
			infoMap[source][num] = signalMeta{
				DeviceAcronym: deviceAcronym,
				SignalType:    sigAcronym,
			}
		}
		c.mu.Lock()
		c.sigInfo = infoMap
		// Cache for this address so Reconnect() can restore instantly on return visit.
		if c.siCache == nil {
			c.siCache = make(map[string]map[string]map[uint64]signalMeta)
		}
		c.siCache[c.addr] = infoMap
		c.mu.Unlock()
		total := 0
		for _, m := range infoMap {
			total += len(m)
		}
		log.Printf("[sttp_client] built sigInfo map: %d sources, %d entries (cached for %s)", len(infoMap), total, c.addr)
	}

	table := dataSet.Table("DeviceDetail")
	if table == nil {
		// TODO: try alternative table names for non-openHistorian publishers
		log.Println("[sttp_client] DeviceDetail table absent from metadata — lat/lon will be 0.0")
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	count := 0
	for i := 0; i < table.RowCount(); i++ {
		row := table.Row(i)

		acronym, isNull, err := row.StringValueByName("Acronym")
		if err != nil || isNull || acronym == "" {
			continue
		}
		name, _, _ := row.StringValueByName("Name")
		lat, latNull, _ := row.DoubleValueByName("Latitude")
		lon, lonNull, _ := row.DoubleValueByName("Longitude")

		if latNull {
			lat = 0.0
		}
		if lonNull {
			lon = 0.0
		}

		c.mu.Lock()
		if state, ok := c.devices[acronym]; ok {
			state.lat = lat
			state.lon = lon
			state.region = deriveRegion(lat, lon)
		} else {
			c.devices[acronym] = &deviceState{
				lat:    lat,
				lon:    lon,
				region: deriveRegion(lat, lon),
			}
		}
		region := c.devices[acronym].region
		c.mu.Unlock()

		_ = c.store.UpsertStation(ctx, store.Station{
			ID:     acronym,
			Name:   name,
			Lat:    lat,
			Lon:    lon,
			Region: region,
			Source: "STTP",
		})
		count++
	}

	log.Printf("[sttp_client] upserted %d stations from DeviceDetail metadata", count)
}

// runPeriodicTasks drives the live heartbeat and spectral event detection.
// Raw frame storage is handled by the in-memory frameCache (no DB writes).
func (c *SttpClient) runPeriodicTasks() {
	liveTicker  := time.NewTicker(200 * time.Millisecond)
	eventTicker := time.NewTicker(5 * time.Second)
	defer liveTicker.Stop()
	defer eventTicker.Stop()

	for {
		select {
		case <-liveTicker.C:
			c.emitLiveFrames()
		case <-eventTicker.C:
			if c.onEvent != nil {
				c.checkEvent()
			}
		}
	}
}

// checkEvent computes the RMS of Δfreq for each selected site and fires onEvent
// when the maximum RMS across sites exceeds the threshold and the cooldown has elapsed.
// Threshold: 0.03 Hz RMS over ~20 s is a clear inter-area oscillation or disturbance.
const eventRMSThreshold = 0.03 // Hz

func (c *SttpClient) checkEvent() {
	if time.Since(c.lastEventAt) < c.eventCooldown {
		return
	}

	c.mu.RLock()
	selected := append([]string(nil), c.selectedSites...)
	c.mu.RUnlock()
	if len(selected) < 2 {
		return // need at least 2 sites before triggering (avoids single-PMU noise)
	}

	const minSamples = 60 // ~2 s at 30 Hz — skip sites with insufficient data

	c.bufMu.Lock()
	var (
		maxRMS      float64
		activeSites []string
	)
	for _, siteID := range selected {
		buf := c.freqBufs[siteID]
		if buf == nil || buf.Len() < minSamples {
			continue
		}
		rms := buf.RMS()
		if rms > maxRMS {
			maxRMS = rms
		}
		if rms >= eventRMSThreshold {
			activeSites = append(activeSites, siteID)
		}
	}
	c.bufMu.Unlock()

	if maxRMS >= eventRMSThreshold && len(activeSites) > 0 {
		c.lastEventAt = time.Now()
		log.Printf("[event_detector] spectral event: rms=%.4f Hz, sites=%v", maxRMS, activeSites)
		c.onEvent(maxRMS, activeSites)
	}
}

// emitLiveFrames emits a synthetic heartbeat for selected devices that have
// gone silent. Uses time.Now() as the timestamp so the waveform advances
// visually even when the STTP publisher stops delivering measurements briefly.
// Skips devices whose last real frame arrived within the past 100 ms to avoid
// flooding the hub when the publisher is healthy.
func (c *SttpClient) emitLiveFrames() {
	c.mu.RLock()
	if len(c.selectedSites) == 0 {
		c.mu.RUnlock()
		return
	}
	selectedSet := make(map[string]bool, len(c.selectedSites))
	for _, s := range c.selectedSites {
		selectedSet[s] = true
	}
	type snapshot struct {
		id    string
		state deviceState
	}
	snaps := make([]snapshot, 0, len(c.selectedSites))
	for id, s := range c.devices {
		if !selectedSet[id] {
			continue
		}
		if s.lastVMag > 0 || s.lastFreq > 0 {
			snaps = append(snaps, snapshot{id: id, state: *s})
		}
	}
	c.mu.RUnlock()

	for _, snap := range snaps {
		// Skip if a real frame arrived within the last 100 ms.
		// Use the monotonic lastSeenAt instead of now.Sub(lastTs): Docker/WSL2 container
		// wall clocks can be minutes ahead of the GPS timestamps, making the naive diff
		// always > 100 ms and causing spurious heartbeats even when STTP is healthy.
		if !snap.state.lastSeenAt.IsZero() && time.Since(snap.state.lastSeenAt) < 100*time.Millisecond {
			continue
		}
		freq := snap.state.lastFreq
		if freq == 0 {
			freq = 60.0 // nominal until first FREQ measurement
		}
		// Advance from the last GPS-synced frame timestamp using the monotonic clock.
		// time.Now() (wall clock) in a Docker/WSL2 container can be minutes ahead of the
		// Windows browser clock after the host wakes from sleep. Using it directly would
		// place synthetic frames outside the chart's visible 5-minute window, making the
		// gap visible even though frames are being emitted.
		// lastTs (GPS, UTC) + elapsed_monotonic ≈ current UTC regardless of wall drift.
		var heartbeatTs time.Time
		if !snap.state.lastSeenAt.IsZero() {
			heartbeatTs = snap.state.lastTs.Add(time.Since(snap.state.lastSeenAt))
		} else {
			heartbeatTs = snap.state.lastTs
		}
		frame := TelemetryFrame{
			SiteID: snap.id,
			Lat:    snap.state.lat,
			Lon:    snap.state.lon,
			Region: snap.state.region,
			Ts:     float64(heartbeatTs.UnixNano()) / 1e9,
			Freq:   freq,
			VMag:   snap.state.lastVMag,
			VAng:   snap.state.lastVAng,
		}
		for _, sink := range c.sinks {
			sink(frame)
		}
	}
}

// RecentFrame is a single PMU frame returned by GetRecentFrames.
type RecentFrame struct {
	SiteID string
	Ts     float64
	Freq   float64
	VMag   float64
}

// GetRecentFrames returns in-memory frames for the given sites with Ts >= since.
// Used by the WebSocket reconnect backfill handler and auto-analysis signal builder.
func (c *SttpClient) GetRecentFrames(sites []string, since time.Time) []RecentFrame {
	sinceTs := float64(since.UnixNano()) / 1e9
	c.bufMu.Lock()
	defer c.bufMu.Unlock()
	var out []RecentFrame
	for _, id := range sites {
		fb := c.frameCache[id]
		if fb == nil {
			continue
		}
		for _, f := range fb.since(sinceTs) {
			out = append(out, RecentFrame{SiteID: id, Ts: f.Ts, Freq: f.Freq, VMag: f.VMag})
		}
	}
	return out
}

// HistoricalFrame is a single timestamped measurement from a historical STTP fetch.
type HistoricalFrame struct {
	SiteID string
	Ts     float64
	Freq   float64
	VMag   float64
	VAng   float64
}

// FetchHistorical opens a short-lived STTP subscriber to replay historical data
// for the given sites between startTime and stopTime ("YYYY-MM-DD HH:MM:SS" UTC).
// Returns all frames sorted by time, or an error if the connection/subscription fails.
// maxWait bounds total blocking time regardless of whether ProcessingComplete fires.
//
// Note: DeviceAcronym filter expressions are rejected by this openHistorian server (same
// issue as live streaming). We use the broadest accepted filter (FREQ only) and apply the
// site filter in Go after receiving data. ProcessingInterval=-1 uses the server default
// to avoid rejection. AutoReconnect is disabled so the subscriber shuts down cleanly
// when ProcessingComplete fires.
func (c *SttpClient) FetchHistorical(ctx context.Context, sites []string, startTime, stopTime string, maxWait time.Duration) ([]HistoricalFrame, error) {
	if c.addr == "" {
		return nil, fmt.Errorf("STTP_ADDR not configured")
	}

	log.Printf("[sttp_hist] querying %q → %q  sites=%v", startTime, stopTime, sites)

	// Use the broadest filter that this server accepts — same as the live tier-1 filter.
	// Device-level filtering is applied after we receive the data (app-level gate).
	filter := "FILTER ActiveMeasurements WHERE SignalType = 'FREQ'"

	// Build a lookup set for site filtering (empty = accept all).
	siteSet := make(map[string]bool, len(sites))
	for _, s := range sites {
		siteSet[s] = true
	}

	done := make(chan struct{})
	var mu sync.Mutex
	var frames []HistoricalFrame

	// Temporary per-device state for pairing FREQ/VPHM/VPHA into frames.
	type hist struct {
		freq float64
		vmag float64
		vang float64
		ts   time.Time
	}
	devState := make(map[string]*hist)

	// sigInfo is populated once metadata arrives.
	// Pre-seed from the live connection's already-loaded map so that historical
	// measurements arriving before the historical metadata response are still resolved
	// correctly. The MetadataReceiver below will overwrite with fresh data if different.
	var siMu sync.RWMutex
	siMap := make(map[string]map[uint64]signalMeta)
	c.mu.RLock()
	for src, m := range c.sigInfo {
		siMap[src] = m
	}
	c.mu.RUnlock()
	log.Printf("[sttp_hist] pre-seeded siMap: %d sources from live connection", len(siMap))

	sub := sttp.NewSubscriber()
	sub.SetStatusMessageLogger(func(msg string) {
		log.Printf("[sttp_hist] %s", msg)
	})
	sub.SetErrorMessageLogger(func(msg string) {
		log.Printf("[sttp_hist] ERROR: %s", msg)
	})
	sub.SetMetadataReceiver(func(dataSet *data.DataSet) {
		if mdt := dataSet.Table("MeasurementDetail"); mdt != nil {
			m := make(map[string]map[uint64]signalMeta)
			for i := 0; i < mdt.RowCount(); i++ {
				row := mdt.Row(i)
				id, _, _ := row.StringValueByName("ID")
				sigAcronym, _, _ := row.StringValueByName("SignalAcronym")
				deviceAcronym, _, _ := row.StringValueByName("DeviceAcronym")
				if sigAcronym == "" || id == "" {
					continue
				}
				idx := strings.IndexByte(id, ':')
				if idx <= 0 {
					continue
				}
				source := id[:idx]
				num, err := strconv.ParseUint(id[idx+1:], 10, 64)
				if err != nil {
					continue
				}
				if m[source] == nil {
					m[source] = make(map[uint64]signalMeta)
				}
				m[source][num] = signalMeta{DeviceAcronym: deviceAcronym, SignalType: sigAcronym}
			}
			siMu.Lock()
			siMap = m
			siMu.Unlock()
		}
	})
	sub.SetNewMeasurementsReceiver(func(measurements []transport.Measurement) {
		mu.Lock()
		defer mu.Unlock()
		for i := range measurements {
			m := &measurements[i]
			meta := sub.Metadata(m)
			if meta == nil {
				continue
			}
			siMu.RLock()
			info := siMap[meta.Source][meta.ID]
			siMu.RUnlock()
			sigType := info.SignalType
			deviceID := info.DeviceAcronym
			if sigType == "" {
				sigType = meta.SignalType
			}
			if deviceID == "" {
				deviceID = deviceIDFromMeta(meta)
			}
			if deviceID == "" {
				continue
			}
			// App-level site gate: skip devices not in the requested set.
			if len(siteSet) > 0 && !siteSet[deviceID] {
				continue
			}
			if devState[deviceID] == nil {
				devState[deviceID] = &hist{}
			}
			st := devState[deviceID]
			switch sigType {
			case "FREQ":
				st.freq = m.Value
				st.ts = m.DateTime()
				frames = append(frames, HistoricalFrame{
					SiteID: deviceID,
					Ts:     float64(st.ts.UnixNano()) / 1e9,
					Freq:   st.freq,
					VMag:   st.vmag,
					VAng:   st.vang,
				})
			case "VPHM", "PM":
				st.vmag = m.Value
			case "VPHA", "PA":
				st.vang = m.Value
			}
		}
	})
	sub.SetHistoricalReadCompleteReceiver(func() {
		log.Printf("[sttp_hist] historical read complete — %d frames", len(frames))
		select {
		case <-done:
		default:
			close(done)
		}
	})

	cfg := sttp.NewConfig()
	cfg.Version = 1
	cfg.AutoReconnect = false // historical query — do not reconnect after ProcessingComplete
	cfg.MaxRetries = 3        // allow up to 3 initial connection attempts (0 fires before first attempt)

	settings := sttp.NewSettings()
	settings.StartTime = startTime
	settings.StopTime = stopTime
	// ProcessingInterval=-1 = use server default (0 = as fast as possible, may be rejected)
	settings.ProcessingInterval = -1
	sub.Subscribe(filter, settings)

	if err := sub.Dial(c.addr, cfg); err != nil {
		return nil, fmt.Errorf("sttp_hist dial: %w", err)
	}
	defer sub.Disconnect()

	select {
	case <-done:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(maxWait):
		log.Printf("[sttp_hist] maxWait %v reached — returning %d frames collected so far", maxWait, len(frames))
	}

	mu.Lock()
	result := make([]HistoricalFrame, len(frames))
	copy(result, frames)
	mu.Unlock()

	// Sort by time
	sort.Slice(result, func(i, j int) bool { return result[i].Ts < result[j].Ts })
	return result, nil
}

// deviceIDFromMeta extracts a stable device identifier from measurement metadata.
// meta.Source contains the device acronym (the prefix before ':' in the measurement key).
func deviceIDFromMeta(meta *transport.MeasurementMetadata) string {
	if meta.Source != "" {
		return meta.Source
	}
	// Fallback: tag is "DEVICE:SIGNAL", extract prefix
	if idx := strings.IndexByte(meta.Tag, ':'); idx > 0 {
		return meta.Tag[:idx]
	}
	return meta.Tag
}

// deriveRegion maps approximate US lat/lon to a NERC region acronym.
func deriveRegion(lat, lon float64) string {
	if lat == 0 && lon == 0 {
		return "UNKNOWN"
	}
	switch {
	case lon < -114:
		return "WECC"
	case lon < -95:
		return "SPP/MISO"
	case lon < -85:
		return "MISO"
	case lon < -75:
		return "PJM"
	default:
		return "NPCC"
	}
}
