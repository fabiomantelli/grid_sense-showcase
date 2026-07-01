import { useEffect, useLayoutEffect, useRef, useState, useMemo } from 'react'
import ReactECharts from 'echarts-for-react'
import { useAppStore } from '../store/useAppStore'
import { getFrames } from '../store/liveBuffer'
import { tooltipPosition } from '../utils/echarts'

const COLOR_PALETTE = [
  '#00d4ff', '#f59e0b', '#10b981', '#f43f5e', '#a78bfa', '#f97316', '#e879f9', '#4ade80',
  '#38bdf8', '#fcd34d', '#2dd4bf', '#fb7185', '#818cf8', '#84cc16', '#f472b6', '#67e8f9',
]
const WINDOW_MS = 300_000 // 5-minute sliding window (covers inter-area mode cycles + operator comfort)

function nominalHz(freq: number): number {
  return freq > 55 ? 60 : 50
}

function gridLabel(siteId: string, freq: number, lon: number): string {
  if (freq > 55) return `${siteId} (60 Hz)`
  if (lon > -20) return `${siteId} (EU 50 Hz)`
  return `${siteId} (50 Hz)`
}

export default function StreamingWaveform({ isActive = true }: { isActive?: boolean }) {
  const waveformSites = useAppStore((s) => s.waveformSites)
  const realtimeFreqs = useAppStore((s) => s.realtimeFreqs)
  const stations      = useAppStore((s) => s.stations)

  // Keep refs so the interval can read latest data without being a memo dep.
  // Live frames are read directly from the module-level buffer via getFrames().
  const realtimeFreqsRef = useRef(realtimeFreqs)
  const stationsRef      = useRef(stations)
  useEffect(() => { realtimeFreqsRef.current = realtimeFreqs }, [realtimeFreqs])
  useEffect(() => { stationsRef.current = stations },           [stations])

  // Ref to the ECharts instance so we can call resize() explicitly when the
  // container transitions from display:none → display:block. useLayoutEffect
  // runs after DOM mutations but before the browser paints, so the chart
  // resizes to its correct dimensions before frame 1 is drawn — no flash.
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  const echartsRef = useRef<any>(null)
  useLayoutEffect(() => {
    if (!isActive) return
    echartsRef.current?.getEchartsInstance?.()?.resize?.()
  }, [isActive])

  // Tick at ~2 fps — only while the tab is visible (saves work when hidden).
  const [tick, setTick] = useState(0)
  useEffect(() => {
    if (!isActive) return
    // Trigger one immediate repaint with fresh buffer data on tab return.
    setTick((t) => t + 1)
    const id = setInterval(() => setTick((t) => t + 1), 500)
    return () => clearInterval(id)
  }, [isActive])

  const option = useMemo(() => {
    const freqs   = realtimeFreqsRef.current
    const stns    = stationsRef.current

    // Each site anchors to its OWN latest timestamp so clock drift between PMUs
    // (common in research networks like MEDFASEE) never hides one site's data
    // behind another's window boundary. The x-axis uses the maximum right-edge
    // across all sites so every site's most-recent data is always visible.
    let axisNow = 0
    const siteRightEdge = new Map<string, number>()
    const wallNow = Date.now()
    for (const siteId of waveformSites) {
      const sf = getFrames(siteId)
      if (sf.length > 0) {
        // Clamp to wall-clock + 5 s so a rogue future timestamp from a
        // GPS-glitching PMU can't push the axis far into the future and
        // make all real frames invisible.
        const edge = Math.min(sf[sf.length - 1].ts * 1000 + 2000, wallNow + 120_000)
        siteRightEdge.set(siteId, edge)
        if (edge > axisNow) axisNow = edge
      }
    }
    if (axisNow === 0) axisNow = wallNow
    const now         = axisNow
    const windowStart = now - WINDOW_MS

    // Always emit a fixed number of series (one per palette slot) so ECharts
    // can merge option updates without notMerge:true. notMerge clears ALL chart
    // state on every tick — including the tooltip — making it vanish instantly.
    // Unused slots get data:[] so they're invisible but preserve series structure.
    const series = COLOR_PALETTE.map((color, idx) => {
      const siteId = waveformSites[idx]
      if (!siteId) {
        return {
          name: `__empty_${idx}`,
          type: 'line',
          data: [] as number[][],
          showSymbol: false,
          lineStyle: { width: 0, color },
          itemStyle: { color },
          emphasis: { disabled: true },
        }
      }

      const sf    = getFrames(siteId)
      const freq  = freqs[siteId] ?? 60
      const nom   = nominalHz(freq)
      // Each site filters relative to its own right-edge so high-latency sites
      // still show their full WINDOW_MS of data rather than being clipped.
      const siteEdge  = siteRightEdge.get(siteId) ?? now
      const siteStart = siteEdge - WINDOW_MS
      const data  = sf
        .filter((f) => f.ts * 1000 >= siteStart)
        .sort((a, b) => a.ts - b.ts)
        .map((f)   => [f.ts * 1000, +(f.freq - nom).toFixed(5)])

      const station = stns.find((s) => s.id === siteId)
      const lon     = station?.lon ?? -50
      const label   = gridLabel(siteId, freq, lon)

      return {
        name: label,
        type: 'line',
        data,
        showSymbol: false,
        lineStyle: { width: 1.5, color },
        itemStyle: { color },
        emphasis: { disabled: true },
      }
    })

    return {
      backgroundColor: 'transparent',
      animation: false,
      tooltip: {
        trigger: 'axis',
        appendToBody: true,
        position: tooltipPosition,
        backgroundColor: '#131929',
        borderColor: '#1e2d45',
        textStyle: { color: '#e2e8f0', fontSize: 11 },
        formatter: (params: { axisValue: number; seriesName: string; value: [number, number] }[]) => {
          const active = params.filter(p => !p.seriesName.startsWith('__empty_') && p.value?.[1] != null)
          if (!active.length) return ''
          const t = new Date(active[0].axisValue)
          const hms = `${t.getUTCHours().toString().padStart(2,'0')}:${t.getUTCMinutes().toString().padStart(2,'0')}:${t.getUTCSeconds().toString().padStart(2,'0')}`
          return [
            `<b>${hms} UTC</b>`,
            ...active.map(p => `${p.seriesName}: <b>${p.value[1] >= 0 ? '+' : ''}${p.value[1].toFixed(4)} Hz</b>`),
          ].join('<br/>')
        },
      },
      xAxis: {
        type: 'time',
        min: windowStart,
        max: now,
        axisLabel: {
          color: '#64748b',
          fontSize: 10,
          formatter: (val: number) => {
            const d = new Date(val)
            return `${d.getUTCHours().toString().padStart(2,'0')}:${d.getUTCMinutes().toString().padStart(2,'0')}:${d.getUTCSeconds().toString().padStart(2,'0')}`
          },
        },
        axisLine: { lineStyle: { color: '#1e2d45' } },
        splitLine: { show: false },
      },
      yAxis: {
        type: 'value',
        name: 'Δf (Hz)',
        nameTextStyle: { color: '#64748b', fontSize: 10 },
        min: -0.15,
        max: 0.15,
        axisLabel: {
          color: '#64748b',
          fontSize: 10,
          formatter: (v: number) => (v >= 0 ? `+${v.toFixed(2)}` : v.toFixed(2)),
        },
        axisLine: { lineStyle: { color: '#1e2d45' } },
        splitLine: { lineStyle: { color: '#1a2236' } },
        markLine: {
          symbol: 'none',
          silent: true,
          data: [
            { yAxis: 0,     lineStyle: { color: '#334155', type: 'solid' } },
            { yAxis:  0.05, lineStyle: { color: '#1e2d45', type: 'dashed' } },
            { yAxis: -0.05, lineStyle: { color: '#1e2d45', type: 'dashed' } },
          ],
        },
      },
      series,
      grid: { left: 56, right: 16, top: 28, bottom: 24 },
    }
  }, [waveformSites, tick]) // tick drives refresh; data read via refs

  if (waveformSites.length === 0) {
    return (
      <div style={{
        display: 'flex', alignItems: 'center', justifyContent: 'center',
        height: '100%', color: '#64748b', fontSize: 12, flexDirection: 'column', gap: 6,
      }}>
        <span style={{ fontSize: 20 }}>〜</span>
        Click a site in the sidebar to add it to the waveform
        <span style={{ fontSize: 11, color: '#374151' }}>Up to 5 PMUs · each becomes one EDMD channel</span>
      </div>
    )
  }

  // Summary bar: current Δf per selected site (reads realtimeFreqs directly — always fresh)
  const summaryItems = waveformSites.map((siteId, idx) => {
    const freq = realtimeFreqs[siteId]
    if (freq == null) return null
    const df = freq - nominalHz(freq)
    const color = COLOR_PALETTE[idx]
    return (
      <span key={siteId} style={{ display: 'flex', alignItems: 'center', gap: 4, fontSize: 11 }}>
        <span style={{ width: 8, height: 8, borderRadius: '50%', background: color, flexShrink: 0 }} />
        <span style={{ color: '#94a3b8' }}>{siteId}</span>
        <span style={{ color, fontFamily: 'monospace', fontWeight: 700 }}>
          {df >= 0 ? '+' : ''}{df.toFixed(4)} Hz
        </span>
      </span>
    )
  }).filter(Boolean)

  return (
    <div style={{ display: 'flex', flexDirection: 'column', height: '100%', gap: 4 }}>
      {summaryItems.length > 0 && (
        <div style={{ display: 'flex', gap: 14, flexWrap: 'wrap', padding: '0 4px', flexShrink: 0 }}>
          {summaryItems}
        </div>
      )}
      <div style={{ flex: 1, minHeight: 0 }}>
        <ReactECharts
          ref={echartsRef}
          option={option}
          style={{ height: '100%', width: '100%' }}
          opts={{ renderer: 'canvas' }}
        />
      </div>
    </div>
  )
}
