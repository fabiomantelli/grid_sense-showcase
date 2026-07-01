import { useMemo, useState } from 'react'
import ReactECharts from 'echarts-for-react'
import { useAppStore } from '../store/useAppStore'
import { computeConsensus } from '../utils/consensus'
import { tooltipPosition } from '../utils/echarts'

function alertColor(alert: string) {
  return alert === 'UNSTABLE' ? '#ef4444' : alert === 'LOW_DAMP' ? '#f59e0b' : '#22c55e'
}

function mscColor(v: number) {
  return v >= 0.7 ? '#22c55e' : v >= 0.5 ? '#f59e0b' : '#ef4444'
}

export default function WelchPSD() {
  const welchPSD       = useAppStore((s) => s.welchPSD)
  const tracks         = useAppStore((s) => s.tracks)
  const visibleMethods = useAppStore((s) => s.visibleMethods)
  const hasAnalyzed    = useAppStore((s) => s.hasAnalyzed)
  const coherences     = useAppStore((s) => s.coherences)

  const [selectedPeakIdx, setSelectedPeakIdx] = useState(0)

  const clusters = useMemo(() => {
    const visible = (tracks ?? []).filter((t) => visibleMethods.has(t.method))
    return computeConsensus(visible).filter((c) => c.methods.length >= 2)
  }, [tracks, visibleMethods])

  const peaks = welchPSD?.peaks ?? []
  const activePeakIdx = Math.min(selectedPeakIdx, Math.max(peaks.length - 1, 0))

  const psdOption = useMemo(() => {
    if (!welchPSD || !welchPSD.freq_hz || welchPSD.freq_hz.length === 0) return {}

    const freqHz = welchPSD.freq_hz ?? []
    const psdDb  = welchPSD.psd_db  ?? []
    const wPeaks = welchPSD.peaks   ?? []

    const psdData: [number, number][] = freqHz.map((f, i) => [f, psdDb[i]])

    const peakData: [number, number][] = wPeaks.map((p) => {
      let minDiff = Infinity
      let nearestDb = 0
      freqHz.forEach((f, i) => {
        const d = Math.abs(f - p.freq_hz)
        if (d < minDiff) { minDiff = d; nearestDb = psdDb[i] }
      })
      return [p.freq_hz, nearestDb]
    })

    // Vertical lines for each detected Welch peak — makes the peaks that trigger
    // "✓ PSD confirmed" explicitly visible regardless of their dB level in the chart.
    const peakLineData = wPeaks.map((p) => ({
      xAxis: p.freq_hz,
      lineStyle: { color: 'rgba(100,200,255,0.45)', type: 'solid' as const, width: 1 },
      label: {
        show: true,
        position: 'insideStartTop' as const,
        formatter: () => `${p.freq_hz.toFixed(3)}`,
        fontSize: 8,
        color: 'rgba(100,200,255,0.75)',
        distance: 2,
      },
    }))

    const markLineData = clusters.map((c) => {
      const color = alertColor(c.alert)
      return {
        xAxis: c.centerFreq,
        lineStyle: { color, type: 'dashed' as const, width: 1.5, opacity: 0.8 },
        label: {
          show: true,
          position: 'insideEndTop' as const,
          formatter: () => c.centerFreq.toFixed(3),
          fontSize: 9,
          color,
          distance: 4,
        },
      }
    })

    const fMin = freqHz[0]
    const fMax = freqHz[freqHz.length - 1]

    return {
      backgroundColor: 'transparent',
      animation: false,
      grid: { top: 28, right: 24, bottom: 44, left: 58 },
      xAxis: {
        type: 'log' as const,
        name: 'Frequency (Hz)',
        nameLocation: 'middle' as const,
        nameGap: 28,
        nameTextStyle: { color: '#64748b', fontSize: 11 },
        min: fMin,
        max: fMax,
        axisLine: { lineStyle: { color: '#1e2d45' } },
        axisLabel: {
          color: '#64748b',
          fontSize: 10,
          formatter: (v: number) => v < 1 ? v.toFixed(2) : v % 1 === 0 ? String(v) : v.toFixed(1),
        },
        splitLine: { lineStyle: { color: '#1a2236', type: 'dashed' as const } },
      },
      yAxis: {
        type: 'value' as const,
        name: 'PSD (dB)',
        nameTextStyle: { color: '#64748b', fontSize: 11 },
        axisLine: { lineStyle: { color: '#1e2d45' } },
        axisLabel: { color: '#64748b', fontSize: 10 },
        splitLine: { lineStyle: { color: '#1a2236', type: 'dashed' as const } },
      },
      tooltip: {
        trigger: 'axis' as const,
        appendToBody: true,
        position: tooltipPosition,
        axisPointer: { type: 'line' as const, lineStyle: { color: '#1e2d45' } },
        backgroundColor: '#0f1929',
        borderColor: '#1e2d45',
        textStyle: { color: '#e2e8f0', fontSize: 11 },
        formatter: (params: { value: [number, number] }[]) => {
          if (!params.length) return ''
          const [f, db] = params[0].value
          return `${f.toFixed(4)} Hz<br/>${db.toFixed(1)} dB`
        },
      },
      series: [
        {
          type: 'line' as const,
          data: psdData,
          lineStyle: { color: '#00d4ff', width: 1.5 },
          areaStyle: {
            color: {
              type: 'linear' as const,
              x: 0, y: 0, x2: 0, y2: 1,
              colorStops: [
                { offset: 0, color: 'rgba(0,212,255,0.30)' },
                { offset: 1, color: 'rgba(0,212,255,0.02)' },
              ],
            },
          },
          symbol: 'none',
          smooth: false,
          markLine: (markLineData.length > 0 || peakLineData.length > 0) ? {
            silent: true,
            symbol: 'none',
            data: [...peakLineData, ...markLineData],
          } : undefined,
        },
        {
          type: 'scatter' as const,
          data: peakData,
          symbol: 'triangle',
          symbolSize: 9,
          itemStyle: { color: '#fbbf24' },
          tooltip: {
            formatter: (p: { value: [number, number] }) =>
              `Welch peak<br/>${p.value[0].toFixed(4)} Hz<br/>${p.value[1].toFixed(1)} dB`,
          },
          z: 10,
        },
      ],
    }
  }, [welchPSD, clusters])

  // Sorted unique site list derived from coherence pairs
  const sites = useMemo(() => {
    if (!coherences || coherences.length === 0) return []
    const s = new Set<string>()
    for (const c of coherences) { s.add(c.site_a); s.add(c.site_b) }
    return Array.from(s).sort()
  }, [coherences])

  // Coherence heatmap at the selected Welch peak frequency
  const heatmapOption = useMemo(() => {
    if (coherences.length === 0 || sites.length === 0 || peaks.length === 0) return null

    const targetHz = peaks[activePeakIdx].freq_hz

    // For each pair, interpolate MSC to the nearest frequency bin of targetHz
    const mscAt: Record<string, Record<string, number>> = {}
    for (const c of coherences) {
      let nearestMSC = 0
      let minDiff = Infinity
      for (let i = 0; i < c.freq_hz.length; i++) {
        const d = Math.abs(c.freq_hz[i] - targetHz)
        if (d < minDiff) { minDiff = d; nearestMSC = c.msc[i] }
      }
      if (!mscAt[c.site_a]) mscAt[c.site_a] = {}
      if (!mscAt[c.site_b]) mscAt[c.site_b] = {}
      mscAt[c.site_a][c.site_b] = nearestMSC
      mscAt[c.site_b][c.site_a] = nearestMSC
    }

    // [x_idx, y_idx, value] — diagonal uses -1 as a sentinel for "self"
    const data: [number, number, number][] = []
    for (let yi = 0; yi < sites.length; yi++) {
      for (let xi = 0; xi < sites.length; xi++) {
        data.push([xi, yi, xi === yi ? -1 : (mscAt[sites[yi]]?.[sites[xi]] ?? 0)])
      }
    }

    return {
      backgroundColor: 'transparent',
      animation: false,
      grid: { top: 8, right: 16, bottom: 44, left: 80 },
      xAxis: {
        type: 'category' as const,
        data: sites,
        axisLabel: {
          color: '#64748b',
          fontSize: 9,
          rotate: 0,
          interval: 0,
          formatter: (v: string) => v.length > 10 ? v.slice(0, 9) + '…' : v,
        },
        axisLine: { lineStyle: { color: '#1e2d45' } },
        splitArea: { show: true, areaStyle: { color: ['#0b1628', '#0d1a2e'] } },
      },
      yAxis: {
        type: 'category' as const,
        data: sites,
        axisLabel: { color: '#64748b', fontSize: 9, interval: 0 },
        axisLine: { lineStyle: { color: '#1e2d45' } },
        splitArea: { show: true, areaStyle: { color: ['#0b1628', '#0d1a2e'] } },
      },
      visualMap: {
        type: 'piecewise' as const,
        show: false,
        dimension: 2,
        pieces: [
          { gte: 0.7, lte: 1.01, color: '#16803c' },   // coherent — green
          { gte: 0.5, lt: 0.7,   color: '#b45309' },   // borderline — amber
          { gte: 0,   lt: 0.5,   color: '#991b1b' },   // incoherent — red
          { lt: 0,               color: '#0a1422' },   // diagonal sentinel
        ],
      },
      tooltip: {
        trigger: 'item' as const,
        appendToBody: true,
        position: tooltipPosition,
        backgroundColor: '#0f1929',
        borderColor: '#1e2d45',
        textStyle: { color: '#e2e8f0', fontSize: 10 },
        formatter: (p: { value: [number, number, number] }) => {
          const [xi, yi, v] = p.value
          if (xi === yi || v < 0) return ''
          const col = mscColor(v)
          return `<b>${sites[yi]} ↔ ${sites[xi]}</b><br/>MSC @ ${targetHz.toFixed(3)} Hz<br/><span style="color:${col};font-size:13px"><b>${v.toFixed(3)}</b></span>`
        },
      },
      series: [{
        type: 'heatmap' as const,
        data,
        label: {
          show: true,
          formatter: (p: { value: [number, number, number] }) =>
            p.value[2] < 0 ? '—' : p.value[2].toFixed(2),
          fontSize: 9,
          color: '#e2e8f0',
        },
        emphasis: { itemStyle: { borderColor: '#00d4ff', borderWidth: 2 } },
        itemStyle: { borderColor: '#060e1a', borderWidth: 4 },
      }],
    }
  }, [coherences, sites, peaks, activePeakIdx])

  if (!hasAnalyzed) {
    return (
      <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'center', height: '100%', color: '#374151', fontSize: 12 }}>
        Run analysis to compute Welch PSD
      </div>
    )
  }

  if (!welchPSD || !welchPSD.freq_hz || welchPSD.freq_hz.length === 0) {
    return (
      <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'center', height: '100%', color: '#374151', fontSize: 12 }}>
        No PSD data — signal too short
      </div>
    )
  }

  const showHeatmap = heatmapOption !== null

  return (
    <div style={{ display: 'flex', flexDirection: 'column', height: '100%' }}>
      {/* Header */}
      <div style={{ display: 'flex', alignItems: 'center', gap: 12, padding: '3px 4px', flexShrink: 0 }}>
        <span style={{ fontSize: 10, color: '#64748b', letterSpacing: '0.05em' }}>
          WELCH PSD — non-parametric spectral reference
        </span>
        <span style={{ fontSize: 9, color: '#94a3b8' }}>
          <span style={{ color: '#fbbf24' }}>▲</span> Welch peaks
          {clusters.length > 0 && (
            <> &nbsp;
              {clusters.map((c) => (
                <span key={c.centerFreq} style={{ color: alertColor(c.alert), marginLeft: 6 }}>
                  — {c.centerFreq.toFixed(3)} Hz ({c.alert || 'STABLE'})
                </span>
              ))}
            </>
          )}
        </span>
      </div>

      {/* PSD chart */}
      <div style={{ flex: 1, minHeight: 0 }}>
        <ReactECharts option={psdOption} style={{ height: '100%' }} opts={{ renderer: 'canvas' }} lazyUpdate />
      </div>

      {/* MSC coherence heatmap */}
      {showHeatmap && (
        <>
          <div style={{
            display: 'flex', alignItems: 'center', gap: 6, padding: '3px 6px', flexShrink: 0,
            borderTop: '1px solid #1a2236', flexWrap: 'wrap',
          }}>
            <span style={{ fontSize: 9, color: '#64748b', letterSpacing: '0.05em', flexShrink: 0 }}>
              MSC COHERENCE
            </span>
            <span style={{ fontSize: 8, color: '#475569', flexShrink: 0 }}>@ mode:</span>
            {peaks.map((p, i) => (
              <button
                key={i}
                onClick={() => setSelectedPeakIdx(i)}
                style={{
                  background: activePeakIdx === i ? '#0f2a47' : 'transparent',
                  border: `1px solid ${activePeakIdx === i ? '#00d4ff' : '#1e2d45'}`,
                  borderRadius: 3,
                  color: activePeakIdx === i ? '#00d4ff' : '#64748b',
                  fontSize: 8,
                  padding: '1px 5px',
                  cursor: 'pointer',
                  lineHeight: '14px',
                }}
              >
                {p.freq_hz.toFixed(3)} Hz
              </button>
            ))}
            <span style={{ marginLeft: 4, fontSize: 8, color: '#475569', flexShrink: 0 }}>
              <span style={{ color: '#ef4444' }}>■</span> &lt;0.5
              {' '}<span style={{ color: '#f59e0b' }}>■</span> 0.5–0.7
              {' '}<span style={{ color: '#22c55e' }}>■</span> ≥0.7
            </span>
          </div>
          <div style={{ flex: 1, minHeight: 0 }}>
            <ReactECharts option={heatmapOption} style={{ height: '100%' }} opts={{ renderer: 'canvas' }} lazyUpdate />
          </div>
        </>
      )}
    </div>
  )
}
