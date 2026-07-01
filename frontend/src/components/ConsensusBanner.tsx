import { useAppStore } from '../store/useAppStore'
import { computeConsensus, computeInstabilityPct, type ConsensusCluster } from '../utils/consensus'
import { METHOD_LABEL_SHORT, METHOD_FAMILY, FAMILY_LABEL } from '../utils/methodColors'
import type { WelchPeak, ModeShape, PLSLScore, TrackDTO, CoherenceResult } from '../types'

// Returns the minimum pairwise MSC at a given frequency (±10% tolerance).
// "Min" gives the worst-case spatial coherence — if even the weakest pair is coherent, all are.
function minMscAt(freq: number, coherences: CoherenceResult[]): number | null {
  if (!coherences.length) return null
  let min = Infinity
  for (const pair of coherences) {
    let best = 0
    for (let k = 0; k < pair.freq_hz.length; k++) {
      if (Math.abs(pair.freq_hz[k] - freq) / freq < 0.10 && pair.msc[k] > best) {
        best = pair.msc[k]
      }
    }
    if (best < min) min = best
  }
  return min === Infinity ? null : min
}

const BAND_LABEL: Record<string, string> = {
  'inter-area': 'Inter-Area',
  'local-inter': 'Loc-Inter',
  'local': 'Local',
  'sub-sync': 'Sub-sync',
  'full': 'Full',
}

const METHOD_LABEL = METHOD_LABEL_SHORT

const ALERT_RANK: Record<string, number> = { UNSTABLE: 3, LOW_DAMP: 2, MARGINAL: 1, '': 0 }

function alertColor(alert: string) {
  return alert === 'UNSTABLE' ? '#ef4444'
    : alert === 'LOW_DAMP' ? '#f59e0b'
    : alert === 'MARGINAL' ? '#eab308' : '#22c55e'
}

function bopMeanFreq(tr: TrackDTO): number {
  if (!tr.freqs?.length) return 0
  return tr.freqs.reduce((a, b) => a + b, 0) / tr.freqs.length
}

function ClusterRow({
  cluster,
  totalMethods,
  welchPeaks,
  modeShapes,
  plslScores,
  plslOscFreq,
  tracks,
  coherences,
  riskPct,
  showRisk,
}: {
  cluster: ConsensusCluster
  totalMethods: number
  welchPeaks: WelchPeak[]
  modeShapes: ModeShape[]
  plslScores: PLSLScore[]
  plslOscFreq: number | null
  tracks: TrackDTO[]
  coherences: CoherenceResult[]
  riskPct: number
  showRisk: boolean
}) {
  const color = alertColor(cluster.alert)
  const hasDft = welchPeaks.length > 0
  const dftOk = cluster.psdConfirmed

  // PLSL: show source badge when oscFreq is within 15% of this cluster's frequency
  const plslNearby = plslOscFreq != null
    && Math.abs(plslOscFreq - cluster.centerFreq) / cluster.centerFreq < 0.15
  const topSource = plslNearby
    ? plslScores.find((sc) => sc.type === 'source')
    : null
  const riskColor = riskPct > 70 ? '#ef4444' : riskPct > 35 ? '#f59e0b' : '#22c55e'
  const matchingShape = modeShapes.find(
    (ms) => Math.abs(ms.freq_hz - cluster.centerFreq) / cluster.centerFreq < 0.15,
  )

  // BOP-DMD uncertainty: LOW_DAMP but CI upper bound crosses 5% → alert may be false
  const bopNearby = tracks.find(
    (t) => t.method === 'bopdmd' && t.zeta_ci_hi?.length &&
      Math.abs(bopMeanFreq(t) - cluster.centerFreq) / cluster.centerFreq < 0.15,
  )
  const isIncerto = bopNearby != null
    && cluster.alert === 'LOW_DAMP'
    && bopNearby.min_zeta < 0.05
    && Math.max(...(bopNearby.zeta_ci_hi ?? [])) >= 0.05

  const minMsc = minMscAt(cluster.centerFreq, coherences)

  const icon = cluster.alert === 'UNSTABLE' ? '✖'
    : cluster.alert === 'LOW_DAMP' ? '⚠'
    : cluster.alert === 'MARGINAL' ? '⚡' : '●'
  const alertLabel = cluster.alert === 'UNSTABLE' ? 'UNSTABLE'
    : cluster.alert === 'LOW_DAMP' ? 'LOW DAMP'
    : cluster.alert === 'MARGINAL' ? 'MARGINAL'
    : 'STABLE'
  const bandStr = BAND_LABEL[cluster.freqBand] ?? cluster.freqBand ?? '—'
  const methodsStr = cluster.methods.map((m) => METHOD_LABEL[m] ?? m).join('+')

  return (
    <div style={{ display: 'flex', alignItems: 'center', gap: 8, minWidth: 0 }}>
      {/* Alert */}
      <span style={{ color, fontWeight: 700, fontSize: 11, letterSpacing: '0.05em', flexShrink: 0, minWidth: 78 }}>
        {icon} {alertLabel}
      </span>

      <span style={{ color: '#1e2d45', flexShrink: 0 }}>│</span>

      {/* Consensus info */}
      {cluster.methods.length >= 2 ? (
        <span style={{ color: '#94a3b8', fontSize: 11 }}>
          <span style={{ color: '#e2e8f0', fontWeight: 600 }}>{cluster.methods.length}/{totalMethods}</span>
          {' '}methods{' → '}
          <span style={{ color: '#e2e8f0', fontVariantNumeric: 'tabular-nums', fontWeight: 600 }}>
            {cluster.centerFreq.toFixed(3)} Hz
          </span>
          {' '}({bandStr})
          {cluster.zetaMethods.length >= 2 && (
            <span style={{ color: '#22c55e', marginLeft: 4, fontSize: 10 }}>
              ζ✓{cluster.zetaMethods.length}
            </span>
          )}
        </span>
      ) : (
        <span style={{ color: '#94a3b8', fontSize: 11 }}>
          <span style={{ color: '#e2e8f0' }}>{methodsStr}</span>
          {' → '}
          <span style={{ color: '#e2e8f0', fontVariantNumeric: 'tabular-nums' }}>
            {cluster.centerFreq.toFixed(3)} Hz
          </span>
          {' '}({bandStr})
        </span>
      )}

      {/* Damping — primary: mean ζ (determines alert); secondary: min ζ (context) */}
      <span
        style={{ color: '#64748b', fontSize: 11, flexShrink: 0 }}
        title={`Mean ζ: ${(cluster.centerZeta * 100).toFixed(2)}% (alert threshold) · Min ζ: ${(cluster.minZeta * 100).toFixed(2)}% (worst window across methods)`}
      >
        ζ = <span style={{ color, fontVariantNumeric: 'tabular-nums', fontWeight: 600 }}>
          {(cluster.centerZeta * 100).toFixed(1)}%
        </span>
        {Math.abs(cluster.minZeta - cluster.centerZeta) > 0.005 && (
          <span style={{
            color: cluster.minZeta < 0 ? '#ef4444' : '#64748b',
            fontSize: 9, marginLeft: 3, fontVariantNumeric: 'tabular-nums',
          }}>
            ({cluster.minZeta < 0 ? '' : 'min '}{(cluster.minZeta * 100).toFixed(1)}%)
          </span>
        )}
      </span>

      {/* Welch PSD badge */}
      {hasDft && (
        <span style={{
          fontSize: 9, padding: '1px 5px', borderRadius: 3, flexShrink: 0,
          fontWeight: 600, letterSpacing: '0.04em',
          background: dftOk ? 'rgba(34,197,94,0.15)' : 'rgba(239,68,68,0.12)',
          border: `1px solid ${dftOk ? 'rgba(34,197,94,0.5)' : 'rgba(239,68,68,0.4)'}`,
          color: dftOk ? '#22c55e' : '#ef4444',
        }}
          title={dftOk
            ? 'Welch PSD found a peak within ±5% of this frequency — spectrally confirmed'
            : 'No Welch PSD peak near this frequency — likely a parametric artifact; trust score penalised ×0.6'}
        >
          {dftOk ? '✓ PSD' : '✗ PSD'}
        </span>
      )}

      {/* KMSCI badge — Koopman Mode Spectral Coherence Index > 0.45 = inter-area coherent */}
      {cluster.kmsci >= 0.45 && (
        <span style={{
          fontSize: 9, padding: '1px 5px', borderRadius: 3, flexShrink: 0,
          fontWeight: 600, letterSpacing: '0.04em',
          background: 'rgba(167,139,250,0.15)',
          border: '1px solid rgba(167,139,250,0.5)',
          color: '#a78bfa',
        }}
          title={`KMSCI = ${cluster.kmsci.toFixed(2)} — Koopman Mode Spectral Coherence Index > 0.45 indicates a coherent inter-area oscillation across all selected PMUs`}
        >
          ◈ INTER-AREA ({cluster.kmsci.toFixed(2)})
        </span>
      )}

      {/* Spatial MSC badge — cross-spectral coherence across PMU site pairs */}
      {minMsc !== null && (
        <span style={{
          fontSize: 9, padding: '1px 5px', borderRadius: 3, flexShrink: 0,
          fontWeight: 600, letterSpacing: '0.04em',
          background: minMsc >= 0.7 ? 'rgba(34,197,94,0.12)' : minMsc >= 0.5 ? 'rgba(251,191,36,0.10)' : 'rgba(239,68,68,0.10)',
          border: `1px solid ${minMsc >= 0.7 ? 'rgba(34,197,94,0.45)' : minMsc >= 0.5 ? 'rgba(251,191,36,0.40)' : 'rgba(239,68,68,0.40)'}`,
          color: minMsc >= 0.7 ? '#22c55e' : minMsc >= 0.5 ? '#f59e0b' : '#ef4444',
        }}
          title={`Spatial coherence (min pairwise MSC): ${(minMsc * 100).toFixed(0)}%${minMsc >= 0.7 ? ' — spatially coherent inter-area mode' : minMsc >= 0.5 ? ' — moderate spatial coherence' : ' — low spatial coherence, possibly local'}`}
        >
          ≈ {(minMsc * 100).toFixed(0)}% coh
        </span>
      )}

      {/* Method trust score badge for the current band */}
      {cluster.methods.length >= 2 && (
        <span style={{
          fontSize: 9, padding: '1px 5px', borderRadius: 3, flexShrink: 0,
          fontWeight: 600, letterSpacing: '0.04em',
          background: cluster.trustScore >= 0.85
            ? 'rgba(34,197,94,0.10)'
            : cluster.trustScore >= 0.65
              ? 'rgba(251,191,36,0.10)'
              : 'rgba(239,68,68,0.10)',
          border: `1px solid ${cluster.trustScore >= 0.85
            ? 'rgba(34,197,94,0.35)'
            : cluster.trustScore >= 0.65
              ? 'rgba(251,191,36,0.35)'
              : 'rgba(239,68,68,0.35)'}`,
          color: cluster.trustScore >= 0.85 ? '#22c55e'
            : cluster.trustScore >= 0.65 ? '#f59e0b' : '#ef4444',
        }}
          title={`Method trust for ${cluster.freqBand || 'this'} band: ${(cluster.trustScore * 100).toFixed(0)}%. Reflects each method's suitability for the frequency range based on the physics of Hankel embedding (EDMD/SSI) vs. short-record decomposition (MP/Prony).`}
        >
          trust {(cluster.trustScore * 100).toFixed(0)}%
        </span>
      )}

      {/* Family diversity badge — cross-family agreement is stronger evidence of a real mode.
          Methods from the same family (e.g. all DMD variants) share the same SVD foundation
          and can be fooled by the same artefact. 3+ distinct families = strong independent confirmation. */}
      {cluster.methods.length >= 2 && (() => {
        const families = new Set(cluster.methods.map((m) => METHOD_FAMILY[m] ?? 'other'))
        const nFam = families.size
        const famNames = [...families].map((f) => FAMILY_LABEL[f] ?? f).join(', ')
        const color = nFam >= 3 ? '#22c55e' : nFam === 2 ? '#f59e0b' : '#64748b'
        const bg    = nFam >= 3 ? 'rgba(34,197,94,0.10)' : nFam === 2 ? 'rgba(251,191,36,0.10)' : 'rgba(100,116,139,0.10)'
        const border= nFam >= 3 ? 'rgba(34,197,94,0.35)' : nFam === 2 ? 'rgba(251,191,36,0.35)' : 'rgba(100,116,139,0.30)'
        const label = nFam >= 3 ? `⊕ ${nFam} fam` : nFam === 2 ? `⊕ 2 fam` : `⊕ 1 fam`
        const psd = cluster.psdConfirmed
          ? '✓ Welch PSD peak also found within ±5% — spectral + parametric confirmation.'
          : '✗ No Welch PSD peak within ±5% — parametric only; may be a low-amplitude real mode or correlated PMU noise. Check Zeta Trend persistence (≥5 cycles) before treating as confirmed.'
        const hint  = nFam >= 3
          ? `${nFam} independent mathematical families agree on this mode (${famNames}). ${psd} (IEEE Task Force on Modal Analysis, 2012)`
          : nFam === 2
            ? `2 independent families agree on this mode (${famNames}) — moderate parametric consensus. ${psd}`
            : `All agreeing methods are from the same family (${famNames}) — they share the same SVD/Koopman basis and can be fooled by the same artefact. Cross-family confirmation (e.g., SSI or FDD) is needed. ${psd}`
        return (
          <span style={{
            fontSize: 9, padding: '1px 5px', borderRadius: 3, flexShrink: 0,
            fontWeight: 600, letterSpacing: '0.04em',
            background: bg, border: `1px solid ${border}`, color,
          }} title={hint}>
            {label}
          </span>
        )
      })()}

      {/* PLSL source badge */}
      {topSource && (
        <span style={{
          fontSize: 9, padding: '1px 5px', borderRadius: 3, flexShrink: 0,
          fontWeight: 600, letterSpacing: '0.04em',
          background: 'rgba(239,68,68,0.15)',
          border: '1px solid rgba(239,68,68,0.5)',
          color: '#ef4444',
        }}
          title={`Phase Lead Source Location: ${topSource.site_id} leads in phase (${topSource.phase_deg > 0 ? '+' : ''}${topSource.phase_deg.toFixed(1)}°) — most likely oscillation source`}
        >
          📍 {topSource.site_id}
        </span>
      )}

      {/* BOP-DMD uncertainty badge */}
      {isIncerto && (
        <span style={{
          fontSize: 9, padding: '1px 5px', borderRadius: 3, flexShrink: 0,
          fontWeight: 600, letterSpacing: '0.04em',
          background: 'rgba(251,191,36,0.15)',
          border: '1px solid rgba(251,191,36,0.5)',
          color: '#f59e0b',
        }}
          title="BOP-DMD 95% CI crosses 5% — LOW_DAMP alert may be a parametric artifact; CI upper bound is above the safe threshold"
        >
          ⚠ UNCERTAIN
        </span>
      )}

      {/* Forcing type badge */}
      {matchingShape && matchingShape.forcing_type !== 'unknown' && (
        <span style={{
          fontSize: 9, padding: '1px 5px', borderRadius: 3, flexShrink: 0,
          fontWeight: 600, letterSpacing: '0.04em',
          background: matchingShape.forcing_type === 'forced'
            ? 'rgba(239,68,68,0.15)' : 'rgba(34,197,94,0.12)',
          border: `1px solid ${matchingShape.forcing_type === 'forced' ? 'rgba(239,68,68,0.5)' : 'rgba(34,197,94,0.4)'}`,
          color: matchingShape.forcing_type === 'forced' ? '#ef4444' : '#22c55e',
        }}
          title={matchingShape.forcing_type === 'forced'
            ? `Forced oscillation (index=${(matchingShape.forcing_index * 100).toFixed(0)}%): amplitude sustained — external source`
            : `Natural decay (index=${(matchingShape.forcing_index * 100).toFixed(0)}%): amplitude diminishing`}
        >
          {matchingShape.forcing_type === 'forced' ? '⚡ FORCED' : '↓ NATURAL'}
        </span>
      )}

      {/* Risk badge — only on the first (worst) row */}
      {showRisk && (
        <span style={{ marginLeft: 'auto', flexShrink: 0 }}>
          <span style={{ fontSize: 9, color: '#64748b', textTransform: 'uppercase' as const, letterSpacing: '0.06em', marginRight: 4 }}>
            Risk
          </span>
          <span style={{ fontSize: 12, fontWeight: 700, fontVariantNumeric: 'tabular-nums', color: riskColor }}>
            {riskPct}%
          </span>
        </span>
      )}
    </div>
  )
}

export default function ConsensusBanner() {
  const tracks         = useAppStore((s) => s.tracks)
  const hasAnalyzed    = useAppStore((s) => s.hasAnalyzed)
  const visibleMethods = useAppStore((s) => s.visibleMethods)
  const welchPeaks     = useAppStore((s) => s.welchPeaks)
  const modeShapes     = useAppStore((s) => s.modeShapes)
  const plslScores     = useAppStore((s) => s.plslScores)
  const plslOscFreq    = useAppStore((s) => s.plslOscFreq)
  const coherences     = useAppStore((s) => s.coherences)

  if (!hasAnalyzed) return null

  const visibleTracks = (tracks ?? []).filter((t) => visibleMethods.has(t.method))
  const riskPct = computeInstabilityPct(visibleTracks)
  const totalActiveMethods = visibleMethods.size

  // All clusters sorted by severity then method count; show consensus (≥2) first.
  // Fall back to all clusters if none have ≥2 methods.
  const allClusters = computeConsensus(visibleTracks, 0.05, 0.20, welchPeaks ?? [])
  const consensusClusters = allClusters.filter((c) => c.methods.length >= 2)
  const sortedClusters: ConsensusCluster[] = (
    consensusClusters.length > 0 ? consensusClusters : allClusters.slice(0, 1)
  ).sort((a, b) => {
    const ra = ALERT_RANK[a.alert] ?? 0
    const rb = ALERT_RANK[b.alert] ?? 0
    if (rb !== ra) return rb - ra                          // UNSTABLE first
    if (a.psdConfirmed !== b.psdConfirmed) return a.psdConfirmed ? -1 : 1
    if (b.methods.length !== a.methods.length) return b.methods.length - a.methods.length
    return a.minZeta - b.minZeta                           // lowest damping first
  })
  const displayClusters = sortedClusters.slice(0, 4)       // cap at 4 rows
  const hiddenCount = sortedClusters.length - displayClusters.length

  if (displayClusters.length === 0) {
    return (
      <div style={{
        display: 'flex', alignItems: 'center', justifyContent: 'space-between',
        padding: '4px 12px', fontSize: 11, color: '#374151',
        borderBottom: '1px solid #1a2236', background: '#0d1526', flexShrink: 0,
      }}>
        <span>No modes detected</span>
        <span style={{ color: '#1e2d45', fontSize: 10 }}>Risk: 0%</span>
      </div>
    )
  }

  // Container style is based on worst-case alert across displayed clusters
  const worstAlert = displayClusters[0].alert
  const worstColor = alertColor(worstAlert)
  const bgColor = worstAlert === 'UNSTABLE' ? 'rgba(127,29,29,0.30)'
    : worstAlert === 'LOW_DAMP' ? 'rgba(120,53,15,0.30)'
    : worstAlert === 'MARGINAL' ? 'rgba(113,63,18,0.25)'
    : 'rgba(20,83,45,0.20)'

  return (
    <div style={{
      display: 'flex', flexDirection: 'column', gap: 2,
      padding: '4px 12px',
      background: bgColor,
      borderBottom: `1px solid ${worstColor}`,
      flexShrink: 0,
    }}>
      {displayClusters.map((cluster, i) => (
        <ClusterRow
          key={`${cluster.centerFreq.toFixed(3)}-${cluster.freqBand}`}
          cluster={cluster}
          totalMethods={totalActiveMethods}
          welchPeaks={welchPeaks ?? []}
          modeShapes={modeShapes ?? []}
          plslScores={plslScores ?? []}
          plslOscFreq={plslOscFreq}
          tracks={visibleTracks}
          coherences={coherences ?? []}
          riskPct={riskPct}
          showRisk={i === 0}
        />
      ))}
      {hiddenCount > 0 && (
        <div style={{ fontSize: 10, color: '#475569', letterSpacing: '0.03em' }}>
          + {hiddenCount} additional mode{hiddenCount > 1 ? 's' : ''} — see{' '}
          <span style={{ color: '#64748b', textDecoration: 'underline', textDecorationStyle: 'dotted' }}>
            Pole Map
          </span>
        </div>
      )}
    </div>
  )
}
