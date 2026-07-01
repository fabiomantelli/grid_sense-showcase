import ReactECharts from 'echarts-for-react'
import { useAppStore } from '../store/useAppStore'
import type { PMURecord } from '../types'
import { tooltipPosition } from '../utils/echarts'

interface Props {
  records: PMURecord[]
}

const darkAxis = {
  axisLine: { lineStyle: { color: '#1e2d45' } },
  splitLine: { lineStyle: { color: '#1a2236' } },
  axisLabel: { color: '#64748b', fontSize: 11 },
  nameTextStyle: { color: '#64748b' },
}

export default function SignalChart({ records }: Props) {
  const nominalHz = useAppStore((s) => s.nominalHz)

  if (!records?.length) return null

  const times = records.map((r) => r.time)
  const freqs = records.map((r) => r.freq_hz)
  const vmags = records.map((r) => r.voltage_mag)

  const option = {
    backgroundColor: 'transparent',
    tooltip: {
      trigger: 'axis',
      appendToBody: true,
      position: tooltipPosition,
      backgroundColor: '#131929',
      borderColor: '#1e2d45',
      textStyle: { color: '#e2e8f0' },
    },
    legend: {
      data: ['Frequency (Hz)', 'Voltage (pu)'],
      bottom: 0,
      textStyle: { color: '#64748b' },
      inactiveColor: '#374151',
    },
    xAxis: {
      type: 'category',
      data: times,
      axisLine: darkAxis.axisLine,
      splitLine: darkAxis.splitLine,
      nameTextStyle: darkAxis.nameTextStyle,
      axisLabel: {
        color: '#64748b',
        fontSize: 11,
        formatter: (v: string) => v.slice(11, 19),
      },
    },
    yAxis: [
      { type: 'value', name: 'Freq (Hz)', min: nominalHz - 0.5, max: nominalHz + 0.5, ...darkAxis },
      { type: 'value', name: 'Voltage (pu)', position: 'right', ...darkAxis },
    ],
    series: [
      {
        name: 'Frequency (Hz)',
        type: 'line',
        data: freqs,
        yAxisIndex: 0,
        showSymbol: false,
        lineStyle: { width: 1.5, color: '#00d4ff' },
      },
      {
        name: 'Voltage (pu)',
        type: 'line',
        data: vmags,
        yAxisIndex: 1,
        showSymbol: false,
        lineStyle: { width: 1.5, color: '#f59e0b' },
      },
    ],
    dataZoom: [
      { type: 'inside' },
      { type: 'slider', bottom: 30, borderColor: '#1e2d45', textStyle: { color: '#64748b' } },
    ],
    grid: { bottom: 80, left: 50, right: 60, top: 12 },
  }

  return <ReactECharts option={option} style={{ height: 220 }} opts={{ renderer: 'canvas' }} />
}
