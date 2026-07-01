import { useAppStore } from '../store/useAppStore'
import { getZetaHistory, type ZetaPoint } from '../store/zetaHistory'

const HISTORY_SEC = 600  // must match zetaHistory.ts
const ZETA_MAX    = 0.20 // Y-axis ceiling (20 %)
const SW = 52            // sparkline width  px
const SH = 14            // sparkline height px

function modeColor(zeta: number): string {
  if (zeta < 0)    return '#ef4444'  // growing  — red
  if (zeta < 0.05) return '#f59e0b'  // low damp — amber
  return '#00d4ff'                   // healthy  — cyan
}

// Maps a ζ value to the sparkline's Y coordinate (top = high ζ = good).
function zy(z: number): number {
  return SH - (Math.min(Math.max(z, 0), ZETA_MAX) / ZETA_MAX) * SH
}

function Sparkline({ pts }: { pts: ZetaPoint[] }) {
  if (pts.length < 3) return null
  const now  = Date.now() / 1000
  const tMin = now - HISTORY_SEC
  const visible = pts.filter(p => p.t >= tMin)
  if (visible.length < 3) return null

  const toX = (t: number) => ((t - tMin) / HISTORY_SEC) * SW

  const d = visible
    .map((p, i) => `${i === 0 ? 'M' : 'L'}${toX(p.t).toFixed(1)},${zy(p.zeta).toFixed(1)}`)
    .join(' ')

  const lastColor = modeColor(visible[visible.length - 1].zeta)

  // Threshold reference lines at ζ = 5 % (amber) and 10 % (green)
  const y5  = zy(0.05)
  const y10 = zy(0.10)

  return (
    <svg
      width={SW} height={SH}
      style={{ flexShrink: 0, display: 'block' }}
      aria-hidden
    >
      <line x1={0} y1={y10} x2={SW} y2={y10} stroke="#22c55e20" strokeWidth={0.75} />
      <line x1={0} y1={y5}  x2={SW} y2={y5}  stroke="#f59e0b25" strokeWidth={0.75} />
      <path d={d} fill="none" stroke={lastColor} strokeWidth={1.3} strokeLinejoin="round" />
    </svg>
  )
}

// Compare mean of last 3 points vs mean 10–20 points back.
// Returns ↑ (improving) / ↓ (degrading) / → (stable) + color.
function trendArrow(pts: ZetaPoint[]): { symbol: string; color: string } | null {
  if (pts.length < 12) return null
  const recent = pts.slice(-3)
  const older  = pts.slice(-20, -10)
  if (older.length === 0) return null
  const avg = (arr: ZetaPoint[]) => arr.reduce((s, p) => s + p.zeta, 0) / arr.length
  const delta = avg(recent) - avg(older)
  if (delta < -0.005) return { symbol: '↓', color: '#ef4444' }  // damping falling → bad
  if (delta >  0.005) return { symbol: '↑', color: '#22c55e' }  // damping rising  → good
  return { symbol: '→', color: '#64748b' }
}

export default function OnlineModeBar() {
  const onlineModes = useAppStore((s) => s.onlineModes)

  if (onlineModes.length === 0) return null

  return (
    <div style={{
      display: 'flex',
      alignItems: 'center',
      gap: 8,
      padding: '3px 20px',
      background: '#080d17',
      borderBottom: '1px solid #1e2d45',
      flexShrink: 0,
      overflow: 'hidden',
    }}>
      <span style={{ fontSize: 9, color: '#475569', letterSpacing: '0.1em', fontWeight: 700, flexShrink: 0 }}>
        ONLINE DMD
      </span>
      <span
        className="pulse"
        style={{ width: 5, height: 5, borderRadius: '50%', background: '#22c55e', display: 'inline-block', flexShrink: 0 }}
      />
      <div style={{ display: 'flex', gap: 6, flexWrap: 'nowrap', overflow: 'hidden' }}>
        {onlineModes.map((m, i) => {
          const color   = modeColor(m.zeta)
          const history = getZetaHistory(m.freq_hz)
          const trend   = trendArrow(history)

          return (
            <span
              key={i}
              title={`Amp: ${m.amp.toFixed(3)}`}
              style={{
                display: 'inline-flex',
                alignItems: 'center',
                gap: 5,
                fontSize: 10,
                padding: '2px 7px 2px 8px',
                borderRadius: 10,
                background: `${color}18`,
                border: `1px solid ${color}55`,
                color,
                fontVariantNumeric: 'tabular-nums',
                whiteSpace: 'nowrap',
                flexShrink: 0,
              }}
            >
              {/* frequency + damping label */}
              <span>{m.freq_hz.toFixed(2)} Hz · ζ={(m.zeta * 100).toFixed(1)}%</span>

              {/* trend arrow — visible once enough history exists */}
              {trend && (
                <span style={{ fontSize: 10, color: trend.color, lineHeight: 1 }}>
                  {trend.symbol}
                </span>
              )}

              {/* ζ sparkline — last 10 min */}
              <Sparkline pts={history} />
            </span>
          )
        })}
      </div>
    </div>
  )
}
