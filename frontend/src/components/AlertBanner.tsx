import { useEffect } from 'react'
import { useAppStore } from '../store/useAppStore'
import type { AlertEvent } from '../types'

const AUTO_DISMISS_MS = 10_000

function AlertItem({ alert, onDismiss }: { alert: AlertEvent; onDismiss: (id: string) => void }) {
  useEffect(() => {
    const timer = setTimeout(() => onDismiss(alert.id), AUTO_DISMISS_MS)
    return () => clearTimeout(timer)
  }, [alert.id, onDismiss])

  const isUnstable = alert.alert === 'UNSTABLE'
  const isMarginal = alert.alert === 'MARGINAL'

  const bg      = isUnstable ? '#7f1d1d' : isMarginal ? '#713f12' : '#78350f'
  const border  = isUnstable ? '#ef4444' : isMarginal ? '#eab308' : '#f59e0b'
  const textClr = isUnstable ? '#fca5a5' : isMarginal ? '#fef08a' : '#fde68a'
  const label   = isUnstable ? '⚠ UNSTABLE MODE' : isMarginal ? '⚡ MARGINAL DAMPING' : '⚠ LOW DAMPING'

  return (
    <div
      className="slide-up"
      style={{
        display: 'flex',
        alignItems: 'center',
        justifyContent: 'space-between',
        padding: '8px 16px',
        background: bg,
        borderTop: `1px solid ${border}`,
        fontSize: 13,
        gap: 12,
      }}
    >
      <span style={{ color: textClr, fontWeight: 600 }}>
        {label} — {alert.site_id}
        {'  '}
        <span style={{ fontWeight: 400 }}>
          f = {alert.freq_hz.toFixed(3)} Hz · ζ = {alert.zeta_pct.toFixed(1)}%
        </span>
      </span>
      <button
        onClick={() => onDismiss(alert.id)}
        style={{
          background: 'transparent',
          border: 'none',
          color: '#94a3b8',
          cursor: 'pointer',
          fontSize: 16,
          lineHeight: 1,
          padding: 0,
        }}
        aria-label="Dismiss"
      >
        ×
      </button>
    </div>
  )
}

export default function AlertBanner() {
  const alerts = useAppStore((s) => s.alerts)
  const dismiss = useAppStore((s) => s.dismissAlert)

  if (!alerts.length) return null

  return (
    <div style={{ position: 'fixed', bottom: 0, left: 0, right: 0, zIndex: 999 }}>
      {alerts.slice(-3).map((a) => (
        <AlertItem key={a.id} alert={a} onDismiss={dismiss} />
      ))}
    </div>
  )
}
