import { useMemo, useRef, useState, useEffect, useCallback } from 'react'
import { MapContainer, TileLayer, CircleMarker, Polyline, Tooltip } from 'react-leaflet'
import 'leaflet/dist/leaflet.css'
import { useAppStore } from '../store/useAppStore'
import type { CoherenceResult, ModeShapeEntry, PLSLScore } from '../types'

// ── Color helpers ──────────────────────────────────────────────────────────────

function freqColor(deviation: number): string {
  if (deviation > 0.3) return '#ef4444'
  if (deviation > 0.1) return '#f59e0b'
  return '#00d4ff'
}

function plslFillColor(type: PLSLScore['type']): string {
  if (type === 'source') return '#ef4444'
  if (type === 'sink') return '#3b82f6'
  return '#6b7280'
}

// ── Coherence helpers ─────────────────────────────────────────────────────────

const MSC_THRESHOLD = 0.70  // minimum coherence to draw an edge

/** Find MSC at the closest frequency bin to targetHz; returns 0 if too far. */
function mscAtFreq(cr: CoherenceResult, targetHz: number): number {
  if (!cr.freq_hz.length) return 0
  let bestIdx = 0, bestDist = Infinity
  for (let i = 0; i < cr.freq_hz.length; i++) {
    const d = Math.abs(cr.freq_hz[i] - targetHz)
    if (d < bestDist) { bestDist = d; bestIdx = i }
  }
  // Only accept within 10% of the target frequency
  if (bestDist > Math.max(targetHz * 0.10, 0.02)) return 0
  return cr.msc[bestIdx] ?? 0
}

// Phase group colors
const INPHASE_COLOR    = '#00d4ff'  // cyan — group A
const ANTIPHASE_COLOR  = '#f97316'  // orange — group B
const MIXED_COLOR      = '#a855f7'  // purple — mixed edge

// ── Phasor inset diagram ──────────────────────────────────────────────────────

// Center is offset right so "180°" label has room on the left
const PI_R   = 50
const PI_CX  = 76   // x-center (extra left margin for "180°" label)
const PI_CY  = 72   // y-center
const PI_W   = 154  // SVG rendered width
const PI_H   = 152  // SVG rendered height
const MIN_R  = 14   // minimum vector display radius (so small-amp sites are visible)

// Arrowhead geometry: returns polygon points string and line endpoint (stops before tip)
const ARROW_LEN  = 8   // arrowhead length in SVG units
const ARROW_HALF = 3   // arrowhead half-width

function makeArrow(cx: number, cy: number, tx: number, ty: number) {
  const dx = tx - cx, dy = ty - cy
  const len = Math.sqrt(dx * dx + dy * dy)
  if (len < 1) return { x1: tx, y1: ty, points: '' }
  const ux = dx / len, uy = dy / len
  const px = -uy, py = ux
  const bx = tx - ARROW_LEN * ux
  const by = ty - ARROW_LEN * uy
  return {
    x1: bx, y1: by,  // line ends here, arrow starts here
    points: `${tx},${ty} ${bx + ARROW_HALF * px},${by + ARROW_HALF * py} ${bx - ARROW_HALF * px},${by - ARROW_HALF * py}`,
  }
}

function PhasorInset({ sites, freqHz }: { sites: ModeShapeEntry[]; freqHz: number }) {
  const [hovered, setHovered] = useState<string | null>(null)
  const leave = useCallback(() => setHovered(null), [])

  return (
    // pointerEvents intentionally left as auto — SVG hit areas need mouse events
    <div style={{
      background: 'rgba(9,13,24,0.92)', border: '1px solid #1e2d45',
      borderRadius: 6, padding: '6px 8px',
      backdropFilter: 'blur(6px)',
    }}>
      <div style={{ fontSize: 9, color: '#475569', letterSpacing: '0.06em', marginBottom: 4, textAlign: 'center' }}>
        {freqHz.toFixed(3)} Hz — phasor
      </div>
      <svg width={PI_W} height={PI_H} viewBox={`0 0 ${PI_W} ${PI_H}`}>

        {/* Reference grid circles at 33%, 67%, 100% */}
        {[0.33, 0.67, 1.0].map((f) => (
          <circle key={f} cx={PI_CX} cy={PI_CY} r={PI_R * f}
            fill="none"
            stroke={f === 1.0 ? '#253658' : '#182030'}
            strokeWidth={f === 1.0 ? 1 : 0.7}
            strokeDasharray={f < 1.0 ? '2 3' : undefined}
          />
        ))}

        {/* Axis lines */}
        <line x1={PI_CX - PI_R - 10} y1={PI_CY} x2={PI_CX + PI_R + 10} y2={PI_CY}
          stroke="#1e2d45" strokeWidth={0.8} />
        <line x1={PI_CX} y1={PI_CY - PI_R - 10} x2={PI_CX} y2={PI_CY + PI_R + 10}
          stroke="#1e2d45" strokeWidth={0.8} />

        {/* Cardinal degree labels */}
        <text x={PI_CX + PI_R + 13} y={PI_CY + 3} fontSize={7} fill="#475569" textAnchor="start">0°</text>
        <text x={PI_CX} y={PI_CY - PI_R - 12} fontSize={7} fill="#475569" textAnchor="middle">90°</text>
        <text x={PI_CX - PI_R - 13} y={PI_CY + 3} fontSize={7} fill="#475569" textAnchor="end">180°</text>
        <text x={PI_CX} y={PI_CY + PI_R + 14} fontSize={7} fill="#475569" textAnchor="middle">-90°</text>

        {/* Phasor vectors with arrowhead tips and hover detection */}
        {sites.map((s) => {
          const r = Math.max(PI_R * s.amp_norm, MIN_R)
          const tx = PI_CX + r * Math.cos(s.phase_rad)
          const ty = PI_CY - r * Math.sin(s.phase_rad)  // y-axis flipped in SVG
          const color = s.in_phase ? INPHASE_COLOR : ANTIPHASE_COLOR
          const { x1, y1, points } = makeArrow(PI_CX, PI_CY, tx, ty)
          const isHov = hovered === s.site_id
          return (
            <g key={s.site_id}
              onMouseEnter={() => setHovered(s.site_id)}
              onMouseLeave={leave}
              style={{ cursor: 'crosshair' }}
            >
              {/* Visible shaft */}
              <line x1={PI_CX} y1={PI_CY} x2={x1} y2={y1}
                stroke={color} strokeWidth={isHov ? 2.5 : 2} strokeOpacity={isHov ? 1 : 0.92} />
              {/* Arrowhead */}
              <polygon points={points} fill={color} opacity={isHov ? 1 : 0.92} />
              {/* Invisible wide hit area for easier hover */}
              <line x1={PI_CX} y1={PI_CY} x2={tx} y2={ty}
                stroke="transparent" strokeWidth={12} />
            </g>
          )
        })}

        {/* Hover tooltip */}
        {hovered && (() => {
          const s = sites.find((s) => s.site_id === hovered)
          if (!s) return null
          const r = Math.max(PI_R * s.amp_norm, MIN_R)
          const tx = PI_CX + r * Math.cos(s.phase_rad)
          const ty = PI_CY - r * Math.sin(s.phase_rad)
          const deg = `${((s.phase_rad * 180) / Math.PI) >= 0 ? '+' : ''}${((s.phase_rad * 180) / Math.PI).toFixed(1)}°`
          const label = `${s.site_id}  ${deg}`
          const w = label.length * 4.8 + 8
          // Position tooltip above the tip; flip below if near top edge
          const ttx = Math.min(Math.max(tx - w / 2, 2), PI_W - w - 2)
          const tty = ty < 28 ? ty + 16 : ty - 16
          return (
            <g pointerEvents="none">
              <rect x={ttx - 2} y={tty - 9} width={w} height={13} rx={2}
                fill="rgba(9,13,24,0.92)" stroke="#334155" strokeWidth={0.8} />
              <text x={ttx + w / 2 - 2} y={tty} fontSize={8} fill="#e2e8f0" textAnchor="middle">
                {label}
              </text>
            </g>
          )
        })()}

        {/* Center origin dot */}
        <circle cx={PI_CX} cy={PI_CY} r={2.2} fill="#253658" />
      </svg>

      {/* Group legend */}
      <div style={{ display: 'flex', justifyContent: 'center', gap: 12, marginTop: 4 }}>
        {[
          { color: INPHASE_COLOR,   label: 'Group A' },
          { color: ANTIPHASE_COLOR, label: 'Group B' },
        ].map(({ color, label }) => (
          <div key={label} style={{ display: 'flex', alignItems: 'center', gap: 4 }}>
            <div style={{ width: 8, height: 8, borderRadius: '50%', background: color }} />
            <span style={{ fontSize: 8, color: '#64748b' }}>{label}</span>
          </div>
        ))}
      </div>
    </div>
  )
}

// ── Map component ─────────────────────────────────────────────────────────────

export default function StationMap() {
  const stations        = useAppStore((s) => s.stations)
  const realtimeFreqs   = useAppStore((s) => s.realtimeFreqs)
  const plslScores      = useAppStore((s) => s.plslScores)
  const plslOscFreq     = useAppStore((s) => s.plslOscFreq)
  const modeShapes      = useAppStore((s) => s.modeShapes)
  const coherences      = useAppStore((s) => s.coherences)
  const selectedModeFreq = useAppStore((s) => s.selectedModeFreq)

  // Track container width so the phasor inset can scale proportionally
  const containerRef = useRef<HTMLDivElement>(null)
  const [containerW, setContainerW] = useState(420)
  useEffect(() => {
    const el = containerRef.current
    if (!el) return
    const ro = new ResizeObserver(([entry]) => setContainerW(entry.contentRect.width))
    ro.observe(el)
    return () => ro.disconnect()
  }, [])
  // Scale 1.0 at ~420px (default window), up to 1.9 at fullscreen, min 0.85
  const phasorScale = Math.min(Math.max(containerW / 420, 0.85), 1.9)

  // Index PLSL scores by site_id for O(1) lookup
  const plslBySite = Object.fromEntries(plslScores.map((sc) => [sc.site_id, sc]))

  // Build station coord map: id → [lat, lon]
  const coordsById = useMemo<Record<string, [number, number]>>(() => {
    const m: Record<string, [number, number]> = {}
    for (const s of stations) {
      if (s.lat != null && s.lon != null && isFinite(s.lat) && isFinite(s.lon)) {
        m[s.id] = [s.lat, s.lon]
      }
    }
    return m
  }, [stations])

  // When a mode is selected, build a lookup of site phase group info
  const modePhaseMap = useMemo<Record<string, { in_phase: boolean; amp_norm: number }>>(() => {
    if (selectedModeFreq == null || modeShapes.length === 0) return {}
    // Pick closest mode by frequency
    const best = modeShapes.reduce((b, ms) =>
      Math.abs(ms.freq_hz - selectedModeFreq) < Math.abs(b.freq_hz - selectedModeFreq) ? ms : b
    )
    const m: Record<string, { in_phase: boolean; amp_norm: number }> = {}
    for (const site of best.sites) m[site.site_id] = { in_phase: site.in_phase, amp_norm: site.amp_norm }
    return m
  }, [selectedModeFreq, modeShapes])

  const modeActive = selectedModeFreq != null && Object.keys(modePhaseMap).length > 0

  // Sites for the selected mode (for phasor inset — includes phase_rad)
  const selectedModeSites = useMemo<ModeShapeEntry[]>(() => {
    if (selectedModeFreq == null || modeShapes.length === 0) return []
    const best = modeShapes.reduce((b, ms) =>
      Math.abs(ms.freq_hz - selectedModeFreq) < Math.abs(b.freq_hz - selectedModeFreq) ? ms : b
    )
    return best.sites
  }, [selectedModeFreq, modeShapes])

  // Build coherence edges to render
  const coherenceEdges = useMemo(() => {
    if (!modeActive || !selectedModeFreq) return []
    const edges: {
      key: string
      positions: [[number, number], [number, number]]
      color: string
      weight: number
      opacity: number
      msc: number
      siteA: string
      siteB: string
    }[] = []

    for (const cr of coherences) {
      const msc = mscAtFreq(cr, selectedModeFreq)
      if (msc < MSC_THRESHOLD) continue

      const posA = coordsById[cr.site_a]
      const posB = coordsById[cr.site_b]
      if (!posA || !posB) continue

      const pA = modePhaseMap[cr.site_a]
      const pB = modePhaseMap[cr.site_b]

      let color = INPHASE_COLOR
      if (pA && pB) {
        if (pA.in_phase === pB.in_phase) {
          color = pA.in_phase ? INPHASE_COLOR : ANTIPHASE_COLOR
        } else {
          color = MIXED_COLOR
        }
      }

      edges.push({
        key: `${cr.site_a}-${cr.site_b}`,
        positions: [posA, posB],
        color,
        weight: 1.5 + msc * 2.5,
        opacity: 0.55 + msc * 0.35,
        msc,
        siteA: cr.site_a,
        siteB: cr.site_b,
      })
    }
    return edges
  }, [coherences, coordsById, modePhaseMap, modeActive, selectedModeFreq])

  return (
    <div ref={containerRef} style={{ position: 'relative', height: '100%', width: '100%' }}>
      <MapContainer
        center={[15, -30]}
        zoom={2}
        style={{ height: '100%', width: '100%', borderRadius: 6, background: '#0b0f1a' }}
      >
        <TileLayer
          url="https://{s}.basemaps.cartocdn.com/dark_all/{z}/{x}/{y}{r}.png"
          attribution='&copy; <a href="https://carto.com/">CARTO</a>'
        />

        {/* Coherence edges — drawn below site markers */}
        {coherenceEdges.map((e) => (
          <Polyline
            key={e.key}
            positions={e.positions}
            pathOptions={{ color: e.color, weight: e.weight, opacity: e.opacity }}
          >
            <Tooltip sticky>
              <div style={{ fontFamily: 'system-ui', fontSize: 11, lineHeight: 1.5 }}>
                <strong>{e.siteA} ↔ {e.siteB}</strong>
                <br />
                MSC = <strong>{(e.msc * 100).toFixed(0)}%</strong>
                {' @ '}{selectedModeFreq?.toFixed(3)} Hz
                <br />
                <span style={{ color: e.color, fontWeight: 600 }}>
                  {e.color === INPHASE_COLOR ? '↑↑ In-phase (Group A)' :
                   e.color === ANTIPHASE_COLOR ? '↑↓ Anti-phase (Group B)' :
                   '↕ Mixed groups'}
                </span>
              </div>
            </Tooltip>
          </Polyline>
        ))}

        {/* Site markers */}
        {stations.filter((s) => s.lat != null && s.lon != null && isFinite(s.lat) && isFinite(s.lon)).map((s) => {
          const freq = realtimeFreqs[s.id]
          const deviation = freq ? Math.abs(freq - 60.0) : 0
          const plsl = plslBySite[s.id]
          const phaseInfo = modePhaseMap[s.id]

          // When a mode is active, override marker appearance by phase group
          let markerColor: string
          let markerRadius: number
          if (modeActive && phaseInfo) {
            markerColor = phaseInfo.in_phase ? INPHASE_COLOR : ANTIPHASE_COLOR
            markerRadius = 5 + phaseInfo.amp_norm * 8
          } else if (modeActive) {
            // Site not in mode shape — dimmed
            markerColor = '#1e2d45'
            markerRadius = 5
          } else {
            markerColor = freq ? freqColor(deviation) : '#1e2d45'
            markerRadius = freq ? 9 : 6
          }

          return (
            <CircleMarker
              key={s.id}
              center={[s.lat, s.lon]}
              radius={markerRadius}
              pathOptions={{
                color: markerColor,
                fillColor: markerColor,
                fillOpacity: modeActive && !phaseInfo ? 0.25 : 0.9,
                weight: 2,
              }}
            >
              <Tooltip>
                <div style={{ fontFamily: 'system-ui', fontSize: 12, lineHeight: 1.5 }}>
                  <strong>{s.name || s.id}</strong>
                  <br />
                  {s.region}
                  {freq !== undefined && (
                    <>
                      <br />
                      f = <strong>{freq.toFixed(4)} Hz</strong>
                    </>
                  )}
                  {phaseInfo && (
                    <>
                      <br />
                      <span style={{ color: phaseInfo.in_phase ? INPHASE_COLOR : ANTIPHASE_COLOR, fontWeight: 600 }}>
                        {phaseInfo.in_phase ? '↑ Group A (in-phase)' : '↓ Group B (anti-phase)'}
                      </span>
                      {' '}· amp {(phaseInfo.amp_norm * 100).toFixed(0)}%
                    </>
                  )}
                  {plsl && !modeActive && (
                    <>
                      <br />
                      <span style={{ color: plslFillColor(plsl.type), fontWeight: 600 }}>
                        {plsl.type === 'source' ? '⚡ SOURCE' : plsl.type === 'sink' ? '↓ SINK' : '~ Neutral'}
                      </span>
                      {' '}(fase {plsl.phase_deg > 0 ? '+' : ''}{plsl.phase_deg.toFixed(1)}° @ {plslOscFreq?.toFixed(3)} Hz)
                    </>
                  )}
                </div>
              </Tooltip>

              {/* PLSL overlay ring — shown only when no mode is active */}
              {plsl && plsl.type !== 'neutral' && !modeActive && (
                <CircleMarker
                  center={[s.lat, s.lon]}
                  radius={8 + Math.abs(plsl.score) * 14}
                  pathOptions={{
                    color: plslFillColor(plsl.type),
                    fillColor: plslFillColor(plsl.type),
                    fillOpacity: 0.25,
                    weight: 2,
                  }}
                  interactive={false}
                />
              )}

              {/* Phase group halo — shown when mode is active and site is in mode shape */}
              {modeActive && phaseInfo && (
                <CircleMarker
                  center={[s.lat, s.lon]}
                  radius={markerRadius + 5 + phaseInfo.amp_norm * 4}
                  pathOptions={{
                    color: phaseInfo.in_phase ? INPHASE_COLOR : ANTIPHASE_COLOR,
                    fillColor: phaseInfo.in_phase ? INPHASE_COLOR : ANTIPHASE_COLOR,
                    fillOpacity: 0.12,
                    weight: 1.2,
                  }}
                  interactive={false}
                />
              )}
            </CircleMarker>
          )
        })}
      </MapContainer>

      {/* Phasor inset — bottom-left, scales with container width */}
      {modeActive && selectedModeFreq != null && selectedModeSites.length > 0 && (
        <div style={{
          position: 'absolute', bottom: 28, left: 8, zIndex: 999,
          transformOrigin: 'bottom left',
          transform: `scale(${phasorScale})`,
        }}>
          <PhasorInset sites={selectedModeSites} freqHz={selectedModeFreq} />
        </div>
      )}

      {/* Coherence legend overlay — visible only when a mode is active */}
      {modeActive && (
        <div style={{
          position: 'absolute', bottom: 24, right: 8, zIndex: 999,
          background: 'rgba(11,15,26,0.88)', border: '1px solid #1e2d45',
          borderRadius: 5, padding: '6px 10px',
          backdropFilter: 'blur(4px)',
          fontSize: 10, color: '#94a3b8',
          pointerEvents: 'none',
        }}>
          <div style={{ marginBottom: 4, color: '#64748b', letterSpacing: '0.06em', textTransform: 'uppercase', fontSize: 9 }}>
            Mode {selectedModeFreq?.toFixed(3)} Hz — Coherence (MSC ≥ 70%)
          </div>
          {[
            { color: INPHASE_COLOR,   label: 'Group A — in-phase' },
            { color: ANTIPHASE_COLOR, label: 'Group B — anti-phase' },
            { color: MIXED_COLOR,     label: 'Mixed groups' },
          ].map(({ color, label }) => (
            <div key={label} style={{ display: 'flex', alignItems: 'center', gap: 5, marginBottom: 2 }}>
              <div style={{ width: 18, height: 2, background: color, borderRadius: 1 }} />
              <span style={{ color: '#94a3b8' }}>{label}</span>
            </div>
          ))}
          {coherenceEdges.length === 0 && (
            <div style={{ color: '#374151', marginTop: 4, fontSize: 9 }}>
              No coherent pairs — need ≥2 PMU sites
            </div>
          )}
        </div>
      )}
    </div>
  )
}
