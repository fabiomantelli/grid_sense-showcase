import { useQueryClient } from '@tanstack/react-query'
import { useAppStore, ALL_METHOD_KEYS, type FreqBand } from '../store/useAppStore'
import { pushCIRun } from '../store/ciHistory'
import type { AnalyzeResponse, EdmdConfig } from '../types'

const BAND_CONFIG: Record<FreqBand, { f_floor: number; f_max: number; window_sec?: number; step_sec?: number }> = {
  'inter-area': { f_floor: 0.10, f_max: 0.70, window_sec: 60, step_sec: 10 },
  'local':      { f_floor: 0.70, f_max: 3.00 },
  'full':       { f_floor: 0.10, f_max: 30.00 },
  'sub-sync':   { f_floor: 3.00, f_max: 30.00, window_sec: 4, step_sec: 1 },
}

export function useEdmd() {
  const queryClient = useQueryClient()

  const analyze = async (signal: number[][], fs: number, method: 'edmd' | 'mp' | 'prony' | 'ssi' | 'bopdmd' | 'all' = 'all', config?: EdmdConfig, siteIds?: string[], methods?: string[]) => {
    if (!signal.length) return

    // Read all needed state fresh at call time — avoids stale closures and
    // removes the need for useEdmd to subscribe to the store at all.
    const { selectedEvent, analysisStartTs, freqBand, setAnalyzing, setAnalyzeError, setAnalysisResults } = useAppStore.getState()

    setAnalyzing(true)
    setAnalyzeError(null)
    try {
      const safeFs = Number.isFinite(fs) && fs > 0 ? fs : 30
      // When band=full and method=all, dispatch as all_bands so the backend runs each
      // frequency band with the appropriate methods and window lengths.
      const effectiveMethod = (method === 'all' && freqBand === 'full') ? 'all_bands' : method
      console.info(`[analyze] method=${effectiveMethod} fs=${safeFs} channels=${signal.length} samples=${signal[0]?.length} band=${freqBand}`)
      const mergedConfig: EdmdConfig = { ...BAND_CONFIG[freqBand], ...config }
      const body: Record<string, unknown> = { signal, fs: safeFs, method: effectiveMethod, config: mergedConfig }
      if (selectedEvent) body.event_id = selectedEvent.id
      if (siteIds && siteIds.length > 0) body.site_ids = siteIds
      if (methods && methods.length > 0) body.methods = methods
      if (!selectedEvent && analysisStartTs != null) body.analysis_start_ts = analysisStartTs

      const abort = new AbortController()
      const abortTimer = setTimeout(() => abort.abort(), 120_000)
      let res: Response
      try {
        res = await fetch('/api/analyze', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify(body),
          signal: abort.signal,
        })
      } finally {
        clearTimeout(abortTimer)
      }
      if (res.status === 409) {
        // Backend already running an analysis — skip this auto-cycle silently.
        // The finally block will clear setAnalyzing(false) for us.
        console.info('[analyze] backend busy (409), skipping this cycle')
        return
      }
      if (!res.ok) {
        const errJson = await res.json().catch(() => ({}))
        throw new Error((errJson as { error?: string }).error ?? `HTTP ${res.status}`)
      }
      const data: AnalyzeResponse = await res.json()

      if (data.skipped_methods && data.skipped_methods.length > 0) {
        console.info(`[analyze] adaptive selection — skipped: [${data.skipped_methods.join(', ')}] (window too short for f_floor in ${freqBand} band)`)
      }

      const returnedMethods = new Set(data.tracks.map((t) => t.method))
      // Live ambient analysis runs edmd+ssi+bopdmd+era+esprit — MP and Prony are
      // reserved for historical event re-analysis (ringdown methods).
      // For ambient we always highlight the full ambient set so chips stay selected
      // even in cycles where a method ran but found no modes (empty tracks ≠ not running).
      // Treat as live ambient only when: no historical event selected, no explicit
      // method list (SttpHistorical passes methods explicitly to force ringdown methods).
      const isLiveAmbient = !selectedEvent &&
        (!methods || methods.length === 0) &&
        (effectiveMethod === 'all' || effectiveMethod === 'all_bands')
      const AMBIENT_METHODS = new Set<string>(['edmd', 'ssi', 'bopdmd', 'era', 'esprit', 'spdmd', 'fdd'])
      const visibleMethods = isLiveAmbient
        ? AMBIENT_METHODS
        : new Set<string>(returnedMethods.size > 0 ? returnedMethods : ALL_METHOD_KEYS)

      // Push BOP-DMD CI snapshot to the cross-run history buffer
      pushCIRun(data.tracks)

      // Single batched set() — one Zustand notification instead of 7.
      setAnalysisResults({
        tracks: data.tracks,
        windows: data.windows ?? [],
        welchPeaks: data.welch_peaks ?? [],
        welchPSD: data.welch_psd ?? null,
        modeShapes: data.mode_shapes ?? [],
        coherences: data.coherence ?? [],
        visibleMethods,
      })

      if (data.saved_event_id != null) {
        queryClient.invalidateQueries({ queryKey: ['events'] })
        console.info(`[analyze] auto-saved event id=${data.saved_event_id}`)
      }
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err)
      console.error('[EDMD] analyze failed:', msg)
      setAnalyzeError(msg)
      useAppStore.getState().setHasAnalyzed(true)
    } finally {
      useAppStore.getState().setAnalyzing(false)
    }
  }

  return { analyze }
}
