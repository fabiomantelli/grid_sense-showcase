import { describe, it, expect } from 'vitest'
import {
  computeInstabilityPct,
  computeConsensus,
  autoMethodsForBand,
  topConsensusCluster,
  METHOD_BAND_TRUST,
} from '../consensus'
import type { TrackDTO } from '../../types'

// ── helpers ──────────────────────────────────────────────────────────────────

function makeTrack(overrides: Partial<TrackDTO> & { freq: number; zeta: number }): TrackDTO {
  return {
    times:      [0, 1, 2],
    freqs:      [overrides.freq, overrides.freq, overrides.freq],
    zetas:      [overrides.zeta, overrides.zeta, overrides.zeta],
    amps:       [1, 1, 1],
    kmscis:     [0, 0, 0],
    alert:      overrides.alert ?? '',
    method:     overrides.method ?? 'edmd',
    freq_band:  overrides.freq_band ?? 'inter-area',
    trend:      'stable',
    min_zeta:   overrides.min_zeta ?? overrides.zeta,
    num_windows: 3,
    ...overrides,
  }
}

// ── computeInstabilityPct ─────────────────────────────────────────────────────

describe('computeInstabilityPct', () => {
  it('returns 0 for empty tracks', () => {
    expect(computeInstabilityPct([])).toBe(0)
  })

  it('returns 0 when min_zeta >= 0.10', () => {
    const t = makeTrack({ freq: 0.5, zeta: 0.15, min_zeta: 0.15 })
    expect(computeInstabilityPct([t])).toBe(0)
  })

  it('returns 0 when min_zeta exactly 0.10', () => {
    const t = makeTrack({ freq: 0.5, zeta: 0.10, min_zeta: 0.10 })
    expect(computeInstabilityPct([t])).toBe(0)
  })

  it('returns 100 when min_zeta <= 0', () => {
    const t = makeTrack({ freq: 0.5, zeta: -0.01, min_zeta: -0.01 })
    expect(computeInstabilityPct([t])).toBe(100)
  })

  it('returns 50 when min_zeta = 0.05 (halfway to threshold)', () => {
    const t = makeTrack({ freq: 0.5, zeta: 0.05, min_zeta: 0.05 })
    expect(computeInstabilityPct([t])).toBe(50)
  })

  it('uses the minimum min_zeta across multiple tracks', () => {
    const t1 = makeTrack({ freq: 0.5, zeta: 0.08, min_zeta: 0.08 })
    const t2 = makeTrack({ freq: 0.8, zeta: 0.03, min_zeta: 0.03 })
    // min = 0.03 → (1 - 0.03/0.10) * 100 = 70
    expect(computeInstabilityPct([t1, t2])).toBe(70)
  })
})

// ── computeConsensus ──────────────────────────────────────────────────────────

describe('computeConsensus', () => {
  it('returns [] for empty tracks', () => {
    expect(computeConsensus([])).toEqual([])
  })

  it('creates one cluster from a single track', () => {
    const t = makeTrack({ freq: 0.5, zeta: 0.08 })
    const clusters = computeConsensus([t])
    expect(clusters).toHaveLength(1)
    expect(clusters[0].centerFreq).toBeCloseTo(0.5)
    expect(clusters[0].methods).toEqual(['edmd'])
  })

  it('clusters tracks within the default 5% frequency tolerance', () => {
    const t1 = makeTrack({ freq: 0.500, zeta: 0.08, method: 'edmd' })
    const t2 = makeTrack({ freq: 0.520, zeta: 0.09, method: 'ssi'  }) // 4% apart
    const clusters = computeConsensus([t1, t2])
    expect(clusters).toHaveLength(1)
    expect(clusters[0].methods.sort()).toEqual(['edmd', 'ssi'])
  })

  it('creates separate clusters when tracks exceed frequency tolerance', () => {
    const t1 = makeTrack({ freq: 0.30, zeta: 0.08, method: 'edmd' })
    const t2 = makeTrack({ freq: 0.80, zeta: 0.09, method: 'ssi'  }) // far apart
    const clusters = computeConsensus([t1, t2])
    expect(clusters).toHaveLength(2)
  })

  it('propagates UNSTABLE alert to cluster', () => {
    const t1 = makeTrack({ freq: 0.5, zeta: 0.03, alert: 'UNSTABLE', method: 'edmd', min_zeta: 0.03 })
    const t2 = makeTrack({ freq: 0.51, zeta: 0.04, alert: 'LOW_DAMP', method: 'ssi', min_zeta: 0.04 })
    const clusters = computeConsensus([t1, t2])
    expect(clusters[0].alert).toBe('UNSTABLE')
  })

  it('promotes to UNSTABLE even if LOW_DAMP track is encountered first', () => {
    const t1 = makeTrack({ freq: 0.5, zeta: 0.04, alert: 'LOW_DAMP', method: 'edmd', min_zeta: 0.04 })
    const t2 = makeTrack({ freq: 0.51, zeta: 0.01, alert: 'UNSTABLE', method: 'ssi', min_zeta: 0.01 })
    const clusters = computeConsensus([t1, t2])
    expect(clusters[0].alert).toBe('UNSTABLE')
  })

  it('sets psdConfirmed true when a Welch peak is within 10% of centerFreq', () => {
    const t = makeTrack({ freq: 0.5, zeta: 0.08 })
    const peaks = [{ freq_hz: 0.52, power: 0.9 }] // 4% away — within 10%
    const clusters = computeConsensus([t], 0.05, 0.20, peaks)
    expect(clusters[0].psdConfirmed).toBe(true)
  })

  it('sets psdConfirmed false when peak is more than 10% away', () => {
    const t = makeTrack({ freq: 0.5, zeta: 0.08 })
    const peaks = [{ freq_hz: 0.80, power: 0.9 }] // 37% away
    const clusters = computeConsensus([t], 0.05, 0.20, peaks)
    expect(clusters[0].psdConfirmed).toBe(false)
  })

  it('penalises trustScore × 0.6 when peaks present but cluster not confirmed', () => {
    const t = makeTrack({ freq: 0.5, zeta: 0.08, method: 'edmd', freq_band: 'inter-area' })
    const peaks = [{ freq_hz: 0.80, power: 0.9 }]
    const rawTrust = METHOD_BAND_TRUST['inter-area']['edmd'] // 1.0
    const clusters = computeConsensus([t], 0.05, 0.20, peaks)
    expect(clusters[0].trustScore).toBeCloseTo(rawTrust * 0.6)
  })

  it('does not penalise when no Welch peaks provided', () => {
    const t = makeTrack({ freq: 0.5, zeta: 0.08, method: 'edmd', freq_band: 'inter-area' })
    const clusters = computeConsensus([t])
    expect(clusters[0].trustScore).toBeCloseTo(METHOD_BAND_TRUST['inter-area']['edmd'])
  })

  it('sorts clusters by descending method count, then ascending minZeta', () => {
    const a1 = makeTrack({ freq: 0.5, zeta: 0.06, method: 'edmd', min_zeta: 0.06 })
    const a2 = makeTrack({ freq: 0.51, zeta: 0.07, method: 'ssi',  min_zeta: 0.07 })
    const b1 = makeTrack({ freq: 0.9, zeta: 0.02, method: 'edmd', min_zeta: 0.02 })

    const clusters = computeConsensus([a1, a2, b1])
    // Cluster A has 2 methods; cluster B has 1 → A first
    expect(clusters[0].methods.sort()).toEqual(['edmd', 'ssi'])
    expect(clusters[1].methods).toEqual(['edmd'])
  })
})

// ── autoMethodsForBand ────────────────────────────────────────────────────────

describe('autoMethodsForBand', () => {
  it('inter-area with threshold 0.70 includes edmd and ssi', () => {
    const methods = autoMethodsForBand('inter-area')
    expect(methods.has('edmd')).toBe(true)
    expect(methods.has('ssi')).toBe(true)
  })

  it('inter-area with threshold 0.70 excludes mp and prony (trust 0.65)', () => {
    const methods = autoMethodsForBand('inter-area', 0.70)
    expect(methods.has('mp')).toBe(false)
    expect(methods.has('prony')).toBe(false)
  })

  it('sub-sync with threshold 0.70 includes mp and bopdmd', () => {
    const methods = autoMethodsForBand('sub-sync')
    expect(methods.has('mp')).toBe(true)
    expect(methods.has('bopdmd')).toBe(true)
  })

  it('sub-sync with threshold 0.70 excludes ssi (trust 0.45)', () => {
    const methods = autoMethodsForBand('sub-sync', 0.70)
    expect(methods.has('ssi')).toBe(false)
  })

  it('unknown band falls back to full band', () => {
    const methods = autoMethodsForBand('nonexistent')
    expect(methods.size).toBeGreaterThan(0)
  })

  it('threshold 0.0 returns all methods for any band', () => {
    const methods = autoMethodsForBand('inter-area', 0.0)
    expect(methods.size).toBe(5) // edmd, ssi, mp, prony, bopdmd
  })
})

// ── topConsensusCluster ───────────────────────────────────────────────────────

describe('topConsensusCluster', () => {
  it('returns null for empty tracks', () => {
    expect(topConsensusCluster([])).toBeNull()
  })

  it('returns the cluster with the most methods when available', () => {
    const t1 = makeTrack({ freq: 0.5, zeta: 0.08, method: 'edmd' })
    const t2 = makeTrack({ freq: 0.51, zeta: 0.09, method: 'ssi'  })
    const t3 = makeTrack({ freq: 0.9,  zeta: 0.07, method: 'edmd' }) // single method

    const top = topConsensusCluster([t1, t2, t3])
    expect(top?.methods.sort()).toEqual(['edmd', 'ssi'])
  })

  it('falls back to single-method cluster when no consensus exists', () => {
    const t = makeTrack({ freq: 0.5, zeta: 0.08 })
    const top = topConsensusCluster([t])
    expect(top).not.toBeNull()
    expect(top?.methods).toHaveLength(1)
  })
})
