export interface Station {
  id: string
  name: string
  lat: number
  lon: number
  region: string
  source: string
}

export interface Event {
  id: number
  start_time: string
  end_time: string
  station_id: string
  source: string
  label: string
  severity: 'NORMAL' | 'MARGINAL' | 'LOW_DAMP' | 'UNSTABLE'
}

export interface PMURecord {
  time: string
  station_id: string
  voltage_mag: number
  voltage_ang: number
  freq_hz: number
  power_p: number
  power_q: number
}

export interface Mode {
  freq_hz: number
  zeta: number
  amp: number
}

export interface WindowResult {
  time_sec: number
  modes: Mode[]
}

export interface TrackDTO {
  times: number[]
  freqs: number[]
  zetas: number[]
  amps: number[]
  kmscis: number[]
  alert: '' | 'MARGINAL' | 'LOW_DAMP' | 'UNSTABLE'
  method: 'edmd' | 'mp' | 'prony' | 'ssi' | 'bopdmd' | 'era' | 'esprit' | 'fdd' | 'hodmd' | 'spdmd'
  freq_band: string
  trend: 'stable' | 'degrading' | 'improving'
  min_zeta: number
  num_windows: number
  freq_ci_lo?: number[]
  freq_ci_hi?: number[]
  zeta_ci_lo?: number[]
  zeta_ci_hi?: number[]
}

export interface WelchPeak {
  freq_hz: number
  power: number // normalized 0–1 relative to strongest peak
}

export interface WelchPSDResult {
  freq_hz: number[]
  psd_db: number[]
  peaks: WelchPeak[]
}

export interface ModeShapeEntry {
  site_id: string
  amp_norm: number
  phase_rad: number
  in_phase: boolean
}

export interface ModeShape {
  freq_hz: number
  sites: ModeShapeEntry[]
  forcing_index: number
  forcing_type: 'natural' | 'forced' | 'unknown'
}

export interface AnalyzeResponse {
  windows: WindowResult[]
  tracks: TrackDTO[]
  welch_peaks?: WelchPeak[]
  welch_psd?: WelchPSDResult
  mode_shapes?: ModeShape[]
  coherence?: CoherenceResult[]
  saved_event_id?: number
  skipped_methods?: string[]  // methods skipped by adaptive selection (window too short for f_floor)
}

/** Emitted by the backend when sustained Δfreq RMS exceeds the oscillation threshold */
export interface SpectralEvent {
  type: 'spectral_event'
  rms_hz: number
  sites: string[]
}

export interface EdmdConfig {
  window_sec?: number
  step_sec?: number
  f_max?: number
  f_floor?: number
  zeta_max?: number
  track_tol?: number
  min_windows?: number
  use_detrend?: boolean
  use_norm?: boolean
  use_butter?: boolean
  butter_ord?: number
  res_thr?: number
}

export interface RealtimeMessage {
  type: 'freq_update' | 'alert' | 'mode_update'
  station_id?: string
  freq_hz?: number
  vmag?: number
  lat?: number
  lon?: number
  region?: string
  timestamp?: number
}

/** Live telemetry frame from Rust broker (via Go WebSocket hub) */
export interface TelemetryFrame {
  type: 'freq_update'
  site_id: string
  freq: number
  vmag: number
  lat: number
  lon: number
  region: string
  ts: number
}

/** Site metadata returned by GET /api/sites (proxied from Rust broker) */
export interface Site {
  site_id: string
  lat: number
  lon: number
  region: string
  last_freq: number
  frame_count: number
  connected_since_secs: number
}

/** Spectrogram result from POST /api/spectrogram */
export interface SpectrogramResult {
  times: number[]
  freqs: number[]
  power_db: number[][]
}

/** Alert raised by EDMD mode tracking */
export interface AlertEvent {
  id: string
  site_id: string
  freq_hz: number
  zeta_pct: number
  alert: 'MARGINAL' | 'LOW_DAMP' | 'UNSTABLE'
  ts: number
}

/** Response from POST /api/vmd */
export interface VMDResponse {
  imfs: number[][]        // [K][N] time-domain modes
  center_freqs: number[]  // Hz per mode, sorted ascending
}

/** Phase-lead score for one PMU site (source location result) */
export interface PLSLScore {
  site_id: string
  score: number      // normalised [-1, 1]; positive = source, negative = sink
  type: 'source' | 'sink' | 'neutral'
  lat: number
  lon: number
  phase_deg: number  // mean phase lead in degrees across all site pairs
}

/** Response from POST /api/plsl */
export interface PLSLResponse {
  scores: PLSLScore[]
  osc_freq_hz: number
  n_sites: number
}

/** Magnitude-squared coherence between two PMU sites. MSC ≥ 0.7 → spatially coherent mode. */
export interface CoherenceResult {
  freq_hz: number[]
  msc: number[]     // MSC(f) ∈ [0, 1]
  site_a: string
  site_b: string
}

/** Full analysis snapshot stored as JSONB in events.analysis_snapshot */
export interface EventSnapshot {
  tracks: TrackDTO[]
  welch_peaks: WelchPeak[]
  welch_psd: WelchPSDResult | null
  mode_shapes: ModeShape[]
  coherence: CoherenceResult[]
}

/** Real-time Online DMD mode update emitted by the broker client */
export interface OnlineModeUpdate {
  type: 'online_mode_update'
  modes: { freq_hz: number; zeta: number; amp: number }[]
  t: number
  n_updates: number
}
