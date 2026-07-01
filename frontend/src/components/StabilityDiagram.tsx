import { useMemo, useState } from 'react'
import ReactECharts from 'echarts-for-react'
import { useAppStore } from '../store/useAppStore'
import { computeConsensus, type ConsensusCluster } from '../utils/consensus'
import { tooltipPosition } from '../utils/echarts'
import { METHOD_COLOR, METHOD_LABEL } from '../utils/methodColors'

export { METHOD_COLOR, METHOD_LABEL }

const ZETA_SAFE      = 0.10
const ZETA_WARN      = 0.05
const ZETA_X_MIN     = -0.03
const ZETA_X_MAX     = 0.35
const FREQ_Y_PAD     = 0.15   // 15% padding above highest detected mode

function clusterAlertColor(alert: string): string {
  return alert === 'UNSTABLE' ? '#ef4444'
    : alert === 'LOW_DAMP' ? '#f59e0b'
    : alert === 'MARGINAL' ? '#eab308'
    : '#22c55e'
}

// Normalize amplitude to symbol size [4, 18] using sqrt scaling
function ampToSize(amp: number, maxAmp: number): number {
  if (maxAmp <= 0) return 7
  return 4 + 14 * Math.sqrt(Math.max(0, amp) / maxAmp)
}

export default function StabilityDiagram() {
  const tracks         = useAppStore((s) => s.tracks)
  const visibleMethods = useAppStore((s) => s.visibleMethods)
  const hasAnalyzed    = useAppStore((s) => s.hasAnalyzed)
  const welchPeaks     = useAppStore((s) => s.welchPeaks)

  const [focusMode, setFocusMode] = useState(true)

  const visibleTracks = (tracks ?? []).filter((t) =>
    visibleMethods.has(t.method) &&
    Array.isArray(t.freqs) && t.freqs.length > 0 &&
    Array.isArray(t.times) && t.times.length > 0 &&
    Array.isArray(t.zetas),
  )

  // Build per-method scatter: each row = [ζ, freq, amp, timeSec, alertCode]
  const { seriesData, maxAmp, maxFreq, minZeta } = useMemo(() => {
    const byMethod: Record<string, [number, number, number, number, number][]> = {}
    let maxAmp = 0, maxFreq = 0.8, minZeta = Infinity

    for (const tr of visibleTracks) {
      const pts = byMethod[tr.method] ?? (byMethod[tr.method] = [])
      const alertCode = tr.alert === 'UNSTABLE' ? 2 : tr.alert === 'LOW_DAMP' ? 1 : 0

      for (let i = 0; i < tr.times.length; i++) {
        const z = (tr.zetas[i] != null ? tr.zetas[i] : tr.min_zeta)
        const f = tr.freqs[i] ?? 0
        const a = tr.amps[i] ?? 0
        const t = tr.times[i] ?? 0
        if (f <= 0) continue
        pts.push([z, f, a, t, alertCode])
        if (a > maxAmp) maxAmp = a
        if (f > maxFreq) maxFreq = f
        if (z < minZeta) minZeta = z
      }
    }

    return { seriesData: byMethod, maxAmp, maxFreq, minZeta: isFinite(minZeta) ? minZeta : 0 }
  }, [visibleTracks])

  const clusters    = useMemo(() => computeConsensus(visibleTracks, 0.05, 0.20, welchPeaks ?? []), [visibleTracks, welchPeaks])
  const topCluster  = clusters.find((c) => c.methods.length >= 2) ?? clusters[0]

  // Returns 1 = PSD confirmed, 0 = peak not found (dim), -1 = no PSD data (neutral, don't dim).
  const psdState = useMemo(() => (freq: number): number => {
    if (!welchPeaks?.length || freq <= 0) return -1
    return welchPeaks.some((p) => Math.abs(p.freq_hz - freq) / Math.max(p.freq_hz, freq) < 0.05) ? 1 : 0
  }, [welchPeaks])
  const yMax        = maxFreq * (1 + FREQ_Y_PAD)

  const option = useMemo(() => {
    const methods = Object.keys(seriesData)

    // Background danger zones via markArea on the first series (or a phantom series)
    const bgSeries = {
      type: 'scatter',
      data: [],
      silent: true,
      markArea: {
        silent: true,
        data: [
          // Unstable zone: ζ < 0
          [
            { xAxis: ZETA_X_MIN, itemStyle: { color: 'rgba(127,29,29,0.18)' } },
            { xAxis: 0 },
          ],
          // Low-damp warning zone: 0 ≤ ζ < 5%
          [
            { xAxis: 0, itemStyle: { color: 'rgba(120,53,15,0.13)' } },
            { xAxis: ZETA_WARN },
          ],
          // Caution zone: 5% ≤ ζ < 10%
          [
            { xAxis: ZETA_WARN, itemStyle: { color: 'rgba(161,98,7,0.07)' } },
            { xAxis: ZETA_SAFE },
          ],
        ],
      },
      markLine: {
        symbol: 'none',
        silent: true,
        lineStyle: { type: 'dashed', width: 1 },
        label: { fontSize: 9 },
        data: [
          {
            xAxis: ZETA_WARN,
            lineStyle: { color: '#f59e0b' },
            label: { formatter: 'ζ = 5%', color: '#f59e0b', position: 'end' },
          },
          {
            xAxis: ZETA_SAFE,
            lineStyle: { color: '#475569' },
            label: { formatter: 'ζ = 10%', color: '#475569', position: 'end' },
          },
          {
            xAxis: 0,
            lineStyle: { color: '#ef4444', type: 'solid', width: 1.5 },
            label: { formatter: 'Stability boundary', color: '#ef4444', position: 'start' },
          },
        ],
      },
    }

    // Welch PSD peak reference lines (horizontal — fixed frequency)
    const welchLines = (welchPeaks ?? []).slice(0, 6).map((p) => ({
      yAxis: p.freq_hz,
      lineStyle: { color: 'rgba(100,116,139,0.4)', type: 'dotted' as const, width: 1 },
      label: { formatter: `${p.freq_hz.toFixed(3)} Hz`, color: '#475569', fontSize: 9, position: 'start' as const },
    }))

    // isConsensusFreq: true when a scatter point's frequency is within ±5% of a
    // confirmed cluster (≥2 methods). Used for the 3-tier opacity visual hierarchy.
    const isConsensusFreq = (freq: number) =>
      clusters.some((c) => c.methods.length >= 2 &&
        Math.abs(freq - c.centerFreq) / Math.max(freq, c.centerFreq) < 0.05)

    // Consensus cluster overlay — diamonds, one per cluster with ≥2 agreeing methods.
    // Drawn above the raw scatter (z:10) so operators immediately see the synthesised modes.
    // Symbol size grows with method count (more methods → more confident → larger diamond).
    const clusterPoints = clusters
      .filter((c) => c.methods.length >= 2)
      .map((c) => {
        const ac = clusterAlertColor(c.alert)
        return {
          value: [c.centerZeta, c.centerFreq],
          symbolSize: Math.min(16 + c.methods.length * 3, 32),
          itemStyle: { color: `${ac}22`, borderColor: ac, borderWidth: 2.5 },
          label: {
            formatter: `${c.centerFreq.toFixed(3)} Hz  ${c.methods.length} meth\nζ ${(c.centerZeta * 100).toFixed(1)}%`,
            color: ac,
          },
          _cl: c as unknown as Record<string, unknown>,
        }
      })

    const clusterSeries = clusterPoints.length > 0 ? {
      name: '__clusters__',
      type: 'scatter' as const,
      symbol: 'diamond',
      z: 10,
      label: { show: false },
      data: clusterPoints,
      emphasis: { scale: 1.15 },
    } : null

    // 3-tier opacity visual hierarchy (ARTeMIS Modal / BPA MANGO best practice):
    //   Tier 1 — Consensus pole (within ±5% of a cluster center):
    //            full color based on alert severity — the "signal"
    //   Tier 2 — Non-consensus, PSD present/neutral:
    //            dimmed background context; more visible in Explore mode
    //   Tier 3 — Non-consensus, no PSD peak found:
    //            near-invisible ghost; just enough to show method scatter
    // Alert borders (red/amber) are always preserved regardless of opacity.
    const methodSeries = methods.map((method) => ({
      name: METHOD_LABEL[method] ?? method,
      type: 'scatter',
      color: METHOD_COLOR[method] ?? '#94a3b8',
      data: seriesData[method].map(([z, f, a, t, alert]) => {
        const ps = psdState(f)
        const inCluster = isConsensusFreq(f)
        let baseOpacity: number
        if (inCluster) {
          // Consensus pole: vivid. PSD-rejected ones are slightly discounted.
          baseOpacity = ps === 0
            ? 0.42
            : (alert === 2 ? 1.0 : alert === 1 ? 0.85 : 0.72)
        } else {
          // Non-consensus: dimmed. Focus mode halves opacity vs Explore mode.
          baseOpacity = ps === 0
            ? (focusMode ? 0.07 : 0.14)
            : (focusMode ? 0.16 : 0.32)
        }
        return {
          value: [z, f],
          symbolSize: ampToSize(a, maxAmp),
          itemStyle: {
            color: METHOD_COLOR[method] ?? '#94a3b8',
            opacity: baseOpacity,
            borderColor: alert === 2 ? '#ef4444' : alert === 1 ? '#f59e0b' : 'transparent',
            borderWidth: alert >= 1 ? 1.5 : 0,
          },
          _meta: { method, z, f, a, t, alert, ps },
        }
      }),
      emphasis: { scale: 1.4 },
    }))

    return {
      backgroundColor: 'transparent',
      animation: false,
      legend: {
        data: methods.map((m) => ({
          name: METHOD_LABEL[m] ?? m,
          icon: 'circle',
          itemStyle: { color: METHOD_COLOR[m] ?? '#94a3b8' },
        })),
        textStyle: { color: '#94a3b8', fontSize: 10 },
        top: 4,
        right: 16,
        itemWidth: 10,
        itemHeight: 10,
      },
      tooltip: {
        trigger: 'item',
        appendToBody: true,
        enterable: true,
        hideDelay: 800,
        position: tooltipPosition,
        backgroundColor: '#131929',
        borderColor: '#1e2d45',
        textStyle: { color: '#e2e8f0', fontSize: 11 },
        formatter: (params: { data: Record<string, unknown>; seriesName: string }) => {
          const d = params.data
          // Cluster marker tooltip
          if (d._cl) {
            const c = d._cl as ConsensusCluster
            const ac = clusterAlertColor(c.alert)
            const alertStr = c.alert === 'UNSTABLE' ? 'UNSTABLE'
              : c.alert === 'LOW_DAMP' ? 'LOW DAMP'
              : c.alert === 'MARGINAL' ? 'MARGINAL' : 'STABLE'
            return [
              `<b>Consensus — ${c.methods.length} method${c.methods.length > 1 ? 's' : ''}</b>`,
              `f = <b>${c.centerFreq.toFixed(4)} Hz</b>`,
              `ζ = <b style="color:${ac}">${(c.centerZeta * 100).toFixed(2)}%</b>  (min ${(c.minZeta * 100).toFixed(2)}%)`,
              `Methods: ${c.methods.map((m) => METHOD_LABEL[m] ?? m).join(', ')}`,
              `<b style="color:${ac}">${alertStr}</b>  · trust ${(c.trustScore * 100).toFixed(0)}%`,
              c.psdConfirmed ? '<span style="color:#22c55e">✓ PSD confirmed</span>' : '',
            ].filter(Boolean).join('<br/>')
          }
          // Raw scatter point tooltip
          const m = d._meta as Record<string, number> | undefined
          if (!m) return ''
          const alertLabel = m.alert === 2 ? '<b style="color:#ef4444">UNSTABLE</b>'
            : m.alert === 1 ? '<b style="color:#f59e0b">LOW DAMP</b>'
            : '<span style="color:#22c55e">STABLE</span>'
          const psdLabel = m.ps === 1
            ? '<span style="color:#22c55e">✓ PSD confirmed</span>'
            : m.ps === 0
              ? '<span style="color:#ef4444">✗ No Welch PSD peak — possible artifact</span>'
              : '<span style="color:#475569">— No Welch PSD data</span>'
          return [
            `<b>${params.seriesName}</b>`,
            `ζ = <b>${(m.z * 100).toFixed(2)}%</b>`,
            `f = <b>${m.f.toFixed(4)} Hz</b>`,
            `Amp = ${m.a.toFixed(4)}`,
            `t = ${m.t.toFixed(1)} s`,
            alertLabel,
            psdLabel,
          ].join('<br/>')
        },
      },
      grid: { left: 58, right: 20, top: 44, bottom: 46 },
      xAxis: {
        type: 'value',
        name: 'Damping Ratio ζ',
        nameLocation: 'middle',
        nameGap: 28,
        nameTextStyle: { color: '#64748b', fontSize: 10 },
        min: ZETA_X_MIN,
        max: ZETA_X_MAX,
        axisLabel: {
          color: '#64748b',
          fontSize: 9,
          formatter: (v: number) => `${(v * 100).toFixed(0)}%`,
        },
        axisLine: { lineStyle: { color: '#1e2d45' } },
        splitLine: { lineStyle: { color: '#1a2236' } },
      },
      yAxis: {
        type: 'value',
        name: 'Frequency [Hz]',
        nameTextStyle: { color: '#64748b', fontSize: 10 },
        min: 0,
        max: yMax,
        axisLabel: {
          color: '#64748b',
          fontSize: 9,
          formatter: (v: number) => v.toFixed(2),
        },
        axisLine: { lineStyle: { color: '#1e2d45' } },
        splitLine: { lineStyle: { color: '#1a2236' } },
        ...(welchLines.length > 0 ? {
          markLine: {
            symbol: 'none',
            silent: true,
            data: welchLines,
          },
        } : {}),
      },
      series: [bgSeries, ...methodSeries, ...(clusterSeries ? [clusterSeries] : [])],
    }
  }, [seriesData, maxAmp, yMax, welchPeaks, psdState, clusters, focusMode])

  // ── Empty state ──────────────────────────────────────────────────────────────
  if (!hasAnalyzed || visibleTracks.length === 0) {
    return (
      <div style={{
        display: 'flex', flexDirection: 'column', alignItems: 'center', justifyContent: 'center',
        height: '100%', gap: 8, color: '#475569',
      }}>
        <span style={{ fontSize: 28 }}>σ+jω</span>
        <span style={{ fontSize: 12 }}>Run analysis to populate the stability diagram</span>
        <span style={{ fontSize: 10, color: '#374151', textAlign: 'center', maxWidth: 280 }}>
          Each point = one mode in one analysis window.
          Tight clusters = consistent detection · wide scatter = uncertain mode.
        </span>
      </div>
    )
  }

  return (
    <div style={{ display: 'flex', flexDirection: 'column', height: '100%', gap: 0 }}>
      {/* Summary header */}
      <div style={{
        display: 'flex', gap: 16, padding: '4px 8px', flexShrink: 0, flexWrap: 'wrap',
        borderBottom: '1px solid #1a2236', background: '#0d1526',
      }}>
        {/* Minimum ζ */}
        <span style={{ fontSize: 11, color: '#94a3b8' }}>
          Min ζ:{' '}
          <span style={{
            fontFamily: 'monospace', fontWeight: 700,
            color: minZeta < 0 ? '#ef4444' : minZeta < ZETA_WARN ? '#f59e0b' : '#22c55e',
          }}>
            {(minZeta * 100).toFixed(2)}%
          </span>
        </span>

        {/* Top consensus cluster */}
        {topCluster && (
          <span style={{ fontSize: 11, color: '#94a3b8' }}>
            Top mode:{' '}
            <span style={{ color: '#e2e8f0', fontFamily: 'monospace', fontWeight: 600 }}>
              {topCluster.centerFreq.toFixed(3)} Hz
            </span>
            {' '}·{' '}
            <span style={{ color: '#e2e8f0', fontFamily: 'monospace' }}>
              ζ {(topCluster.centerZeta * 100).toFixed(2)}%
            </span>
            {' '}·{' '}
            <span style={{ color: '#94a3b8' }}>
              {topCluster.methods.length} methods
            </span>
          </span>
        )}

        {/* Focus / Explore toggle */}
        <button
          onClick={() => setFocusMode((v) => !v)}
          title={focusMode
            ? 'Focus mode: non-consensus poles dimmed — click to show all poles at full opacity (Explore mode)'
            : 'Explore mode: all poles visible — click to dim non-consensus poles (Focus mode)'}
          style={{
            padding: '2px 9px',
            background: focusMode ? 'rgba(0,212,255,0.10)' : 'transparent',
            color: focusMode ? '#00d4ff' : '#475569',
            border: `1px solid ${focusMode ? '#00d4ff' : '#1e2d45'}`,
            borderRadius: 3, cursor: 'pointer', fontSize: 10,
            fontWeight: focusMode ? 600 : 400,
          }}
        >
          {focusMode ? '◉ Focus' : '○ Explore'}
        </button>

        {/* Zone legend */}
        <span style={{ marginLeft: 'auto', display: 'flex', gap: 10, alignItems: 'center' }}>
          {[
            { label: 'UNSTABLE', color: 'rgba(127,29,29,0.6)', text: '#ef4444' },
            { label: 'LOW DAMP  (ζ < 5%)', color: 'rgba(120,53,15,0.5)', text: '#f59e0b' },
            { label: 'CAUTION (ζ < 10%)', color: 'rgba(161,98,7,0.35)', text: '#b45309' },
          ].map((z) => (
            <span key={z.label} style={{ display: 'flex', alignItems: 'center', gap: 4, fontSize: 9 }}>
              <span style={{ width: 10, height: 10, background: z.color, borderRadius: 2, flexShrink: 0 }} />
              <span style={{ color: z.text }}>{z.label}</span>
            </span>
          ))}
        </span>
      </div>

      {/* Chart */}
      <div style={{ flex: 1, minHeight: 0 }}>
        <ReactECharts
          option={option}
          style={{ height: '100%', width: '100%' }}
          opts={{ renderer: 'canvas' }}
          notMerge={false}
        />
      </div>

      {/* Footer: point size legend */}
      <div style={{
        padding: '3px 10px', borderTop: '1px solid #1a2236', background: '#0d1526',
        fontSize: 9, color: '#374151', display: 'flex', gap: 12, alignItems: 'center', flexShrink: 0,
      }}>
        <span>◆ = consensus cluster ≥2 methods (size ∝ method count)</span>
        <span>·</span>
        <span>Vivid dots = consensus poles · Dim dots = single-method (background context)</span>
        <span>·</span>
        <span>Ghost (very dim) = no Welch PSD peak ±5%</span>
        <span>·</span>
        <span>Dotted lines = Welch PSD peaks</span>
      </div>
    </div>
  )
}
