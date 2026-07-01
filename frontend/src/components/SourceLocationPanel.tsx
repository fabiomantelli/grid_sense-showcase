import { useState } from 'react'
import { useAppStore } from '../store/useAppStore'
import { getFrames } from '../store/liveBuffer'
import type { PLSLResponse, PLSLScore } from '../types'

const SCORE_BAR_WIDTH = 80

function ScoreBar({ score }: { score: number }) {
  const pct = Math.abs(score) * 100
  const color = score > 0.15 ? '#ef4444' : score < -0.15 ? '#3b82f6' : '#6b7280'
  const left = score < 0 ? `${50 - pct / 2}%` : '50%'
  return (
    <div style={{ position: 'relative', width: SCORE_BAR_WIDTH, height: 8, background: '#1e2d45', borderRadius: 4, overflow: 'hidden' }}>
      <div style={{ position: 'absolute', top: 0, left: '50%', width: 1, height: '100%', background: '#374151' }} />
      <div style={{
        position: 'absolute', top: 0, left, width: `${pct / 2}%`, height: '100%',
        background: color, borderRadius: 4, transition: 'width 0.3s',
      }} />
    </div>
  )
}

function TypeBadge({ type }: { type: PLSLScore['type'] }) {
  const cfg = type === 'source'
    ? { bg: 'rgba(239,68,68,0.15)', border: 'rgba(239,68,68,0.5)', color: '#ef4444', label: '⚡ SOURCE' }
    : type === 'sink'
    ? { bg: 'rgba(59,130,246,0.15)', border: 'rgba(59,130,246,0.5)', color: '#3b82f6', label: '↓ SINK' }
    : { bg: 'rgba(107,114,128,0.12)', border: 'rgba(107,114,128,0.4)', color: '#6b7280', label: '~ NEUTRAL' }
  return (
    <span style={{
      fontSize: 9, padding: '1px 5px', borderRadius: 3, fontWeight: 600,
      letterSpacing: '0.04em', background: cfg.bg, border: `1px solid ${cfg.border}`, color: cfg.color,
    }}>
      {cfg.label}
    </span>
  )
}

export default function SourceLocationPanel() {
  const welchPeaks   = useAppStore((s) => s.welchPeaks)
  const waveformSites = useAppStore((s) => s.waveformSites)
  const selectedEvent = useAppStore((s) => s.selectedEvent)
  const plslScores   = useAppStore((s) => s.plslScores)
  const plslOscFreq  = useAppStore((s) => s.plslOscFreq)
  const setPlslScores = useAppStore((s) => s.setPlslScores)
  const clearPlslScores = useAppStore((s) => s.clearPlslScores)
  const stations     = useAppStore((s) => s.stations)

  const [oscFreq, setOscFreq] = useState<string>('')
  const [halfBand, setHalfBand] = useState<string>('0.05')
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState<string | null>(null)

  // 120 s window — same cap used by live analysis; sufficient for CPSD at ≥0.1 Hz
  const PLSL_WINDOW_SEC = 120

  // Collect site data: prefer live frames, fall back to nothing.
  // Trims to the last PLSL_WINDOW_SEC and downsamples to ≤30 Hz to bound payload
  // size regardless of how many live frames have accumulated.
  function buildSiteData(): { site_id: string; lat: number; lon: number; freq: number[] }[] {
    if (selectedEvent) return []
    return waveformSites.flatMap((siteId) => {
      const all = getFrames(siteId)
      if (all.length < 10) return []
      const cutoff = all[all.length - 1].ts - PLSL_WINDOW_SEC
      const windowed = all.filter((f) => f.ts >= cutoff)
      if (windowed.length < 10) return []
      // Estimate native fs, then compute downsample step so effective fs ≤ 30 Hz
      const span = windowed[windowed.length - 1].ts - windowed[0].ts
      const rawFs = span > 0 ? Math.round(windowed.length / span) : 30
      const step = rawFs <= 30 ? 1 : Math.ceil(rawFs / 30)
      const freq = windowed.filter((_, i) => i % step === 0).map((f) => f.freq)
      const st = stations.find((s) => s.id === siteId)
      return [{ site_id: siteId, lat: st?.lat ?? 0, lon: st?.lon ?? 0, freq }]
    })
  }

  // Estimate effective fs (after downsampling) from the first live site
  function estimateFs(): number {
    const first = waveformSites[0]
    const all = getFrames(first)
    if (all.length < 2) return 30
    const span = all[all.length - 1].ts - all[0].ts
    if (span <= 0) return 30
    const rawFs = Math.max(1, Math.round(all.length / span))
    return Math.min(rawFs, 30)
  }

  async function handleRun() {
    const freq = parseFloat(oscFreq) || welchPeaks[0]?.freq_hz
    if (!freq || freq <= 0) {
      setError('Selecione ou insira uma frequência de oscilação válida.')
      return
    }
    const band = parseFloat(halfBand) || 0.05
    const siteData = buildSiteData()
    if (siteData.length < 2) {
      setError('São necessários ≥2 sites com dados ao vivo pinados.')
      return
    }
    const fs = estimateFs()
    setLoading(true)
    setError(null)
    clearPlslScores()
    try {
      const res = await fetch('/api/plsl', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          sites: siteData,
          fs,
          osc_freq_hz: freq,
          half_band_hz: band,
        }),
      })
      if (!res.ok) {
        const body = await res.json().catch(() => ({}))
        throw new Error(body.error ?? `HTTP ${res.status}`)
      }
      const data: PLSLResponse = await res.json()
      setPlslScores(data.scores, data.osc_freq_hz)
    } catch (e: unknown) {
      setError(e instanceof Error ? e.message : 'Erro desconhecido')
    } finally {
      setLoading(false)
    }
  }

  const hasLiveSites = waveformSites.length >= 2
  const liveSiteCount = buildSiteData().length

  return (
    <div style={{ display: 'flex', flexDirection: 'column', height: '100%', gap: 10, padding: '8px 4px', overflowY: 'auto' }}>

      {/* Header */}
      <div style={{ fontSize: 10, color: '#64748b', letterSpacing: '0.08em', textTransform: 'uppercase' }}>
        Phase Lead Source Location
      </div>

      {/* Explanation */}
      <div style={{ fontSize: 11, color: '#475569', lineHeight: 1.5 }}>
        Identifies which site <strong style={{ color: '#94a3b8' }}>leads in phase</strong> all others
        at the forced oscillation frequency — the source site appears in{' '}
        <span style={{ color: '#ef4444' }}>red</span> on the map.
      </div>

      {/* Frequency selector */}
      <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
        <span style={{ fontSize: 10, color: '#64748b' }}>Target frequency (Hz)</span>

        {/* Welch peak buttons */}
        {welchPeaks.length > 0 && (
          <div style={{ display: 'flex', gap: 4, flexWrap: 'wrap' }}>
            {welchPeaks.slice(0, 6).map((p) => {
              const active = Math.abs(parseFloat(oscFreq) - p.freq_hz) < 0.001
              return (
                <button
                  key={p.freq_hz}
                  onClick={() => setOscFreq(p.freq_hz.toFixed(4))}
                  title={`Welch PSD peak — power ${(p.power * 100).toFixed(0)}%`}
                  style={{
                    padding: '2px 7px', fontSize: 11,
                    background: active ? 'rgba(0,212,255,0.15)' : '#111827',
                    color: active ? '#00d4ff' : '#64748b',
                    border: `1px solid ${active ? '#00d4ff' : '#1e2d45'}`,
                    borderRadius: 4, cursor: 'pointer',
                  }}
                >
                  {p.freq_hz.toFixed(3)} Hz
                </button>
              )
            })}
          </div>
        )}

        <div style={{ display: 'flex', gap: 6, alignItems: 'center' }}>
          <input
            type="number"
            step="0.01"
            min="0.01"
            max="30"
            value={oscFreq}
            onChange={(e) => setOscFreq(e.target.value)}
            placeholder={welchPeaks[0] ? welchPeaks[0].freq_hz.toFixed(3) : '0.300'}
            style={{
              width: 90, padding: '3px 7px', fontSize: 12,
              background: '#111827', color: '#e2e8f0',
              border: '1px solid #1e2d45', borderRadius: 4,
            }}
          />
          <span style={{ fontSize: 10, color: '#64748b' }}>Band ±</span>
          <input
            type="number"
            step="0.01"
            min="0.01"
            max="1"
            value={halfBand}
            onChange={(e) => setHalfBand(e.target.value)}
            style={{
              width: 60, padding: '3px 7px', fontSize: 12,
              background: '#111827', color: '#e2e8f0',
              border: '1px solid #1e2d45', borderRadius: 4,
            }}
          />
          <span style={{ fontSize: 10, color: '#64748b' }}>Hz</span>
        </div>
      </div>

      {/* Status & run button */}
      <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
        <button
          onClick={handleRun}
          disabled={loading || !hasLiveSites}
          title={!hasLiveSites ? 'Pin ≥2 sites on the Live Waveform to enable' : undefined}
          style={{
            padding: '5px 16px', fontSize: 12, fontWeight: 600,
            background: (!loading && hasLiveSites) ? '#0099bb' : '#1a2236',
            color: (!loading && hasLiveSites) ? '#fff' : '#64748b',
            border: 'none', borderRadius: 5,
            cursor: (!loading && hasLiveSites) ? 'pointer' : 'not-allowed',
          }}
        >
          {loading ? 'Computing…' : 'Locate Source'}
        </button>
        <span style={{ fontSize: 10, color: '#475569' }}>
          {liveSiteCount} site{liveSiteCount !== 1 ? 's' : ''} available
        </span>
        {plslOscFreq != null && !loading && (
          <button
            onClick={clearPlslScores}
            style={{
              padding: '3px 8px', fontSize: 10, background: 'transparent',
              color: '#64748b', border: '1px solid #1e2d45', borderRadius: 4, cursor: 'pointer',
            }}
          >
            Clear
          </button>
        )}
      </div>

      {/* Error */}
      {error && (
        <div style={{ fontSize: 11, color: '#ef4444', padding: '4px 8px', background: 'rgba(239,68,68,0.1)', borderRadius: 4 }}>
          {error}
        </div>
      )}

      {/* Live mode notice when event is selected */}
      {selectedEvent && (
        <div style={{ fontSize: 11, color: '#f59e0b', padding: '4px 8px', background: 'rgba(251,191,36,0.08)', borderRadius: 4 }}>
          PLSL requires live data. Deselect the event and pin ≥2 sites.
        </div>
      )}

      {/* Results table */}
      {plslScores.length > 0 && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 2 }}>
          <div style={{ fontSize: 10, color: '#64748b', marginBottom: 2 }}>
            Result @ {plslOscFreq?.toFixed(3)} Hz — {plslScores.length} site{plslScores.length !== 1 ? 's' : ''}
          </div>

          {/* Table header */}
          <div style={{
            display: 'grid', gridTemplateColumns: '1fr 60px 80px 90px',
            gap: 6, padding: '3px 6px',
            fontSize: 9, color: '#374151', letterSpacing: '0.06em', textTransform: 'uppercase',
            borderBottom: '1px solid #1a2236',
          }}>
            <span>Site</span>
            <span>Phase (°)</span>
            <span>Score</span>
            <span>Type</span>
          </div>

          {plslScores.map((sc) => (
            <div
              key={sc.site_id}
              style={{
                display: 'grid', gridTemplateColumns: '1fr 60px 80px 90px',
                gap: 6, padding: '4px 6px', alignItems: 'center',
                background: sc.type === 'source' ? 'rgba(239,68,68,0.05)'
                  : sc.type === 'sink' ? 'rgba(59,130,246,0.05)' : 'transparent',
                borderRadius: 3,
              }}
            >
              <span style={{ fontSize: 11, color: '#e2e8f0', fontWeight: sc.type !== 'neutral' ? 600 : 400 }}>
                {sc.site_id}
              </span>
              <span style={{
                fontSize: 11, fontVariantNumeric: 'tabular-nums', textAlign: 'right',
                color: sc.phase_deg > 0 ? '#ef4444' : sc.phase_deg < 0 ? '#3b82f6' : '#6b7280',
              }}>
                {sc.phase_deg > 0 ? '+' : ''}{sc.phase_deg.toFixed(1)}°
              </span>
              <ScoreBar score={sc.score} />
              <TypeBadge type={sc.type} />
            </div>
          ))}
        </div>
      )}

      {/* Empty state */}
      {!loading && plslScores.length === 0 && !error && (
        <div style={{ fontSize: 11, color: '#374151', textAlign: 'center', paddingTop: 16 }}>
          {hasLiveSites
            ? 'Select a frequency and click "Locate Source"'
            : 'Pin ≥2 sites on the Live Waveform to use this panel'}
        </div>
      )}
    </div>
  )
}
