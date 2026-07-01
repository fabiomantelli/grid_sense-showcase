import { create } from 'zustand'
import type { Event, Station, TrackDTO, WindowResult, AlertEvent, WelchPeak, WelchPSDResult, ModeShape, PLSLScore, CoherenceResult } from '../types'
import { pushFrame, snapshotForSites, getLatestFreqs, clearAllFrames } from './liveBuffer'
import { pushZetaPoints } from './zetaHistory'

const MAX_WAVEFORM_SITES = 16

export const ALL_METHOD_KEYS = ['edmd', 'mp', 'prony', 'ssi', 'bopdmd', 'era', 'esprit', 'fdd', 'hodmd', 'spdmd'] as const
export type MethodKey = (typeof ALL_METHOD_KEYS)[number]

export type FreqBand = 'inter-area' | 'local' | 'full' | 'sub-sync'

interface AppState {
  // Existing
  selectedEvent: Event | null
  stations: Station[]
  realtimeFreqs: Record<string, number>  // station_id → freq_hz
  tracks: TrackDTO[]
  windows: WindowResult[]
  analyzing: boolean
  hasAnalyzed: boolean
  analyzeError: string | null

  // Backend connectivity (driven by WebSocket state)
  wsConnected: boolean
  setWsConnected: (v: boolean) => void

  // Live streaming frames per site (last MAX_LIVE_FRAMES)
  liveFrames: Record<string, { ts: number; freq: number; vmag: number }[]>

  // Sites pinned to the multi-PMU waveform (max MAX_WAVEFORM_SITES)
  waveformSites: string[]

  // Alerts
  alerts: AlertEvent[]

  // Method visibility: which methods to display in ModeChart (toggled by chips)
  visibleMethods: Set<string>

  // Unix epoch (seconds) of the analysis window start; null = relative "Time (s)" axis
  analysisStartTs: number | null

  // Nominal system frequency (50 or 60 Hz)
  nominalHz: 50 | 60

  // Frequency band for modal analysis
  freqBand: FreqBand

  // Welch PSD spectral peaks (ground truth for mode confirmation)
  welchPeaks: WelchPeak[]

  // Full Welch PSD curve for plotting
  welchPSD: WelchPSDResult | null

  // Mode shapes: spatial distribution per Welch-confirmed mode
  modeShapes: ModeShape[]

  // Phase Lead Source Location results
  plslScores: PLSLScore[]
  plslOscFreq: number | null

  // Cross-spectral coherence results (pairwise MSC between PMU sites)
  coherences: CoherenceResult[]

  // Online DMD real-time modes
  onlineModes: { freq_hz: number; zeta: number; amp: number }[]
  onlineUpdates: number

  // Spectral event detected by backend event detector (fires auto-analysis)
  spectralEvent: { rmsHz: number; sites: string[] } | null

  // Currently selected mode frequency (Hz) for coherence map overlay; null = off
  selectedModeFreq: number | null

  // Actions
  setSelectedEvent: (e: Event | null) => void
  setStations: (s: Station[]) => void
  setTracks: (t: TrackDTO[]) => void
  setWindows: (w: WindowResult[]) => void
  setAnalyzing: (v: boolean) => void
  setHasAnalyzed: (v: boolean) => void
  setAnalyzeError: (e: string | null) => void
  applyFreqUpdate: (siteId: string, freq: number, vmag: number, ts: number) => void
  syncLiveFrames: () => void
  clearLiveBuffer: () => void
  setSttpConnecting: (v: boolean) => void

  // True while waiting for the first frames from the new STTP server after a CONNECT.
  // syncLiveFrames forces realtimeFreqs: {} while this is set so stale pipeline frames
  // from the old server can't flicker back into the Live Sites list.
  sttpConnecting: boolean
  sttpConnectingSince: number  // Date.now() when connecting started; used for 90s auto-timeout
  toggleWaveformSite: (siteId: string) => void
  pushAlert: (a: AlertEvent) => void
  dismissAlert: (id: string) => void
  toggleVisibleMethod: (m: string) => void
  setVisibleMethods: (methods: Set<string>) => void
  setNominalHz: (hz: 50 | 60) => void
  setFreqBand: (b: FreqBand) => void
  setAnalysisStartTs: (ts: number | null) => void
  setWelchPeaks: (peaks: WelchPeak[]) => void
  setWelchPSD: (psd: WelchPSDResult | null) => void
  setModeShapes: (shapes: ModeShape[]) => void
  setPlslScores: (scores: PLSLScore[], oscFreq: number) => void
  clearPlslScores: () => void
  setOnlineModes: (modes: { freq_hz: number; zeta: number; amp: number }[], nUpdates: number) => void
  setCoherences: (c: CoherenceResult[]) => void
  setSpectralEvent: (ev: { rmsHz: number; sites: string[] } | null) => void
  setSelectedModeFreq: (hz: number | null) => void
  // Batches all analysis result updates into a single Zustand set() call to
  // avoid 7 separate subscriber notifications after each analysis response.
  setAnalysisResults: (r: {
    tracks: TrackDTO[]
    windows: WindowResult[]
    welchPeaks: WelchPeak[]
    welchPSD: WelchPSDResult | null
    modeShapes: ModeShape[]
    coherences: CoherenceResult[]
    visibleMethods: Set<string>
  }) => void
}

export const useAppStore = create<AppState>((set, get) => ({
  selectedEvent: null,
  stations: [],
  realtimeFreqs: {},
  tracks: [],
  windows: [],
  analyzing: false,
  hasAnalyzed: false,
  analyzeError: null,
  liveFrames: {},
  waveformSites: [],
  alerts: [],
  visibleMethods: new Set<string>(ALL_METHOD_KEYS),
  nominalHz: 60,
  freqBand: 'full' as FreqBand,
  analysisStartTs: null,
  welchPeaks: [],
  welchPSD: null,
  modeShapes: [],
  plslScores: [],
  plslOscFreq: null,
  coherences: [],
  onlineModes: [],
  onlineUpdates: 0,
  spectralEvent: null,
  selectedModeFreq: null,
  wsConnected: false,
  sttpConnecting: false,
  sttpConnectingSince: 0,

  setWsConnected: (v) => set({ wsConnected: v }),
  setSelectedEvent: (e) => set({ selectedEvent: e, tracks: [], windows: [], hasAnalyzed: false, analyzeError: null }),
  setStations: (s) => set({ stations: s }),
  setTracks: (t) => set({ tracks: t }),
  setWindows: (w) => set({ windows: w }),
  setAnalyzing: (v) => set({ analyzing: v }),
  setHasAnalyzed: (v) => set({ hasAnalyzed: v }),
  setAnalyzeError: (e) => set({ analyzeError: e }),

  applyFreqUpdate: (siteId, freq, vmag, ts) => {
    // Write to module-level circular buffer only — no Zustand set() per frame.
    // realtimeFreqs is flushed to Zustand at 2 Hz by syncLiveFrames, keeping
    // the sidebar up-to-date without 450 Hz subscriber notifications and GC churn.
    pushFrame(siteId, ts, freq, vmag)
  },

  syncLiveFrames: () => {
    if (get().sttpConnecting) {
      // While reconnecting, actively drain any old-server frames that arrive
      // via the WebSocket TCP pipeline. Clearing every tick (500 ms) ensures
      // stale frames never accumulate in _latestFreqs where they could flicker
      // back when the flag clears.
      // Auto-clear after 90 s in case the DataSourcePanel is closed before the
      // connection poll clears the flag (avoids permanent loading state).
      if (Date.now() - get().sttpConnectingSince > 90_000) {
        set({ sttpConnecting: false, liveFrames: snapshotForSites(get().waveformSites), realtimeFreqs: getLatestFreqs() })
      } else {
        clearAllFrames()
        set({ liveFrames: {}, realtimeFreqs: {} })
      }
      return
    }
    set({ liveFrames: snapshotForSites(get().waveformSites), realtimeFreqs: getLatestFreqs() })
  },

  clearLiveBuffer: () => {
    clearAllFrames()
    // Also clear waveformSites so stale site IDs from the old server don't
    // keep the chart scrolling empty — user must re-select from the new server.
    set({ realtimeFreqs: {}, liveFrames: {}, waveformSites: [], sttpConnecting: true, sttpConnectingSince: Date.now() })
  },

  setSttpConnecting: (v) => {
    if (!v) {
      // Final clear: syncLiveFrames already drains every 500 ms while connecting,
      // but do one last wipe here too so the very first post-connecting sync
      // starts with a guaranteed-empty buffer.
      clearAllFrames()
    }
    set({ sttpConnecting: v })
  },

  toggleWaveformSite: (siteId) =>
    set((state) => {
      if (state.waveformSites.includes(siteId)) {
        // Do NOT clearFrames — the CircularBuffer is bounded by MAX_FRAMES and keeps
        // accumulating even when unpinned. Preserving it means re-pinning instantly
        // restores the full 5-minute history instead of starting from scratch.
        return {
          waveformSites: state.waveformSites.filter((s) => s !== siteId),
        }
      }
      if (state.waveformSites.length >= MAX_WAVEFORM_SITES) return {}
      return { waveformSites: [...state.waveformSites, siteId] }
    }),

  pushAlert: (a) =>
    set((state) => ({ alerts: [...state.alerts.slice(-9), a] })),

  dismissAlert: (id) =>
    set((state) => ({ alerts: state.alerts.filter((a) => a.id !== id) })),

  toggleVisibleMethod: (m) =>
    set((state) => {
      const next = new Set(state.visibleMethods)
      if (next.has(m)) {
        if (next.size <= 1) return {} // keep at least one visible
        next.delete(m)
      } else {
        next.add(m)
      }
      return { visibleMethods: next }
    }),

  setVisibleMethods: (methods) => set({ visibleMethods: methods }),

  setNominalHz: (hz) => set({ nominalHz: hz }),
  setFreqBand: (b) => set({ freqBand: b }),
  setAnalysisStartTs: (ts) => set({ analysisStartTs: ts }),
  setWelchPeaks: (peaks) => set({ welchPeaks: peaks }),
  setWelchPSD: (psd) => set({ welchPSD: psd }),
  setModeShapes: (shapes) => set({ modeShapes: shapes }),
  setPlslScores: (scores, oscFreq) => set({ plslScores: scores, plslOscFreq: oscFreq }),
  clearPlslScores: () => set({ plslScores: [], plslOscFreq: null }),
  setOnlineModes: (modes, nUpdates) => {
    pushZetaPoints(modes)
    set({ onlineModes: modes, onlineUpdates: nUpdates })
  },
  setCoherences: (c) => set({ coherences: c }),
  setSpectralEvent: (ev) => set({ spectralEvent: ev }),
  setSelectedModeFreq: (hz) => set({ selectedModeFreq: hz }),
  setAnalysisResults: (r) => set({
    tracks: r.tracks,
    windows: r.windows,
    welchPeaks: r.welchPeaks,
    welchPSD: r.welchPSD,
    modeShapes: r.modeShapes,
    coherences: r.coherences,
    visibleMethods: r.visibleMethods,
    hasAnalyzed: true,
  }),
}))
