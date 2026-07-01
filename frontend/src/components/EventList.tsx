import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { useAppStore } from '../store/useAppStore'
import type { Event } from '../types'

type SeverityFilter = 'ALL' | 'MARGINAL' | 'LOW_DAMP' | 'UNSTABLE'

const BADGE: Record<string, { bg: string; color: string }> = {
  UNSTABLE: { bg: '#7f1d1d', color: '#fca5a5' },
  LOW_DAMP: { bg: '#78350f', color: '#fde68a' },
  MARGINAL: { bg: '#713f12', color: '#fef08a' },
  NORMAL:   { bg: '#14532d', color: '#86efac' },
}

const SEV_BUTTONS: { key: SeverityFilter; label: string }[] = [
  { key: 'ALL',      label: 'All'      },
  { key: 'MARGINAL', label: 'Marginal' },
  { key: 'LOW_DAMP', label: 'Low damp' },
  { key: 'UNSTABLE', label: 'Unstable' },
]

async function fetchEvents(from: string, to: string, severity: SeverityFilter): Promise<Event[]> {
  const params = new URLSearchParams({ limit: '200' })
  if (from) params.set('from', from)
  if (to)   params.set('to',   to)
  if (severity !== 'ALL') params.set('severity', severity)
  const res = await fetch(`/api/events?${params}`)
  if (!res.ok) throw new Error('Failed to fetch events')
  const data = await res.json()
  return Array.isArray(data) ? data : []
}

export default function EventList() {
  const [from, setFrom]         = useState('')
  const [to, setTo]             = useState('')
  const [severity, setSeverity] = useState<SeverityFilter>('ALL')

  const { data: events = [], isLoading } = useQuery({
    queryKey: ['events', from, to, severity],
    queryFn: () => fetchEvents(from, to, severity),
    refetchInterval: (query) => query.state.status === 'error' ? false : 30_000,
    retry: 1,
  })
  const { selectedEvent, setSelectedEvent } = useAppStore()

  const inputStyle: React.CSSProperties = {
    background: '#0f1926', border: '1px solid #1e2d45', borderRadius: 4,
    color: '#e2e8f0', fontSize: 11, padding: '4px 6px', width: '100%',
    colorScheme: 'dark',
  }

  return (
    <div style={{ display: 'flex', flexDirection: 'column', height: '100%' }}>
      {/* ── Filter bar ── */}
      <div style={{ padding: '10px 12px', borderBottom: '1px solid #1a2236', flexShrink: 0 }}>
        <div style={{ display: 'flex', flexDirection: 'column', gap: 6, marginBottom: 8 }}>
          <div>
            <div style={{ fontSize: 10, color: '#64748b', marginBottom: 3 }}>From</div>
            <input
              type="datetime-local"
              value={from}
              onChange={(e) => setFrom(e.target.value)}
              style={inputStyle}
            />
          </div>
          <div>
            <div style={{ fontSize: 10, color: '#64748b', marginBottom: 3 }}>To</div>
            <input
              type="datetime-local"
              value={to}
              onChange={(e) => setTo(e.target.value)}
              style={inputStyle}
            />
          </div>
        </div>
        <div style={{ display: 'flex', gap: 4, alignItems: 'center' }}>
          {SEV_BUTTONS.map(({ key, label }) => {
            const active = severity === key
            return (
              <button
                key={key}
                onClick={() => setSeverity(key)}
                style={{
                  fontSize: 10, padding: '3px 10px', borderRadius: 10, cursor: 'pointer',
                  border: active ? '1px solid #3b82f6' : '1px solid #1e2d45',
                  background: active ? '#1e3a5f' : 'transparent',
                  color: active ? '#93c5fd' : '#64748b',
                  fontWeight: active ? 700 : 400,
                  transition: 'all 0.15s',
                }}
              >
                {label}
              </button>
            )
          })}
          {(from || to || severity !== 'ALL') && (
            <button
              onClick={() => { setFrom(''); setTo(''); setSeverity('ALL') }}
              style={{
                marginLeft: 'auto', fontSize: 10, padding: '3px 8px', borderRadius: 10,
                border: '1px solid #374151', background: 'transparent', color: '#6b7280',
                cursor: 'pointer',
              }}
            >
              Clear
            </button>
          )}
        </div>
      </div>

      {/* ── Event list ── */}
      <div style={{ flex: 1, overflowY: 'auto', minHeight: 0 }}>
        {isLoading ? (
          <div style={{ padding: '12px 16px', fontSize: 12, color: '#64748b' }}>Loading…</div>
        ) : !events.length ? (
          <div style={{ padding: '12px 16px', fontSize: 12, color: '#64748b' }}>No events found.</div>
        ) : (
          <ul style={{ listStyle: 'none', margin: 0, padding: 0 }}>
            {events.map((ev) => {
              const badge = BADGE[ev.severity] ?? BADGE.NORMAL
              const isSelected = selectedEvent?.id === ev.id
              return (
                <li
                  key={ev.id}
                  onClick={() => setSelectedEvent(isSelected ? null : ev)}
                  style={{
                    padding: '9px 14px',
                    cursor: 'pointer',
                    borderBottom: '1px solid #1a2236',
                    background: isSelected ? '#1e2d45' : 'transparent',
                    transition: 'background 0.15s',
                  }}
                  onMouseEnter={(e) => { if (!isSelected) (e.currentTarget as HTMLElement).style.background = '#131929' }}
                  onMouseLeave={(e) => { if (!isSelected) (e.currentTarget as HTMLElement).style.background = 'transparent' }}
                >
                  <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 8 }}>
                    <span style={{ fontSize: 12, fontWeight: 600, color: '#e2e8f0', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                      {ev.label || `Event #${ev.id}`}
                    </span>
                    <span style={{
                      fontSize: 10, padding: '2px 7px', borderRadius: 10,
                      background: badge.bg, color: badge.color, fontWeight: 700,
                      whiteSpace: 'nowrap', flexShrink: 0,
                    }}>
                      {ev.severity}
                    </span>
                  </div>
                  <div style={{ fontSize: 11, color: '#64748b', marginTop: 3 }}>
                    {ev.source} · {new Date(ev.start_time).toLocaleString()}
                  </div>
                </li>
              )
            })}
          </ul>
        )}
      </div>

      {/* ── Count footer ── */}
      {!isLoading && events.length > 0 && (
        <div style={{ padding: '6px 12px', borderTop: '1px solid #1a2236', fontSize: 10, color: '#374151', flexShrink: 0 }}>
          {events.length} event{events.length !== 1 ? 's' : ''}
          {events.length === 200 ? ' (limit reached — refine filters)' : ''}
        </div>
      )}
    </div>
  )
}
