import type { MethodKey } from '../store/useAppStore'
import { METHOD_BAND_TRUST } from '../utils/consensus'

const METHOD_META: Record<MethodKey, {
  label: string
  fullName: string
  color: string
  badge: string
  badgeTitle: string
}> = {
  edmd:   { label: 'EDMD',   fullName: 'EDMD (Koopman/KMSCI)',              color: '#00d4ff', badge: 'multi-PMU', badgeTitle: 'Uses all PMU channels simultaneously' },
  mp:     { label: 'MP',     fullName: 'Matrix Pencil',                     color: '#f59e0b', badge: 'avg-ch',    badgeTitle: 'Averages channels before analysis' },
  prony:  { label: 'Prony',  fullName: 'Prony',                             color: '#22c55e', badge: 'multi-PMU', badgeTitle: 'Uses all PMU channels simultaneously' },
  ssi:    { label: 'SSI',    fullName: 'SSI-COV',                           color: '#a855f7', badge: 'avg-ch',    badgeTitle: 'Averages channels before analysis' },
  bopdmd: { label: 'BOP',    fullName: 'BOP-DMD (Bootstrap Confidence CI)', color: '#e2e8f0', badge: '95% CI',    badgeTitle: 'Bagging Optimized DMD — adds 95% bootstrap CIs to EDMD eigenvalues' },
  era:    { label: 'ERA',    fullName: 'ERA+NExT',                          color: '#06b6d4', badge: 'multi-PMU', badgeTitle: 'Eigensystem Realization Algorithm with Natural Excitation Technique — best for ambient PMU noise' },
  esprit: { label: 'ESPRIT', fullName: 'ESPRIT (TLS + FB)',                 color: '#fb7185', badge: 'per-ch',    badgeTitle: 'TLS-ESPRIT with forward-backward averaging — resolves closely-spaced modes (<0.05 Hz apart)' },
  fdd:    { label: 'FDD',    fullName: 'FDD (Frequency Domain Decomp.)',    color: '#f97316', badge: 'spectral',  badgeTitle: 'Non-parametric spectral method — primary ambient tool in WECC/ESAMS; computes cross-spectral SVD across all channels' },
  hodmd:  { label: 'HODMD',  fullName: 'HODMD (Higher-Order DMD)',          color: '#8b5cf6', badge: 'multi-PMU', badgeTitle: 'Higher-Order DMD (Le Clainche & Vega 2017) — larger delay dimension than EDMD for better inter-area frequency resolution' },
  spdmd:  { label: 'SP-DMD', fullName: 'SP-DMD (Sparsity-Promoting DMD)',   color: '#ec4899', badge: 'sparse',   badgeTitle: 'Sparsity-Promoting DMD (Jovanović et al. 2014) — L1 penalty selects the most dynamically significant modes only' },
}

const ALL_METHODS: MethodKey[] = ['edmd', 'mp', 'prony', 'ssi', 'bopdmd', 'era', 'esprit', 'fdd', 'hodmd', 'spdmd']

// Methods active in live ambient streaming (backend ambientMethods set).
// These chips always appear "running" in live mode — even if no modes found yet.
const AMBIENT_METHODS = new Set<MethodKey>(['edmd', 'ssi', 'bopdmd', 'era', 'esprit', 'fdd', 'spdmd'])

// Methods that only run for historical (event) analysis — heavy or ringdown-only.
// In live mode these chips dim with an "event-only" badge.
const EVENT_ONLY_METHODS = new Set<MethodKey>(['mp', 'prony', 'hodmd'])

interface Props {
  visibleMethods: Set<string>
  onToggle: (m: string) => void
  /** When true, only render the chips (no Run/Auto buttons) */
  chipsOnly?: boolean
  onRun?: () => void
  autoAnalyze?: boolean
  onToggleAuto?: () => void
  isLoading?: boolean
  canRun?: boolean
  runLabel?: string
  hasEvent?: boolean
  canAnalyzeLive?: boolean
  liveMinSpanSec?: number
  /** Current frequency band — used to show auto-skip badges */
  freqBand?: string
  /** True when a historical event or STTP window is loaded — unlocks MP & Prony */
  isHistorical?: boolean
}

const AUTO_SKIP_THRESHOLD = 0.70

export default function MethodSelector({
  visibleMethods, onToggle, chipsOnly = false,
  onRun, autoAnalyze, onToggleAuto,
  isLoading, canRun, runLabel, hasEvent, canAnalyzeLive, liveMinSpanSec,
  freqBand, isHistorical = false,
}: Props) {
  return (
    <div style={{ display: 'flex', alignItems: 'center', gap: 5, flexWrap: 'wrap' }}>
      {ALL_METHODS.map((m) => {
        const meta = METHOD_META[m]

        // isRunning: is this method active in the backend right now?
        // In live mode → only AMBIENT_METHODS run. In historical → all run.
        const isRunning = isHistorical ? !EVENT_ONLY_METHODS.has(m) || true : AMBIENT_METHODS.has(m)
        // isDisplayed: does the user want to see this method's results in charts?
        const isDisplayed = visibleMethods.has(m)

        const eventOnly = !isRunning  // not running = event-only in current mode

        // Visual state matrix:
        //  running + displayed  → full color (operator sees results) ← primary state
        //  running + hidden     → color border only, no fill (running but results hidden by user)
        //  not running          → dimmed amber "event-only"
        const trust = freqBand ? (METHOD_BAND_TRUST[freqBand]?.[m] ?? 0.70) : 1
        const lowTrust = isRunning && freqBand ? trust < AUTO_SKIP_THRESHOLD : false

        const chipColor = eventOnly ? '#64748b' : meta.color

        let bgColor: string
        let borderColor: string
        let textColor: string
        let dotBg: string
        let dotBorder: string
        let opacity = 1

        if (eventOnly) {
          bgColor = '#111827'; borderColor = '#1e2d45'
          textColor = '#374151'; dotBg = 'transparent'; dotBorder = '#374151'
          opacity = 0.45
        } else if (isDisplayed) {
          // Running + displayed: full color — operator sees it's active
          bgColor = `${chipColor}18`; borderColor = chipColor
          textColor = chipColor; dotBg = chipColor; dotBorder = chipColor
        } else {
          // Running + hidden: color border only — running but user hid the results
          bgColor = '#111827'; borderColor = `${chipColor}60`
          textColor = `${chipColor}80`; dotBg = 'transparent'; dotBorder = `${chipColor}80`
        }

        const chipTitle = eventOnly
          ? `${meta.fullName} — not running in live mode (event-only: loads on historical events). Click to toggle display when historical data is loaded.`
          : isDisplayed
            ? `${meta.fullName} — running ✓ · click to hide results from charts`
            : `${meta.fullName} — running ✓ · click to show results in charts`

        return (
          <button
            key={m}
            onClick={() => onToggle(m)}
            title={chipTitle}
            style={{
              display: 'flex', alignItems: 'center', gap: 4,
              padding: '3px 8px',
              background: bgColor,
              color: textColor,
              border: `1px solid ${borderColor}`,
              borderRadius: 12,
              cursor: 'pointer',
              fontSize: 11,
              fontWeight: isDisplayed && !eventOnly ? 600 : 400,
              opacity,
              transition: 'color 0.15s, border-color 0.15s, background 0.15s, opacity 0.15s',
            }}
          >
            <span style={{
              width: 6, height: 6, borderRadius: '50%',
              background: dotBg,
              border: `1.5px solid ${dotBorder}`,
              flexShrink: 0,
              display: 'inline-block',
            }} />
            {meta.label}
            {eventOnly ? (
              <span style={{
                fontSize: 8, padding: '1px 4px',
                background: 'rgba(245,158,11,0.10)',
                color: '#92400e',
                borderRadius: 3,
                letterSpacing: '0.04em',
                border: '1px solid rgba(245,158,11,0.25)',
              }}>
                event-only
              </span>
            ) : lowTrust ? (
              <span style={{
                fontSize: 8, padding: '1px 4px',
                background: isDisplayed ? `${chipColor}22` : 'rgba(100,116,139,0.15)',
                color: isDisplayed ? chipColor : '#64748b',
                borderRadius: 3,
                letterSpacing: '0.04em',
              }}>
                {Math.round(trust * 100)}%
              </span>
            ) : (
              <span style={{
                fontSize: 8, padding: '1px 4px',
                background: isDisplayed ? `${chipColor}22` : '#1a2236',
                color: isDisplayed ? chipColor : '#4b5563',
                borderRadius: 3,
                letterSpacing: '0.04em',
              }}>
                {meta.badge}
              </span>
            )}
          </button>
        )
      })}

      {!chipsOnly && !hasEvent && onToggleAuto && (
        <button
          onClick={onToggleAuto}
          disabled={!canAnalyzeLive && !autoAnalyze}
          title={
            !canAnalyzeLive && !autoAnalyze
              ? `Wait for ≥2 live sites with ${liveMinSpanSec ?? 45}s of data`
              : autoAnalyze
                ? 'Auto-analysis active — click to stop'
                : 'Auto: re-run analysis every 15s'
          }
          style={{
            padding: '3px 10px',
            background: autoAnalyze ? 'rgba(0,212,255,0.15)' : '#111827',
            color: autoAnalyze ? '#00d4ff' : (canAnalyzeLive ? '#64748b' : '#374151'),
            border: `1px solid ${autoAnalyze ? '#00d4ff' : '#1e2d45'}`,
            borderRadius: 5,
            cursor: canAnalyzeLive || autoAnalyze ? 'pointer' : 'not-allowed',
            fontSize: 11,
            fontWeight: autoAnalyze ? 700 : 400,
            display: 'flex', alignItems: 'center', gap: 4,
          }}
        >
          {autoAnalyze && (
            <span style={{
              width: 6, height: 6, borderRadius: '50%',
              background: '#00d4ff',
              animation: 'pulse 1.4s ease-in-out infinite',
              display: 'inline-block', flexShrink: 0,
            }} />
          )}
          Auto {autoAnalyze ? 'ON' : 'OFF'}
        </button>
      )}

      {!chipsOnly && onRun && (
        <button
          onClick={onRun}
          disabled={!canRun || isLoading}
          title={!canRun && !isLoading ? `Select an event or wait for ≥2 live sites with ${liveMinSpanSec ?? 45}s of data` : undefined}
          style={{
            padding: '4px 14px',
            background: canRun && !isLoading ? '#0099bb' : '#1a2236',
            color: canRun && !isLoading ? '#fff' : '#64748b',
            border: 'none', borderRadius: 5,
            cursor: canRun && !isLoading ? 'pointer' : 'not-allowed',
            fontSize: 12, fontWeight: 600,
            marginLeft: 4,
          }}
        >
          {runLabel ?? '▶ Run'}
        </button>
      )}
    </div>
  )
}
