import { useState, useEffect } from 'react'
import { useAppStore } from '../store/useAppStore'
import type { ModeShape } from '../types'

function forcingBadge(shape: ModeShape) {
  if (shape.forcing_type === 'forced') {
    return (
      <span style={{
        fontSize: 9, padding: '2px 6px', borderRadius: 3, fontWeight: 700, letterSpacing: '0.05em',
        background: 'rgba(239,68,68,0.15)', border: '1px solid rgba(239,68,68,0.5)', color: '#ef4444',
      }}
        title={`Forcing index ${(shape.forcing_index * 100).toFixed(0)}%: amplitude sustained — likely driven by an external source`}
      >
        ⚡ FORCED
      </span>
    )
  }
  if (shape.forcing_type === 'natural') {
    return (
      <span style={{
        fontSize: 9, padding: '2px 6px', borderRadius: 3, fontWeight: 700, letterSpacing: '0.05em',
        background: 'rgba(34,197,94,0.12)', border: '1px solid rgba(34,197,94,0.4)', color: '#22c55e',
      }}
        title={`Forcing index ${(shape.forcing_index * 100).toFixed(0)}%: amplitude decaying — natural (free) oscillation`}
      >
        ↓ NATURAL
      </span>
    )
  }
  return (
    <span style={{
      fontSize: 9, padding: '2px 6px', borderRadius: 3, fontWeight: 600,
      background: 'rgba(100,116,139,0.15)', border: '1px solid rgba(100,116,139,0.3)', color: '#94a3b8',
    }}
      title={`Forcing index ${(shape.forcing_index * 100).toFixed(0)}%: insufficient amplitude contrast to classify`}
    >
      ? UNKNOWN
    </span>
  )
}

function AmpBar({ value }: { value: number }) {
  return (
    <div style={{ display: 'flex', alignItems: 'center', gap: 4 }}>
      <div style={{ width: 56, height: 6, background: '#1a2236', borderRadius: 3, overflow: 'hidden' }}>
        <div style={{
          width: `${value * 100}%`, height: '100%', borderRadius: 3,
          background: `hsl(${Math.round(120 * value)}, 70%, 50%)`,
        }} />
      </div>
      <span style={{ fontSize: 9, color: '#94a3b8', fontVariantNumeric: 'tabular-nums', minWidth: 28 }}>
        {(value * 100).toFixed(0)}%
      </span>
    </div>
  )
}

function PhaseIcon({ rad }: { rad: number }) {
  const deg = (rad * 180) / Math.PI
  const inPhase = Math.abs(rad) < Math.PI / 2
  return (
    <span style={{ color: inPhase ? '#22c55e' : '#f87171', fontSize: 10, fontVariantNumeric: 'tabular-nums' }}>
      {deg >= 0 ? '+' : ''}{deg.toFixed(0)}°
    </span>
  )
}

export default function ModeShapeChart() {
  const modeShapes          = useAppStore((s) => s.modeShapes)
  const hasAnalyzed         = useAppStore((s) => s.hasAnalyzed)
  const setSelectedModeFreq = useAppStore((s) => s.setSelectedModeFreq)
  const [selectedIdx, setSelectedIdx] = useState(0)

  // Reset selection + push to map overlay when shapes change
  useEffect(() => {
    setSelectedIdx(0)
    if (modeShapes.length > 0) setSelectedModeFreq(modeShapes[0].freq_hz)
  }, [modeShapes, setSelectedModeFreq])

  // Clear map overlay on unmount
  useEffect(() => () => { setSelectedModeFreq(null) }, [setSelectedModeFreq])

  if (!hasAnalyzed) {
    return (
      <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'center', height: '100%', color: '#374151', fontSize: 12 }}>
        Run analysis to compute mode shapes
      </div>
    )
  }

  if (modeShapes.length === 0) {
    return (
      <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'center', height: '100%', color: '#374151', fontSize: 12 }}>
        No mode shapes — run with ≥2 PMU sites to see spatial distribution
      </div>
    )
  }

  const idx = Math.min(selectedIdx, modeShapes.length - 1)
  const shape = modeShapes[idx]

  const handleSelectMode = (i: number) => {
    setSelectedIdx(i)
    setSelectedModeFreq(modeShapes[i].freq_hz)
  }

  return (
    <div style={{ display: 'flex', flexDirection: 'column', height: '100%', gap: 0 }}>

      {/* Mode tabs */}
      <div style={{
        display: 'flex', alignItems: 'center', gap: 4,
        padding: '3px 4px', borderBottom: '1px solid #1a2236', flexShrink: 0,
      }}>
        <span style={{ fontSize: 9, color: '#64748b', letterSpacing: '0.05em', marginRight: 4 }}>
          MODE SHAPE — select frequency:
        </span>
        <div style={{ display: 'flex', gap: 3, flexWrap: 'wrap' }}>
          {modeShapes.map((ms, i) => (
            <button
              key={ms.freq_hz}
              onClick={() => handleSelectMode(i)}
              style={{
                padding: '1px 7px',
                background: i === idx ? 'rgba(0,212,255,0.15)' : '#111827',
                color: i === idx ? '#00d4ff' : '#64748b',
                border: `1px solid ${i === idx ? '#00d4ff' : '#1e2d45'}`,
                borderRadius: 3, cursor: 'pointer',
                fontSize: 10, fontWeight: i === idx ? 600 : 400,
              }}
            >
              {ms.freq_hz.toFixed(3)} Hz
            </button>
          ))}
        </div>

        {/* Map overlay hint */}
        <span style={{ marginLeft: 'auto', fontSize: 9, color: '#334155', display: 'flex', alignItems: 'center', gap: 3 }}>
          <span style={{ width: 5, height: 5, borderRadius: '50%', background: '#00d4ff', opacity: 0.7, display: 'inline-block' }} />
          Map overlay active
        </span>
      </div>

      {/* Shape details */}
      <div style={{ flex: 1, overflow: 'auto', padding: '6px 4px' }}>

        {/* Forcing type + index */}
        <div style={{ display: 'flex', alignItems: 'center', gap: 8, marginBottom: 8 }}>
          {forcingBadge(shape)}
          <div style={{ display: 'flex', alignItems: 'center', gap: 4 }}>
            <span style={{ fontSize: 10, color: '#64748b' }}>Forcing index:</span>
            <div style={{ width: 48, height: 5, background: '#1a2236', borderRadius: 3, overflow: 'hidden' }}>
              <div style={{
                width: `${shape.forcing_index * 100}%`, height: '100%', borderRadius: 3,
                background: shape.forcing_type === 'forced' ? '#ef4444' : shape.forcing_type === 'natural' ? '#22c55e' : '#64748b',
              }} />
            </div>
            <span style={{ fontSize: 10, color: '#94a3b8', fontVariantNumeric: 'tabular-nums' }}>
              {(shape.forcing_index * 100).toFixed(0)}%
            </span>
          </div>
        </div>

        {/* Site table */}
        <table style={{ width: '100%', borderCollapse: 'collapse', fontSize: 11 }}>
          <thead>
            <tr style={{ borderBottom: '1px solid #1a2236' }}>
              <th style={{ textAlign: 'left', color: '#64748b', fontWeight: 600, fontSize: 9, padding: '3px 4px', letterSpacing: '0.06em' }}>SITE</th>
              <th style={{ textAlign: 'left', color: '#64748b', fontWeight: 600, fontSize: 9, padding: '3px 4px', letterSpacing: '0.06em' }}>AMPLITUDE</th>
              <th style={{ textAlign: 'right', color: '#64748b', fontWeight: 600, fontSize: 9, padding: '3px 4px', letterSpacing: '0.06em' }}>PHASE</th>
              <th style={{ textAlign: 'center', color: '#64748b', fontWeight: 600, fontSize: 9, padding: '3px 4px', letterSpacing: '0.06em' }}>STATUS</th>
              <th style={{ textAlign: 'center', color: '#64748b', fontWeight: 600, fontSize: 9, padding: '3px 4px', letterSpacing: '0.06em' }}>GROUP</th>
            </tr>
          </thead>
          <tbody>
            {shape.sites.map((site) => (
              <tr key={site.site_id} style={{ borderBottom: '1px solid #0f1a2e' }}>
                <td style={{ padding: '4px 4px', color: '#e2e8f0', fontWeight: 500 }}>
                  {site.site_id}
                </td>
                <td style={{ padding: '4px 4px' }}>
                  <AmpBar value={site.amp_norm} />
                </td>
                <td style={{ padding: '4px 4px', textAlign: 'right' }}>
                  <PhaseIcon rad={site.phase_rad} />
                </td>
                <td style={{ padding: '4px 4px', textAlign: 'center' }}>
                  <span style={{
                    fontSize: 9, padding: '1px 5px', borderRadius: 3, fontWeight: 600,
                    background: site.in_phase ? 'rgba(34,197,94,0.10)' : 'rgba(248,113,113,0.10)',
                    border: `1px solid ${site.in_phase ? 'rgba(34,197,94,0.35)' : 'rgba(248,113,113,0.35)'}`,
                    color: site.in_phase ? '#22c55e' : '#f87171',
                  }}>
                    {site.in_phase ? '↑ in-phase' : '↓ anti'}
                  </span>
                </td>
                <td style={{ padding: '4px 4px', textAlign: 'center' }}>
                  <span style={{
                    fontSize: 9, padding: '1px 7px', borderRadius: 3, fontWeight: 700,
                    background: site.in_phase ? 'rgba(0,212,255,0.10)' : 'rgba(249,115,22,0.10)',
                    border: `1px solid ${site.in_phase ? 'rgba(0,212,255,0.35)' : 'rgba(249,115,22,0.35)'}`,
                    color: site.in_phase ? '#00d4ff' : '#f97316',
                    letterSpacing: '0.04em',
                  }}>
                    {site.in_phase ? 'A' : 'B'}
                  </span>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  )
}
