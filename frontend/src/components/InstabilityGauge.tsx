import ReactECharts from 'echarts-for-react'
import { useAppStore } from '../store/useAppStore'
import type { TrackDTO } from '../types'

function computeInstability(tracks: TrackDTO[]): number {
  if (!tracks.length) return 0
  // Use min_zeta from each track (already filtered by the tracker, not raw window noise)
  const minZeta = tracks.reduce((min, tr) => Math.min(min, tr.min_zeta ?? Infinity), Infinity)
  if (!isFinite(minZeta) || minZeta >= 0.1) return 0
  if (minZeta <= 0) return 100
  // Linear map: 0.10 → 0%, 0.05 → 30%, 0.01 → 70%, 0 → 100%
  return Math.round(Math.max(0, Math.min(100, (1 - minZeta / 0.10) * 100)))
}

export default function InstabilityGauge() {
  const tracks = useAppStore((s) => s.tracks)
  const value = computeInstability(tracks)

  const color =
    value > 70 ? '#ef4444' :
    value > 40 ? '#f59e0b' :
    '#22c55e'

  const option = {
    backgroundColor: 'transparent',
    series: [{
      type: 'gauge',
      startAngle: 200,
      endAngle: -20,
      min: 0,
      max: 100,
      radius: '90%',
      center: ['50%', '60%'],
      pointer: {
        length: '70%',
        width: 4,
        itemStyle: { color },
      },
      progress: {
        show: true,
        width: 8,
        itemStyle: { color },
      },
      axisLine: {
        lineStyle: { width: 8, color: [[1, '#1a2236']] },
      },
      axisTick: { show: false },
      splitLine: { show: false },
      axisLabel: { show: false },
      anchor: {
        show: true,
        size: 10,
        itemStyle: { color },
      },
      data: [{ value, name: 'Instability' }],
      title: {
        offsetCenter: [0, '30%'],
        fontSize: 10,
        color: '#64748b',
      },
      detail: {
        valueAnimation: true,
        offsetCenter: [0, '10%'],
        fontSize: 20,
        fontWeight: 700,
        color,
        formatter: '{value}%',
      },
    }],
  }

  return (
    <div style={{ display: 'flex', flexDirection: 'column', alignItems: 'center', padding: '2px 8px' }}>
      <div style={{ fontSize: 9, color: '#64748b', letterSpacing: '0.08em', textTransform: 'uppercase', marginBottom: 0 }}>
        Instability
      </div>
      <ReactECharts
        option={option}
        style={{ height: 80, width: 100 }}
        opts={{ renderer: 'canvas' }}
      />
    </div>
  )
}
