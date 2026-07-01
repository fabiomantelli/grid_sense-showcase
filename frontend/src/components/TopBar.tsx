import { useEffect, useRef, useState } from 'react'
import { useAppStore } from '../store/useAppStore'
import DataSourcePanel from './DataSourcePanel'

const S = {
  bar: {
    display: 'flex',
    alignItems: 'center',
    justifyContent: 'space-between',
    padding: '0 20px',
    height: 48,
    background: '#0d1526',
    borderBottom: '1px solid #1e2d45',
    flexShrink: 0,
    zIndex: 100,
  } as React.CSSProperties,
  logo: {
    display: 'flex',
    alignItems: 'center',
    gap: 10,
  } as React.CSSProperties,
  dot: {
    width: 8,
    height: 8,
    borderRadius: '50%',
    background: '#00d4ff',
  } as React.CSSProperties,
  title: {
    fontSize: 15,
    fontWeight: 700,
    letterSpacing: '0.12em',
    color: '#00d4ff',
    textTransform: 'uppercase' as const,
  },
  sub: {
    fontSize: 10,
    color: '#64748b',
    letterSpacing: '0.06em',
    marginLeft: 2,
  },
  right: {
    display: 'flex',
    alignItems: 'center',
    gap: 20,
  } as React.CSSProperties,
  clock: {
    fontFamily: "'JetBrains Mono', 'Fira Code', monospace",
    fontSize: 13,
    color: '#94a3b8',
    letterSpacing: '0.06em',
  },
  alertBadge: (n: number): React.CSSProperties => ({
    display: 'flex',
    alignItems: 'center',
    gap: 6,
    padding: '3px 10px',
    borderRadius: 20,
    background: n > 0 ? '#7f1d1d' : '#1a2236',
    border: `1px solid ${n > 0 ? '#ef4444' : '#1e2d45'}`,
    fontSize: 12,
    color: n > 0 ? '#fca5a5' : '#64748b',
    fontWeight: 600,
  }),
  statusRow: {
    display: 'flex',
    alignItems: 'center',
    gap: 12,
  } as React.CSSProperties,
}

function StatusDot({ label, active }: { label: string; active: boolean }) {
  return (
    <span style={{ display: 'flex', alignItems: 'center', gap: 5, fontSize: 11, color: '#64748b' }}>
      <span
        className={active ? 'pulse' : ''}
        style={{
          width: 6,
          height: 6,
          borderRadius: '50%',
          background: active ? '#22c55e' : '#374151',
          display: 'inline-block',
        }}
      />
      {label}
    </span>
  )
}

export default function TopBar() {
  const alerts = useAppStore((s) => s.alerts)
  const realtimeFreqs = useAppStore((s) => s.realtimeFreqs)
  const nominalHz = useAppStore((s) => s.nominalHz)
  const setNominalHz = useAppStore((s) => s.setNominalHz)
  const wsConnected = useAppStore((s) => s.wsConnected)
  const [utc, setUtc] = useState('')
  const [showSources, setShowSources] = useState(false)
  const sourceBtnRef = useRef<HTMLButtonElement>(null)

  useEffect(() => {
    const tick = () => setUtc(new Date().toUTCString().slice(0, -4) + ' UTC')
    tick()
    const id = setInterval(tick, 1000)
    return () => clearInterval(id)
  }, [])

  const siteCount = Object.keys(realtimeFreqs).length
  const alertCount = alerts.length

  return (
    <header style={{ ...S.bar, position: 'relative' }}>
      <div style={S.logo}>
        <div style={S.dot} className="pulse" />
        <div>
          <div style={S.title}>Grid Sense</div>
          <div style={S.sub}>Koopman Analytics · PMU Streaming · EDMD</div>
        </div>
      </div>

      <div style={S.right}>
        {!wsConnected && (
          <span style={{
            display: 'flex', alignItems: 'center', gap: 5,
            padding: '2px 10px', borderRadius: 10,
            background: 'rgba(245,158,11,0.10)',
            border: '1px solid rgba(245,158,11,0.35)',
            color: '#f59e0b', fontSize: 10, fontWeight: 600,
            letterSpacing: '0.06em',
          }}>
            <span style={{ width: 5, height: 5, borderRadius: '50%', background: '#f59e0b', display: 'inline-block', flexShrink: 0 }} className="pulse" />
            BACKEND RECONNECTING…
          </span>
        )}
        <div style={S.statusRow}>
          <StatusDot label="BROKER" active={siteCount > 0} />
          <StatusDot label="API" active={wsConnected} />
          <StatusDot label={`${siteCount} SITES`} active={siteCount > 0} />
        </div>

        <button
          onClick={() => setNominalHz(nominalHz === 60 ? 50 : 60)}
          title="Toggle nominal system frequency (affects signal chart Y-axis)"
          style={{
            padding: '3px 10px',
            background: '#111827',
            color: '#64748b',
            border: '1px solid #1e2d45',
            borderRadius: 5,
            cursor: 'pointer',
            fontSize: 11,
            fontFamily: "'JetBrains Mono', 'Fira Code', monospace",
            letterSpacing: '0.04em',
          }}
        >
          {nominalHz} Hz
        </button>

        <div style={S.alertBadge(alertCount)}>
          {alertCount > 0 ? `⚠ ${alertCount} ALERT${alertCount > 1 ? 'S' : ''}` : '✓ NOMINAL'}
        </div>

        <button
          ref={sourceBtnRef}
          onClick={() => setShowSources(s => !s)}
          title="Data source configuration"
          style={{
            padding: '3px 7px',
            background: showSources ? 'rgba(0,212,255,0.12)' : 'none',
            border: 'none',
            color: showSources ? '#00d4ff' : '#00d4ffcc',
            cursor: 'pointer',
            fontSize: 20,
            lineHeight: '20px',
            borderRadius: 4,
            display: 'flex',
            alignItems: 'center',
            transition: 'color 0.15s, background 0.15s',
          }}
          onMouseEnter={e => {
            const b = e.currentTarget as HTMLButtonElement
            b.style.color = '#00d4ff'
            if (!showSources) b.style.background = 'rgba(0,212,255,0.08)'
          }}
          onMouseLeave={e => {
            const b = e.currentTarget as HTMLButtonElement
            b.style.color = showSources ? '#00d4ff' : '#00d4ffcc'
            if (!showSources) b.style.background = 'none'
          }}
        >
          ⚙
        </button>

        <div style={S.clock}>{utc}</div>
      </div>

      {showSources && <DataSourcePanel onClose={() => setShowSources(false)} />}
    </header>
  )
}
