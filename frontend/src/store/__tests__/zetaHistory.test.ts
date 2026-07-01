import { describe, it, expect, beforeEach, vi, afterEach } from 'vitest'
import { pushZetaPoints, getZetaHistory, clearZetaHistory } from '../zetaHistory'

const NOW_S = 1_700_000_000

beforeEach(() => {
  clearZetaHistory()
  vi.useFakeTimers()
  vi.setSystemTime(NOW_S * 1000)
})

afterEach(() => {
  vi.useRealTimers()
})

describe('pushZetaPoints / getZetaHistory', () => {
  it('stores a point and retrieves it by frequency', () => {
    pushZetaPoints([{ freq_hz: 0.5, zeta: 0.08 }])
    const pts = getZetaHistory(0.5)
    expect(pts).toHaveLength(1)
    expect(pts[0].zeta).toBeCloseTo(0.08)
  })

  it('returns [] for a frequency with no history', () => {
    expect(getZetaHistory(0.5)).toHaveLength(0)
  })

  it('accumulates multiple pushes for the same frequency bucket', () => {
    pushZetaPoints([{ freq_hz: 0.5, zeta: 0.08 }])
    vi.advanceTimersByTime(5_000)
    pushZetaPoints([{ freq_hz: 0.5, zeta: 0.07 }])
    expect(getZetaHistory(0.5)).toHaveLength(2)
  })
})

describe('frequency bucketing', () => {
  it('groups modes within the same 0.10 Hz bucket', () => {
    // 0.50 and 0.54 → both round to 0.5 bucket
    pushZetaPoints([{ freq_hz: 0.50, zeta: 0.08 }])
    pushZetaPoints([{ freq_hz: 0.54, zeta: 0.07 }])
    expect(getZetaHistory(0.5)).toHaveLength(2)
  })

  it('keeps modes in adjacent buckets separate', () => {
    pushZetaPoints([{ freq_hz: 0.50, zeta: 0.08 }])
    pushZetaPoints([{ freq_hz: 0.60, zeta: 0.07 }])
    expect(getZetaHistory(0.5)).toHaveLength(1)
    expect(getZetaHistory(0.6)).toHaveLength(1)
  })
})

describe('trimming old points (HISTORY_SEC = 600)', () => {
  it('retains points within the 600 s window', () => {
    pushZetaPoints([{ freq_hz: 0.5, zeta: 0.08 }])
    vi.advanceTimersByTime(599_000)
    pushZetaPoints([{ freq_hz: 0.5, zeta: 0.07 }]) // triggers trim
    expect(getZetaHistory(0.5)).toHaveLength(2)
  })

  it('trims points older than 600 s on the next push', () => {
    pushZetaPoints([{ freq_hz: 0.5, zeta: 0.08 }])
    vi.advanceTimersByTime(601_000) // advance past history window
    pushZetaPoints([{ freq_hz: 0.5, zeta: 0.07 }]) // triggers trim
    const pts = getZetaHistory(0.5)
    expect(pts).toHaveLength(1)
    expect(pts[0].zeta).toBeCloseTo(0.07)
  })
})

describe('stale-track eviction (STALE_SEC = 120)', () => {
  it('evicts a frequency track not updated for 120 s', () => {
    pushZetaPoints([{ freq_hz: 0.5, zeta: 0.08 }])
    vi.advanceTimersByTime(121_000) // past STALE_SEC
    // Push a different frequency to trigger eviction
    pushZetaPoints([{ freq_hz: 0.9, zeta: 0.10 }])
    expect(getZetaHistory(0.5)).toHaveLength(0)
  })

  it('keeps a track that was recently updated', () => {
    pushZetaPoints([{ freq_hz: 0.5, zeta: 0.08 }])
    vi.advanceTimersByTime(60_000) // 60 s — below STALE_SEC
    pushZetaPoints([{ freq_hz: 0.5, zeta: 0.07 }])
    expect(getZetaHistory(0.5)).toHaveLength(2)
  })
})

describe('clearZetaHistory', () => {
  it('removes all stored history', () => {
    pushZetaPoints([{ freq_hz: 0.5, zeta: 0.08 }])
    pushZetaPoints([{ freq_hz: 0.9, zeta: 0.06 }])
    clearZetaHistory()
    expect(getZetaHistory(0.5)).toHaveLength(0)
    expect(getZetaHistory(0.9)).toHaveLength(0)
  })
})
