import { useState } from 'react'
import ReactECharts from 'echarts-for-react'
import { useEdmd } from '../hooks/useEdmd'
import type { VMDResponse } from '../types'
import { tooltipPosition } from '../utils/echarts'

interface Props {
  signal: number[]
  fs: number
  sourceLabel?: string
}

const IMF_COLORS = ['#00d4ff', '#f59e0b', '#22c55e', '#a855f7', '#ef4444', '#f97316']

function buildOption(result: VMDResponse, fs: number) {
  const n = result.imfs[0]?.length ?? 0
  const times = Array.from({ length: n }, (_, i) => +(i / fs).toFixed(3))

  const series = result.imfs.map((imf, k) => ({
    type: 'line' as const,
    name: `IMF ${k + 1}: ${result.center_freqs[k].toFixed(3)} Hz`,
    data: imf.map((v, i) => [times[i], +v.toFixed(6)]),
    smooth: false,
    showSymbol: false,
    lineStyle: { width: 1.2, color: IMF_COLORS[k % IMF_COLORS.length] },
    itemStyle: { color: IMF_COLORS[k % IMF_COLORS.length] },
  }))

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
    },
    legend: {
      data: series.map((s) => s.name),
      top: 0,
      type: 'scroll' as const,
      textStyle: { color: '#64748b', fontSize: 9 },
      inactiveColor: '#1e2d45',
      itemWidth: 14, itemHeight: 8,
    },
    dataZoom: [{ type: 'inside' as const, filterMode: 'none' as const }],
    grid: { left: 56, right: 20, top: 28, bottom: 36 },
    xAxis: {
      type: 'value' as const,
      name: 'Time (s)',
      nameLocation: 'middle' as const,
      nameGap: 24,
      nameTextStyle: { color: '#64748b', fontSize: 10 },
      axisLabel: { color: '#64748b', fontSize: 10 },
      axisLine: { lineStyle: { color: '#1e2d45' } },
      splitLine: { lineStyle: { color: '#111827' } },
    },
    yAxis: {
      type: 'value' as const,
      name: 'Δf (Hz)',
      nameLocation: 'middle' as const,
      nameRotate: 90,
      nameGap: 40,
      nameTextStyle: { color: '#64748b', fontSize: 10 },
      axisLabel: { color: '#64748b', fontSize: 10 },
      axisLine: { lineStyle: { color: '#1e2d45' } },
      splitLine: { lineStyle: { color: '#111827' } },
      scale: true,
    },
    series,
  }
}

export default function VMDPanel({ signal, fs, sourceLabel }: Props) {
  const [K, setK] = useState(3)
  const [alpha, setAlpha] = useState(2000)
  const [result, setResult] = useState<VMDResponse | null>(null)
  const [loading, setLoading] = useState(false)
  const [analyzing, setAnalyzing] = useState(false)
  const [error, setError] = useState('')
  const { analyze } = useEdmd()

  const handleDecompose = async () => {
    if (!signal.length) return
    setLoading(true)
    setError('')
    setResult(null)
    try {
      const res = await fetch('/api/vmd', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ signal, fs, config: { k: K, alpha } }),
      })
      if (!res.ok) {
        const body = await res.json().catch(() => ({}))
        throw new Error((body as { error?: string }).error ?? `HTTP ${res.status}`)
      }
      const data: VMDResponse = await res.json()
      setResult(data)
    } catch (e) {
      setError(String(e))
    } finally {
      setLoading(false)
    }
  }

  const handleAnalyzeIMFs = async () => {
    if (!result) return
    setAnalyzing(true)
    try {
      await analyze(result.imfs, fs, 'all')
    } finally {
      setAnalyzing(false)
    }
  }

  return (
    <div style={{ display: 'flex', flexDirection: 'column', height: '100%', gap: 8 }}>
      {/* Controls */}
      <div style={{ display: 'flex', alignItems: 'center', gap: 10, flexWrap: 'wrap', flexShrink: 0 }}>
        {/* K slider */}
        <div style={{ display: 'flex', alignItems: 'center', gap: 5 }}>
          <span style={{ fontSize: 11, color: '#64748b' }}>K =</span>
          <input
            type="range" min={2} max={6} step={1} value={K}
            onChange={(e) => setK(Number(e.target.value))}
            style={{ width: 80, accentColor: '#00d4ff' }}
          />
          <span style={{ fontSize: 12, color: '#e2e8f0', fontVariantNumeric: 'tabular-nums', minWidth: 12 }}>{K}</span>
        </div>

        {/* Alpha */}
        <div style={{ display: 'flex', alignItems: 'center', gap: 5 }}>
          <span style={{ fontSize: 11, color: '#64748b' }}>α =</span>
          <input
            type="number" min={100} max={10000} step={100} value={alpha}
            onChange={(e) => setAlpha(Number(e.target.value))}
            style={{
              width: 68, padding: '2px 6px', fontSize: 11,
              background: '#111827', color: '#e2e8f0',
              border: '1px solid #1e2d45', borderRadius: 4,
            }}
          />
        </div>

        <button
          onClick={handleDecompose}
          disabled={loading || !signal.length}
          style={{
            padding: '4px 14px', fontSize: 12, fontWeight: 600,
            background: loading || !signal.length ? '#1a2236' : '#0099bb',
            color: loading || !signal.length ? '#64748b' : '#fff',
            border: 'none', borderRadius: 5,
            cursor: loading || !signal.length ? 'not-allowed' : 'pointer',
          }}
        >
          {loading ? 'Decomposing…' : 'Decompose'}
        </button>

        {result && (
          <button
            onClick={handleAnalyzeIMFs}
            disabled={analyzing}
            title="Analyzes each IMF as a separate channel with all methods"
            style={{
              padding: '4px 12px', fontSize: 12, fontWeight: 600,
              background: analyzing ? '#1a2236' : 'rgba(0,212,255,0.12)',
              color: analyzing ? '#64748b' : '#00d4ff',
              border: '1px solid #00d4ff', borderRadius: 5,
              cursor: analyzing ? 'not-allowed' : 'pointer',
            }}
          >
            {analyzing ? 'Analyzing…' : '▶ Analyze IMFs'}
          </button>
        )}

        {sourceLabel && (
          <span style={{ fontSize: 11, color: '#64748b', marginLeft: 'auto' }}>
            {sourceLabel}
          </span>
        )}
        {error && <span style={{ fontSize: 11, color: '#ef4444' }}>{error}</span>}
      </div>

      {/* Center frequency badges */}
      {result && (
        <div style={{ display: 'flex', gap: 5, flexWrap: 'wrap', flexShrink: 0 }}>
          {result.center_freqs.map((f, k) => (
            <span key={k} style={{
              fontSize: 10, padding: '2px 8px', borderRadius: 10,
              background: `${IMF_COLORS[k % IMF_COLORS.length]}18`,
              border: `1px solid ${IMF_COLORS[k % IMF_COLORS.length]}`,
              color: IMF_COLORS[k % IMF_COLORS.length],
              fontVariantNumeric: 'tabular-nums',
            }}>
              IMF {k + 1}: {f.toFixed(3)} Hz
            </span>
          ))}
        </div>
      )}

      {/* Chart */}
      {result ? (
        <div style={{ flex: 1, minHeight: 0 }}>
          <ReactECharts
            option={buildOption(result, fs)}
            style={{ height: '100%' }}
            opts={{ renderer: 'canvas' }}
          />
        </div>
      ) : (
        <div style={{
          flex: 1, display: 'flex', alignItems: 'center', justifyContent: 'center',
          color: '#374151', fontSize: 12,
        }}>
          {!signal.length
            ? 'Select an event or pin ≥1 site on the Live Waveform'
            : 'Configure K and α, then click "Decompose"'}
        </div>
      )}
    </div>
  )
}
