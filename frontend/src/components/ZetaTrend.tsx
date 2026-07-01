import { useMemo, useState } from 'react'
import ReactECharts from 'echarts-for-react'
import { useAppStore } from '../store/useAppStore'
import { getAllCIHistory, ciHistorySize } from '../store/ciHistory'
import { tooltipPosition } from '../utils/echarts'
import { METHOD_COLOR } from '../utils/methodColors'

// ── Helpers ───────────────────────────────────────────────────────────────────

function linReg(xs: number[], ys: number[]): { slope: number; intercept: number } {
  const n = xs.length
  if (n < 2) return { slope: 0, intercept: ys[0] ?? 0 }
  let sx = 0, sy = 0, sxy = 0, sx2 = 0
  for (let i = 0; i < n; i++) {
    sx += xs[i]; sy += ys[i]; sxy += xs[i] * ys[i]; sx2 += xs[i] * xs[i]
  }
  const denom = n * sx2 - sx * sx
  if (Math.abs(denom) < 1e-10) return { slope: 0, intercept: sy / n }
  const slope = (n * sxy - sx * sy) / denom
  return { slope, intercept: (sy - slope * sx) / n }
}

// Distinct colors for up to 8 tracked modes in continuous view
const FREQ_PALETTE = [
  '#00d4ff', '#f59e0b', '#a855f7', '#22c55e',
  '#f97316', '#06b6d4', '#8b5cf6', '#e2e8f0',
]

// ── View-mode toggle ─────────────────────────────────────────────────────────

function ViewToggle({
  mode,
  onChange,
  ciCount,
}: {
  mode: 'run' | 'continuous'
  onChange: (m: 'run' | 'continuous') => void
  ciCount: number
}) {
  return (
    <div style={{ display: 'flex', gap: 4, alignItems: 'center' }}>
      {(['run', 'continuous'] as const).map((v) => {
        const active = mode === v
        const label = v === 'run' ? 'Per Run' : 'Continuous CI'
        return (
          <button
            key={v}
            onClick={() => onChange(v)}
            title={
              v === 'run'
                ? 'Damping ratio per analysis window in the current run'
                : 'BOP-DMD 95% CI accumulated across successive auto-analysis runs (last 10 min)'
            }
            style={{
              padding: '2px 9px',
              background: active ? 'rgba(0,212,255,0.12)' : 'transparent',
              color: active ? '#00d4ff' : '#64748b',
              border: `1px solid ${active ? '#00d4ff' : '#1e2d45'}`,
              borderRadius: 3,
              cursor: 'pointer',
              fontSize: 10,
              fontWeight: active ? 600 : 400,
              display: 'flex',
              alignItems: 'center',
              gap: 5,
            }}
          >
            {label}
            {v === 'continuous' && ciCount > 0 && (
              <span style={{
                fontSize: 8,
                padding: '1px 4px',
                background: active ? 'rgba(0,212,255,0.18)' : '#1a2236',
                color: active ? '#00d4ff' : '#475569',
                borderRadius: 3,
              }}>
                {ciCount} pts
              </span>
            )}
          </button>
        )
      })}
    </div>
  )
}

// ── Per-run view (original) ───────────────────────────────────────────────────

function useRunViewOption(displayTracks: ReturnType<typeof useAppStore.getState>['tracks']) {
  return useMemo(() => {
    if (!displayTracks || displayTracks.length === 0) return { option: {}, slopeSummary: [] }

    let tMin = Infinity, tMax = -Infinity, yMax = 0
    for (const tr of displayTracks) {
      for (const t of tr.times) { if (t < tMin) tMin = t; if (t > tMax) tMax = t }
      for (const z of tr.zetas) { const pct = z * 100; if (pct > yMax) yMax = pct }
    }
    yMax = Math.max(yMax * 1.15, 10)

    const series: object[] = []
    const slopeSummary: { label: string; slopePctHr: number; color: string }[] = []

    for (const tr of displayTracks) {
      const color = METHOD_COLOR[tr.method] ?? '#94a3b8'
      const zetaPct = tr.zetas.map((z) => z * 100)
      const pts: [number, number][] = tr.times.map((t, i) => [t, zetaPct[i]])
      const { slope, intercept } = linReg(tr.times, zetaPct)
      const trendPts: [number, number][] = [
        [tMin, slope * tMin + intercept],
        [tMax, slope * tMax + intercept],
      ]
      const label = `${tr.method.toUpperCase()} ${tr.freqs[0]?.toFixed(3) ?? ''}Hz`

      // 95% CI band — shown when the method has CI arrays (BOP-DMD, Prony, MP)
      const hasCi = tr.zeta_ci_lo?.length === tr.times.length && tr.zeta_ci_hi?.length === tr.times.length
      if (hasCi) {
        const ciLoPts: [number, number][] = tr.times.map((t, i) => [t, (tr.zeta_ci_lo![i] ?? tr.zetas[i]) * 100])
        const ciHiBand: [number, number][] = tr.times.map((t, i) => [
          t,
          ((tr.zeta_ci_hi![i] ?? tr.zetas[i]) - (tr.zeta_ci_lo![i] ?? tr.zetas[i])) * 100,
        ])
        const ciGroupId = `ci-${label}`
        series.push({
          type: 'line', name: `${label} CI lo`, data: ciLoPts,
          stack: ciGroupId, symbol: 'none', lineStyle: { opacity: 0 },
          areaStyle: { color: 'transparent' }, tooltip: { show: false }, z: 1,
        })
        series.push({
          type: 'line', name: `${label} CI hi`, data: ciHiBand,
          stack: ciGroupId, symbol: 'none', lineStyle: { opacity: 0 },
          areaStyle: { color: `${color}22` }, tooltip: { show: false }, z: 1,
        })
      }

      series.push({
        type: 'scatter', name: label, data: pts,
        symbolSize: 4, itemStyle: { color }, z: 3,
      })
      series.push({
        type: 'line', name: `${label} trend`, data: trendPts,
        lineStyle: { color, type: 'dashed' as const, width: 1, opacity: 0.55 },
        symbol: 'none', tooltip: { show: false },
      })

      slopeSummary.push({ label, slopePctHr: slope * 3600, color })
    }

    // Reference lines
    series.push({
      type: 'scatter', data: [],
      markLine: {
        silent: true, symbol: ['none', 'none'],
        data: [
          { yAxis: 3, lineStyle: { color: '#f59e0b', type: 'dashed' as const, width: 1.5 },
            label: { show: true, formatter: '3% LOW DAMP', color: '#f59e0b', fontSize: 8, position: 'insideEndTop' as const } },
          { yAxis: 0, lineStyle: { color: '#ef4444', type: 'solid' as const, width: 1.5 },
            label: { show: true, formatter: 'UNSTABLE', color: '#ef4444', fontSize: 8, position: 'insideEndTop' as const } },
        ],
      },
    })

    const opt = {
      animation: false,
      backgroundColor: 'transparent',
      grid: { top: 20, right: 24, bottom: 36, left: 50 },
      legend: {
        data: displayTracks.map((tr) => `${tr.method.toUpperCase()} ${tr.freqs[0]?.toFixed(3) ?? ''}Hz`),
        textStyle: { color: '#94a3b8', fontSize: 9 },
        bottom: 0, itemHeight: 6, itemWidth: 10,
      },
      xAxis: {
        type: 'value' as const, name: 'Time (s)',
        nameLocation: 'middle' as const, nameGap: 22,
        nameTextStyle: { color: '#64748b', fontSize: 10 },
        min: tMin, max: tMax,
        axisLine: { lineStyle: { color: '#1e2d45' } },
        axisLabel: { color: '#64748b', fontSize: 10 },
        splitLine: { lineStyle: { color: '#1a2236', type: 'dashed' as const } },
      },
      yAxis: {
        type: 'value' as const, name: 'ζ (%)',
        nameTextStyle: { color: '#64748b', fontSize: 10 },
        min: 0, max: yMax,
        axisLine: { lineStyle: { color: '#1e2d45' } },
        axisLabel: { color: '#64748b', fontSize: 10, formatter: (v: number) => v.toFixed(1) },
        splitLine: { lineStyle: { color: '#1a2236', type: 'dashed' as const } },
      },
      tooltip: {
        trigger: 'item' as const, appendToBody: true, position: tooltipPosition,
        backgroundColor: '#0f1929', borderColor: '#1e2d45',
        textStyle: { color: '#e2e8f0', fontSize: 11 },
        formatter: (p: { seriesName: string; value: [number, number] }) =>
          `${p.seriesName}<br/>t = ${p.value[0].toFixed(1)} s<br/>ζ = ${p.value[1].toFixed(2)}%`,
      },
      series,
    }

    return { option: opt, slopeSummary }
  }, [displayTracks])
}

// ── Continuous CI view ────────────────────────────────────────────────────────

function useContinuousOption(tracks: ReturnType<typeof useAppStore.getState>['tracks']) {
  return useMemo(() => {
    // Reading ciHistory inside useMemo that depends on `tracks` means we
    // re-read it every time a new analysis completes — correct behavior.
    const ciHistory = getAllCIHistory()
    if (ciHistory.length === 0) return null

    let yMax = 0
    let tMin = Infinity
    let tMax = -Infinity

    for (const { pts } of ciHistory) {
      for (const p of pts) {
        const hiPct = p.ci_hi * 100
        if (hiPct > yMax) yMax = hiPct
        if (p.wallTime < tMin) tMin = p.wallTime
        if (p.wallTime > tMax) tMax = p.wallTime
      }
    }
    yMax = Math.max(yMax * 1.15, 10)

    const series: object[] = []

    ciHistory.forEach(({ freq, pts }, idx) => {
      const color = FREQ_PALETTE[idx % FREQ_PALETTE.length]
      const label = `${freq.toFixed(2)} Hz`
      const tMs = (t: number) => t * 1000

      // CI lower baseline (transparent fill, stacked)
      const ciGroupId = `ci-${label}`
      series.push({
        type: 'line',
        name: `${label} CI lo`,
        data: pts.map((p) => [tMs(p.wallTime), p.ci_lo * 100]),
        stack: ciGroupId,
        symbol: 'none',
        lineStyle: { opacity: 0 },
        areaStyle: { color: 'transparent' },
        tooltip: { show: false },
        z: 1,
      })

      // CI band width (filled area stacked on top of baseline)
      series.push({
        type: 'line',
        name: `${label} CI band`,
        data: pts.map((p) => [tMs(p.wallTime), (p.ci_hi - p.ci_lo) * 100]),
        stack: ciGroupId,
        symbol: 'none',
        lineStyle: { opacity: 0 },
        areaStyle: { color: `${color}28` },
        tooltip: { show: false },
        z: 1,
      })

      // Central ζ line
      series.push({
        type: 'line',
        name: label,
        color,
        data: pts.map((p) => [tMs(p.wallTime), p.zeta * 100]),
        symbol: 'circle',
        symbolSize: 5,
        lineStyle: { color, width: 1.5 },
        itemStyle: { color },
        z: 3,
      })
    })

    // Alert reference lines
    series.push({
      type: 'scatter', data: [],
      markLine: {
        silent: true, symbol: ['none', 'none'],
        data: [
          { yAxis: 3, lineStyle: { color: '#f59e0b', type: 'dashed' as const, width: 1.5 },
            label: { show: true, formatter: '3% LOW DAMP', color: '#f59e0b', fontSize: 8, position: 'insideEndTop' as const } },
          { yAxis: 0, lineStyle: { color: '#ef4444', type: 'solid' as const, width: 1.5 },
            label: { show: true, formatter: 'UNSTABLE', color: '#ef4444', fontSize: 8, position: 'insideEndTop' as const } },
        ],
      },
    })

    const opt = {
      animation: false,
      backgroundColor: 'transparent',
      grid: { top: 20, right: 24, bottom: 40, left: 50 },
      legend: {
        data: ciHistory.map(({ freq }, i) => ({
          name: `${freq.toFixed(2)} Hz`,
          icon: 'circle',
          itemStyle: { color: FREQ_PALETTE[i % FREQ_PALETTE.length] },
        })),
        textStyle: { color: '#94a3b8', fontSize: 9 },
        bottom: 0, itemHeight: 6, itemWidth: 10,
      },
      xAxis: {
        type: 'time' as const,
        axisLine: { lineStyle: { color: '#1e2d45' } },
        axisLabel: {
          color: '#64748b', fontSize: 9,
          formatter: (val: number) => {
            const diffMin = (Date.now() - val) / 60000
            if (diffMin < 0.5) return 'now'
            return `-${diffMin.toFixed(0)}m`
          },
        },
        splitLine: { lineStyle: { color: '#1a2236', type: 'dashed' as const } },
        min: tMin * 1000,
        max: tMax * 1000 + 5000,
      },
      yAxis: {
        type: 'value' as const, name: 'ζ (%)',
        nameTextStyle: { color: '#64748b', fontSize: 10 },
        min: 0, max: yMax,
        axisLine: { lineStyle: { color: '#1e2d45' } },
        axisLabel: { color: '#64748b', fontSize: 10, formatter: (v: number) => v.toFixed(1) },
        splitLine: { lineStyle: { color: '#1a2236', type: 'dashed' as const } },
      },
      tooltip: {
        trigger: 'item' as const, appendToBody: true, position: tooltipPosition,
        backgroundColor: '#0f1929', borderColor: '#1e2d45',
        textStyle: { color: '#e2e8f0', fontSize: 11 },
        formatter: (p: { seriesName: string; value: [number, number] }) => {
          if (!p.value || p.seriesName.includes('CI')) return ''
          const d = new Date(p.value[0])
          const timeStr = d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit' })
          return `<b>${p.seriesName}</b> (BOP-DMD)<br/>ζ = <b>${p.value[1].toFixed(2)}%</b><br/>${timeStr}`
        },
      },
      series,
    }

    return opt
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [tracks])  // re-run whenever a new analysis completes
}

// ── Main component ────────────────────────────────────────────────────────────

export default function ZetaTrend() {
  const tracks         = useAppStore((s) => s.tracks)
  const visibleMethods = useAppStore((s) => s.visibleMethods)
  const hasAnalyzed    = useAppStore((s) => s.hasAnalyzed)

  const [viewMode, setViewMode] = useState<'run' | 'continuous'>('run')

  const visibleTracks = useMemo(
    () => (tracks ?? []).filter((t) => visibleMethods.has(t.method) && t.times.length >= 2),
    [tracks, visibleMethods],
  )

  const displayTracks = useMemo(
    () => [...visibleTracks].sort((a, b) => a.min_zeta - b.min_zeta).slice(0, 8),
    [visibleTracks],
  )

  const { option: runOption, slopeSummary } = useRunViewOption(displayTracks)
  const continuousOption = useContinuousOption(tracks)
  const ciCount = useMemo(() => ciHistorySize(), [tracks])

  if (!hasAnalyzed) {
    return (
      <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'center', height: '100%', color: '#374151', fontSize: 12 }}>
        Run analysis to compute ζ(t) trend
      </div>
    )
  }

  return (
    <div style={{ display: 'flex', flexDirection: 'column', height: '100%' }}>

      {/* Header row */}
      <div style={{ display: 'flex', alignItems: 'center', gap: 12, padding: '3px 4px', flexShrink: 0 }}>
        <span style={{ fontSize: 10, color: '#64748b', letterSpacing: '0.05em' }}>
          {viewMode === 'run' ? 'DAMPING RATIO EVOLUTION — linear trend per track' : 'BOP-DMD 95% CI — CONTINUOUS ACROSS RUNS'}
        </span>
        <div style={{ marginLeft: 'auto' }}>
          <ViewToggle mode={viewMode} onChange={setViewMode} ciCount={ciCount} />
        </div>
      </div>

      {/* Chart or empty state */}
      {viewMode === 'run' ? (
        displayTracks.length === 0 ? (
          <div style={{ flex: 1, display: 'flex', alignItems: 'center', justifyContent: 'center', color: '#374151', fontSize: 12 }}>
            No tracks with ≥3 windows — try a longer signal or wider band
          </div>
        ) : (
          <div style={{ flex: 1, minHeight: 0 }}>
            <ReactECharts option={runOption} style={{ height: '100%' }} opts={{ renderer: 'canvas' }} lazyUpdate />
          </div>
        )
      ) : (
        continuousOption ? (
          <div style={{ flex: 1, minHeight: 0 }}>
            <ReactECharts option={continuousOption} style={{ height: '100%' }} opts={{ renderer: 'canvas' }} lazyUpdate />
          </div>
        ) : (
          <div style={{ flex: 1, display: 'flex', flexDirection: 'column', alignItems: 'center', justifyContent: 'center', gap: 8, color: '#374151' }}>
            <span style={{ fontSize: 28, opacity: 0.3 }}>σ±ε</span>
            <span style={{ fontSize: 12 }}>No CI history yet</span>
            <span style={{ fontSize: 10, color: '#334155', textAlign: 'center', maxWidth: 300 }}>
              Enable <b style={{ color: '#64748b' }}>Auto analysis</b> — after 2+ BOP-DMD runs the
              95% confidence interval trend will appear here automatically.
            </span>
          </div>
        )
      )}

      {/* Slope summary (run view only) */}
      {viewMode === 'run' && slopeSummary.length > 0 && (
        <div style={{
          display: 'flex', gap: 12, flexWrap: 'wrap', padding: '3px 4px',
          flexShrink: 0, borderTop: '1px solid #1a2236',
        }}>
          {slopeSummary.map(({ label, slopePctHr, color }) => {
            const sign = slopePctHr >= 0 ? '+' : ''
            const trendColor = slopePctHr < -0.5 ? '#ef4444' : slopePctHr < 0 ? '#f59e0b' : '#22c55e'
            return (
              <span key={label} style={{ fontSize: 10, color: '#94a3b8' }}>
                <span style={{ color }}>{label}</span>
                {' '}
                <span style={{ color: trendColor, fontWeight: 600, fontVariantNumeric: 'tabular-nums' }}>
                  {sign}{slopePctHr.toFixed(2)} %/hr
                </span>
              </span>
            )
          })}
        </div>
      )}

      {/* Continuous view footnote */}
      {viewMode === 'continuous' && continuousOption && (
        <div style={{
          padding: '3px 6px', borderTop: '1px solid #1a2236', flexShrink: 0,
          fontSize: 9, color: '#374151', display: 'flex', gap: 10, alignItems: 'center',
        }}>
          <span>BOP-DMD bootstrap 95% CI · mean across windows per run · last 10 min</span>
          <span>·</span>
          <span>Shaded band = [CI_lo, CI_hi] · Line = mean ζ</span>
          <span style={{ marginLeft: 'auto', color: '#1e2d45' }}>{ciCount} snapshots</span>
        </div>
      )}
    </div>
  )
}
