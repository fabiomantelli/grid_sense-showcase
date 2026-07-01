import { useQuery } from '@tanstack/react-query'
import type { Site } from '../types'
import { useAppStore } from '../store/useAppStore'

const MAX_WAVEFORM_SITES = 16

async function fetchSites(): Promise<Site[]> {
  const res = await fetch('/api/sites')
  if (!res.ok) throw new Error(`${res.status}`)
  const data = await res.json()
  return Array.isArray(data) ? data : []
}

function freqColor(freq: number): string {
  const nominal = freq > 55 ? 60 : 50
  const dev = Math.abs(freq - nominal)
  if (dev > 0.3) return '#ef4444'
  if (dev > 0.1) return '#f59e0b'
  return '#22c55e'
}

export default function SiteGrid() {
  const { data: sites = [] } = useQuery<Site[]>({
    queryKey: ['sites'],
    queryFn: fetchSites,
    refetchInterval: (query) => query.state.status === 'error' ? 8_000 : 2_000,
    retry: 0,
  })
  const realtimeFreqs = useAppStore((s) => s.realtimeFreqs)
  const waveformSites = useAppStore((s) => s.waveformSites)
  const toggleWaveformSite = useAppStore((s) => s.toggleWaveformSite)
  const sttpConnecting = useAppStore((s) => s.sttpConnecting)

  // While STTP is reconnecting to a new server, show a loading placeholder so
  // stale pipeline frames from the old server can't flicker in briefly.
  if (sttpConnecting) {
    return (
      <div style={{ padding: '12px 16px', fontSize: 12, color: '#64748b', display: 'flex', alignItems: 'center', gap: 8 }}>
        <span className="pulse" style={{ width: 6, height: 6, borderRadius: '50%', background: '#f59e0b', display: 'inline-block', flexShrink: 0 }} />
        Connecting to new server…
      </div>
    )
  }

  // Only show sites currently streaming live data.
  const liveSites = sites.filter((s) => !!realtimeFreqs[s.site_id])

  if (!liveSites.length) {
    return (
      <div style={{ padding: '12px 16px', fontSize: 12, color: '#64748b' }}>
        No live sites yet — waiting for STTP data…
      </div>
    )
  }

  return (
    <div style={{ padding: '8px 12px', display: 'flex', flexDirection: 'column', gap: 6 }}>
      <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', marginBottom: 2 }}>
        <div style={{ fontSize: 10, color: '#64748b', letterSpacing: '0.08em', textTransform: 'uppercase' }}>
          Live Sites · click to add to waveform
        </div>
        <div
          title={`${waveformSites.length} of ${MAX_WAVEFORM_SITES} PMUs selected for waveform.\nLimit of ${MAX_WAVEFORM_SITES} balances analysis quality vs. compute time — SVD-based methods (EDMD, SSI, ERA) scale cubically with channel count.`}
          style={{
            fontSize: 10,
            fontFamily: 'monospace',
            color: waveformSites.length >= MAX_WAVEFORM_SITES ? '#f59e0b' : '#475569',
            letterSpacing: '0.05em',
            cursor: 'default',
          }}
        >
          {waveformSites.length}/{MAX_WAVEFORM_SITES}
        </div>
      </div>
      {liveSites.map((site) => {
        const liveFreq = realtimeFreqs[site.site_id] ?? site.last_freq
        const color = freqColor(liveFreq)
        const isLive = true  // filtered above
        const waveIdx = waveformSites.indexOf(site.site_id)
        const inWaveform = waveIdx >= 0

        return (
          <div
            key={site.site_id}
            title="Click to add/remove from waveform"
            onClick={() => toggleWaveformSite(site.site_id)}
            style={{
              position: 'relative',
              background: inWaveform ? '#0d1e36' : '#131929',
              border: inWaveform ? '1px solid #00d4ff' : '1px solid #1e2d45',
              borderRadius: 6,
              padding: '7px 10px',
              display: 'flex',
              alignItems: 'center',
              justifyContent: 'space-between',
              cursor: 'pointer',
              transition: 'border-color 0.15s, background 0.15s',
            }}
          >
            {/* Waveform order badge */}
            {inWaveform && (
              <span style={{
                position: 'absolute',
                top: 3,
                left: 3,
                width: 14,
                height: 14,
                borderRadius: '50%',
                background: '#00d4ff',
                color: '#0b0f1a',
                fontSize: 9,
                fontWeight: 700,
                display: 'flex',
                alignItems: 'center',
                justifyContent: 'center',
                lineHeight: 1,
              }}>
                {waveIdx + 1}
              </span>
            )}

            <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
              <span
                className={isLive ? 'pulse' : ''}
                style={{
                  width: 7,
                  height: 7,
                  borderRadius: '50%',
                  background: isLive ? '#22c55e' : '#374151',
                  flexShrink: 0,
                }}
              />
              <div>
                <div style={{ fontSize: 12, fontWeight: 600, color: inWaveform ? '#00d4ff' : '#e2e8f0' }}>
                  {site.site_id}
                </div>
                <div style={{ fontSize: 10, color: '#64748b' }}>{site.region}</div>
              </div>
            </div>
            <div style={{ textAlign: 'right' }}>
              <div style={{ fontSize: 13, fontWeight: 700, color, fontFamily: 'monospace' }}>
                {liveFreq.toFixed(3)} Hz
              </div>
              <div style={{ fontSize: 10, color: '#64748b' }}>
                {site.frame_count.toLocaleString()} frames
              </div>
            </div>
          </div>
        )
      })}
    </div>
  )
}
