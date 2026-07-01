// Module-level mutable circular buffers for live PMU frames.
// Kept outside Zustand so frame pushes (240 Hz with 8 PMUs) never trigger
// React re-renders or GC-intensive array spreads.

const MAX_FRAMES = 18_000 // 5 min × 60 Hz upper bound per site

export interface LiveFrame {
  ts: number
  freq: number
  vmag: number
}

class CircularBuffer {
  private readonly data: LiveFrame[]
  private head = 0  // next write slot
  private _size = 0

  constructor(private readonly cap: number) {
    this.data = new Array(cap)
  }

  push(frame: LiveFrame): void {
    this.data[this.head] = frame
    this.head = (this.head + 1) % this.cap
    if (this._size < this.cap) this._size++
  }

  get size(): number {
    return this._size
  }

  // Returns frames in chronological order (oldest → newest). O(n).
  toArray(): LiveFrame[] {
    const out = new Array<LiveFrame>(this._size)
    const start = this._size < this.cap ? 0 : this.head
    for (let i = 0; i < this._size; i++) {
      out[i] = this.data[(start + i) % this.cap]
    }
    return out
  }
}

const _buffers = new Map<string, CircularBuffer>()
const _latestFreqs = new Map<string, number>()
const _EMPTY: readonly LiveFrame[] = Object.freeze([])
let _version = 0

/** Monotonic counter — incremented on every clearAllFrames() call.
 *  Lets callers detect if the buffer was wiped after they started a fetch. */
export function getBufferVersion(): number { return _version }

/** Append a frame to the circular buffer for siteId. O(1).
 *  Rejects timestamps >300 s in the future to guard against PMU GPS clock
 *  glitches. 300 s (5 min) also accommodates Docker/WSL2 → Windows clock drift,
 *  which can reach 60–120 s after the host wakes from sleep; without this slack
 *  the heartbeat's wall-clock frames would be silently dropped, leaving the
 *  chart blank whenever STTP reconnects. True GPS glitches are hours or days off. */
export function pushFrame(siteId: string, ts: number, freq: number, vmag: number): void {
  if (ts > Date.now() / 1000 + 300) return
  let buf = _buffers.get(siteId)
  if (!buf) {
    buf = new CircularBuffer(MAX_FRAMES)
    _buffers.set(siteId, buf)
  }
  buf.push({ ts, freq, vmag })
  _latestFreqs.set(siteId, freq)
}

/** Return frames in chronological order for siteId. O(n). */
export function getFrames(siteId: string): readonly LiveFrame[] {
  return _buffers.get(siteId)?.toArray() ?? _EMPTY
}

/**
 * Snapshot only the requested sites (waveformSites).
 * Avoids allocating arrays for every PMU in the buffer — only the pinned
 * ones are used by App.tsx computations and the spectrogram.
 */
export function snapshotForSites(siteIds: readonly string[]): Record<string, LiveFrame[]> {
  const out: Record<string, LiveFrame[]> = {}
  for (const id of siteIds) {
    const buf = _buffers.get(id)
    if (buf && buf.size > 0) out[id] = buf.toArray()
  }
  return out
}

/** Snapshot of the most recent freq_hz per site for the Zustand 2 Hz tick. */
export function getLatestFreqs(): Record<string, number> {
  return Object.fromEntries(_latestFreqs)
}

/** Remove the buffer for siteId (called when a site is un-pinned). */
export function clearFrames(siteId: string): void {
  _buffers.delete(siteId)
}

/** Clear all site buffers and frequency cache (called on STTP server switch). */
export function clearAllFrames(): void {
  _buffers.clear()
  _latestFreqs.clear()
  _version++
}
