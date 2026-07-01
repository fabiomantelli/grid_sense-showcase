/**
 * Module-level ring buffer for Online DMD ζ history.
 * Kept outside Zustand so pushZetaPoints() never triggers React renders —
 * OnlineModeBar reads it synchronously during its own render cycle.
 */

const HISTORY_SEC    = 600   // 10 minutes
const FREQ_BUCKET_HZ = 0.10  // group modes within ±0.05 Hz (inter-area drift tolerance)
const STALE_SEC      = 120   // remove a track if not updated for 2 min

export type ZetaPoint = { t: number; zeta: number }

const _store = new Map<number, ZetaPoint[]>()

function bucket(hz: number): number {
  return Math.round(hz / FREQ_BUCKET_HZ) * FREQ_BUCKET_HZ
}

export function pushZetaPoints(modes: { freq_hz: number; zeta: number }[]): void {
  const now    = Date.now() / 1000
  const cutoff = now - HISTORY_SEC

  for (const m of modes) {
    const key = bucket(m.freq_hz)
    let pts = _store.get(key)
    if (!pts) { pts = []; _store.set(key, pts) }
    pts.push({ t: now, zeta: m.zeta })
    // Trim old points from the front
    const firstKeep = pts.findIndex(p => p.t >= cutoff)
    if (firstKeep > 0) pts.splice(0, firstKeep)
    else if (firstKeep === -1) pts.length = 0
  }

  // Evict tracks not updated recently
  const staleCutoff = now - STALE_SEC
  for (const [key, pts] of _store) {
    if (pts.length === 0 || pts[pts.length - 1].t < staleCutoff) {
      _store.delete(key)
    }
  }
}

export function getZetaHistory(freqHz: number): ZetaPoint[] {
  return _store.get(bucket(freqHz)) ?? []
}

export function clearZetaHistory(): void {
  _store.clear()
}
