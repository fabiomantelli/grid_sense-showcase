import type { TrackDTO, WelchPeak } from '../types'

// Per-band, per-method confidence weight (0–1).
// Reflects each method's suitability for the frequency range:
//   inter-area: SSI+EDMD dominate (Hankel/covariance need long records but are unbiased for ambient)
//   local: all methods reliable
//   sub-sync: MP+BOP lead (short-record deterministic fit)
//   full/unknown: conservative equal weight
export const METHOD_BAND_TRUST: Record<string, Record<string, number>> = {
  // Parametric / subspace methods (era, esprit added with their known strengths)
  // New methods (fdd, hodmd, spdmd) added per literature:
  //   FDD:   primary ambient method (WECC OMS) — excellent inter-area, poor sub-sync
  //   HODMD: larger delay than EDMD → better inter-area freq resolution
  //   SP-DMD: sparse selection of dominant modes → reliable across bands
  'inter-area': { edmd: 1.0, ssi: 1.0, mp: 0.65, prony: 0.65, bopdmd: 0.75, era: 0.90, esprit: 0.95, fdd: 0.95, hodmd: 0.95, spdmd: 0.90 },
  'local':      { edmd: 0.95, ssi: 0.85, mp: 0.90, prony: 0.90, bopdmd: 1.0,  era: 0.80, esprit: 0.90, fdd: 0.75, hodmd: 0.90, spdmd: 0.90 },
  'sub-sync':   { edmd: 0.55, ssi: 0.45, mp: 1.0,  prony: 0.80, bopdmd: 0.90, era: 0.40, esprit: 0.70, fdd: 0.30, hodmd: 0.55, spdmd: 0.60 },
  'full':       { edmd: 0.70, ssi: 0.60, mp: 1.0,  prony: 0.85, bopdmd: 0.80, era: 0.65, esprit: 0.80, fdd: 0.70, hodmd: 0.75, spdmd: 0.80 },
}

function getBandTrust(method: string, band: string): number {
  return METHOD_BAND_TRUST[band]?.[method] ?? 0.70
}

function meanFreq(tr: TrackDTO): number {
  if (!Array.isArray(tr.freqs) || tr.freqs.length === 0) return 0
  return tr.freqs.reduce((a, b) => a + b, 0) / tr.freqs.length
}

function meanZeta(tr: TrackDTO): number {
  if (!Array.isArray(tr.zetas) || tr.zetas.length === 0) return tr.min_zeta ?? 0
  return tr.zetas.reduce((a, b) => a + b, 0) / tr.zetas.length
}

function meanKmsci(tr: TrackDTO): number {
  if (!Array.isArray(tr.kmscis) || tr.kmscis.length === 0) return 0
  return tr.kmscis.reduce((a, b) => a + b, 0) / tr.kmscis.length
}

export function computeInstabilityPct(tracks: TrackDTO[]): number {
  if (!tracks.length) return 0
  const minZeta = tracks.reduce((min, tr) => Math.min(min, tr.min_zeta ?? Infinity), Infinity)
  if (!isFinite(minZeta) || minZeta >= 0.1) return 0
  if (minZeta <= 0) return 100
  return Math.round(Math.max(0, Math.min(100, (1 - minZeta / 0.10) * 100)))
}

export interface ConsensusCluster {
  centerFreq:   number
  centerZeta:   number    // weighted-mean ζ across agreeing methods
  methods:      string[]  // methods agreeing on frequency (±5% relative)
  zetaMethods:  string[]  // subset of methods also agreeing on ζ (±20% relative)
  minZeta:      number
  alert:        '' | 'MARGINAL' | 'LOW_DAMP' | 'UNSTABLE'
  freqBand:     string
  kmsci:        number    // max mean-KMSCI across EDMD tracks in this cluster (0 if no EDMD)
  trustScore:   number    // weighted average of band-trust scores across methods
  psdConfirmed: boolean   // true when a Welch PSD peak exists within ±5% of centerFreq
}

function isPsdConfirmed(freq: number, peaks: WelchPeak[]): boolean {
  if (!peaks.length || freq <= 0) return false
  return peaks.some((p) => Math.abs(p.freq_hz - freq) / Math.max(p.freq_hz, freq) < 0.05)
}

// computeConsensus groups tracks into frequency clusters using RELATIVE tolerance
// (freqTol = 0.05 → ±5% of f). Within each cluster it checks ζ-agreement (zetaTol
// = 0.20 → ±20%) between all pairs of methods to identify the zetaMethods subset.
// welchPeaks: when provided, clusters without a matching Welch peak get trustScore×0.6.
export function computeConsensus(
  tracks: TrackDTO[],
  freqTol   = 0.05,
  zetaTol   = 0.20,
  welchPeaks: WelchPeak[] = [],
): ConsensusCluster[] {
  if (!tracks.length) return []

  // Pre-compute per-track statistics once.
  const stats = tracks.map((tr) => ({
    tr,
    freq:   meanFreq(tr),
    zeta:   meanZeta(tr),
    kmsci:  meanKmsci(tr),
    trust:  getBandTrust(tr.method, tr.freq_band),
  }))

  const clusters: ConsensusCluster[] = []

  for (const s of stats) {
    if (s.freq <= 0) continue

    // Find existing cluster within ±freqTol (relative).
    const existing = clusters.find((c) => {
      const ref = Math.max(c.centerFreq, s.freq)
      return ref > 0 && Math.abs(c.centerFreq - s.freq) / ref <= freqTol
    })

    if (existing) {
      if (!existing.methods.includes(s.tr.method)) {
        existing.methods.push(s.tr.method)
      }
      // Update center as trust-weighted mean frequency.
      const members = stats.filter(
        (x) => existing.methods.includes(x.tr.method) &&
          Math.abs(x.freq - existing.centerFreq) / Math.max(x.freq, existing.centerFreq) <= freqTol,
      )
      const sumW = members.reduce((a, x) => a + x.trust, 0)
      existing.centerFreq = sumW > 0
        ? members.reduce((a, x) => a + x.freq * x.trust, 0) / sumW
        : members.reduce((a, x) => a + x.freq, 0) / members.length

      if (s.tr.min_zeta < existing.minZeta) existing.minZeta = s.tr.min_zeta
      if (s.tr.alert === 'UNSTABLE') existing.alert = 'UNSTABLE'
      else if (s.tr.alert === 'LOW_DAMP' && existing.alert !== 'UNSTABLE') existing.alert = 'LOW_DAMP'
      else if (s.tr.alert === 'MARGINAL' && existing.alert !== 'UNSTABLE' && existing.alert !== 'LOW_DAMP') existing.alert = 'MARGINAL'
      if (s.kmsci > existing.kmsci) existing.kmsci = s.kmsci
      if (s.tr.freq_band && !existing.freqBand) existing.freqBand = s.tr.freq_band

      // Recompute zetaMethods and trustScore from all members.
      recomputeZetaMethods(existing, stats, freqTol, zetaTol)
    } else {
      const cluster: ConsensusCluster = {
        centerFreq:   s.freq,
        centerZeta:   s.zeta,
        methods:      [s.tr.method],
        zetaMethods:  [s.tr.method],
        minZeta:      s.tr.min_zeta,
        alert:        s.tr.alert,
        freqBand:     s.tr.freq_band ?? '',
        kmsci:        s.kmsci,
        trustScore:   s.trust,
        psdConfirmed: false,
      }
      clusters.push(cluster)
    }
  }

  // Final pass: recompute zetaMethods, trustScore, and psdConfirmed for every cluster.
  for (const c of clusters) {
    recomputeZetaMethods(c, stats, freqTol, zetaTol)
    c.psdConfirmed = isPsdConfirmed(c.centerFreq, welchPeaks)
    // Penalise clusters not corroborated by Welch PSD: multiply trust by 0.6.
    // This keeps them visible for the operator but de-emphasises spurious parametric poles.
    if (welchPeaks.length > 0 && !c.psdConfirmed) {
      c.trustScore *= 0.6
    }
  }

  return clusters.sort((a, b) => {
    if (b.methods.length !== a.methods.length) return b.methods.length - a.methods.length
    return a.minZeta - b.minZeta
  })
}

function recomputeZetaMethods(
  c: ConsensusCluster,
  stats: { tr: TrackDTO; freq: number; zeta: number; kmsci: number; trust: number }[],
  freqTol: number,
  zetaTol: number,
): void {
  const members = stats.filter((s) => {
    if (!c.methods.includes(s.tr.method) || s.freq <= 0) return false
    const ref = Math.max(c.centerFreq, s.freq)
    return Math.abs(c.centerFreq - s.freq) / ref <= freqTol
  })

  // ζ-agreement: each member vs. every other member within ±zetaTol.
  // A method is in zetaMethods if it agrees with at least one other method on ζ.
  const zetaSet = new Set<string>()
  for (let i = 0; i < members.length; i++) {
    for (let j = i + 1; j < members.length; j++) {
      const za = members[i].zeta
      const zb = members[j].zeta
      const ref = Math.max(za, zb)
      const agree = ref > 0
        ? Math.abs(za - zb) / ref <= zetaTol
        : Math.abs(za - zb) < 0.005
      if (agree) {
        zetaSet.add(members[i].tr.method)
        zetaSet.add(members[j].tr.method)
      }
    }
  }
  c.zetaMethods = [...zetaSet]

  // Weighted-mean ζ over all frequency-agreeing members.
  const sumW = members.reduce((a, s) => a + s.trust, 0)
  c.centerZeta = sumW > 0
    ? members.reduce((a, s) => a + s.zeta * s.trust, 0) / sumW
    : members.reduce((a, s) => a + s.zeta, 0) / (members.length || 1)

  // Trust score = mean trust of all frequency-agreeing methods.
  c.trustScore = members.length > 0
    ? members.reduce((a, s) => a + s.trust, 0) / members.length
    : 0.5
}

// autoMethodsForBand returns the set of methods whose band trust ≥ threshold.
// Used by live auto-analysis to skip methods that are known to perform poorly
// in a given frequency band, reducing compute and spurious modes.
export function autoMethodsForBand(band: string, threshold = 0.70): Set<string> {
  const trust = METHOD_BAND_TRUST[band]
  if (!trust) return new Set(Object.keys(METHOD_BAND_TRUST['full'] ?? {}))
  return new Set(Object.entries(trust).filter(([, v]) => v >= threshold).map(([k]) => k))
}

export function topConsensusCluster(tracks: TrackDTO[], welchPeaks: WelchPeak[] = []): ConsensusCluster | null {
  const clusters = computeConsensus(tracks, 0.05, 0.20, welchPeaks)
  return clusters.find((c) => c.methods.length >= 2) ?? clusters[0] ?? null
}
