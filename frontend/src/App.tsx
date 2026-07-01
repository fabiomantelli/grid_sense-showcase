import { useEffect, useRef, useState, useCallback } from 'react'
import { useQuery } from '@tanstack/react-query'
import { useAppStore } from './store/useAppStore'
import { useWebSocket } from './hooks/useWebSocket'
import { useEdmd } from './hooks/useEdmd'
import { DraggableWindow, type WinState } from './components/DraggableWindow'

import TopBar from './components/TopBar'
import AlertBanner from './components/AlertBanner'
import EventList from './components/EventList'
import SiteGrid from './components/SiteGrid'
import StationMap from './components/Map'
import StreamingWaveform from './components/StreamingWaveform'
import Spectrogram from './components/Spectrogram'
import ModeChart, { ModeTablePanel } from './components/ModeChart'
import MethodSelector from './components/MethodSelector'
import ConsensusBanner from './components/ConsensusBanner'
import SttpHistorical from './components/SttpHistorical'
import WelchPSD from './components/WelchPSD'
import ZetaTrend from './components/ZetaTrend'
import ModeShapeChart from './components/ModeShapeChart'
import SourceLocationPanel from './components/SourceLocationPanel'
import VMDPanel from './components/VMDPanel'
import StabilityDiagram from './components/StabilityDiagram'
import OnlineModeBar from './components/OnlineModeBar'
import EventSummaryCard from './components/EventSummaryCard'
import type { EventSnapshot, Station } from './types'

async function fetchStations(): Promise<Station[]> {
  const res = await fetch('/api/stations')
  if (!res.ok) throw new Error(`${res.status}`)
  const data = await res.json()
  return Array.isArray(data) ? data : []
}

async function fetchEventSnapshot(eventId: number): Promise<EventSnapshot | null> {
  const res = await fetch(`/api/events/${eventId}/tracks`)
  if (!res.ok) return null
  const data = await res.json()
  if (data && typeof data === 'object' && Array.isArray(data.tracks)) {
    return {
      tracks: data.tracks ?? [],
      welch_peaks: data.welch_peaks ?? [],
      welch_psd: data.welch_psd ?? null,
      mode_shapes: data.mode_shapes ?? [],
      coherence: data.coherence ?? [],
    }
  }
  if (Array.isArray(data)) {
    return { tracks: data, welch_peaks: [], welch_psd: null, mode_shapes: [], coherence: [] }
  }
  return null
}

type RightTab = 'waveform' | 'spectrogram' | 'sttp' | 'vmd' | 'stability'
type AnalysisTab = 'chart' | 'table' | 'welch' | 'source' | 'zeta' | 'shape'

// ── Window layout ──────────────────────────────────────────────────────────────
const WINDOW_IDS = ['live-sites', 'events', 'map', 'signal', 'analysis'] as const
type WinId = typeof WINDOW_IDS[number]

function computeWindowDefaults(): Record<WinId, WinState> {
  const VW = typeof window !== 'undefined' ? window.innerWidth : 1440
  // Subtract approximate height of TopBar (48) + OnlineModeBar (36)
  const VH = typeof window !== 'undefined' ? window.innerHeight - 84 : 820
  const P = 8
  const sideW = 260
  const mapW = 420
  const topH = Math.min(420, Math.floor(VH * 0.50))
  const botH = Math.max(200, VH - topH - P * 3)
  const signalW = Math.max(320, VW - sideW - mapW - P * 5)
  return {
    'live-sites': { x: P, y: P, w: sideW, h: topH,               minimized: false, maximized: false },
    'events':     { x: P, y: P + topH + P, w: sideW, h: botH,    minimized: false, maximized: false },
    'map':        { x: P + sideW + P, y: P, w: mapW, h: topH,    minimized: false, maximized: false },
    'signal':     { x: P + sideW + P + mapW + P, y: P, w: signalW, h: topH, minimized: false, maximized: false },
    'analysis':   { x: P + sideW + P, y: P + topH + P, w: mapW + P + signalW, h: botH, minimized: false, maximized: false },
  }
}

export default function App() {
  useWebSocket()
  const selectedEvent    = useAppStore((s) => s.selectedEvent)
  const analyzing        = useAppStore((s) => s.analyzing)
  const liveFrames       = useAppStore((s) => s.liveFrames)
  const waveformSites    = useAppStore((s) => s.waveformSites)
  const visibleMethods   = useAppStore((s) => s.visibleMethods)
  const freqBand         = useAppStore((s) => s.freqBand)
  const setStations       = useAppStore((s) => s.setStations)
  const toggleVisibleMethod = useAppStore((s) => s.toggleVisibleMethod)
  const setFreqBand       = useAppStore((s) => s.setFreqBand)
  const setTracks         = useAppStore((s) => s.setTracks)
  const setWindows        = useAppStore((s) => s.setWindows)
  const setAnalysisStartTs = useAppStore((s) => s.setAnalysisStartTs)
  const setAnalyzing      = useAppStore((s) => s.setAnalyzing)
  const setHasAnalyzed    = useAppStore((s) => s.setHasAnalyzed)
  const setAnalyzeError   = useAppStore((s) => s.setAnalyzeError)
  const setWelchPeaks     = useAppStore((s) => s.setWelchPeaks)
  const setWelchPSD       = useAppStore((s) => s.setWelchPSD)
  const setModeShapes     = useAppStore((s) => s.setModeShapes)
  const clearPlslScores   = useAppStore((s) => s.clearPlslScores)
  const setCoherences     = useAppStore((s) => s.setCoherences)
  const spectralEvent     = useAppStore((s) => s.spectralEvent)
  const setSpectralEvent  = useAppStore((s) => s.setSpectralEvent)
  const { analyze } = useEdmd()
  const [fs] = useState(30)
  const [rightTab, setRightTab] = useState<RightTab>('waveform')
  const [analysisTab, setAnalysisTab] = useState<AnalysisTab>('chart')
  const [autoAnalyze, setAutoAnalyze] = useState(false)
  const [spectrogramSite, setSpectrogramSite] = useState<string | null>(null)
  const [spectralToast, setSpectralToast] = useState<{ rmsHz: number; sites: string[] } | null>(null)
  const lastEventAnalyzedAtRef = useRef(0)
  const [historicalLabel, setHistoricalLabel] = useState<string | null>(null)
  const AUTO_INTERVAL_SEC = 15
  const autoIntervalRef = useRef<ReturnType<typeof setInterval> | null>(null)
  const analyzeLiveRefFn = useRef<() => void>(() => {})
  const lastAnalyzedMaxTsRef = useRef<number>(0)
  const NEW_DATA_MIN_SEC = 60

  // ── Window manager ────────────────────────────────────────────────────────
  const [layoutVersion, setLayoutVersion] = useState(0)
  const [windowOrder, setWindowOrder] = useState<WinId[]>([...WINDOW_IDS])
  const [defaults] = useState(computeWindowDefaults)

  const bringToFront = useCallback((id: WinId) => {
    setWindowOrder((prev) => {
      if (prev[prev.length - 1] === id) return prev
      return [...prev.filter((w) => w !== id), id]
    })
  }, [])

  const zFor = (id: WinId) => 10 + windowOrder.indexOf(id)
  const isFoc = (id: WinId) => windowOrder[windowOrder.length - 1] === id

  const resetLayout = useCallback(() => {
    WINDOW_IDS.forEach((id) => {
      try { localStorage.removeItem(`gs_win_${id}`) } catch {}
    })
    setWindowOrder([...WINDOW_IDS])
    setLayoutVersion((v) => v + 1)
  }, [])

  // ── Data fetching ─────────────────────────────────────────────────────────
  const { data: stations } = useQuery({ queryKey: ['stations'], queryFn: fetchStations })
  useEffect(() => { if (stations) setStations(stations) }, [stations, setStations])

  const { data: eventSnapshot, isLoading: snapshotLoading } = useQuery({
    queryKey: ['eventSnapshot', selectedEvent?.id],
    queryFn: () => selectedEvent ? fetchEventSnapshot(selectedEvent.id) : Promise.resolve(null),
    enabled: !!selectedEvent,
  })
  useEffect(() => {
    if (selectedEvent && eventSnapshot && eventSnapshot.tracks.length > 0) {
      setTracks(eventSnapshot.tracks)
      setWindows([])
      setWelchPeaks(eventSnapshot.welch_peaks ?? [])
      setWelchPSD(eventSnapshot.welch_psd ?? null)
      setModeShapes(eventSnapshot.mode_shapes ?? [])
      setCoherences(eventSnapshot.coherence ?? [])
      setHasAnalyzed(true)
    }
  }, [selectedEvent, eventSnapshot]) // eslint-disable-line react-hooks/exhaustive-deps

  const LIVE_MIN_SPAN_SEC = 70  // WindowSec(60) + 1×StepSec(10) → guarantees ≥2 analysis windows

  function liveSpanSec(frames: { ts: number }[]): number {
    if (frames.length < 2) return 0
    return frames[frames.length - 1].ts - frames[0].ts
  }

  const qualifyingSites = waveformSites.filter((s) => liveSpanSec(liveFrames[s] ?? []) >= LIVE_MIN_SPAN_SEC)
  const canAnalyzeLive = qualifyingSites.length >= 2

  const ANALYSIS_SEC = 120

  const handleAnalyzeLive = () => {
    const qualifying = waveformSites
      .map((s) => ({ s, frames: liveFrames[s] ?? [] }))
      .filter(({ frames }) => liveSpanSec(frames) >= LIVE_MIN_SPAN_SEC)
    if (qualifying.length < 2) return

    const trimmed = qualifying.map(({ s, frames: f }) => {
      const siteLatest = f.length > 0 ? f[f.length - 1].ts : 0
      const cutoff = siteLatest - ANALYSIS_SEC
      const slice = f.filter((fr) => fr.ts >= cutoff)
      return { s, frames: slice.length >= 2 ? slice : f }
    })

    const ref = trimmed[0].frames
    const spanSec = ref[ref.length - 1].ts - ref[0].ts
    const rawFs = spanSec > 0 ? Math.max(1, Math.round(ref.length / spanSec)) : 1
    const downsampleStep = rawFs <= 30 ? 1 : Math.ceil(rawFs / 30)
    const estFs = Math.round(rawFs / downsampleStep)

    const channels = trimmed.map(({ frames: f }) => {
      if (downsampleStep <= 1) return f.map((fr) => fr.freq)
      return f.filter((_, i) => i % downsampleStep === 0).map((fr) => fr.freq)
    })

    const currentMaxTs = trimmed.reduce(
      (max, { frames: f }) => (f.length > 0 ? Math.max(max, f[f.length - 1].ts) : max),
      0,
    )
    if (currentMaxTs - lastAnalyzedMaxTsRef.current < NEW_DATA_MIN_SEC) return
    lastAnalyzedMaxTsRef.current = currentMaxTs

    console.info(`[live] sites=${trimmed.length} rawFs=${rawFs} estFs=${estFs} samples=${channels[0].length} span=${spanSec.toFixed(0)}s`)
    const siteIds = trimmed.map(({ s }) => s)

    const startTs = trimmed.reduce(
      (min, { frames: f }) => (f.length > 0 ? Math.min(min, f[0].ts) : min),
      Infinity,
    )
    setAnalysisStartTs(isFinite(startTs) ? startTs : null)
    analyze(channels, estFs, 'all', { min_windows: 2 }, siteIds)
  }

  const handleRunAnalysis = () => {
    if (historicalLabel || selectedEvent) return
    if (!canAnalyzeLive) return
    lastAnalyzedMaxTsRef.current = 0
    handleAnalyzeLive()
  }

  const handleReturnToLive = () => {
    setHistoricalLabel(null)
    useAppStore.getState().setSelectedEvent(null)
    setTracks([])
    setWindows([])
    setAnalysisStartTs(null)
    setWelchPeaks([])
    setWelchPSD(null)
    setModeShapes([])
    setCoherences([])
    clearPlslScores()
    setHasAnalyzed(false)
    setAnalyzeError(null)
    setAnalyzing(false)
  }

  useEffect(() => {
    analyzeLiveRefFn.current = () => {
      if (!analyzing && canAnalyzeLive && !historicalLabel) handleAnalyzeLive()
    }
  })

  const handleEventAnalyze = useCallback(() => {
    if (analyzing || !canAnalyzeLive || historicalLabel || selectedEvent) return
    const now = Date.now() / 1000
    if (now - lastEventAnalyzedAtRef.current < 30) return
    lastEventAnalyzedAtRef.current = now
    lastAnalyzedMaxTsRef.current = 0
    handleAnalyzeLive()
  }, [analyzing, canAnalyzeLive, historicalLabel, selectedEvent]) // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    if (!spectralEvent) return
    const ev = spectralEvent
    setSpectralEvent(null)
    setSpectralToast(ev)
    setTimeout(() => setSpectralToast(null), 6000)
    handleEventAnalyze()
  }, [spectralEvent]) // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    if (historicalLabel) setAutoAnalyze(false)
  }, [historicalLabel])

  useEffect(() => {
    if (autoAnalyze && !selectedEvent && !historicalLabel) {
      analyzeLiveRefFn.current()
      autoIntervalRef.current = setInterval(() => {
        analyzeLiveRefFn.current()
      }, AUTO_INTERVAL_SEC * 1000)
    } else {
      if (autoIntervalRef.current) {
        clearInterval(autoIntervalRef.current)
        autoIntervalRef.current = null
      }
    }
    return () => {
      if (autoIntervalRef.current) {
        clearInterval(autoIntervalRef.current)
        autoIntervalRef.current = null
      }
    }
  }, [autoAnalyze, selectedEvent])

  useEffect(() => {
    if (selectedEvent) {
      setAutoAnalyze(false)
      setHistoricalLabel(null)
    }
  }, [selectedEvent])

  const canRun = !analyzing && !historicalLabel && !selectedEvent && canAnalyzeLive
  const bestSpanSec = waveformSites.reduce((max, s) => Math.max(max, liveSpanSec(liveFrames[s] ?? [])), 0)
  const runLabel = analyzing ? 'Analyzing…'
    : canAnalyzeLive ? `▶ Run All ×${qualifyingSites.length}`
    : bestSpanSec > 0 ? `▶ (${Math.ceil(LIVE_MIN_SPAN_SEC - bestSpanSec)}s…)`
    : '▶ Run All'

  // ── Spectrogram signal ─────────────────────────────────────────────────────
  const isGlobalBand = freqBand === 'inter-area' || freqBand === 'local'
  const activeLiveSite = (spectrogramSite && waveformSites.includes(spectrogramSite))
    ? spectrogramSite
    : waveformSites[0] ?? null

  const SPECTROGRAM_WINDOW_SEC = 300
  const globalLatestTs = waveformSites.reduce((max, s) => {
    const sf = liveFrames[s] ?? []
    return sf.length > 0 ? Math.max(max, sf[sf.length - 1].ts) : max
  }, 0)
  const spectrogramCutoff = globalLatestTs > 0 ? globalLatestTs - SPECTROGRAM_WINDOW_SEC : 0

  let spectrogramSignal: number[] = []
  let spectrogramFsEff = fs
  let spectrogramStartTs: number | undefined
  let spectrogramLabel = ''

  if (isGlobalBand && waveformSites.length > 0) {
    const perSiteWindowed = waveformSites
      .map((s) => (liveFrames[s] ?? []).filter((f) => f.ts >= spectrogramCutoff))
      .filter((frames) => frames.length >= 2)
    if (perSiteWindowed.length > 0) {
      const minLen = Math.min(...perSiteWindowed.map((f) => f.length))
      const aligned = perSiteWindowed.map((f) => f.slice(f.length - minLen))
      spectrogramSignal = Array.from({ length: minLen }, (_, i) =>
        aligned.reduce((sum, frames) => sum + frames[i].freq, 0) / aligned.length
      )
      const ref = aligned[0]
      const refSpan = ref.length >= 2 ? ref[ref.length - 1].ts - ref[0].ts : 0
      spectrogramFsEff = refSpan > 0 ? Math.max(1, Math.round(ref.length / refSpan)) : fs
      spectrogramStartTs = ref[0].ts
      spectrogramLabel = `Avg ${perSiteWindowed.length} PMUs · ${minLen} samples · ~${spectrogramFsEff} Hz`
    }
  } else {
    const allSiteFrames = activeLiveSite ? liveFrames[activeLiveSite] ?? [] : []
    const windowedSiteFrames = allSiteFrames.filter((f) => f.ts >= spectrogramCutoff)
    const span = windowedSiteFrames.length >= 2
      ? windowedSiteFrames[windowedSiteFrames.length - 1].ts - windowedSiteFrames[0].ts
      : 0
    spectrogramFsEff = span > 0 ? Math.max(1, Math.round(windowedSiteFrames.length / span)) : fs
    spectrogramSignal = windowedSiteFrames.map((f) => f.freq)
    spectrogramStartTs = windowedSiteFrames.length > 0 ? windowedSiteFrames[0].ts : undefined
    spectrogramLabel = activeLiveSite
      ? `Live — ${activeLiveSite} · ${spectrogramSignal.length} samples · ~${spectrogramFsEff} Hz`
      : ''
  }

  return (
    <div style={{ display: 'flex', flexDirection: 'column', height: '100vh', overflow: 'hidden', background: '#0b0f1a' }}>

      {/* Spectral event toast */}
      {spectralToast && (
        <div style={{
          position: 'fixed', top: 52, right: 12, zIndex: 9999,
          background: '#1c1008', border: '1px solid #f97316',
          borderRadius: 6, padding: '7px 14px',
          color: '#fdba74', fontSize: 11, maxWidth: 340,
          boxShadow: '0 4px 16px rgba(0,0,0,0.5)',
          animation: 'fadein 0.25s ease',
        }}>
          <span style={{ color: '#fb923c', marginRight: 6, fontWeight: 700 }}>⚡</span>
          Spectral event detected — Δf RMS {spectralToast.rmsHz.toFixed(3)} Hz
          {' · '}{spectralToast.sites.slice(0, 3).join(', ')}{spectralToast.sites.length > 3 ? ` +${spectralToast.sites.length - 3}` : ''}
          {' — '}
          <span style={{ color: '#94a3b8' }}>auto-analyzing…</span>
        </div>
      )}

      <TopBar />
      <OnlineModeBar />

      {/* Offline Analysis banner */}
      {(historicalLabel || selectedEvent) && (
        <div style={{
          display: 'flex', alignItems: 'center', gap: 10,
          padding: '5px 14px', flexShrink: 0,
          background: 'rgba(245,158,11,0.07)',
          borderBottom: '1px solid rgba(245,158,11,0.2)',
        }}>
          <span style={{
            fontSize: 10, fontWeight: 700, letterSpacing: '0.08em',
            padding: '2px 8px', borderRadius: 4,
            background: 'rgba(245,158,11,0.15)', color: '#fbbf24',
            border: '1px solid rgba(245,158,11,0.35)', flexShrink: 0,
          }}>
            OFFLINE ANALYSIS
          </span>
          <span style={{ fontSize: 11, color: '#94a3b8' }}>
            {historicalLabel ? `STTP window: ${historicalLabel}` : `Historical event #${selectedEvent!.id} — ${selectedEvent!.label || selectedEvent!.severity}`}
          </span>
          <span style={{ marginLeft: 'auto', display: 'flex', alignItems: 'center', gap: 6 }}>
            <span style={{ width: 6, height: 6, borderRadius: '50%', background: '#22c55e', flexShrink: 0, animation: 'pulse 1.5s ease-in-out infinite' }} />
            <span style={{ fontSize: 10, color: '#64748b' }}>Live telemetry buffering in background — alerts remain active</span>
          </span>
        </div>
      )}

      {/* ── Windowed canvas ─────────────────────────────────────────────────── */}
      <div style={{ flex: 1, position: 'relative', overflow: 'hidden' }}>

        {/* Reset Layout button */}
        <ResetBtn onClick={resetLayout} />

        {/* ── Live Telemetry Sites ─────────────────────────────────────────── */}
        <DraggableWindow
          key={`ls-${layoutVersion}`}
          id="live-sites"
          title="Live Telemetry Sites"
          defaultState={defaults['live-sites']}
          zIndex={zFor('live-sites')}
          isFocused={isFoc('live-sites')}
          onFocus={() => bringToFront('live-sites')}
          minW={220} minH={200}
        >
          <div style={{ flex: 1, overflow: 'auto' }}>
            <SiteGrid />
          </div>
        </DraggableWindow>

        {/* ── Historical Events / Event Summary ────────────────────────────── */}
        <DraggableWindow
          key={`ev-${layoutVersion}`}
          id="events"
          title={selectedEvent ? `Event #${selectedEvent.id}` : 'Historical Events'}
          defaultState={defaults['events']}
          zIndex={zFor('events')}
          isFocused={isFoc('events')}
          onFocus={() => bringToFront('events')}
          minW={220} minH={150}
        >
          <div style={{ flex: 1, overflow: 'auto' }}>
            {selectedEvent
              ? snapshotLoading
                ? (
                  <div style={{ display: 'flex', flexDirection: 'column', alignItems: 'center', justifyContent: 'center', height: '100%', gap: 10, color: '#475569' }}>
                    <div style={{ width: 22, height: 22, border: '2px solid #1e2d45', borderTopColor: '#00d4ff', borderRadius: '50%', animation: 'spin 0.8s linear infinite' }} />
                    <span style={{ fontSize: 11 }}>Loading event…</span>
                  </div>
                )
                : <EventSummaryCard event={selectedEvent} tracks={eventSnapshot?.tracks ?? []} />
              : <EventList />
            }
          </div>
        </DraggableWindow>

        {/* ── Grid Status Map ──────────────────────────────────────────────── */}
        <DraggableWindow
          key={`map-${layoutVersion}`}
          id="map"
          title="Grid Status Map"
          defaultState={defaults['map']}
          zIndex={zFor('map')}
          isFocused={isFoc('map')}
          onFocus={() => bringToFront('map')}
          minW={300} minH={200}
        >
          <div style={{ flex: 1, overflow: 'hidden' }}>
            <StationMap />
          </div>
        </DraggableWindow>

        {/* ── Signal Analysis (tabbed) ─────────────────────────────────────── */}
        <DraggableWindow
          key={`sig-${layoutVersion}`}
          id="signal"
          title="Signal Analysis"
          defaultState={defaults['signal']}
          zIndex={zFor('signal')}
          isFocused={isFoc('signal')}
          onFocus={() => bringToFront('signal')}
          minW={300} minH={200}
        >
          {/* Tab bar */}
          <div style={{ display: 'flex', borderBottom: '1px solid #1a2236', background: '#0d1526', flexShrink: 0 }}>
            {([
              { key: 'waveform',    label: 'Live Waveform' },
              { key: 'spectrogram', label: 'Spectrogram' },
              { key: 'sttp',        label: 'STTP Historical' },
              { key: 'vmd',         label: 'VMD' },
              { key: 'stability',   label: 'Pole Map' },
            ] as { key: RightTab; label: string }[]).map(({ key, label }) => (
              <button
                key={key}
                onClick={() => setRightTab(key)}
                style={{
                  padding: '7px 14px',
                  background: 'transparent',
                  border: 'none',
                  borderBottom: rightTab === key ? '2px solid #00d4ff' : '2px solid transparent',
                  color: rightTab === key ? '#00d4ff' : '#64748b',
                  cursor: 'pointer',
                  fontSize: 12,
                  fontWeight: rightTab === key ? 600 : 400,
                }}
              >
                {label}
              </button>
            ))}
          </div>

          {/* Tab content */}
          <div style={{ flex: 1, overflow: 'hidden', padding: 8 }}>
            <div style={{ height: '100%', display: rightTab === 'waveform' ? 'block' : 'none' }}>
              <StreamingWaveform isActive={rightTab === 'waveform'} />
            </div>
            {rightTab === 'sttp' && (
              <SttpHistorical onLoaded={(label) => setHistoricalLabel(label)} />
            )}
            {rightTab === 'vmd' && (
              <VMDPanel signal={spectrogramSignal} fs={spectrogramFsEff} sourceLabel={spectrogramLabel} />
            )}
            {rightTab === 'stability' && <StabilityDiagram />}
            {rightTab === 'spectrogram' && (
              <div style={{ display: 'flex', flexDirection: 'column', height: '100%', gap: 6 }}>
                {!selectedEvent && waveformSites.length >= 2 && (
                  <div style={{ display: 'flex', gap: 4, flexShrink: 0, alignItems: 'center' }}>
                    {isGlobalBand ? (
                      <>
                        <span style={{ fontSize: 10, color: '#64748b' }}>Spatial:</span>
                        <span style={{ fontSize: 10, padding: '2px 8px', background: 'rgba(0,212,255,0.12)', border: '1px solid rgba(0,212,255,0.35)', borderRadius: 4, color: '#00d4ff', fontWeight: 600 }}>
                          Avg {waveformSites.length} PMUs
                        </span>
                      </>
                    ) : (
                      <>
                        <span style={{ fontSize: 10, color: '#64748b' }}>PMU:</span>
                        {waveformSites.map((s) => {
                          const active = s === activeLiveSite
                          return (
                            <button
                              key={s}
                              onClick={() => setSpectrogramSite(s)}
                              style={{
                                padding: '2px 8px',
                                background: active ? 'rgba(0,212,255,0.15)' : '#111827',
                                color: active ? '#00d4ff' : '#64748b',
                                border: `1px solid ${active ? '#00d4ff' : '#1e2d45'}`,
                                borderRadius: 4, cursor: 'pointer', fontSize: 11,
                                fontWeight: active ? 600 : 400,
                              }}
                            >
                              {s}
                            </button>
                          )
                        })}
                      </>
                    )}
                  </div>
                )}
                <div style={{ flex: 1, minHeight: 0 }}>
                  <Spectrogram signal={spectrogramSignal} fs={spectrogramFsEff} sourceLabel={spectrogramLabel} startTs={spectrogramStartTs} />
                </div>
              </div>
            )}
          </div>
        </DraggableWindow>

        {/* ── Modal Analysis ───────────────────────────────────────────────── */}
        <DraggableWindow
          key={`an-${layoutVersion}`}
          id="analysis"
          title="Modal Analysis"
          defaultState={defaults['analysis']}
          zIndex={zFor('analysis')}
          isFocused={isFoc('analysis')}
          onFocus={() => bringToFront('analysis')}
          minW={400} minH={200}
        >
          {/* Row 1: badge + action buttons */}
          <div style={{
            display: 'flex', alignItems: 'center', gap: 8,
            padding: '5px 12px', borderBottom: '1px solid #1a2236',
            background: '#0d1526', flexShrink: 0,
          }}>
            {(historicalLabel || selectedEvent) && (
              <span style={{
                fontSize: 10, padding: '2px 7px',
                background: 'rgba(251,191,36,0.12)',
                border: '1px solid #92400e',
                borderRadius: 4, color: '#fbbf24',
                whiteSpace: 'nowrap', flexShrink: 0,
              }}>
                {historicalLabel ? `STTP · ${historicalLabel}` : `Event #${selectedEvent!.id}`}
              </span>
            )}

            <div style={{ marginLeft: 'auto', display: 'flex', alignItems: 'center', gap: 6 }}>
              {historicalLabel || selectedEvent ? (
                <button
                  onClick={handleReturnToLive}
                  style={{
                    padding: '4px 14px',
                    background: '#111827', color: '#00d4ff',
                    border: '1px solid #00d4ff',
                    borderRadius: 5, cursor: 'pointer',
                    fontSize: 12, fontWeight: 600,
                  }}
                >
                  ↩ Return to Live
                </button>
              ) : (
                <>
                  {!selectedEvent && (
                    <button
                      onClick={() => setAutoAnalyze((v) => !v)}
                      disabled={!canAnalyzeLive && !autoAnalyze}
                      title={
                        !canAnalyzeLive && !autoAnalyze
                          ? `Wait for ≥2 live sites with ${LIVE_MIN_SPAN_SEC}s of data`
                          : autoAnalyze
                            ? 'Auto-analysis active — click to stop'
                            : 'Auto: re-run analysis every 15s'
                      }
                      style={{
                        padding: '3px 10px',
                        background: autoAnalyze ? 'rgba(0,212,255,0.15)' : '#111827',
                        color: autoAnalyze ? '#00d4ff' : (canAnalyzeLive ? '#64748b' : '#374151'),
                        border: `1px solid ${autoAnalyze ? '#00d4ff' : '#1e2d45'}`,
                        borderRadius: 5,
                        cursor: canAnalyzeLive || autoAnalyze ? 'pointer' : 'not-allowed',
                        fontSize: 11, fontWeight: autoAnalyze ? 700 : 400,
                        display: 'flex', alignItems: 'center', gap: 4,
                      }}
                    >
                      {autoAnalyze && (
                        <span style={{ width: 6, height: 6, borderRadius: '50%', background: '#00d4ff', animation: 'pulse 1.4s ease-in-out infinite', display: 'inline-block', flexShrink: 0 }} />
                      )}
                      Auto {autoAnalyze ? 'ON' : 'OFF'}
                    </button>
                  )}
                  <button
                    onClick={handleRunAnalysis}
                    disabled={!canRun || analyzing}
                    title={!canRun && !analyzing ? `Select an event or wait for ≥2 live sites with ${LIVE_MIN_SPAN_SEC}s of data` : undefined}
                    style={{
                      padding: '4px 14px',
                      background: canRun && !analyzing ? '#0099bb' : '#1a2236',
                      color: canRun && !analyzing ? '#fff' : '#64748b',
                      border: 'none', borderRadius: 5,
                      cursor: canRun && !analyzing ? 'pointer' : 'not-allowed',
                      fontSize: 12, fontWeight: 600,
                    }}
                  >
                    {runLabel ?? '▶ Run All'}
                  </button>
                </>
              )}
            </div>
          </div>

          {/* Row 2: method chips + frequency band selector */}
          <div style={{
            padding: '4px 12px', borderBottom: '1px solid #1a2236',
            background: '#0d1526', flexShrink: 0,
            display: 'flex', alignItems: 'center', gap: 8,
          }}>
            <MethodSelector
              chipsOnly
              visibleMethods={visibleMethods}
              onToggle={toggleVisibleMethod}
              freqBand={freqBand}
              isHistorical={!!(historicalLabel || selectedEvent)}
            />
            <div style={{ marginLeft: 'auto', display: 'flex', alignItems: 'center', gap: 4 }}>
              <span style={{ fontSize: 10, color: '#64748b', marginRight: 2, whiteSpace: 'nowrap' }}>Band:</span>
              {([
                { key: 'inter-area', label: 'Inter-Area', title: '0.1 – 0.7 Hz — inter-area oscillations (60 s window, 10 s step)' },
                { key: 'local',      label: 'Local',      title: '0.7 – 3.0 Hz — local machine & PSS modes (30 s window)' },
                { key: 'sub-sync',   label: 'Sub-sync',   title: '3 – 30 Hz — SSCI / IBR / torsional — 4 s window' },
                { key: 'full',       label: 'All Bands',  title: '0.1 – 30 Hz — runs all methods across all bands in parallel' },
              ] as const).map(({ key, label, title }) => (
                <button
                  key={key}
                  onClick={() => setFreqBand(key)}
                  title={title}
                  style={{
                    padding: '2px 8px',
                    background: freqBand === key ? 'rgba(0,212,255,0.15)' : '#111827',
                    color: freqBand === key ? '#00d4ff' : '#64748b',
                    border: `1px solid ${freqBand === key ? '#00d4ff' : '#1e2d45'}`,
                    borderRadius: 4, cursor: 'pointer',
                    fontSize: 11, fontWeight: freqBand === key ? 600 : 400,
                  }}
                >
                  {label}
                </button>
              ))}
            </div>
          </div>

          {/* Consensus banner */}
          <ConsensusBanner />

          {/* Analysis sub-tabs */}
          <div style={{
            display: 'flex', gap: 0, padding: '0 8px',
            borderBottom: '1px solid #1a2236', background: '#0a1120', flexShrink: 0,
          }}>
            {([
              { key: 'chart',  label: 'Charts',    title: 'Mode frequency & damping tracks + KMSCI' },
              { key: 'table',  label: 'Table',     title: 'Mode track summary: freq, damping, CI, alert status' },
              { key: 'welch',  label: 'Welch PSD', title: 'Welch power spectral density — spectral ground truth' },
              { key: 'source', label: 'Source',    title: 'Phase Lead Source Location — forced oscillation origin' },
              { key: 'zeta',   label: 'ζ Trend',   title: 'Damping trend per analysis window (Per Run or Continuous CI)' },
              { key: 'shape',  label: 'Shape',     title: 'Mode shape: spatial amplitude & phase distribution across PMU sites' },
            ] as { key: AnalysisTab; label: string; title: string }[]).map(({ key, label, title }) => (
              <button
                key={key}
                onClick={() => setAnalysisTab(key)}
                title={title}
                style={{
                  padding: '5px 10px',
                  background: 'transparent',
                  color: analysisTab === key ? '#00d4ff' : '#64748b',
                  border: 'none',
                  borderBottom: analysisTab === key ? '2px solid #00d4ff' : '2px solid transparent',
                  cursor: 'pointer',
                  fontSize: 11, fontWeight: analysisTab === key ? 600 : 400,
                  whiteSpace: 'nowrap',
                }}
              >
                {label}
              </button>
            ))}
          </div>

          {/* Tab content */}
          <div style={{ flex: 1, overflow: 'hidden', padding: 8, minHeight: 0 }}>
            {analysisTab === 'chart'  && <ModeChart />}
            {analysisTab === 'table'  && <ModeTablePanel />}
            {analysisTab === 'welch'  && <WelchPSD />}
            {analysisTab === 'source' && <SourceLocationPanel />}
            {analysisTab === 'zeta'   && <ZetaTrend />}
            {analysisTab === 'shape'  && <ModeShapeChart />}
          </div>
        </DraggableWindow>

      </div>
      {/* ─────────────────────────────────────────────────────────────────────── */}

      <AlertBanner />
    </div>
  )
}

// Small floating button that resets window positions to the default layout.
function ResetBtn({ onClick }: { onClick: () => void }) {
  const [hov, setHov] = useState(false)
  return (
    <button
      onClick={onClick}
      onMouseEnter={() => setHov(true)}
      onMouseLeave={() => setHov(false)}
      title="Reset all windows to the default layout"
      style={{
        position: 'absolute',
        bottom: 10,
        right: 10,
        zIndex: 9999,
        padding: '4px 11px',
        background: hov ? '#111827' : 'rgba(11,15,26,0.75)',
        border: `1px solid ${hov ? '#334155' : '#1e2d45'}`,
        borderRadius: 5,
        color: hov ? '#64748b' : '#334155',
        fontSize: 10,
        letterSpacing: '0.05em',
        cursor: 'pointer',
        backdropFilter: 'blur(6px)',
        transition: 'all 0.18s ease',
      }}
    >
      ⊞ Reset Layout
    </button>
  )
}
