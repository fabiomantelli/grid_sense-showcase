/**
 * Ring buffer of BOP-DMD confidence-interval snapshots across successive
 * analysis runs. Each push captures the mean ζ + 95% CI for every
 * BOP-DMD track after a completed analysis, keyed by frequency bucket.
 *
 * Kept outside Zustand (same pattern as zetaHistory) so pushes never
 * trigger React renders — ZetaTrend reads it inside its own useMemo.
 */

import type { TrackDTO } from '../types'

const HISTORY_SEC    = 600   // 10 minutes
const FREQ_BUCKET_HZ = 0.10  // group modes within ±0.05 Hz
const STALE_SEC      = 240   // evict if no new run for 4 min

export interface CIRunPoint {
  wallTime: number  // Unix timestamp (seconds) when the analysis completed
  freq: number      // mean mode frequency across windows [Hz]
  zeta: number      // mean damping ratio across windows
  ci_lo: number     // mean 95% CI lower bound
  ci_hi: number     // mean 95% CI upper bound
}

const _store = new Map<number, CIRunPoint[]>()

function bucket(hz: number): number {
  return Math.round(hz / FREQ_BUCKET_HZ) * FREQ_BUCKET_HZ
}

function mean(arr: number[]): number {
  return arr.reduce((a, b) => a + b, 0) / arr.length
}

/**
 * Call after each completed analysis. Extracts BOP-DMD tracks that have CI
 * arrays and pushes one snapshot per frequency bucket.
 */
export function pushCIRun(tracks: TrackDTO[]): void {
  const now    = Date.now() / 1000
  const cutoff = now - HISTORY_SEC

  for (const tr of tracks) {
    if (tr.method !== 'bopdmd') continue
    if (!tr.zeta_ci_lo?.length || !tr.zeta_ci_hi?.length) continue
    if (tr.zeta_ci_lo.length !== tr.times.length) continue
    if (tr.times.length === 0) continue

    const freq   = mean(tr.freqs)
    const zeta   = mean(tr.zetas)
    const ci_lo  = mean(tr.zeta_ci_lo)
    const ci_hi  = mean(tr.zeta_ci_hi)
    if (freq <= 0 || !isFinite(zeta) || !isFinite(ci_lo) || !isFinite(ci_hi)) continue

    const key = bucket(freq)
    let pts = _store.get(key)
    if (!pts) { pts = []; _store.set(key, pts) }

    pts.push({ wallTime: now, freq, zeta, ci_lo, ci_hi })

    // Trim points older than HISTORY_SEC
    const firstKeep = pts.findIndex((p) => p.wallTime >= cutoff)
    if (firstKeep > 0) pts.splice(0, firstKeep)
    else if (firstKeep === -1) pts.length = 0
  }

  // Evict frequency buckets with no recent updates
  const staleCutoff = now - STALE_SEC
  for (const [key, pts] of _store) {
    if (pts.length === 0 || pts[pts.length - 1].wallTime < staleCutoff) {
      _store.delete(key)
    }
  }
}

/** Returns all tracked frequency buckets with ≥2 points, sorted by frequency. */
export function getAllCIHistory(): { freq: number; pts: CIRunPoint[] }[] {
  return Array.from(_store.entries())
    .filter(([, pts]) => pts.length >= 2)
    .map(([freq, pts]) => ({ freq, pts: [...pts] }))
    .sort((a, b) => a.freq - b.freq)
}

/** Total number of CI snapshots stored across all buckets. */
export function ciHistorySize(): number {
  let n = 0
  for (const pts of _store.values()) n += pts.length
  return n
}

export function clearCIHistory(): void {
  _store.clear()
}
