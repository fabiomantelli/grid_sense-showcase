import { describe, it, expect, beforeEach, vi, afterEach } from 'vitest'
import { pushCIRun, getAllCIHistory, ciHistorySize, clearCIHistory } from '../ciHistory'
import type { TrackDTO } from '../../types'

const NOW_S = 1_700_000_000

function makeBopTrack(freq: number, zeta: number, n = 3): TrackDTO {
  return {
    times:       Array.from({ length: n }, (_, i) => i),
    freqs:       Array(n).fill(freq),
    zetas:       Array(n).fill(zeta),
    amps:        Array(n).fill(1),
    kmscis:      Array(n).fill(0),
    alert:       '',
    method:      'bopdmd',
    freq_band:   'inter-area',
    trend:       'stable',
    min_zeta:    zeta,
    num_windows: n,
    zeta_ci_lo:  Array(n).fill(zeta - 0.01),
    zeta_ci_hi:  Array(n).fill(zeta + 0.01),
  }
}

beforeEach(() => {
  clearCIHistory()
  vi.useFakeTimers()
  vi.setSystemTime(NOW_S * 1000)
})

afterEach(() => {
  vi.useRealTimers()
})

describe('pushCIRun', () => {
  it('stores a valid bopdmd track', () => {
    pushCIRun([makeBopTrack(0.5, 0.08)])
    expect(ciHistorySize()).toBe(1)
  })

  it('ignores non-bopdmd tracks', () => {
    const t: TrackDTO = { ...makeBopTrack(0.5, 0.08), method: 'edmd' }
    pushCIRun([t])
    expect(ciHistorySize()).toBe(0)
  })

  it('ignores bopdmd tracks with no CI arrays', () => {
    const t: TrackDTO = { ...makeBopTrack(0.5, 0.08), zeta_ci_lo: undefined, zeta_ci_hi: undefined }
    pushCIRun([t])
    expect(ciHistorySize()).toBe(0)
  })

  it('ignores bopdmd tracks with empty times', () => {
    const t: TrackDTO = { ...makeBopTrack(0.5, 0.08), times: [], freqs: [], zetas: [], zeta_ci_lo: [], zeta_ci_hi: [] }
    pushCIRun([t])
    expect(ciHistorySize()).toBe(0)
  })

  it('ignores bopdmd tracks where CI length != times length', () => {
    const t: TrackDTO = { ...makeBopTrack(0.5, 0.08), zeta_ci_lo: [0.07] } // length mismatch
    pushCIRun([t])
    expect(ciHistorySize()).toBe(0)
  })

  it('stores correct mean values', () => {
    // getAllCIHistory requires >= 2 points; push twice to make it visible.
    pushCIRun([makeBopTrack(0.5, 0.08)])
    vi.advanceTimersByTime(1_000)
    pushCIRun([makeBopTrack(0.5, 0.08)])
    const history = getAllCIHistory()
    expect(history).toHaveLength(1)
    const pt = history[0].pts[0]
    expect(pt.freq).toBeCloseTo(0.5)
    expect(pt.zeta).toBeCloseTo(0.08)
    expect(pt.ci_lo).toBeCloseTo(0.07)
    expect(pt.ci_hi).toBeCloseTo(0.09)
  })

  it('trims points older than 600 s on the next push', () => {
    // Push an old point, advance past window, push a fresh one.
    // After trim only 1 point remains per bucket → below the >=2 threshold.
    // Verify via ciHistorySize that only the new point is kept.
    pushCIRun([makeBopTrack(0.5, 0.08)])
    expect(ciHistorySize()).toBe(1)
    vi.advanceTimersByTime(601_000)
    pushCIRun([makeBopTrack(0.5, 0.07)]) // triggers trim of the old point
    expect(ciHistorySize()).toBe(1) // old point gone, new point retained
  })

  it('evicts frequency buckets not updated for 240 s', () => {
    pushCIRun([makeBopTrack(0.5, 0.08)])
    vi.advanceTimersByTime(241_000)
    pushCIRun([makeBopTrack(0.9, 0.07)]) // triggers eviction
    expect(ciHistorySize()).toBe(1) // only the new 0.9 Hz track
  })
})

describe('getAllCIHistory', () => {
  it('returns empty array when no history', () => {
    expect(getAllCIHistory()).toEqual([])
  })

  it('only returns buckets with >= 2 points', () => {
    pushCIRun([makeBopTrack(0.5, 0.08)])
    expect(getAllCIHistory()).toHaveLength(0) // only 1 point

    vi.advanceTimersByTime(1_000)
    pushCIRun([makeBopTrack(0.5, 0.07)])
    expect(getAllCIHistory()).toHaveLength(1) // now 2 points
  })

  it('returns entries sorted ascending by frequency', () => {
    pushCIRun([makeBopTrack(0.9, 0.07)])
    pushCIRun([makeBopTrack(0.9, 0.06)])
    vi.advanceTimersByTime(1_000)
    pushCIRun([makeBopTrack(0.3, 0.09)])
    pushCIRun([makeBopTrack(0.3, 0.08)])
    vi.advanceTimersByTime(1_000)
    pushCIRun([makeBopTrack(0.6, 0.08)])
    pushCIRun([makeBopTrack(0.6, 0.07)])

    const history = getAllCIHistory()
    const freqs = history.map((h) => h.freq)
    expect(freqs).toEqual([...freqs].sort((a, b) => a - b))
  })
})

describe('ciHistorySize', () => {
  it('counts all snapshots across all buckets', () => {
    pushCIRun([makeBopTrack(0.5, 0.08)])
    pushCIRun([makeBopTrack(0.5, 0.07)])
    pushCIRun([makeBopTrack(0.9, 0.06)])
    expect(ciHistorySize()).toBe(3)
  })
})

describe('clearCIHistory', () => {
  it('resets all stored history', () => {
    pushCIRun([makeBopTrack(0.5, 0.08)])
    clearCIHistory()
    expect(ciHistorySize()).toBe(0)
    expect(getAllCIHistory()).toEqual([])
  })
})
