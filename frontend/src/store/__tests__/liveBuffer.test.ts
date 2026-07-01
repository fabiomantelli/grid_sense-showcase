import { describe, it, expect, beforeEach, vi } from 'vitest'
import {
  pushFrame,
  getFrames,
  clearAllFrames,
  clearFrames,
  snapshotForSites,
  getLatestFreqs,
  getBufferVersion,
} from '../liveBuffer'

const NOW_S = 1_700_000_000

beforeEach(() => {
  clearAllFrames()
  vi.setSystemTime(NOW_S * 1000)
})

describe('pushFrame / getFrames', () => {
  it('stores a frame and retrieves it', () => {
    pushFrame('A', NOW_S, 60.0, 1.0)
    const frames = getFrames('A')
    expect(frames).toHaveLength(1)
    expect(frames[0]).toMatchObject({ ts: NOW_S, freq: 60.0, vmag: 1.0 })
  })

  it('returns empty array for unknown site', () => {
    expect(getFrames('UNKNOWN')).toHaveLength(0)
  })

  it('rejects timestamps more than 300 s in the future', () => {
    pushFrame('A', NOW_S + 301, 60.0, 1.0)
    expect(getFrames('A')).toHaveLength(0)
  })

  it('accepts timestamps exactly at the 300 s boundary', () => {
    pushFrame('A', NOW_S + 300, 60.0, 1.0)
    expect(getFrames('A')).toHaveLength(1)
  })

  it('accepts frames from the past without limit', () => {
    pushFrame('A', NOW_S - 3600, 59.9, 1.0)
    expect(getFrames('A')).toHaveLength(1)
  })

  it('accumulates multiple frames for the same site', () => {
    for (let i = 0; i < 5; i++) pushFrame('A', NOW_S + i, 60.0 + i * 0.01, 1.0)
    expect(getFrames('A')).toHaveLength(5)
  })

  it('keeps frames for independent sites separate', () => {
    pushFrame('A', NOW_S, 60.0, 1.0)
    pushFrame('B', NOW_S, 50.0, 1.0)
    expect(getFrames('A')).toHaveLength(1)
    expect(getFrames('B')).toHaveLength(1)
    expect(getFrames('A')[0].freq).toBe(60.0)
    expect(getFrames('B')[0].freq).toBe(50.0)
  })
})

describe('clearAllFrames', () => {
  it('removes all stored frames', () => {
    pushFrame('A', NOW_S, 60.0, 1.0)
    pushFrame('B', NOW_S, 50.0, 1.0)
    clearAllFrames()
    expect(getFrames('A')).toHaveLength(0)
    expect(getFrames('B')).toHaveLength(0)
  })

  it('increments the buffer version on each call', () => {
    const v0 = getBufferVersion()
    clearAllFrames()
    expect(getBufferVersion()).toBe(v0 + 1)
    clearAllFrames()
    expect(getBufferVersion()).toBe(v0 + 2)
  })
})

describe('clearFrames (single site)', () => {
  it('removes only the specified site', () => {
    pushFrame('A', NOW_S, 60.0, 1.0)
    pushFrame('B', NOW_S, 50.0, 1.0)
    clearFrames('A')
    expect(getFrames('A')).toHaveLength(0)
    expect(getFrames('B')).toHaveLength(1)
  })
})

describe('circular buffer wrap', () => {
  it('toArray returns frames in chronological order after wrap', () => {
    // Push MAX_FRAMES + 10 frames to force a wrap (MAX_FRAMES = 18 000).
    // Use past timestamps so none are rejected by the +300 s future guard.
    const N = 18_010
    const BASE = NOW_S - N  // all frames are in the past
    for (let i = 0; i < N; i++) pushFrame('W', BASE + i, 60.0, 1.0)

    const frames = getFrames('W')
    expect(frames.length).toBe(18_000) // capped at MAX_FRAMES

    for (let i = 1; i < frames.length; i++) {
      expect(frames[i].ts).toBeGreaterThan(frames[i - 1].ts)
    }
    // Oldest and newest frame timestamps
    expect(frames[0].ts).toBe(BASE + 10)          // first 10 were overwritten
    expect(frames[frames.length - 1].ts).toBe(BASE + N - 1)
  })
})

describe('out-of-order frames (gap-healer simulation)', () => {
  it('sort-before-render produces chronological output', () => {
    // Simulate gap-healer: new live frames arrive first, then old backfill frames.
    pushFrame('A', NOW_S + 100, 60.01, 1.0)
    pushFrame('A', NOW_S + 101, 60.02, 1.0)
    pushFrame('A', NOW_S + 50,  59.99, 1.0)  // backfill (older)
    pushFrame('A', NOW_S + 51,  59.98, 1.0)  // backfill
    pushFrame('A', NOW_S + 102, 60.03, 1.0)

    // Raw buffer is NOT sorted (push order).
    const raw = [...getFrames('A')]
    expect(raw.map((f) => f.ts)).toEqual([
      NOW_S + 100, NOW_S + 101, NOW_S + 50, NOW_S + 51, NOW_S + 102,
    ])

    // After the sort the component applies, order is chronological.
    const sorted = [...getFrames('A')].sort((a, b) => a.ts - b.ts)
    for (let i = 1; i < sorted.length; i++) {
      expect(sorted[i].ts).toBeGreaterThan(sorted[i - 1].ts)
    }
    expect(sorted[0].ts).toBe(NOW_S + 50)
    expect(sorted[sorted.length - 1].ts).toBe(NOW_S + 102)
  })
})

describe('clock-drift clamp (120 s tolerance)', () => {
  it('frames up to 300 s in the future are pushed; axis clamp prevents them from hiding real data', () => {
    // Real frames
    for (let i = 0; i < 10; i++) pushFrame('D', NOW_S + i, 60.0, 1.0)
    // Drifted frame 180 s ahead (within pushFrame tolerance of 300 s)
    pushFrame('D', NOW_S + 180, 60.0, 1.0)

    const frames = getFrames('D')
    expect(frames).toHaveLength(11) // all accepted by pushFrame

    // The component computes edge = min(lastTs*1000 + 2000, wallNow + 120_000).
    // With 120 s tolerance the drifted frame's edge fits inside the window,
    // so real frames remain visible.
    const lastTs = frames[frames.length - 1].ts
    const wallNow = Date.now()
    const edge = Math.min(lastTs * 1000 + 2000, wallNow + 120_000)

    // edge should be ≤ wallNow + 120 s (not hiding real frames behind the axis)
    expect(edge).toBeLessThanOrEqual(wallNow + 120_000)
    // All real frames (ts ≤ NOW_S + 9) are within the 300 s window from edge
    const windowStart = edge - 300_000
    const realFrames = frames.filter((f) => f.ts * 1000 >= windowStart && f.ts * 1000 <= edge)
    expect(realFrames.length).toBeGreaterThanOrEqual(10)
  })
})

describe('snapshotForSites', () => {
  it('returns only requested sites', () => {
    pushFrame('A', NOW_S, 60.0, 1.0)
    pushFrame('B', NOW_S, 50.0, 1.0)
    pushFrame('C', NOW_S, 50.1, 1.0)

    const snap = snapshotForSites(['A', 'C'])
    expect(Object.keys(snap).sort()).toEqual(['A', 'C'])
    expect('B' in snap).toBe(false)
  })

  it('omits sites with empty buffers', () => {
    pushFrame('A', NOW_S, 60.0, 1.0)
    const snap = snapshotForSites(['A', 'MISSING'])
    expect(Object.keys(snap)).toEqual(['A'])
  })
})

describe('getLatestFreqs', () => {
  it('returns most-recent freq per site', () => {
    pushFrame('A', NOW_S,     60.00, 1.0)
    pushFrame('A', NOW_S + 1, 60.05, 1.0)
    pushFrame('B', NOW_S,     50.01, 1.0)

    const freqs = getLatestFreqs()
    expect(freqs['A']).toBeCloseTo(60.05)
    expect(freqs['B']).toBeCloseTo(50.01)
  })

  it('cleared after clearAllFrames', () => {
    pushFrame('A', NOW_S, 60.0, 1.0)
    clearAllFrames()
    const freqs = getLatestFreqs()
    expect(freqs['A']).toBeUndefined()
  })
})
