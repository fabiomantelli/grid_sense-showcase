import { useEffect, useRef, useState } from 'react'
import { useAppStore } from '../store/useAppStore'

interface DataSourceConfig {
  sttp_addr: string
  sttp_enabled: boolean
  sttp_connected: boolean
  broker_ws_url: string
  broker_enabled: boolean
}

interface TestResult {
  ok: boolean
  error?: string
  addr?: string
}

type TestState = 'idle' | 'testing' | 'ok' | 'fail'
type ConnectState = 'idle' | 'connecting' | 'connected' | 'fail'

const mono: React.CSSProperties = {
  fontFamily: "'JetBrains Mono', 'Fira Code', 'Cascadia Code', monospace",
}

function Led({ on, pulse, color }: { on: boolean; pulse?: boolean; color?: string }) {
  const c = color ?? (on ? '#22c55e' : '#374151')
  return (
    <span
      className={on && pulse !== false ? 'pulse' : ''}
      style={{
        display: 'inline-block',
        width: 7, height: 7,
        borderRadius: '50%',
        background: c,
        boxShadow: on ? `0 0 5px ${c}88` : 'none',
        flexShrink: 0,
      }}
    />
  )
}

function StatusLabel({ enabled, connected }: { enabled: boolean; connected: boolean }) {
  if (!enabled) return <span style={{ ...mono, fontSize: 10, color: '#374151' }}>DISABLED</span>
  if (connected) return <span style={{ ...mono, fontSize: 10, color: '#22c55e', letterSpacing: '0.05em' }}>CONNECTED</span>
  return <span style={{ ...mono, fontSize: 10, color: '#f59e0b', letterSpacing: '0.05em' }}>CONNECTING…</span>
}

function SourceRow({
  label,
  sublabel,
  value,
  onChange,
  enabled,
  connected,
  testState,
  testError,
  onTest,
  placeholder,
  onConnect,
  connectState,
}: {
  label: string
  sublabel: string
  value: string
  onChange: (v: string) => void
  enabled: boolean
  connected: boolean
  testState: TestState
  testError?: string
  onTest: () => void
  placeholder: string
  onConnect?: () => void
  connectState?: ConnectState
}) {
  const effectiveConnected = connectState === 'connected' ? true : connected
  const ledColor = connectState === 'connecting' ? '#f59e0b'
    : connectState === 'connected' ? '#22c55e'
    : connectState === 'fail' ? '#ef4444'
    : testState === 'ok' ? '#22c55e'
    : testState === 'fail' ? '#ef4444'
    : effectiveConnected ? '#22c55e'
    : enabled ? '#f59e0b'
    : '#374151'

  return (
    <div style={{
      padding: '12px 16px',
      borderBottom: '1px solid #1e2d45',
    }}>
      <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', marginBottom: 8 }}>
        <div>
          <div style={{ ...mono, fontSize: 9, color: '#475569', letterSpacing: '0.12em', textTransform: 'uppercase' }}>
            {label}
          </div>
          <div style={{ fontSize: 10, color: '#64748b', marginTop: 1 }}>{sublabel}</div>
        </div>
        <div style={{ display: 'flex', alignItems: 'center', gap: 6 }}>
          <Led on={enabled || connectState === 'connected'} color={ledColor}
            pulse={(effectiveConnected || connectState === 'connecting') && testState === 'idle'} />
          {connectState === 'connecting'
            ? <span style={{ ...mono, fontSize: 10, color: '#f59e0b', letterSpacing: '0.05em' }}>CONNECTING…</span>
            : connectState === 'connected'
            ? <span style={{ ...mono, fontSize: 10, color: '#22c55e', letterSpacing: '0.05em' }}>CONNECTED</span>
            : connectState === 'fail'
            ? <span style={{ ...mono, fontSize: 10, color: '#ef4444', letterSpacing: '0.05em' }}>CONNECT FAILED</span>
            : <StatusLabel enabled={enabled} connected={connected} />
          }
        </div>
      </div>

      <div style={{ display: 'flex', gap: 6, alignItems: 'center' }}>
        <input
          value={value}
          onChange={e => onChange(e.target.value)}
          placeholder={placeholder}
          spellCheck={false}
          style={{
            flex: 1,
            ...mono,
            fontSize: 12,
            background: '#0a0f1a',
            color: value ? '#e2e8f0' : '#374151',
            border: `1px solid ${testState === 'ok' ? '#166534' : testState === 'fail' ? '#7f1d1d' : '#1e2d45'}`,
            borderRadius: 4,
            padding: '5px 8px',
            outline: 'none',
            transition: 'border-color 0.2s',
          }}
          onFocus={e => { e.currentTarget.style.borderColor = '#00d4ff44' }}
          onBlur={e => {
            e.currentTarget.style.borderColor = testState === 'ok' ? '#166534' : testState === 'fail' ? '#7f1d1d' : '#1e2d45'
          }}
        />
        <button
          onClick={onTest}
          disabled={!value.trim() || testState === 'testing'}
          title="Test TCP reachability only — does not reconnect"
          style={{
            ...mono,
            fontSize: 10,
            padding: '5px 10px',
            background: testState === 'testing' ? '#0a0f1a' : '#111827',
            color: testState === 'testing' ? '#475569'
              : testState === 'ok' ? '#22c55e'
              : testState === 'fail' ? '#ef4444'
              : '#64748b',
            border: `1px solid ${testState === 'ok' ? '#166534' : testState === 'fail' ? '#7f1d1d' : '#1e2d45'}`,
            borderRadius: 4,
            cursor: value.trim() && testState !== 'testing' ? 'pointer' : 'not-allowed',
            letterSpacing: '0.06em',
            whiteSpace: 'nowrap',
            transition: 'color 0.2s, border-color 0.2s',
          }}
        >
          {testState === 'testing' ? '…' : testState === 'ok' ? '✓ PING' : testState === 'fail' ? '✗ FAIL' : 'PING'}
        </button>
        {onConnect && (
          <button
            onClick={onConnect}
            disabled={!value.trim() || connectState === 'connecting'}
            title={connectState === 'connected'
              ? 'Change address and reconnect STTP stream'
              : 'Apply address and connect STTP stream'}
            style={{
              ...mono,
              fontSize: 10,
              padding: '5px 10px',
              background: connectState === 'connecting' ? '#0a0f1a' : 'rgba(0,212,255,0.08)',
              color: connectState === 'connecting' ? '#475569'
                : connectState === 'fail' ? '#ef4444'
                : '#00d4ff',
              border: `1px solid ${connectState === 'connecting' ? '#1e2d45'
                : connectState === 'fail' ? '#7f1d1d'
                : '#00d4ff33'}`,
              borderRadius: 4,
              cursor: value.trim() && connectState !== 'connecting' ? 'pointer' : 'not-allowed',
              letterSpacing: '0.06em',
              whiteSpace: 'nowrap',
              fontWeight: 600,
              transition: 'color 0.2s, border-color 0.2s',
            }}
          >
            {connectState === 'connecting' ? 'CONNECTING…' : connectState === 'connected' ? 'RECONNECT' : 'CONNECT'}
          </button>
        )}
      </div>

      {testState === 'fail' && testError && (
        <div style={{ ...mono, fontSize: 10, color: '#f87171', marginTop: 5, lineHeight: 1.4 }}>
          {testError}
        </div>
      )}
    </div>
  )
}

interface Props {
  onClose: () => void
}

export default function DataSourcePanel({ onClose }: Props) {
  const clearLiveBuffer = useAppStore((s) => s.clearLiveBuffer)
  const setSttpConnecting = useAppStore((s) => s.setSttpConnecting)
  const [cfg, setCfg] = useState<DataSourceConfig | null>(null)
  const [sttpAddr, setSttpAddr] = useState('')
  const [brokerURL, setBrokerURL] = useState('')
  const [sttpTest, setSttpTest] = useState<TestState>('idle')
  const [brokerTest, setBrokerTest] = useState<TestState>('idle')
  const [sttpTestErr, setSttpTestErr] = useState<string | undefined>()
  const [brokerTestErr, setBrokerTestErr] = useState<string | undefined>()
  const [sttpConnect, setSttpConnect] = useState<ConnectState>('idle')
  const [saveMsg, setSaveMsg] = useState<string | null>(null)
  const panelRef = useRef<HTMLDivElement>(null)
  const pollRef = useRef<ReturnType<typeof setInterval> | null>(null)

  function stopPoll() {
    if (pollRef.current) { clearInterval(pollRef.current); pollRef.current = null }
  }

  useEffect(() => {
    fetch('/api/config')
      .then(r => r.json())
      .then((d: DataSourceConfig) => {
        setCfg(d)
        setSttpAddr(d.sttp_addr ?? '')
        setBrokerURL(d.broker_ws_url ?? '')
        if (d.sttp_connected) setSttpConnect('connected')
      })
      .catch(() => {})
    return stopPoll
  }, [])

  useEffect(() => {
    function handleClick(e: MouseEvent) {
      if (panelRef.current && !panelRef.current.contains(e.target as Node)) {
        onClose()
      }
    }
    document.addEventListener('mousedown', handleClick)
    return () => document.removeEventListener('mousedown', handleClick)
  }, [onClose])

  async function runTest(addr: string, setTest: (s: TestState) => void, setErr: (e?: string) => void) {
    if (!addr.trim()) return
    setTest('testing')
    setErr(undefined)
    try {
      const r = await fetch('/api/config/test', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ addr }),
      })
      const d: TestResult = await r.json()
      setTest(d.ok ? 'ok' : 'fail')
      if (!d.ok) setErr(d.error)
      setTimeout(() => setTest('idle'), 4000)
    } catch {
      setTest('fail')
      setErr('Request failed')
      setTimeout(() => setTest('idle'), 4000)
    }
  }

  async function handleSttpConnect() {
    if (!sttpAddr.trim()) return
    setSttpConnect('connecting')
    stopPoll()
    // Immediately clear the frontend's live buffer so old server's PMUs
    // disappear from realtimeFreqs and SiteGrid as soon as CONNECT is clicked.
    clearLiveBuffer()
    try {
      const r = await fetch('/api/config/sttp', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ addr: sttpAddr }),
      })
      if (!r.ok) { setSttpConnect('fail'); return }
      // Poll GET /api/config until sttp_connected flips true (max 30 s).
      let attempts = 0
      pollRef.current = setInterval(async () => {
        attempts++
        try {
          const pr = await fetch('/api/config')
          const pd: DataSourceConfig = await pr.json()
          setCfg(pd)
          // Keep the displayed addr in sync with what the backend is actually using.
          // If Reconnect() silently failed, this surfaces the real addr rather than
          // leaving the panel showing an addr the backend never connected to.
          setSttpAddr(pd.sttp_addr ?? '')
          if (pd.sttp_connected) {
            setSttpConnect('connected')
            stopPoll()
            // Delay by 600 ms (> one syncLiveFrames tick = 500 ms) so any
            // old-server WebSocket frames still in the TCP pipeline are
            // processed and discarded by the sttpConnecting drain loop
            // before we let SiteGrid render the new server's sites.
            setTimeout(() => setSttpConnecting(false), 600)
          } else if (attempts >= 15) {
            // 15 × 2 s = 30 s timeout
            setSttpConnect('fail')
            setSttpConnecting(false)  // give up; show whatever arrived
            stopPoll()
          }
        } catch { /* ignore poll errors */ }
      }, 2000)
    } catch {
      setSttpConnect('fail')
    }
  }

  function handleSave() {
    const lines = [
      brokerURL ? `BROKER_WS_URL=${brokerURL}` : null,
    ].filter(Boolean).join('\n')
    navigator.clipboard.writeText(lines).then(() => {
      setSaveMsg('Copied — paste BROKER_WS_URL into your .env or Docker config and restart.')
      setTimeout(() => setSaveMsg(null), 6000)
    }).catch(() => {
      setSaveMsg('Set BROKER_WS_URL in your environment and restart the API.')
      setTimeout(() => setSaveMsg(null), 6000)
    })
  }

  const brokerDirty = cfg !== null && brokerURL !== (cfg.broker_ws_url ?? '')

  return (
    <div
      ref={panelRef}
      style={{
        position: 'absolute',
        top: 52,
        right: 12,
        width: 380,
        background: '#0d1526',
        border: '1px solid #1e2d45',
        borderRadius: 6,
        boxShadow: '0 8px 32px rgba(0,0,0,0.6)',
        zIndex: 2000,
        overflow: 'hidden',
      }}
    >
      {/* Header */}
      <div style={{
        display: 'flex', alignItems: 'center', justifyContent: 'space-between',
        padding: '10px 16px',
        borderBottom: '1px solid #1e2d45',
        background: '#0a0f1a',
      }}>
        <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
          <span style={{ fontSize: 10, color: '#00d4ff', letterSpacing: '0.14em', fontWeight: 700, ...mono }}>
            DATA SOURCES
          </span>
          <span style={{
            fontSize: 9, ...mono, color: '#475569', letterSpacing: '0.06em',
            background: '#111827', padding: '1px 5px', borderRadius: 3, border: '1px solid #1e2d45',
          }}>
            STTP: live reconnect · Broker: restart required
          </span>
        </div>
        <button
          onClick={onClose}
          style={{
            background: 'none', border: 'none', color: '#475569',
            cursor: 'pointer', fontSize: 14, lineHeight: 1, padding: '2px 4px',
          }}
          title="Close"
        >×</button>
      </div>

      {/* STTP Row */}
      <SourceRow
        label="INPUT A · STTP / OPENHISTORIAN"
        sublabel="openHistorian or openPDC endpoint (host:port)"
        value={sttpAddr}
        onChange={v => { setSttpAddr(v); setSttpTest('idle'); setSttpConnect('idle') }}
        enabled={cfg?.sttp_enabled ?? false}
        connected={cfg?.sttp_connected ?? false}
        testState={sttpTest}
        testError={sttpTestErr}
        onTest={() => runTest(sttpAddr, setSttpTest, setSttpTestErr)}
        placeholder="203.0.113.10:7175"
        onConnect={handleSttpConnect}
        connectState={sttpConnect}
      />

      {/* Broker Row */}
      <SourceRow
        label="INPUT B · BROKER WEBSOCKET"
        sublabel="Rust grid-sense-broker WebSocket stream"
        value={brokerURL}
        onChange={v => { setBrokerURL(v); setBrokerTest('idle') }}
        enabled={cfg?.broker_enabled ?? false}
        connected={cfg?.broker_enabled ?? false}
        testState={brokerTest}
        testError={brokerTestErr}
        onTest={() => runTest(brokerURL, setBrokerTest, setBrokerTestErr)}
        placeholder="ws://localhost:7071/ws/stream"
      />

      {/* Footer */}
      <div style={{ padding: '10px 16px', background: '#0a0f1a' }}>
        {saveMsg ? (
          <div style={{
            ...mono, fontSize: 10, color: '#94a3b8', lineHeight: 1.5,
            background: '#111827', border: '1px solid #1e2d45',
            borderRadius: 4, padding: '8px 10px',
          }}>
            {saveMsg}
          </div>
        ) : (
          <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between' }}>
            <span style={{ ...mono, fontSize: 9, color: '#374151', letterSpacing: '0.06em' }}>
              Broker changes require API restart
            </span>
            <button
              onClick={handleSave}
              disabled={!brokerDirty}
              title="Copy BROKER_WS_URL to clipboard"
              style={{
                ...mono,
                fontSize: 10,
                padding: '4px 12px',
                background: brokerDirty ? 'rgba(0,212,255,0.10)' : '#111827',
                color: brokerDirty ? '#00d4ff' : '#374151',
                border: `1px solid ${brokerDirty ? '#00d4ff44' : '#1e2d45'}`,
                borderRadius: 4,
                cursor: brokerDirty ? 'pointer' : 'not-allowed',
                letterSpacing: '0.08em',
                fontWeight: brokerDirty ? 600 : 400,
                transition: 'all 0.15s',
              }}
            >
              COPY ENV VARS
            </button>
          </div>
        )}
      </div>
    </div>
  )
}
