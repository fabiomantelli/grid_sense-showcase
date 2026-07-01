import type { Event, TrackDTO } from '../types'

interface Props {
  event: Event
  tracks: TrackDTO[]
}

const SEV_COLOR: Record<string, { text: string; bg: string; border: string }> = {
  UNSTABLE: { text: '#fca5a5', bg: 'rgba(239,68,68,0.12)',   border: 'rgba(239,68,68,0.4)'   },
  LOW_DAMP: { text: '#fde68a', bg: 'rgba(251,191,36,0.12)',  border: 'rgba(251,191,36,0.4)'  },
  MARGINAL: { text: '#fef08a', bg: 'rgba(234,179,8,0.12)',   border: 'rgba(234,179,8,0.4)'   },
  NORMAL:   { text: '#86efac', bg: 'rgba(16,185,129,0.10)',  border: 'rgba(16,185,129,0.3)'  },
}

function duration(start: string, end: string): string {
  const sec = Math.round((new Date(end).getTime() - new Date(start).getTime()) / 1000)
  if (sec < 60) return `${sec}s`
  if (sec < 3600) return `${Math.floor(sec / 60)}m ${sec % 60}s`
  return `${Math.floor(sec / 3600)}h ${Math.floor((sec % 3600) / 60)}m`
}

function meanFreq(track: TrackDTO): number {
  if (!track.freqs.length) return 0
  return track.freqs.reduce((s, f) => s + f, 0) / track.freqs.length
}

export default function EventSummaryCard({ event, tracks }: Props) {
  const sev = SEV_COLOR[event.severity] ?? SEV_COLOR.NORMAL
  const startStr = new Date(event.start_time).toLocaleString()
  const endStr   = new Date(event.end_time).toLocaleString()
  const dur      = duration(event.start_time, event.end_time)

  // Deduplicate mode clusters by mean freq (keep highest-alert per cluster)
  const modes = tracks
    .map((t) => ({ freq: meanFreq(t), minZeta: t.min_zeta, alert: t.alert }))
    .sort((a, b) => a.freq - b.freq)

  return (
    <div style={{
      height: '100%', display: 'flex', flexDirection: 'column', gap: 12,
      padding: '10px 12px', overflowY: 'auto',
    }}>

      {/* Header */}
      <div style={{ display: 'flex', alignItems: 'flex-start', gap: 10 }}>
        <div style={{ flex: 1 }}>
          <div style={{ fontSize: 13, fontWeight: 700, color: '#e2e8f0', lineHeight: 1.3 }}>
            {event.label || `Event #${event.id}`}
          </div>
          <div style={{ fontSize: 11, color: '#64748b', marginTop: 3 }}>
            {event.source} · #{event.id}
          </div>
        </div>
        <span style={{
          fontSize: 11, padding: '3px 10px', borderRadius: 10, fontWeight: 700,
          color: sev.text, background: sev.bg, border: `1px solid ${sev.border}`,
          flexShrink: 0,
        }}>
          {event.severity}
        </span>
      </div>

      {/* Time info */}
      <div style={{
        display: 'grid', gridTemplateColumns: '1fr 1fr', gap: '6px 16px',
        fontSize: 11, padding: '8px 10px',
        background: '#0d1526', borderRadius: 5, border: '1px solid #1a2236',
      }}>
        <div>
          <div style={{ color: '#64748b', marginBottom: 2 }}>Start</div>
          <div style={{ color: '#e2e8f0', fontVariantNumeric: 'tabular-nums' }}>{startStr}</div>
        </div>
        <div>
          <div style={{ color: '#64748b', marginBottom: 2 }}>End</div>
          <div style={{ color: '#e2e8f0', fontVariantNumeric: 'tabular-nums' }}>{endStr}</div>
        </div>
        <div>
          <div style={{ color: '#64748b', marginBottom: 2 }}>Duration</div>
          <div style={{ color: '#e2e8f0' }}>{dur}</div>
        </div>
        {event.station_id && (
          <div>
            <div style={{ color: '#64748b', marginBottom: 2 }}>Primary site</div>
            <div style={{ color: '#e2e8f0' }}>{event.station_id}</div>
          </div>
        )}
      </div>

      {/* Detected modes */}
      {modes.length > 0 && (
        <div>
          <div style={{ fontSize: 10, color: '#64748b', letterSpacing: '0.08em', textTransform: 'uppercase', marginBottom: 6 }}>
            Detected modes
          </div>
          <div style={{ display: 'flex', flexDirection: 'column', gap: 3 }}>
            {/* Header row */}
            <div style={{
              display: 'grid', gridTemplateColumns: '90px 80px 1fr',
              fontSize: 9, color: '#374151', letterSpacing: '0.06em', textTransform: 'uppercase',
              padding: '2px 8px', borderBottom: '1px solid #1a2236',
            }}>
              <span>Freq (Hz)</span>
              <span>Min ζ (%)</span>
              <span>Alert</span>
            </div>
            {modes.map((m, i) => {
              const alertColor = m.alert === 'UNSTABLE' ? '#fca5a5'
                : m.alert === 'LOW_DAMP' ? '#fde68a'
                : m.alert === 'MARGINAL' ? '#fef08a' : '#86efac'
              return (
                <div key={i} style={{
                  display: 'grid', gridTemplateColumns: '90px 80px 1fr',
                  fontSize: 11, padding: '4px 8px', alignItems: 'center',
                  background: i % 2 === 0 ? 'rgba(255,255,255,0.02)' : 'transparent',
                  borderRadius: 3,
                }}>
                  <span style={{ color: '#00d4ff', fontVariantNumeric: 'tabular-nums', fontWeight: 600 }}>
                    {m.freq.toFixed(3)}
                  </span>
                  <span style={{ color: '#e2e8f0', fontVariantNumeric: 'tabular-nums' }}>
                    {(m.minZeta * 100).toFixed(2)}%
                  </span>
                  <span style={{ color: alertColor, fontWeight: m.alert ? 600 : 400, fontSize: 10 }}>
                    {m.alert || '—'}
                  </span>
                </div>
              )
            })}
          </div>
        </div>
      )}

      {/* STTP hint */}
      <div style={{
        marginTop: 'auto', padding: '8px 10px', borderRadius: 5,
        background: 'rgba(0,212,255,0.05)', border: '1px solid rgba(0,212,255,0.15)',
        fontSize: 11, color: '#475569', lineHeight: 1.5,
      }}>
        Raw PMU signal resides in <strong style={{ color: '#94a3b8' }}>openHistorian 2</strong>.
        Use the <strong style={{ color: '#00d4ff' }}>STTP Historical</strong> tab to fetch the
        signal for this time window and re-run the modal analysis.
      </div>
    </div>
  )
}
