import { useState } from 'react'
import ReactECharts from 'echarts-for-react'
import type { SpectrogramResult } from '../types'
import { tooltipPosition } from '../utils/echarts'

interface Props {
  signal: number[]
  fs: number
  sourceLabel?: string
  startTs?: number  // Unix epoch seconds of first sample → enables UTC x-axis
}

function adaptiveStftParams(n: number): { windowSize: number; overlap: number } {
  const MAX_TIME_BINS = 500
  const MIN_WIN = 128
  // With 50% overlap: step = winSize/2 → bins ≈ (n - winSize) / (winSize/2)
  // Solve for winSize: winSize ≥ 2*n / (MAX_TIME_BINS + 2)
  const raw = Math.ceil((2 * n) / (MAX_TIME_BINS + 2))
  // Round up to nearest power of 2
  const win = Math.max(MIN_WIN, Math.pow(2, Math.ceil(Math.log2(raw))))
  return { windowSize: win, overlap: 0.5 }
}

type SpectroMethod = 'stft' | 'sst'

async function fetchSpectrogram(signal: number[], fs: number, method: SpectroMethod): Promise<SpectrogramResult> {
  const { windowSize, overlap } = adaptiveStftParams(signal.length)
  const res = await fetch('/api/spectrogram', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ signal, fs, window_size: windowSize, overlap, method }),
  })
  if (!res.ok) throw new Error('Spectrogram request failed')
  return res.json()
}

function fmtUtc(epochSec: number): string {
  const d = new Date(epochSec * 1000)
  return `${d.getUTCHours().toString().padStart(2,'0')}:${d.getUTCMinutes().toString().padStart(2,'0')}:${d.getUTCSeconds().toString().padStart(2,'0')}`
}

export default function Spectrogram({ signal, fs, sourceLabel, startTs }: Props) {
  const [result, setResult] = useState<SpectrogramResult | null>(null)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [method, setMethod] = useState<SpectroMethod>('stft')

  const handleCompute = async () => {
    setLoading(true)
    setError('')
    try {
      const r = await fetchSpectrogram(signal, fs, method)
      setResult(r)
    } catch (e) {
      setError(String(e))
    } finally {
      setLoading(false)
    }
  }

  const buildOption = (r: SpectrogramResult, m: SpectroMethod) => {
    // Flatten to ECharts heatmap data: [timeIdx, freqIdx, power]
    const data: [number, number, number][] = []
    let minP = Infinity, maxP = -Infinity
    for (let t = 0; t < r.power_db.length; t++) {
      for (let f = 0; f < r.power_db[t].length; f++) {
        const p = r.power_db[t][f]
        data.push([t, f, p])
        if (p < minP) minP = p
        if (p > maxP) maxP = p
      }
    }

    // Show only freqs up to 6 Hz
    const fMax = 6.0
    const maxFIdx = r.freqs.findIndex((f) => f > fMax)
    const fSlice = maxFIdx > 0 ? r.freqs.slice(0, maxFIdx) : r.freqs
    const dataFiltered = data.filter(([, fi]) => fi < fSlice.length)

    const { windowSize } = adaptiveStftParams(signal.length)
    const freqRes = (fs / windowSize).toFixed(3)
    const timeBins = r.times.length
    const methodLabel = m === 'sst' ? 'SST (reassigned)' : 'STFT'
    const yAxisName = m === 'sst' ? 'Freq — SST (Hz)' : 'Freq (Hz)'

    // x-axis labels: wall-clock UTC when startTs is known, else elapsed seconds
    const xLabels = startTs
      ? r.times.map((t) => fmtUtc(startTs + t))
      : r.times.map((t) => t.toFixed(1))
    const xAxisName = startTs ? 'UTC' : 'Time (s)'

    return {
      backgroundColor: 'transparent',
      animation: false,
      title: {
        text: `Spectrogram (${methodLabel})  ·  ${timeBins} frames  ·  Δf=${freqRes} Hz  ·  win=${windowSize}`,
        textStyle: { fontSize: 11, color: '#94a3b8', fontWeight: 400 },
      },
      tooltip: {
        // ECharts heatmap passes params as an object {value:[t,f,p]}, not an array
        formatter: (params: { value: number[] }) => {
          const [ti, fi, p] = params.value
          const timeStr = startTs
            ? `${fmtUtc(startTs + r.times[ti])} UTC`
            : `${r.times[ti].toFixed(1)}s`
          const freqStr = `${(r.freqs[fi] ?? 0).toFixed(3)} Hz`
          return `<span style="color:#64748b;font-size:10px">${timeStr}</span><br/>${freqStr}<br/><b>${p.toFixed(1)} dB</b>`
        },
        backgroundColor: '#131929',
        borderColor: '#1e2d45',
        textStyle: { color: '#e2e8f0', fontSize: 11 },
        appendToBody: true,
        position: tooltipPosition,
      },
      visualMap: {
        min: minP,
        max: maxP,
        calculable: true,
        realtime: false,
        orient: 'vertical',
        right: 8,
        top: 'middle' as const,
        itemHeight: 140,
        inRange: {
          color: ['#0b0f1a', '#1a237e', '#1565c0', '#00838f', '#00c853', '#f9a825', '#e53935'],
        },
        textStyle: { color: '#64748b', fontSize: 10 },
      },
      xAxis: {
        type: 'category',
        data: xLabels,
        name: xAxisName,
        nameLocation: 'middle' as const,
        nameGap: 28,
        nameTextStyle: { color: '#64748b', fontSize: 10 },
        axisLabel: {
          color: '#64748b', fontSize: 10,
          interval: Math.max(0, Math.floor(r.times.length / 6) - 1),
          hideOverlap: true,
        },
        axisLine: { lineStyle: { color: '#1e2d45' } },
      },
      yAxis: {
        type: 'category',
        data: fSlice.map((f) => f.toFixed(2)),
        name: yAxisName,
        nameLocation: 'middle' as const,
        nameRotate: 90,
        nameGap: 48,
        nameTextStyle: { color: '#64748b', fontSize: 10 },
        axisLabel: {
          color: '#64748b', fontSize: 10,
          interval: Math.max(0, Math.floor(fSlice.length / 6) - 1),
        },
        axisLine: { lineStyle: { color: '#1e2d45' } },
      },
      series: [{
        type: 'heatmap',
        data: dataFiltered,
        progressive: 0,
        emphasis: { disabled: true },
      }],
      grid: { left: 72, right: 115, top: 36, bottom: 36 },
    }
  }

  return (
    <div style={{ display: 'flex', flexDirection: 'column', height: '100%', gap: 8 }}>
      <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
        {/* STFT / SST toggle */}
        {(['stft', 'sst'] as SpectroMethod[]).map((m) => (
          <button
            key={m}
            onClick={() => setMethod(m)}
            style={{
              padding: '3px 10px', fontSize: 11,
              background: method === m ? 'rgba(0,212,255,0.15)' : '#111827',
              color: method === m ? '#00d4ff' : '#64748b',
              border: `1px solid ${method === m ? '#00d4ff' : '#1e2d45'}`,
              borderRadius: 4, cursor: 'pointer', fontWeight: method === m ? 600 : 400,
            }}
          >
            {m === 'stft' ? 'STFT' : 'SST'}
          </button>
        ))}

        <button
          onClick={handleCompute}
          disabled={loading || !signal.length}
          style={{
            padding: '4px 14px',
            background: loading ? '#1a2236' : '#0099bb',
            color: loading ? '#64748b' : '#fff',
            border: 'none',
            borderRadius: 5,
            cursor: loading || !signal.length ? 'not-allowed' : 'pointer',
            fontSize: 12,
            fontWeight: 600,
          }}
        >
          {loading ? 'Computing…' : 'Compute'}
        </button>

        {sourceLabel && (
          <span style={{ fontSize: 11, color: '#64748b' }}>{sourceLabel} · {signal.length} samples</span>
        )}
        {error && <span style={{ fontSize: 11, color: '#ef4444' }}>{error}</span>}
      </div>

      {result ? (
        <div style={{ flex: 1, minHeight: 0 }}>
          <ReactECharts
            option={buildOption(result, method)}
            style={{ width: '100%', height: '100%' }}
            opts={{ renderer: 'canvas' }}
            notMerge
          />
        </div>
      ) : (
        <div style={{
          flex: 1, display: 'flex', alignItems: 'center', justifyContent: 'center',
          color: '#374151', fontSize: 12,
        }}>
          Select STFT or SST and click Compute
        </div>
      )}
    </div>
  )
}
