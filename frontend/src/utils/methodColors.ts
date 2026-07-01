// Canonical per-method color palette — single source of truth.
// Stable/normal state color; alert variants (LOW_DAMP, UNSTABLE) are derived at render time.
export const METHOD_COLOR: Record<string, string> = {
  edmd:   '#00d4ff',
  mp:     '#f59e0b',
  ssi:    '#a855f7',
  prony:  '#22c55e',
  bopdmd: '#e2e8f0',
  era:    '#06b6d4',
  esprit: '#fb7185',
  fdd:    '#f97316', // orange — distinct from all parametric methods
  hodmd:  '#8b5cf6', // violet — Higher-Order DMD
  spdmd:  '#ec4899', // pink — Sparsity-Promoting DMD
}

export const METHOD_LABEL: Record<string, string> = {
  edmd:   'EDMD',
  mp:     'Matrix Pencil',
  ssi:    'SSI-COV',
  prony:  'Prony',
  bopdmd: 'BOP-DMD',
  era:    'ERA+NExT',
  esprit: 'ESPRIT',
  fdd:    'FDD',
  hodmd:  'HODMD',
  spdmd:  'SP-DMD',
}

export const METHOD_LABEL_SHORT: Record<string, string> = {
  edmd:   'EDMD',
  mp:     'MP',
  ssi:    'SSI',
  prony:  'Prony',
  bopdmd: 'BOP',
  era:    'ERA',
  esprit: 'ESPRIT',
  fdd:    'FDD',
  hodmd:  'HODMD',
  spdmd:  'SP-DMD',
}

// Mathematical family of each method — used to assess independence of consensus.
// Methods from the same family share the same SVD/Koopman/subspace foundation and
// can be fooled by the same artefacts. Cross-family agreement is stronger evidence.
//   dmd:      Koopman operator via SVD (EDMD, BOP-DMD, HODMD, SP-DMD)
//   subspace: State-space subspace identification (SSI-CVA, ERA+NExT)
//   esprit:   Rotational invariance / MUSIC family (TLS-FB-ESPRIT)
//   spectral: Non-parametric cross-spectral (FDD/EFDD)
//   ringdown: Classical AR / deterministic damped sinusoids (Matrix Pencil, Prony)
export const METHOD_FAMILY: Record<string, string> = {
  edmd:   'dmd',
  bopdmd: 'dmd',
  hodmd:  'dmd',
  spdmd:  'dmd',
  ssi:    'subspace',
  era:    'subspace',
  esprit: 'esprit',
  fdd:    'spectral',
  mp:     'ringdown',
  prony:  'ringdown',
}

export const FAMILY_LABEL: Record<string, string> = {
  dmd:      'Koopman/DMD',
  subspace: 'Subspace (SSI/ERA)',
  esprit:   'ESPRIT',
  spectral: 'Spectral (FDD)',
  ringdown: 'Ringdown (MP/Prony)',
}
