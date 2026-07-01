import { useEffect, useRef } from 'react'
import { useAppStore } from '../store/useAppStore'
import { pushFrame, getBufferVersion } from '../store/liveBuffer'
import type { OnlineModeUpdate } from '../types'

const RECONNECT_MIN_MS = 1_000
const RECONNECT_MAX_MS = 30_000

export function useWebSocket() {
  const applyFreqUpdate   = useAppStore((s) => s.applyFreqUpdate)
  const syncLiveFrames    = useAppStore((s) => s.syncLiveFrames)
  const setOnlineModes    = useAppStore((s) => s.setOnlineModes)
  const setSpectralEvent  = useAppStore((s) => s.setSpectralEvent)
  const setWsConnected    = useAppStore((s) => s.setWsConnected)
  const waveformSites     = useAppStore((s) => s.waveformSites)
  const wsRef = useRef<WebSocket | null>(null)
  const timerRef = useRef<ReturnType<typeof setTimeout> | null>(null)
  const unmountedRef = useRef(false)
  const sitesRef = useRef<string[]>([])
  const retryDelayRef = useRef(RECONNECT_MIN_MS)

  // Sync waveformSites → STTP filter (debounced 500ms).
  // Phasor streams (VPHM/VPHA/PM/PA) are added only for selected sites;
  // FREQ remains active for all PMUs on the server side.
  useEffect(() => {
    sitesRef.current = waveformSites
    const timer = setTimeout(() => {
      fetch('/api/sttp/sites', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ sites: sitesRef.current }),
      }).catch(() => {})
    }, 500)
    return () => clearTimeout(timer)
  }, [waveformSites])

  useEffect(() => {
    unmountedRef.current = false

    function connect() {
      if (unmountedRef.current) return

      const scheme = window.location.protocol === 'https:' ? 'wss' : 'ws'
      const url = `${scheme}://${window.location.host}/ws/realtime`

      const ws = new WebSocket(url)
      wsRef.current = ws

      ws.onopen = () => {
        retryDelayRef.current = RECONNECT_MIN_MS  // reset backoff on successful connect
        setWsConnected(true)
        // Re-send the current site selection so the backend STTP filter is
        // correct after a reconnect or backend restart (selectedSites resets
        // to empty on the server side whenever the process restarts).
        if (sitesRef.current.length > 0) {
          fetch('/api/sttp/sites', {
            method: 'PUT',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ sites: sitesRef.current }),
          }).catch(() => {})

          // Gap healing: backfill the liveBuffer from the ring buffer for the
          // last 150 s so that any WebSocket disconnect gap appears healed in
          // the waveform chart.
          // Capture the buffer version before the fetch; if clearAllFrames()
          // runs mid-flight (STTP server switch), the version increments and
          // we discard the response rather than pushing stale frames.
          const sitesParam = sitesRef.current.join(',')
          const versionAtFetch = getBufferVersion()
          fetch(`/api/freq/recent?sites=${encodeURIComponent(sitesParam)}&seconds=310`)
            .then((r) => r.json())
            .then((frames: Array<{ station_id: string; ts: number; freq_hz: number; vmag: number }>) => {
              if (getBufferVersion() !== versionAtFetch) return  // buffer cleared mid-flight — discard
              let n = 0
              for (const f of frames) {
                pushFrame(f.station_id, f.ts, f.freq_hz, f.vmag ?? 1.0)
                n++
              }
              if (n > 0) console.info(`[ws] gap healed: backfilled ${n} frames`)
            })
            .catch(() => {})
        }
      }

      ws.onmessage = (ev) => {
        try {
          const msg = JSON.parse(ev.data)
          if (msg.type === 'freq_update') {
            const siteId = msg.station_id as string
            const freq = msg.freq_hz as number
            const vmag = (msg.vmag as number) ?? 1.0
            const ts = (msg.ts as number) ?? Date.now() / 1000
            applyFreqUpdate(siteId, freq, vmag, ts)
          } else if (msg.type === 'online_mode_update') {
            const update = msg as OnlineModeUpdate
            setOnlineModes(update.modes, update.n_updates)
          } else if (msg.type === 'spectral_event') {
            setSpectralEvent({ rmsHz: msg.rms_hz as number, sites: msg.sites as string[] })
          }
        } catch {
          // ignore parse errors
        }
      }

      // Application-level heartbeat: send a data frame every 25 s so the
      // backend can reset its read deadline. WebSocket control-frame Pong may
      // not be forwarded by nginx to the upstream; a ws.send() data frame is
      // always forwarded and is the primary keepalive mechanism.
      const heartbeatId = setInterval(() => {
        if (ws.readyState === WebSocket.OPEN) {
          ws.send(JSON.stringify({ type: 'ping' }))
        }
      }, 25_000)

      ws.onclose = () => {
        clearInterval(heartbeatId)
        setWsConnected(false)
        if (!unmountedRef.current) {
          timerRef.current = setTimeout(connect, retryDelayRef.current)
          retryDelayRef.current = Math.min(retryDelayRef.current * 2, RECONNECT_MAX_MS)
        }
      }

      ws.onerror = () => {
        // onclose fires after onerror
      }
    }

    // Chrome throttles setTimeout by 1–5 min in background tabs, so the
    // 1 s reconnect timer fires only after the user switches back to the tab.
    // visibilitychange fires instantly when the tab becomes visible — clear
    // any pending throttled timer and reconnect immediately instead.
    function onVisible() {
      if (document.visibilityState !== 'visible') return
      const ws = wsRef.current
      if (ws && (ws.readyState === WebSocket.OPEN || ws.readyState === WebSocket.CONNECTING)) return
      if (timerRef.current) { clearTimeout(timerRef.current); timerRef.current = null }
      connect()
    }
    document.addEventListener('visibilitychange', onVisible)

    connect()

    return () => {
      unmountedRef.current = true
      document.removeEventListener('visibilitychange', onVisible)
      if (timerRef.current) clearTimeout(timerRef.current)
      const ws = wsRef.current
      if (!ws) return
      if (ws.readyState === WebSocket.CONNECTING) {
        // Calling close() on a CONNECTING socket logs a browser error.
        // Let it open first, then close cleanly.
        ws.onopen = () => ws.close()
      } else {
        ws.close()
      }
    }
  }, [applyFreqUpdate, setOnlineModes, setSpectralEvent, setWsConnected])

  // Sync the module-level frame buffers into Zustand at 2 Hz.
  // This drives the button label, spectrogram, and analysis gate in App.tsx
  // without triggering a 240 Hz Zustand update on every incoming frame.
  useEffect(() => {
    const id = setInterval(syncLiveFrames, 500)
    return () => clearInterval(id)
  }, [syncLiveFrames])

  return wsRef
}
