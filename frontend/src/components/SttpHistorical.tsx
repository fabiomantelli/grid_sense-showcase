import { useState, useMemo, useEffect, useRef, useCallback } from 'react'
import ReactECharts from 'echarts-for-react'
import { useAppStore } from '../store/useAppStore'
import { useEdmd } from '../hooks/useEdmd'
import Spectrogram from './Spectrogram'
import { tooltipPosition } from '../utils/echarts'

interface SiteChannel {
  times: number[]
  freqs: number[]
  vmags: number[]
}

interface HistoricalResponse {
  channels: Record<string, SiteChannel>
  total: number
  start_time: string
  stop_time: string
}

const COLOR_PALETTE = [
  '#00d4ff', '#f59e0b', '#10b981', '#f43f5e', '#a78bfa', '#f97316', '#e879f9', '#4ade80',
  '#38bdf8', '#fcd34d', '#2dd4bf', '#fb7185', '#818cf8', '#84cc16', '#f472b6', '#67e8f9',
]

const darkAxis = {
  axisLine: { lineStyle: { color: '#1e2d45' } },
  splitLine: { lineStyle: { color: '#1a2236' } },
  axisLabel: { color: '#64748b', fontSize: 10 },
}

function fmtDuration(ms: number): string {
  if (ms < 60_000) return `${(ms / 1000).toFixed(1)} s`
  if (ms < 3_600_000) return `${Math.floor(ms / 60_000)}m ${Math.floor((ms % 60_000) / 1000)}s`
  return `${(ms / 3_600_000).toFixed(2)} h`
}

// "YYYY-MM-DDTHH:MM:SS.mmm" — full UTC precision for sub-second PMU event selection.
function toUTCDatetimeString(d: Date): string {
  const p2 = (n: number) => String(n).padStart(2, '0')
  const p3 = (n: number) => String(n).padStart(3, '0')
  return `${d.getUTCFullYear()}-${p2(d.getUTCMonth() + 1)}-${p2(d.getUTCDate())}` +
    `T${p2(d.getUTCHours())}:${p2(d.getUTCMinutes())}:${p2(d.getUTCSeconds())}.${p3(d.getUTCMilliseconds())}`
}

// "YYYY-MM-DDTHH:MM[:SS[.mmm]]" → "YYYY-MM-DD HH:MM:SS[.mmm]" for openHistorian.
function toHistorianUTC(utcIso: string): string {
  const base = utcIso.replace('T', ' ')
  if (base.length >= 19) return base   // already has seconds (or ms)
  return base + ':00'                   // only HH:MM — pad seconds
}

interface Props {
  onLoaded: (label: string) => void
}

type ViewTab = 'waveform' | 'spectrogram'

export default function SttpHistorical({ onLoaded }: Props) {
  const { waveformSites, setTracks, setWindows, setHasAnalyzed } = useAppStore()
  const setAnalysisStartTs = useAppStore((s) => s.setAnalysisStartTs)
  const setWelchPeaks = useAppStore((s) => s.setWelchPeaks)
  const setWelchPSD   = useAppStore((s) => s.setWelchPSD)
  const freqBand      = useAppStore((s) => s.freqBand)
  const isGlobalBand  = freqBand === 'inter-area' || freqBand === 'local'
  const globalAnalyzing = useAppStore((s) => s.analyzing)
  const { analyze } = useEdmd()

  const now = new Date()
  const oneHourAgo = new Date(now.getTime() - 60 * 60 * 1000)

  const [startTime, setStartTime] = useState(toUTCDatetimeString(oneHourAgo))
  const [stopTime, setStopTime]   = useState(toUTCDatetimeString(now))
  const [nowUTC, setNowUTC]       = useState(toUTCDatetimeString(new Date()))

  useEffect(() => {
    const id = setInterval(() => setNowUTC(toUTCDatetimeString(new Date())), 30_000)
    return () => clearInterval(id)
  }, [])

  const isFuture   = stopTime > nowUTC || startTime > nowUTC
  const isInverted = startTime >= stopTime
  const timeError  = isFuture ? '⚠ future time — no data' : isInverted ? '⚠ start must be before stop' : null

  const [selectedSites, setSelectedSites] = useState<Set<string>>(new Set(waveformSites))
  const [loading, setLoading]   = useState(false)
  const [status, setStatus]     = useState<string | null>(null)
  const [error, setError]       = useState<string | null>(null)
  const [channels, setChannels] = useState<Record<string, SiteChannel> | null>(null)
  const [siteSignals, setSiteSignals] = useState<Record<string, number[]> | null>(null)
  const [spectroFs, setSpectroFs]     = useState(30)
  const [spectroSite, setSpectroSite] = useState<string | null>(null)
  const [viewTab, setViewTab]         = useState<ViewTab>('waveform')

  // Zoom selection: [startMs, endMs] in epoch-ms, null = full window
  const [zoomRange, setZoomRange] = useState<[number, number] | null>(null)
  // Full data range from last successful fetch — used to restore on zoom-out/reset
  const [origRange, setOrigRange] = useState<[number, number] | null>(null)
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  const echartsRef = useRef<any>(null)
  // Current Y-axis half-extent from data; updated in chartOption useMemo
  const yMaxRef = useRef<number>(0.15)

  // ── Rubber band zoom (TradingView/Grafana-style) ─────────────────────────────
  interface DragBand {
    left: number; top: number; width: number; height: number
    startMs: number; endMs: number   // live data values shown in labels
    yLo: number; yHi: number         // Δf Hz bounds for Y zoom
  }
  const [dragBand, setDragBand] = useState<DragBand | null>(null)
  const isDraggingRef  = useRef(false)
  const dragStartRef   = useRef<{ x: number; y: number; rect: DOMRect } | null>(null)
  const chartContainerRef = useRef<HTMLDivElement>(null)

  const handleChartMouseDown = useCallback((e: React.MouseEvent<HTMLDivElement>) => {
    if (e.button !== 0 || !channels) return
    e.preventDefault()
    const rect = (e.currentTarget as HTMLDivElement).getBoundingClientRect()
    isDraggingRef.current = true
    dragStartRef.current  = { x: e.clientX - rect.left, y: e.clientY - rect.top, rect }
    setDragBand(null)
  }, [channels])

  // Document-level listeners — work even when mouse leaves the container.
  useEffect(() => {
    const onMove = (e: MouseEvent) => {
      if (!isDraggingRef.current || !dragStartRef.current) return
      const { x: sx, y: sy, rect } = dragStartRef.current
      const cx = Math.max(0, Math.min(e.clientX - rect.left, rect.width))
      const cy = Math.max(0, Math.min(e.clientY - rect.top,  rect.height))

      const instance = echartsRef.current?.getEchartsInstance?.()
      // Compute live data values for the edge labels
      const startMs = (instance?.convertFromPixel({ xAxisIndex: 0 }, Math.min(sx, cx)) as number) ?? 0
      const endMs   = (instance?.convertFromPixel({ xAxisIndex: 0 }, Math.max(sx, cx)) as number) ?? 0
      // Canvas Y is inverted: smaller pixelY → higher Δf value
      const yHi = (instance?.convertFromPixel({ yAxisIndex: 0 }, Math.min(sy, cy)) as number) ?? 0
      const yLo = (instance?.convertFromPixel({ yAxisIndex: 0 }, Math.max(sy, cy)) as number) ?? 0

      setDragBand({
        left: Math.min(sx, cx), top: Math.min(sy, cy),
        width: Math.abs(cx - sx), height: Math.abs(cy - sy),
        startMs, endMs, yLo, yHi,
      })
    }

    const onUp = (e: MouseEvent) => {
      if (!isDraggingRef.current || !dragStartRef.current) return
      isDraggingRef.current = false
      const { x: sx, y: sy, rect } = dragStartRef.current
      const ex = Math.max(0, Math.min(e.clientX - rect.left, rect.width))
      const ey = Math.max(0, Math.min(e.clientY - rect.top,  rect.height))
      dragStartRef.current = null
      setDragBand(null)

      if (Math.abs(ex - sx) < 6) return  // click, not a drag

      const instance = echartsRef.current?.getEchartsInstance?.()
      if (!instance) return

      const ms0 = instance.convertFromPixel({ xAxisIndex: 0 }, Math.min(sx, ex)) as number
      const ms1 = instance.convertFromPixel({ xAxisIndex: 0 }, Math.max(sx, ex)) as number
      if (!isFinite(ms0) || !isFinite(ms1) || ms1 - ms0 < 1000) return

      // X zoom via dataZoom dispatch
      instance.dispatchAction({ type: 'dataZoom', startValue: ms0, endValue: ms1 })

      // Y zoom: only apply if the user dragged more than ~10px vertically
      if (Math.abs(ey - sy) > 10) {
        const yHi = instance.convertFromPixel({ yAxisIndex: 0 }, Math.min(sy, ey)) as number
        const yLo = instance.convertFromPixel({ yAxisIndex: 0 }, Math.max(sy, ey)) as number
        if (isFinite(yLo) && isFinite(yHi) && yHi > yLo)
          instance.setOption({ yAxis: [{ min: yLo, max: yHi }] })
      }

      // Update Start/Stop inputs so "Fetch & Analyze" re-queries this window
      setStartTime(toUTCDatetimeString(new Date(ms0)))
      setStopTime(toUTCDatetimeString(new Date(ms1)))
      setZoomRange([ms0, ms1])
    }

    document.addEventListener('mousemove', onMove)
    document.addEventListener('mouseup',   onUp)
    return () => {
      document.removeEventListener('mousemove', onMove)
      document.removeEventListener('mouseup',   onUp)
    }
  }, [setStartTime, setStopTime])

  // dataZoom event: scroll-wheel or slider changed the visible X range → sync inputs.
  const handleDataZoom = useCallback((params: {
    start?: number; end?: number; startValue?: number; endValue?: number
    batch?: Array<{ start?: number; end?: number; startValue?: number; endValue?: number }>
  }) => {
    const p  = params.batch?.[0] ?? params
    const sv = p.startValue
    const ev = p.endValue
    if (sv != null && ev != null && isFinite(sv) && isFinite(ev)) {
      setStartTime(toUTCDatetimeString(new Date(sv as number)))
      setStopTime(toUTCDatetimeString(new Date(ev as number)))
      setZoomRange([sv as number, ev as number])
    } else if ((p.start ?? 0) < 0.01 && (p.end ?? 100) > 99.99 && origRange) {
      // Zoomed out to 100% — restore original range in inputs
      setStartTime(toUTCDatetimeString(new Date(origRange[0])))
      setStopTime(toUTCDatetimeString(new Date(origRange[1])))
      setZoomRange(null)
    }
  }, [origRange, setStartTime, setStopTime])

  // Double-click: reset both X and Y zoom to original full-data view.
  const handleChartDoubleClick = useCallback(() => {
    const instance = echartsRef.current?.getEchartsInstance?.()
    if (!instance) return
    instance.dispatchAction({ type: 'dataZoom', start: 0, end: 100 })
    instance.setOption({ yAxis: [{ min: -yMaxRef.current, max: yMaxRef.current }] })
    if (origRange) {
      setStartTime(toUTCDatetimeString(new Date(origRange[0])))
      setStopTime(toUTCDatetimeString(new Date(origRange[1])))
    }
    setZoomRange(null)
  }, [origRange, setStartTime, setStopTime])
  // ─────────────────────────────────────────────────────────────────────────────

  useEffect(() => {
    setSelectedSites(new Set(waveformSites))
  }, [waveformSites])

  const toggleSite = (site: string) => {
    setSelectedSites((prev) => {
      const next = new Set(prev)
      if (next.has(site)) {
        if (next.size > 1) next.delete(site)
      } else {
        next.add(site)
      }
      return next
    })
  }

  const handleFetch = async () => {
    const sites = [...selectedSites]
    if (sites.length === 0) { setError('Select at least one PMU site'); return }

    const start = toHistorianUTC(startTime)
    const stop  = toHistorianUTC(stopTime)
    setLoading(true)
    setError(null)
    setChannels(null)
    setSiteSignals(null)
    setSpectroSite(null)
    setViewTab('waveform')
    setZoomRange(null)
    setOrigRange(null)
    setAnalysisStartTs(null)
    setTracks([])
    setWindows([])
    setWelchPeaks([])
    setWelchPSD(null)
    setHasAnalyzed(false)
    setStatus('Connecting to openHistorian…')

    try {
      const res = await fetch('/api/sttp/historical', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ sites, start_time: start, stop_time: stop }),
      })
      if (!res.ok) {
        const err = await res.json().catch(() => ({}))
        throw new Error((err as { error?: string }).error ?? `HTTP ${res.status}`)
      }

      const data: HistoricalResponse = await res.json()
      const channelSites = Object.keys(data.channels)
      if (channelSites.length === 0 || data.total === 0) {
        setError('No data returned — check the time range and that the sites have archived data')
        return
      }

      const firstCh = data.channels[channelSites[0]]
      const n = firstCh.times.length
      if (n < 2) { setError('Too few samples — try a longer time range'); return }

      const spanSec  = firstCh.times[n - 1] - firstCh.times[0]
      const nativeFs = spanSec > 0 ? Math.max(1, Math.round(n / spanSec)) : 1
      const signal: number[][] = channelSites.map((site) => data.channels[site].freqs)

      const signalMap: Record<string, number[]> = {}
      channelSites.forEach((site, i) => { signalMap[site] = signal[i] })

      const startEpoch = new Date(data.start_time.replace(' ', 'T') + 'Z').getTime() / 1000
      if (!isNaN(startEpoch)) setAnalysisStartTs(startEpoch)

      // Store original time bounds so double-click reset can restore them
      setOrigRange([firstCh.times[0] * 1000, firstCh.times[n - 1] * 1000])

      setChannels(data.channels)
      setSiteSignals(signalMap)
      setSpectroFs(nativeFs)
      setSpectroSite(channelSites[0])
      setStatus(`${data.total} samples · ${channelSites.length} sites · ~${nativeFs} Hz · Running analysis…`)
      await analyze(signal, nativeFs, 'all', undefined, channelSites, ['edmd', 'mp', 'ssi', 'prony', 'bopdmd'])
      const label = `${start.slice(0, 19)} → ${stop.slice(0, 19)}`
      setStatus(`${data.total} samples · ${channelSites.length} sites · ~${nativeFs} Hz`)
      onLoaded(label)
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err))
    } finally {
      setLoading(false)
    }
  }

  // Re-analyze using only the data within the current zoom selection.
  const handleAnalyzeWindow = useCallback(async () => {
    if (!channels || !zoomRange) return
    const [startMs, endMs] = zoomRange
    const sites = Object.keys(channels)

    const filtered: Array<{ site: string; times: number[]; freqs: number[] }> = []
    for (const site of sites) {
      const ch   = channels[site]
      const keep = ch.times.map((t) => t * 1000 >= startMs && t * 1000 <= endMs)
      const times = ch.times.filter((_, i) => keep[i])
      const freqs = ch.freqs.filter((_, i) => keep[i])
      if (times.length >= 4) filtered.push({ site, times, freqs })
    }

    if (filtered.length < 1) {
      setError('Selection window too short or empty')
      return
    }

    const firstCh  = filtered[0]
    const n        = firstCh.times.length
    const spanSec  = firstCh.times[n - 1] - firstCh.times[0]
    const fs       = spanSec > 0 ? Math.max(1, Math.round(n / spanSec)) : 1
    const signal   = filtered.map(({ freqs }) => freqs)
    const siteIds  = filtered.map(({ site }) => site)

    setAnalysisStartTs(firstCh.times[0])
    setTracks([])
    setWindows([])
    setWelchPeaks([])
    setWelchPSD(null)
    setHasAnalyzed(false)

    await analyze(signal, fs, 'all', undefined, siteIds, ['edmd', 'mp', 'ssi', 'prony', 'bopdmd'])

    const fmt = (ms: number) => new Date(ms).toISOString().slice(11, 23) + 'Z'
    onLoaded(`Selection: ${fmt(startMs)} → ${fmt(endMs)}`)
  }, [channels, zoomRange, analyze, onLoaded, setAnalysisStartTs, setTracks, setWindows, setWelchPeaks, setWelchPSD, setHasAnalyzed])

  // Build ECharts option for the historical waveform (Δf = freq − nominal)
  const chartOption = useMemo(() => {
    if (!channels) return null
    const sites = Object.keys(channels)
    if (sites.length === 0) return null

    let maxExcursion = 0
    const seriesData = sites.map((site) => {
      const ch = channels[site]
      const firstValid = ch.freqs.find((f) => f > 0) ?? 60
      const nom    = firstValid > 55 ? 60 : 50
      const deltas = ch.freqs.map((f) => f - nom)
      for (const d of deltas) {
        const abs = Math.abs(d)
        if (abs > maxExcursion) maxExcursion = abs
      }
      return { site, nom, deltas, times: ch.times }
    })
    const yMax = Math.max(0.05, Math.ceil(maxExcursion * 1.1 / 0.05) * 0.05)
    yMaxRef.current = yMax  // captured for double-click Y-axis reset

    const series = seriesData.map(({ site, deltas, times }, idx) => {
      const data = times.map((t, i) => [t * 1000, +deltas[i].toFixed(5)])
      return {
        name: site,
        type: 'line' as const,
        data,
        symbol: 'none',
        lineStyle: { width: 1.5, color: COLOR_PALETTE[idx % COLOR_PALETTE.length] },
        itemStyle:  { color: COLOR_PALETTE[idx % COLOR_PALETTE.length] },
        emphasis:   { disabled: true },
        markLine: {
          silent: true,
          symbol: ['none', 'none'],
          label: { show: false },
          data: [
            { yAxis: 0,           lineStyle: { color: '#334155', type: 'solid'  as const, width: 1 } },
            { yAxis:  yMax * 0.5, lineStyle: { color: '#1e2d45', type: 'dashed' as const, width: 1 } },
            { yAxis: -yMax * 0.5, lineStyle: { color: '#1e2d45', type: 'dashed' as const, width: 1 } },
          ],
        },
      }
    })

    return {
      backgroundColor: 'transparent',
      animation: false,
      tooltip: {
        trigger: 'axis' as const,
        backgroundColor: '#131929',
        borderColor: '#1e2d45',
        textStyle: { color: '#e2e8f0', fontSize: 11 },
        appendToBody: true,
        position: tooltipPosition,
        formatter: (params: { seriesName: string; value: [number, number] }[]) => {
          if (!params?.length) return ''
          const ts  = new Date(params[0].value[0]).toISOString().replace('T', ' ').slice(0, 23) + ' UTC'
          const rows = params.map(p => {
            const v = p.value[1]
            return `<span style="color:${COLOR_PALETTE[sites.indexOf(p.seriesName) % COLOR_PALETTE.length]}">${p.seriesName}</span>: ${v >= 0 ? '+' : ''}${v.toFixed(4)} Hz`
          }).join('<br/>')
          return `<div style="font-size:10px;color:#64748b">${ts}</div>${rows}`
        },
      },
      legend: {
        data: sites,
        textStyle: { color: '#94a3b8', fontSize: 10 },
        bottom: 2,
        itemHeight: 8,
      },
      // Extra bottom room: 16 slider + 6 gap + 20 legend ≈ 42, plus axis labels ≈ 72 total
      grid: { left: 8, right: 8, top: 12, bottom: 72, containLabel: true },
      dataZoom: [
        // Scroll to zoom — drag is handled by the custom rubber band overlay, not ECharts.
        {
          type: 'inside',
          xAxisIndex: 0,
          filterMode: 'filter',
          zoomOnMouseWheel: true,
          moveOnMouseMove: false,
        },
        // Visual range slider below the x-axis
        {
          type: 'slider',
          xAxisIndex: 0,
          filterMode: 'filter',
          height: 16,
          bottom: 22,
          showDetail: true,
          textStyle: { color: '#475569', fontSize: 9 },
          handleStyle: { color: '#00d4ff', borderColor: '#00d4ff' },
          handleSize: '70%',
          fillerColor: 'rgba(0,212,255,0.07)',
          borderColor: '#1e2d45',
          backgroundColor: '#0a1120',
          dataBackground: {
            areaStyle: { color: '#1a2236', opacity: 0.8 },
            lineStyle: { color: '#1e2d45', width: 1 },
          },
          selectedDataBackground: {
            areaStyle: { color: 'rgba(0,212,255,0.12)' },
            lineStyle: { color: 'rgba(0,212,255,0.5)', width: 1 },
          },
          labelFormatter: (val: number) => new Date(val).toISOString().slice(11, 23) + 'Z',
        },
      ],
      xAxis: {
        type: 'time' as const,
        ...darkAxis,
        axisLabel: { ...darkAxis.axisLabel, formatter: (v: number) => new Date(v).toISOString().slice(11, 19) + 'Z' },
      },
      yAxis: {
        type: 'value' as const,
        ...darkAxis,
        min: -yMax,
        max:  yMax,
        axisLabel: { ...darkAxis.axisLabel, formatter: (v: number) => (v >= 0 ? `+${v.toFixed(2)}` : v.toFixed(2)) },
        name: 'Δf (Hz)',
        nameTextStyle: { color: '#64748b', fontSize: 10 },
      },
      series,
    }
  }, [channels])

  const inputStyle: React.CSSProperties = {
    background: '#111827', border: '1px solid #1e2d45', borderRadius: 4,
    color: '#e2e8f0', padding: '4px 8px', fontSize: 12, colorScheme: 'dark',
  }
  const labelStyle: React.CSSProperties = {
    fontSize: 10, color: '#64748b', textTransform: 'uppercase', letterSpacing: '0.06em',
  }

  const hasData = !!channels && !!siteSignals

  // Format a zoom boundary as "HH:MM:SS.mmm"
  const fmtZoom = (ms: number) => new Date(ms).toISOString().slice(11, 23) + 'Z'

  let spectroSignal: number[] = []
  let spectroStartTs: number | undefined
  let spectroLabel: string | undefined

  if (isGlobalBand && siteSignals && Object.keys(siteSignals).length > 0) {
    const siteKeys = Object.keys(siteSignals)
    const minLen   = Math.min(...siteKeys.map((k) => siteSignals[k].length))
    if (minLen > 0) {
      spectroSignal  = Array.from({ length: minLen }, (_, i) =>
        siteKeys.reduce((sum, k) => sum + siteSignals[k][i], 0) / siteKeys.length
      )
      const firstSite = siteKeys[0]
      spectroStartTs  = channels?.[firstSite]?.times?.[0]
      spectroLabel    = `Avg ${siteKeys.length} PMUs · ${minLen} samples · ~${spectroFs} Hz`
    }
  } else {
    spectroSignal  = (spectroSite && siteSignals) ? (siteSignals[spectroSite] ?? []) : []
    spectroStartTs = (spectroSite && channels?.[spectroSite]?.times?.length)
      ? channels[spectroSite].times[0]
      : undefined
    spectroLabel   = spectroSite
      ? `STTP ${spectroSite} · ${spectroSignal.length} samples · ~${spectroFs} Hz`
      : undefined
  }

  return (
    <div style={{ display: 'flex', flexDirection: 'column', height: '100%', gap: 0 }}>

      {/* ── Controls ── */}
      <div style={{ display: 'flex', flexDirection: 'column', gap: 8, padding: '6px 2px', flexShrink: 0 }}>

        <div style={{ display: 'flex', gap: 10, alignItems: 'flex-end', flexWrap: 'wrap' }}>
          <div style={{ display: 'flex', flexDirection: 'column', gap: 2 }}>
            <span style={labelStyle}>Start <span style={{ color: '#00d4ff' }}>UTC</span></span>
            <input
              type="datetime-local" step="0.001"
              value={startTime} onChange={(e) => setStartTime(e.target.value)}
              style={inputStyle} disabled={loading}
            />
          </div>
          <div style={{ display: 'flex', flexDirection: 'column', gap: 2 }}>
            <span style={labelStyle}>Stop <span style={{ color: '#00d4ff' }}>UTC</span></span>
            <input
              type="datetime-local" step="0.001"
              value={stopTime} onChange={(e) => setStopTime(e.target.value)}
              style={inputStyle} disabled={loading}
            />
          </div>

          <div style={{ display: 'flex', flexDirection: 'column', gap: 3, alignSelf: 'flex-end', paddingBottom: 2 }}>
            <span style={{ fontSize: 10, color: '#22c55e', fontVariantNumeric: 'tabular-nums' }}>
              Now UTC: {nowUTC.replace('T', ' ')}
            </span>
            {timeError && (
              <span style={{
                fontSize: 10, color: '#f87171',
                background: 'rgba(127,29,29,0.3)', border: '1px solid #7f1d1d',
                borderRadius: 3, padding: '1px 5px',
              }}>
                {timeError}
              </span>
            )}
          </div>

          <div style={{ display: 'flex', flexDirection: 'column', gap: 2 }}>
            <span style={labelStyle}>Sites</span>
            <div style={{ display: 'flex', gap: 4, flexWrap: 'wrap' }}>
              {waveformSites.length === 0 ? (
                <span style={{ fontSize: 11, color: '#374151' }}>Pin sites in Live Waveform first</span>
              ) : waveformSites.map((site) => {
                const active = selectedSites.has(site)
                return (
                  <button key={site} onClick={() => toggleSite(site)} disabled={loading}
                    style={{
                      padding: '3px 8px',
                      background: active ? 'rgba(0,212,255,0.15)' : '#111827',
                      color: active ? '#00d4ff' : '#64748b',
                      border: `1px solid ${active ? '#00d4ff' : '#1e2d45'}`,
                      borderRadius: 4, cursor: loading ? 'not-allowed' : 'pointer',
                      fontSize: 11, fontWeight: active ? 600 : 400,
                    }}>
                    {site}
                  </button>
                )
              })}
            </div>
          </div>
        </div>

        <div style={{ display: 'flex', gap: 8, alignItems: 'center' }}>
          <button onClick={handleFetch} disabled={loading || selectedSites.size === 0 || !!timeError}
            style={{
              padding: '5px 16px',
              background: loading || selectedSites.size === 0 || !!timeError ? '#1a2236' : '#0099bb',
              color:  loading || selectedSites.size === 0 || !!timeError ? '#64748b' : '#fff',
              border: 'none', borderRadius: 5,
              cursor: loading || selectedSites.size === 0 || !!timeError ? 'not-allowed' : 'pointer',
              fontSize: 12, fontWeight: 600,
            }}>
            {loading
              ? <span style={{ display: 'flex', alignItems: 'center', gap: 6 }}>
                  <span style={{ width: 8, height: 8, borderRadius: '50%', background: '#00d4ff',
                    animation: 'pulse 1.4s ease-in-out infinite', display: 'inline-block' }} />
                  Fetching…
                </span>
              : 'Fetch & Analyze'}
          </button>
          {status && !error && (
            <span style={{ fontSize: 11, color: hasData ? '#22c55e' : '#94a3b8' }}>{status}</span>
          )}
          {error && (
            <span style={{
              fontSize: 11, color: '#f87171', background: 'rgba(127,29,29,0.25)',
              border: '1px solid #7f1d1d', borderRadius: 4, padding: '3px 8px',
            }}>{error}</span>
          )}
        </div>
      </div>

      {/* ── Content (after fetch) ── */}
      {hasData ? (
        <div style={{ flex: 1, minHeight: 0, display: 'flex', flexDirection: 'column' }}>

          {/* Mini tab bar + Analyze Selection */}
          <div style={{
            display: 'flex', alignItems: 'center', gap: 6,
            borderTop: '1px solid #1a2236', padding: '4px 2px',
            flexShrink: 0,
          }}>
            {(['waveform', 'spectrogram'] as ViewTab[]).map((t) => (
              <button key={t} onClick={() => setViewTab(t)}
                style={{
                  padding: '2px 10px',
                  background: viewTab === t ? 'rgba(0,212,255,0.15)' : 'transparent',
                  color: viewTab === t ? '#00d4ff' : '#64748b',
                  border: `1px solid ${viewTab === t ? '#00d4ff' : '#1e2d45'}`,
                  borderRadius: 4, cursor: 'pointer',
                  fontSize: 10, fontWeight: viewTab === t ? 600 : 400,
                }}>
                {t === 'waveform' ? 'Waveform' : 'Spectrogram'}
              </button>
            ))}

            {/* Zoom hint (waveform only, no selection yet) */}
            {viewTab === 'waveform' && !zoomRange && (
              <span style={{ fontSize: 10, color: '#374151', marginLeft: 4 }}>
                drag to select window · scroll to zoom view
              </span>
            )}

            {/* Selection active: show time range + two action options */}
            {viewTab === 'waveform' && zoomRange && (
              <span style={{ display: 'flex', alignItems: 'center', gap: 6, marginLeft: 4 }}>
                <span style={{ fontSize: 10, color: '#475569', fontVariantNumeric: 'tabular-nums' }}>
                  {fmtZoom(zoomRange[0])} → {fmtZoom(zoomRange[1])}
                </span>
                {/* Fast path: analyze already-loaded data, no server round-trip */}
                <button
                  onClick={handleAnalyzeWindow}
                  disabled={globalAnalyzing}
                  title="Re-run modal methods on the selected window using already-loaded data (no re-fetch)"
                  style={{
                    padding: '2px 8px',
                    background: globalAnalyzing ? '#1a2236' : 'rgba(0,212,255,0.15)',
                    color:  globalAnalyzing ? '#475569' : '#00d4ff',
                    border: `1px solid ${globalAnalyzing ? '#1e2d45' : '#00d4ff'}`,
                    borderRadius: 4,
                    cursor: globalAnalyzing ? 'not-allowed' : 'pointer',
                    fontSize: 10, fontWeight: 600,
                    display: 'flex', alignItems: 'center', gap: 4,
                  }}>
                  {globalAnalyzing
                    ? <><span style={{ width: 5, height: 5, borderRadius: '50%', background: '#00d4ff', animation: 'pulse 1.4s ease-in-out infinite', display: 'inline-block' }} /> Analyzing…</>
                    : '↻ Analyze'
                  }
                </button>
                {/* Full path hint: "Fetch & Analyze" button (controls row) now has updated inputs */}
                <span style={{ fontSize: 9, color: '#374151' }}>
                  or Fetch & Analyze↑ for full-res re-fetch
                </span>
              </span>
            )}

            {/* Spectrogram site picker / aggregation badge */}
            {viewTab === 'spectrogram' && siteSignals && Object.keys(siteSignals).length > 1 && (
              <>
                <span style={{ fontSize: 10, color: '#1e2d45' }}>|</span>
                {isGlobalBand ? (
                  <span style={{
                    fontSize: 10, padding: '2px 8px',
                    background: 'rgba(0,212,255,0.12)',
                    border: '1px solid rgba(0,212,255,0.35)',
                    borderRadius: 4, color: '#00d4ff', fontWeight: 600,
                  }}>
                    Avg {Object.keys(siteSignals).length} PMUs
                  </span>
                ) : (
                  Object.keys(siteSignals).map((site) => (
                    <button key={site} onClick={() => setSpectroSite(site)}
                      style={{
                        padding: '2px 8px',
                        background: spectroSite === site ? 'rgba(0,212,255,0.15)' : '#111827',
                        color: spectroSite === site ? '#00d4ff' : '#64748b',
                        border: `1px solid ${spectroSite === site ? '#00d4ff' : '#1e2d45'}`,
                        borderRadius: 4, cursor: 'pointer', fontSize: 10,
                      }}>
                      {site}
                    </button>
                  ))
                )}
              </>
            )}
          </div>

          {/* Tab content */}
          <div style={{ flex: 1, minHeight: 160 }}>
            {viewTab === 'waveform' && chartOption && (
              /* Rubber band zoom container.
                 Crosshair = ready to drag. col-resize = drag in progress.
                 Double-click resets both X and Y zoom to original full-data bounds. */
              <div
                ref={chartContainerRef}
                style={{
                  position: 'relative', width: '100%', height: '100%',
                  cursor: dragBand ? 'col-resize' : 'crosshair',
                  userSelect: 'none',
                }}
                onMouseDown={handleChartMouseDown}
                onDoubleClick={handleChartDoubleClick}
              >
                <ReactECharts
                  ref={echartsRef}
                  option={chartOption}
                  style={{ width: '100%', height: '100%' }}
                  opts={{ renderer: 'canvas' }}
                  onEvents={{ datazoom: handleDataZoom }}
                />

                {/* ── Rubber band selection overlay ── */}
                {dragBand && dragBand.width > 4 && (
                  <div style={{
                    position: 'absolute',
                    left: dragBand.left, top: dragBand.top,
                    width: dragBand.width, height: dragBand.height || '100%',
                    background: 'rgba(0,212,255,0.06)',
                    border: '1px solid rgba(0,212,255,0.6)',
                    boxShadow: 'inset 0 0 0 1px rgba(0,212,255,0.12), 0 0 8px rgba(0,212,255,0.08)',
                    pointerEvents: 'none',
                    zIndex: 10,
                  }}>
                    {/* Start time — top-left */}
                    {dragBand.width > 90 && isFinite(dragBand.startMs) && (
                      <span style={{
                        position: 'absolute', top: 4, left: 4,
                        fontSize: 9, fontVariantNumeric: 'tabular-nums',
                        color: '#00d4ff', background: 'rgba(11,15,26,0.88)',
                        padding: '1px 5px', borderRadius: 3,
                        border: '1px solid rgba(0,212,255,0.25)',
                        whiteSpace: 'nowrap', lineHeight: '14px',
                      }}>
                        {new Date(dragBand.startMs).toISOString().slice(11, 23)}Z
                      </span>
                    )}
                    {/* End time — top-right */}
                    {dragBand.width > 90 && isFinite(dragBand.endMs) && (
                      <span style={{
                        position: 'absolute', top: 4, right: 4,
                        fontSize: 9, fontVariantNumeric: 'tabular-nums',
                        color: '#00d4ff', background: 'rgba(11,15,26,0.88)',
                        padding: '1px 5px', borderRadius: 3,
                        border: '1px solid rgba(0,212,255,0.25)',
                        whiteSpace: 'nowrap', lineHeight: '14px',
                      }}>
                        {new Date(dragBand.endMs).toISOString().slice(11, 23)}Z
                      </span>
                    )}
                    {/* Duration — center bottom */}
                    {dragBand.width > 140 && isFinite(dragBand.endMs - dragBand.startMs) && (
                      <span style={{
                        position: 'absolute', bottom: 4, left: '50%', transform: 'translateX(-50%)',
                        fontSize: 9, color: '#94a3b8', background: 'rgba(11,15,26,0.88)',
                        padding: '1px 6px', borderRadius: 3,
                        border: '1px solid rgba(255,255,255,0.08)',
                        whiteSpace: 'nowrap', lineHeight: '14px',
                      }}>
                        Δt {fmtDuration(dragBand.endMs - dragBand.startMs)}
                        {dragBand.height > 20 && isFinite(dragBand.yHi)
                          ? ` · Δf ${dragBand.yLo.toFixed(3)}→${dragBand.yHi.toFixed(3)} Hz`
                          : ''}
                      </span>
                    )}
                  </div>
                )}
              </div>
            )}
            {viewTab === 'spectrogram' && (
              <Spectrogram
                signal={spectroSignal}
                fs={spectroFs}
                sourceLabel={spectroLabel}
                startTs={spectroStartTs}
              />
            )}
          </div>
        </div>
      ) : !loading && !error && (
        <div style={{
          flex: 1, display: 'flex', alignItems: 'center', justifyContent: 'center',
          color: '#374151', fontSize: 12, textAlign: 'center', padding: '0 16px',
        }}>
          Fetches FREQ from openHistorian for the selected window, then runs all 4 modal methods.
          Results appear in the Mode Chart below.
        </div>
      )}
    </div>
  )
}
