import React, { useMemo } from 'react'
import ReactECharts from 'echarts-for-react'
import { useAppStore } from '../store/useAppStore'
import type { TrackDTO, WindowResult, WelchPeak } from '../types'
import { computeConsensus } from '../utils/consensus'
import { tooltipPosition } from '../utils/echarts'
import { METHOD_COLOR, METHOD_LABEL_SHORT } from '../utils/methodColors'

// ── Colour / style helpers ─────────────────────────────────────────────────

// Alert-state variants derived from the canonical stable color.
// LOW_DAMP lightens toward white; UNSTABLE is always red.
const METHOD_COLORS: Record<string, Record<string, string>> = {
  edmd:   { UNSTABLE: '#ef4444', LOW_DAMP: '#f97316', MARGINAL: '#eab308', '': METHOD_COLOR.edmd },
  mp:     { UNSTABLE: '#ef4444', LOW_DAMP: '#fbbf24', MARGINAL: '#eab308', '': METHOD_COLOR.mp },
  ssi:    { UNSTABLE: '#ef4444', LOW_DAMP: '#c084fc', MARGINAL: '#eab308', '': METHOD_COLOR.ssi },
  prony:  { UNSTABLE: '#ef4444', LOW_DAMP: '#86efac', MARGINAL: '#eab308', '': METHOD_COLOR.prony },
  bopdmd: { UNSTABLE: '#ef4444', LOW_DAMP: '#d1d5db', MARGINAL: '#eab308', '': METHOD_COLOR.bopdmd },
  era:    { UNSTABLE: '#ef4444', LOW_DAMP: '#67e8f9', MARGINAL: '#eab308', '': METHOD_COLOR.era },
  esprit: { UNSTABLE: '#ef4444', LOW_DAMP: '#fda4af', MARGINAL: '#eab308', '': METHOD_COLOR.esprit },
}

function trackColor(method: string | undefined, alert: string) {
  const p = METHOD_COLORS[method ?? 'edmd'] ?? METHOD_COLORS['edmd']
  return p[alert] ?? p['']
}

function lineType(method: string | undefined): 'solid' | 'dashed' | 'dotted' {
  if (method === 'mp' || method === 'ssi') return 'dashed'
  if (method === 'prony') return 'dotted'
  return 'solid'
}

function meanFreq(tr: TrackDTO) {
  if (!Array.isArray(tr.freqs) || tr.freqs.length === 0) return 0
  return tr.freqs.reduce((a, b) => a + b, 0) / tr.freqs.length
}

// A track is spectrally confirmed if its mean frequency is within ±5% of any Welch PSD peak.
function isSpecConfirmed(tr: TrackDTO, peaks: WelchPeak[]): boolean {
  if (!peaks.length) return false
  const f = meanFreq(tr)
  return peaks.some((p) => Math.abs(f - p.freq_hz) / p.freq_hz < 0.05)
}

const METHOD_LABEL: Record<string, string> = METHOD_LABEL_SHORT
const BAND_LABEL: Record<string, string> = {
  'inter-area': 'Inter-Area',
  'local-inter': 'Local',
  'local': 'Local',
  'sub-sync': 'Sub-sync',
}
const TREND_ARROW: Record<string, string> = { degrading: '↓', improving: '↑', stable: '→' }

// ── Mode summary table ──────────────────────────────────────────────────────

function ModeTable({ tracks, welchPeaks }: { tracks: TrackDTO[]; welchPeaks: WelchPeak[] }) {
  const hasCIs = tracks.some(tr => tr.method === 'bopdmd' && tr.zeta_ci_lo?.length)
  const headers = ['Method', 'Freq (Hz)', 'Band', 'Min ζ%', 'Max ζ%', 'Trend', 'Alert', 'Spec', ...(hasCIs ? ['95% CI (ζ)'] : [])]
  return (
    <table style={{ width: '100%', borderCollapse: 'collapse', fontSize: 11 }}>
      <thead>
        <tr style={{ color: '#64748b', background: '#0b1220' }}>
          {headers.map(h => (
            <th key={h} style={{
              textAlign: (h === 'Freq (Hz)' || h === 'Min ζ%' || h === 'Max ζ%' || h === 'Spec' || h === '95% CI (ζ)') ? 'right' : 'left',
              padding: '5px 12px', fontWeight: 500, fontSize: 10,
              borderBottom: '1px solid #1a2236', letterSpacing: '0.04em',
              position: 'sticky', top: 0, background: '#0b1220', zIndex: 1,
            }}>{h}</th>
          ))}
        </tr>
      </thead>
      <tbody>
        {tracks.map((tr, i) => {
          const alertColor = tr.alert === 'UNSTABLE' ? '#ef4444'
            : tr.alert === 'LOW_DAMP' ? '#f59e0b'
            : tr.alert === 'MARGINAL' ? '#eab308' : '#94a3b8'
          const trend = TREND_ARROW[tr.trend] ?? '→'
          const confirmed = isSpecConfirmed(tr, welchPeaks)
          const zetaCIHi = tr.zeta_ci_hi
          const zetaCILo = tr.zeta_ci_lo
          let ciLabel = ''
          if (tr.method === 'bopdmd' && zetaCILo?.length && zetaCIHi?.length) {
            const loMin = Math.min(...zetaCILo) * 100
            const hiMax = Math.max(...zetaCIHi) * 100
            ciLabel = `[${loMin.toFixed(1)}%, ${hiMax.toFixed(1)}%]`
          }
          const maxZeta = Array.isArray(tr.zetas) && tr.zetas.length > 0
            ? Math.max(...tr.zetas) * 100 : null
          const rowBg = i % 2 === 0 ? 'transparent' : 'rgba(255,255,255,0.015)'
          return (
            <tr key={i} style={{ borderBottom: '1px solid #0f1520', background: rowBg }}>
              <td style={{ padding: '5px 12px' }}>
                <span style={{
                  fontSize: 10, padding: '2px 7px', borderRadius: 3, fontWeight: 700,
                  background: `${trackColor(tr.method, tr.alert)}22`,
                  border: `1px solid ${trackColor(tr.method, tr.alert)}55`,
                  color: trackColor(tr.method, tr.alert),
                  letterSpacing: '0.04em',
                }}>
                  {METHOD_LABEL[tr.method] ?? tr.method}
                </span>
              </td>
              <td style={{ padding: '5px 12px', textAlign: 'right', color: '#e2e8f0', fontVariantNumeric: 'tabular-nums', fontWeight: 600 }}>
                {meanFreq(tr).toFixed(3)}
              </td>
              <td style={{ padding: '5px 12px', color: '#64748b', fontSize: 10 }}>
                {BAND_LABEL[tr.freq_band] ?? tr.freq_band ?? '—'}
              </td>
              <td style={{ padding: '5px 12px', textAlign: 'right', color: alertColor, fontVariantNumeric: 'tabular-nums', fontWeight: 600 }}>
                {((tr.min_zeta ?? 0) * 100).toFixed(1)}%
              </td>
              <td style={{ padding: '5px 12px', textAlign: 'right', color: '#64748b', fontVariantNumeric: 'tabular-nums' }}>
                {maxZeta !== null ? `${maxZeta.toFixed(1)}%` : '—'}
              </td>
              <td style={{ padding: '5px 12px', color: '#64748b', fontSize: 10 }}>
                <span style={{ color: tr.trend === 'degrading' ? '#f87171' : tr.trend === 'improving' ? '#4ade80' : '#64748b' }}>
                  {trend}
                </span>
                {' '}{tr.trend ?? 'stable'}
              </td>
              <td style={{ padding: '5px 12px' }}>
                {tr.alert ? (
                  <span style={{
                    fontSize: 10, padding: '2px 7px', borderRadius: 3, fontWeight: 700,
                    background: tr.alert === 'UNSTABLE' ? 'rgba(239,68,68,0.15)'
                      : tr.alert === 'MARGINAL' ? 'rgba(234,179,8,0.15)' : 'rgba(245,158,11,0.15)',
                    border: `1px solid ${tr.alert === 'UNSTABLE' ? 'rgba(239,68,68,0.5)'
                      : tr.alert === 'MARGINAL' ? 'rgba(234,179,8,0.5)' : 'rgba(245,158,11,0.5)'}`,
                    color: alertColor,
                  }}>
                    {tr.alert}
                  </span>
                ) : (
                  <span style={{ color: '#334155', fontSize: 10 }}>—</span>
                )}
              </td>
              <td style={{ padding: '5px 12px', textAlign: 'right' }}>
                {welchPeaks.length > 0 ? (
                  confirmed
                    ? <span style={{ color: '#22c55e', fontSize: 12 }} title="Spectrally confirmed by Welch PSD">✓</span>
                    : <span style={{ color: '#374151', fontSize: 10 }}>—</span>
                ) : null}
              </td>
              {hasCIs && (
                <td style={{ padding: '5px 12px', textAlign: 'right', color: '#64748b', fontVariantNumeric: 'tabular-nums', fontSize: 10 }}>
                  {ciLabel || '—'}
                </td>
              )}
            </tr>
          )
        })}
      </tbody>
    </table>
  )
}

// ── Standalone Table panel (reads from store, used as its own tab) ───────────

export function ModeTablePanel() {
  const tracks         = useAppStore((s) => s.tracks)
  const welchPeaks     = useAppStore((s) => s.welchPeaks)
  const hasAnalyzed    = useAppStore((s) => s.hasAnalyzed)
  const visibleMethods = useAppStore((s) => s.visibleMethods)

  if (!hasAnalyzed) {
    return (
      <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'center', height: '100%', color: '#374151', fontSize: 12 }}>
        Run analysis to see mode table
      </div>
    )
  }

  const safeTracks = (tracks ?? [])
    .filter((tr) => visibleMethods.has(tr.method))
    .filter((tr) => Array.isArray(tr.freqs) && tr.freqs.length > 0
         && Array.isArray(tr.times) && Array.isArray(tr.zetas))

  if (!safeTracks.length) {
    return (
      <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'center', height: '100%', color: '#374151', fontSize: 12 }}>
        No stable mode tracks detected
      </div>
    )
  }

  return (
    <div style={{ height: '100%', overflow: 'auto' }}>
      <ModeTable tracks={safeTracks} welchPeaks={welchPeaks ?? []} />
    </div>
  )
}

// ── ECharts option builder ──────────────────────────────────────────────────

function utcLabel(ms: number): string {
  const d = new Date(ms)
  return `${String(d.getUTCHours()).padStart(2,'0')}:${String(d.getUTCMinutes()).padStart(2,'0')}:${String(d.getUTCSeconds()).padStart(2,'0')}`
}

function toMs(t: number, startTs: number | null): number {
  return startTs !== null ? (startTs + t) * 1000 : t
}

function buildOption(tracks: TrackDTO[], windows: WindowResult[], hasKMSCI: boolean, consensusFreqs: number[], startTs: number | null, welchPeaks: WelchPeak[]) {
  const isUtc = startTs !== null
  const darkAxis = {
    axisLine:  { lineStyle: { color: '#1e2d45' } },
    splitLine: { lineStyle: { color: '#111827' } },
    axisLabel: { color: '#64748b', fontSize: 10 },
    nameTextStyle: { color: '#64748b', fontSize: 10 },
  }

  // Grid layout — top leaves room for the scrollable legend row (~24 px ≈ 8%);
  // bottom on the last grid ensures x-axis labels are never clipped by the table below.
  const grids = hasKMSCI
    ? [
        { top: '14%', height: '25%', left: 62, right: 20 },
        { top: '46%', height: '20%', left: 62, right: 20 },
        { top: '73%', bottom: '9%',  left: 62, right: 20 },
      ]
    : [
        { top: '12%', height: '38%', left: 62, right: 20 },
        { top: '57%', bottom: '9%',  left: 62, right: 20 },
      ]

  const nGrids = hasKMSCI ? 3 : 2

  const xAxes = Array.from({ length: nGrids }, (_, i) => ({
    gridIndex: i,
    type: isUtc ? 'time' as const : 'value' as const,
    name: i === nGrids - 1 ? (isUtc ? 'Time (UTC)' : 'Time (s)') : '',
    axisLabel: {
      show: i === nGrids - 1,
      color: '#64748b',
      fontSize: 10,
      ...(isUtc ? { formatter: (val: number) => utcLabel(val) } : {}),
    },
    axisLine:  { lineStyle: { color: '#1e2d45' } },
    splitLine: { lineStyle: { color: '#111827' } },
  }))

  // nameLocation:'middle' places the label alongside the axis (rotated 90°) so it never
  // bleeds upward into the grid above.
  const yAxes = [
    { gridIndex: 0, type: 'value' as const, name: 'Freq (Hz)', scale: true, nameLocation: 'middle' as const, nameRotate: 90, nameGap: 40, ...darkAxis },
    { gridIndex: 1, type: 'value' as const, name: 'Damp (%)',  scale: true, nameLocation: 'middle' as const, nameRotate: 90, nameGap: 40, ...darkAxis },
    ...(hasKMSCI ? [{ gridIndex: 2, type: 'value' as const, name: 'KMSCI', min: 0, max: 1.05, nameLocation: 'middle' as const, nameRotate: 90, nameGap: 40, ...darkAxis }] : []),
  ]

  // Consensus band markArea in frequency grid (where ≥2 methods agree)
  const consensusBandSeries = consensusFreqs.length > 0 ? [{
    type: 'line' as const,
    xAxisIndex: 0, yAxisIndex: 0,
    data: [], z: 0, silent: true,
    markArea: {
      silent: true,
      data: consensusFreqs.map((f) => [
        { yAxis: f - 0.03, itemStyle: { color: 'rgba(255,255,255,0.055)' } },
        { yAxis: f + 0.03 },
      ]),
    },
  }] : []

  // Welch PSD peaks: thin horizontal lines at each confirmed spectral frequency.
  // Brighter line for stronger peaks (power > 0.5), dimmer for weaker ones.
  const welchSeries = welchPeaks.length > 0 ? [{
    type: 'line' as const,
    xAxisIndex: 0, yAxisIndex: 0,
    data: [], z: 1, silent: true,
    markLine: {
      symbol: 'none',
      animation: false,
      label: {
        show: true,
        position: 'insideEndTop' as const,
        formatter: (p: { data: { yAxis: number; name: string } }) => p.data.name,
        color: 'rgba(134,197,255,0.7)',
        fontSize: 8,
      },
      lineStyle: { type: 'dashed' as const, width: 1, color: 'rgba(100,180,255,0.35)' },
      data: welchPeaks.map((p) => ({
        yAxis: p.freq_hz,
        name: `${p.freq_hz.toFixed(3)}`,
        lineStyle: { color: p.power > 0.5 ? 'rgba(100,180,255,0.55)' : 'rgba(100,180,255,0.25)' },
      })),
    },
  }] : []

  // Raw window scatter (freq chart, grey dots behind tracks)
  const scatterData = windows.flatMap(w => w.modes.map(m => [toMs(w.time_sec, startTs), m.freq_hz]))
  const scatterSeries = scatterData.length > 0 ? [{
    type: 'scatter' as const,
    xAxisIndex: 0, yAxisIndex: 0,
    data: scatterData,
    symbolSize: 3,
    itemStyle: { color: 'rgba(100,116,139,0.30)' },
    emphasis: { disabled: true },
    z: 1,
    silent: true,
  }] : []

  // BOP-DMD 95% CI bands — stacked area approach (lower bound base + upper delta fill)
  const freqCIBands = tracks.flatMap((tr, idx) => {
    if (tr.method !== 'bopdmd' || !tr.freq_ci_lo?.length || !tr.freq_ci_hi?.length) return []
    const stackKey = `bopfq${idx}`
    return [
      {
        type: 'line' as const, xAxisIndex: 0, yAxisIndex: 0,
        data: tr.times.map((t, j) => [toMs(t, startTs), tr.freq_ci_lo![j]]),
        lineStyle: { opacity: 0 }, areaStyle: { opacity: 0 },
        stack: stackKey, symbol: 'none', silent: true, z: 2,
      },
      {
        type: 'line' as const, xAxisIndex: 0, yAxisIndex: 0,
        data: tr.times.map((t, j) => [toMs(t, startTs), (tr.freq_ci_hi![j] ?? 0) - (tr.freq_ci_lo![j] ?? 0)]),
        lineStyle: { opacity: 0 },
        areaStyle: { color: 'rgba(226,232,240,0.10)', origin: 'auto' as const },
        stack: stackKey, symbol: 'none', silent: true, z: 2,
      },
    ]
  })

  const dampCIBands = tracks.flatMap((tr, idx) => {
    if (tr.method !== 'bopdmd' || !tr.zeta_ci_lo?.length || !tr.zeta_ci_hi?.length) return []
    const stackKey = `bopdp${idx}`
    return [
      {
        type: 'line' as const, xAxisIndex: 1, yAxisIndex: 1,
        data: tr.times.map((t, j) => [toMs(t, startTs), (tr.zeta_ci_lo![j] ?? 0) * 100]),
        lineStyle: { opacity: 0 }, areaStyle: { opacity: 0 },
        stack: stackKey, symbol: 'none', silent: true, z: 2,
      },
      {
        type: 'line' as const, xAxisIndex: 1, yAxisIndex: 1,
        data: tr.times.map((t, j) => [toMs(t, startTs), ((tr.zeta_ci_hi![j] ?? 0) - (tr.zeta_ci_lo![j] ?? 0)) * 100]),
        lineStyle: { opacity: 0 },
        areaStyle: { color: 'rgba(226,232,240,0.10)', origin: 'auto' as const },
        stack: stackKey, symbol: 'none', silent: true, z: 2,
      },
    ]
  })

  // Frequency tracks
  const freqSeries = tracks.map(tr => ({
    type: 'line' as const,
    xAxisIndex: 0, yAxisIndex: 0,
    name: `${METHOD_LABEL[tr.method] ?? tr.method} ${meanFreq(tr).toFixed(3)} Hz`,
    data: tr.times.map((t, j) => [toMs(t, startTs), tr.freqs[j]]),
    smooth: false,
    itemStyle: { color: trackColor(tr.method, tr.alert) },
    lineStyle: { width: 2, type: lineType(tr.method) },
    symbolSize: 4, z: 3,
  }))

  // Damping zones (dummy series carries markArea + markLine)
  const dummyDamp = {
    type: 'line' as const,
    xAxisIndex: 1, yAxisIndex: 1,
    data: [], z: 0, silent: true,
    markLine: {
      symbol: 'none',
      lineStyle: { color: '#374151', type: 'dashed' as const, width: 1 },
      label: { color: '#64748b', fontSize: 9 },
      data: [
        { yAxis: 0, name: '0%' },
        { yAxis: 5, name: '5%' },
        { yAxis: -5, name: '-5%' },
      ],
    },
    markArea: {
      silent: true,
      data: [
        [{ yAxis: -50, itemStyle: { color: 'rgba(239,68,68,0.12)' } }, { yAxis: 0 }],
        [{ yAxis: 0,   itemStyle: { color: 'rgba(249,115,22,0.10)' } }, { yAxis: 5 }],
        [{ yAxis: 5,   itemStyle: { color: 'rgba(34,197,94,0.06)' }  }, { yAxis: 50 }],
      ],
    },
  }

  // Damping tracks
  const dampSeries = tracks.map(tr => ({
    type: 'line' as const,
    xAxisIndex: 1, yAxisIndex: 1,
    name: `${METHOD_LABEL[tr.method] ?? tr.method} ${meanFreq(tr).toFixed(3)} Hz`,
    data: tr.times.map((t, j) => [toMs(t, startTs), tr.zetas[j] * 100]),
    smooth: false,
    itemStyle: { color: trackColor(tr.method, tr.alert) },
    lineStyle: { width: 2, type: lineType(tr.method) },
    symbolSize: 4, z: 3,
    markPoint: {
      data: tr.zetas
        .map((z, j) => z < 0
          ? { coord: [toMs(tr.times[j], startTs), z * 100], symbol: 'triangle', symbolRotate: 180, symbolSize: 8 }
          : null)
        .filter(Boolean) as object[],
      itemStyle: { color: '#ef4444' },
    },
  }))

  // KMSCI threshold (dummy) + KMSCI tracks
  const kmsciThreshold = hasKMSCI ? [{
    type: 'line' as const,
    xAxisIndex: 2, yAxisIndex: 2,
    data: [], silent: true, z: 0,
    markLine: {
      symbol: 'none',
      lineStyle: { color: '#3b82f6', type: 'dashed' as const, width: 1 },
      label: { color: '#3b82f6', fontSize: 9, formatter: 'inter-area ≥ 0.45' },
      data: [{ yAxis: 0.45 }],
    },
  }] : []

  const kmsciSeries = hasKMSCI
    ? tracks
        .filter(tr => tr.method === 'edmd' && tr.kmscis?.some(v => v > 0))
        .map(tr => ({
          type: 'line' as const,
          xAxisIndex: 2, yAxisIndex: 2,
          name: `KMSCI ${meanFreq(tr).toFixed(3)} Hz`,
          data: tr.times.map((t, j) => [toMs(t, startTs), tr.kmscis?.[j] ?? 0]),
          smooth: false,
          itemStyle: { color: trackColor(tr.method, tr.alert) },
          lineStyle: { width: 1.5, type: 'solid' as const },
          symbolSize: 3, z: 3,
        }))
    : []

  const trackNames = tracks.map(tr => `${METHOD_LABEL[tr.method] ?? tr.method} ${meanFreq(tr).toFixed(3)} Hz`)

  return {
    backgroundColor: 'transparent',
    tooltip: {
      trigger: 'axis' as const,
      backgroundColor: '#131929',
      borderColor: '#1e2d45',
      textStyle: { color: '#e2e8f0', fontSize: 11 },
      appendToBody: true,
      position: tooltipPosition,
    },
    axisPointer: {
      link: [{ xAxisIndex: 'all' as const }],
      label: { backgroundColor: '#1e2d45' },
    },
    legend: {
      data: trackNames,
      top: 0,
      type: 'scroll' as const,
      textStyle: { color: '#64748b', fontSize: 9 },
      inactiveColor: '#1e2d45',
      itemWidth: 14, itemHeight: 8,
      padding: [2, 8],
    },
    dataZoom: [{
      type: 'inside' as const,
      xAxisIndex: Array.from({ length: nGrids }, (_, i) => i),
      filterMode: 'none' as const,
    }],
    grid: grids,
    xAxis: xAxes,
    yAxis: yAxes,
    series: [
      ...consensusBandSeries,
      ...welchSeries,
      ...scatterSeries,
      ...freqCIBands,
      ...dampCIBands,
      dummyDamp,
      ...freqSeries,
      ...dampSeries,
      ...kmsciThreshold,
      ...kmsciSeries,
    ],
  }
}

// ── Main component ──────────────────────────────────────────────────────────
// React.memo: prevents re-renders triggered by App re-rendering at 50 fps
// (App subscribes to liveFrames without a selector, causing the entire tree to
//  cascade on every PMU frame; ModeChart has no props so memo is a perfect shield).

const ModeChart = React.memo(function ModeChart() {
  const tracks          = useAppStore((s) => s.tracks)
  const windows         = useAppStore((s) => s.windows)
  const hasAnalyzed     = useAppStore((s) => s.hasAnalyzed)
  const analyzeError    = useAppStore((s) => s.analyzeError)
  const visibleMethods  = useAppStore((s) => s.visibleMethods)
  const analysisStartTs = useAppStore((s) => s.analysisStartTs)
  const welchPeaks      = useAppStore((s) => s.welchPeaks)

  // All hooks must come before any early return (Rules of Hooks).
  const safeTracks = useMemo(() =>
    (tracks ?? [])
      .filter((tr) => visibleMethods.has(tr.method))
      .filter((tr) => Array.isArray(tr.freqs) && tr.freqs.length > 0
           && Array.isArray(tr.times) && Array.isArray(tr.zetas)),
    [tracks, visibleMethods],
  )

  const hasKMSCI = useMemo(() =>
    visibleMethods.has('edmd') && safeTracks.some(
      tr => tr.method === 'edmd' && Array.isArray(tr.kmscis) && tr.kmscis.some(v => v > 0),
    ),
    [safeTracks, visibleMethods],
  )

  const consensusFreqs = useMemo(() =>
    computeConsensus(safeTracks)
      .filter((c) => c.methods.length >= 2)
      .map((c) => c.centerFreq),
    [safeTracks],
  )

  // buildOption is the most expensive step; only recompute when analysis data changes.
  const option = useMemo(
    () => buildOption(safeTracks, windows ?? [], hasKMSCI, consensusFreqs, analysisStartTs, welchPeaks ?? []),
    [safeTracks, windows, hasKMSCI, consensusFreqs, analysisStartTs, welchPeaks],
  )

  // Before first analysis
  if (!hasAnalyzed) {
    return (
      <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'center', height: '100%', color: '#374151', fontSize: 12 }}>
        Run analysis to see mode tracks
      </div>
    )
  }

  // Analysis failed with an error
  if (analyzeError) {
    return (
      <div style={{ display: 'flex', flexDirection: 'column', alignItems: 'center', justifyContent: 'center', height: '100%', gap: 6 }}>
        <span style={{ color: '#ef4444', fontSize: 12 }}>Analysis failed</span>
        <span style={{ color: '#64748b', fontSize: 11, textAlign: 'center', maxWidth: 380, fontFamily: 'monospace' }}>
          {analyzeError}
        </span>
      </div>
    )
  }

  // Analysis ran but no persistent tracks found
  if (!safeTracks.length) {
    const hasScatter = (windows ?? []).length > 0
    if (!hasScatter) {
      return (
        <div style={{ display: 'flex', flexDirection: 'column', alignItems: 'center', justifyContent: 'center', height: '100%', gap: 6 }}>
          <span style={{ color: '#64748b', fontSize: 12 }}>No stable modes detected</span>
          <span style={{ color: '#374151', fontSize: 11, textAlign: 'center', maxWidth: 320 }}>
            Signal may lack oscillatory content or is too short. Try a historical event for best results.
          </span>
        </div>
      )
    }
    // Scatter-only chart: show raw window detections even without persistent tracks
  }

  return (
    <ReactECharts
      option={option}
      style={{ height: '100%' }}
      opts={{ renderer: 'canvas' }}
      lazyUpdate
    />
  )
})

export default ModeChart
