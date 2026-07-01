# Grid Sense

Real-time power grid oscillation monitoring and modal analysis platform. Ingests PMU (Phasor Measurement Unit) frequency streams, applies eleven spectral and parametric methods in parallel, and displays results on an operator dashboard built for sub-minute latency decision-making.

Built solo over ~6 weeks by an electrical engineer, following an NSF SBIR pitch review, to prove out the platform end-to-end: real STTP/openHistorian ingestion, concurrent signal processing, and an operator-facing dashboard — not just a simulator demo.

**Skills demonstrated:** concurrent Go (goroutine-per-method dispatch), Rust systems programming (lock-free TCP fan-out broker), real-time WebSocket streaming, TimescaleDB time-series modeling, DSP/modal analysis & control theory (Koopman operator theory, Prony, SSI-COV, matrix pencil, synchrosqueezing), React/TypeScript.

Licensed under [PolyForm Noncommercial 1.0.0](LICENSE) — free to read, run, and evaluate; commercial use requires a separate license.

Author: Fabio Mantelli — [LinkedIn](https://www.linkedin.com/in/fabiommantelli/)

**Note on this public release:** the mode-tracking, event-confirmation, and event-lifecycle internals (`tracker.go`, `mode_state_machine.go`, the 3-gate confirmation block in `handlers.go`) ship as simplified reference implementations here. The full tuned versions are available under a commercial license — see [LICENSE](LICENSE) or reach out via LinkedIn above.

---

## Table of Contents

1. [Architecture Overview](#architecture-overview)
2. [Services](#services)
3. [Analytical Methods](#analytical-methods)
   - [EDMD / Koopman](#1-edmd--koopman-operator)
   - [Matrix Pencil](#2-matrix-pencil)
   - [SSI-COV](#3-ssi-cov)
   - [Prony](#4-prony)
   - [BOP-DMD](#5-bop-dmd--bootstrap-confidence-intervals)
   - [ERA+NExT](#6-eranext)
   - [ESPRIT](#7-esprit)
   - [Welch PSD](#8-welch-psd)
   - [Mode Shapes](#9-mode-shape-extraction)
   - [STFT Spectrogram](#10-stft-spectrogram)
   - [SST](#11-synchrosqueezing-transform-sst)
   - [VMD](#12-variational-mode-decomposition-vmd)
   - [PLSL](#13-phase-lead-source-location-plsl)
   - [Online DMD](#14-online-dmd)
4. [Multi-Method Consensus](#multi-method-consensus)
5. [Mode Tracking](#mode-tracking)
6. [Modal Event State Machine](#modal-event-state-machine)
7. [Historical Event Detection Pipeline](#historical-event-detection-pipeline)
8. [API Reference](#api-reference)
9. [Frontend Components](#frontend-components)
10. [Operator Workflow: Verifying a Real Oscillatory Mode](#operator-workflow-verifying-a-real-oscillatory-mode)
11. [Data Flow](#data-flow)
12. [Development Setup](#development-setup)

---

## Architecture Overview

```
┌─────────────────┐    TCP     ┌──────────────────┐   WebSocket   ┌───────────────────┐
│  PMU Simulator  │──────────▶│   Rust Broker     │◀─────────────│                   │
│  (grid-sense-   │           │  (grid-sense-     │              │   Go API Server   │
│   sim)          │           │   broker)         │──────────────▶│   (Fiber v2)     │
└─────────────────┘           │  :7070 TCP        │   WS stream   │   :8080           │
                              │  :7071 HTTP/WS    │              └──────┬────────────┘
                              └──────────────────┘                     │
                                                                        │ HTTP + WS
┌──────────────────────────────────────────────────────────────────┐    │
│                      TimescaleDB (PostgreSQL)                    │◀───┤
│  events, stations, PMU records (time-series)                    │    │
└──────────────────────────────────────────────────────────────────┘    │
                                                                        │
                              ┌─────────────────────────────────────────▼────┐
                              │          React / TypeScript Frontend          │
                              │  Vite · ECharts · Leaflet · Zustand           │
                              │  :3000 (dev) / :80 (prod)                    │
                              └──────────────────────────────────────────────┘
```

### Key design decisions

- **Rust broker** handles high-frequency TCP ingestion from hardware PMUs or simulators and fans out data over WebSocket to any number of consumers without loss.
- **Go API** is the analytical core: it runs all parametric and spectral methods concurrently using goroutines, persists events to TimescaleDB, and proxies the broker WebSocket to browser clients.
- **STTP protocol** (openECA) is supported as an alternative ingestion path for real SCADA/EMS historians via `SttpClient`.
- **React frontend** never re-derives modal results — it only renders what the backend sends. All heavy computation is server-side.

---

## Services

| Service | Language | Responsibility |
|---|---|---|
| `broker` | Rust | Aggregates TCP PMU streams, serves live frames over WebSocket |
| `sim` | Rust | Synthetic PMU simulator with configurable fault injection |
| `api` | Go 1.26 | REST + WebSocket API, all signal processing |
| `db` | TimescaleDB | Time-series and event storage |
| `frontend` | TypeScript | Operator dashboard |

---

## Analytical Methods

All parametric methods share a common preprocessing pipeline:

1. **Detrend** — linear trend removal via least-squares fit (optional, default ON)
2. **Normalize** — zero-mean unit-variance per channel (optional, default ON)
3. **Butterworth bandpass** — 4th-order zero-phase filter via `FiltFilt` (optional, default ON)

Methods are dispatched concurrently. With `method=all`, up to seven parametric goroutines run simultaneously and results are merged before returning.

---

### 1. EDMD / Koopman Operator

**File:** `backend/internal/edmd/edmd.go`

Extended Dynamic Mode Decomposition with delay-coordinate embedding and optional polynomial lifting. Identifies the Koopman operator `K` such that `X' ≈ K·X` in a lifted observable space, then extracts its eigenvalues as oscillatory modes.

**Algorithm (per window):**

1. Build Hankel matrix `H` from `X = [x(t), x(t+1), ..., x(t+N-1)]` with `d` delay rows and optional polynomial features.
2. Split into snapshot pairs: `X₁ = H[:, :-1]`, `X₂ = H[:, 1:]`.
3. Thin SVD of `X₁` with optional rank truncation: `U, Σ, Vᵀ = SVD(X₁)`.
4. Reduced Koopman matrix: `Ã = Uᵀ · X₂ · V · Σ⁻¹`.
5. Eigendecompose `Ã` → discrete eigenvalues `λ_k`.
6. Physical modes: `freq_k = |Im(log λ_k)| · fs / (2π)`, `ζ_k = −Re(log λ_k) / |log λ_k|`.
7. Per-mode residual filter: reject modes where `‖X₂ − K·X₁‖ / ‖X₂‖ > ResThr`.
8. **KMSCI** (Koopman Mode Spectral Coherence Index): computed from the projection of each Koopman mode onto the Welch PSD peak; values > 0.45 indicate inter-area character.

**Key parameters:** `window_sec=30`, `step_sec=5`, `delays=0`, `poly_deg=1`, `res_thr=0.35`, `rank=0` (auto).

---

### 2. Matrix Pencil

**File:** `backend/internal/edmd/matrix_pencil.go`

Generalized Pencil of Function (GPF) method. Fits a sum-of-complex-exponentials model without assuming stationarity or a specific system order.

**Algorithm (per window):**

1. Build Hankel matrix `Y` from the signal.
2. SVD of `Y` → determine pencil parameter `L = N/3` and model order `M` from singular value gap.
3. Form pencil matrices `Y₁ = Y[:, :-1]`, `Y₂ = Y[:, 1:]`.
4. Generalized eigenvalues of `(Y₂, Y₁)` give poles `z_k` (discrete eigenvalues).
5. Physical modes extracted identically to EDMD.

**Strength:** no Hankel lifting needed; handles short windows well; complementary to EDMD when the system is close to linear.

---

### 3. SSI-COV

**File:** `backend/internal/edmd/ssi.go`

Stochastic Subspace Identification — Covariance-driven (Van Overschee & De Moor, 1996, Algorithm 4.1). Designed for ambient data where the excitation is unknown broadband noise.

**Algorithm (per window):**

1. Estimate output covariance sequence `R_i = E[y(t+i)·yᵀ(t)]` from multi-channel data.
2. Build block-Toeplitz matrix from covariance lags.
3. SVD → project onto observability subspace → extract state-space matrices `(A, C)`.
4. Eigendecompose `A` → continuous modes via `log`.

**Key parameters:** `block_rows` (auto: `min(N/20, 40)`), `model_order` (auto: `block_rows/2`).

**Strength:** optimal for ambient PMU data (no ringdown needed); treats measurement noise correctly.

---

### 4. Prony

**File:** `backend/internal/edmd/prony.go`

Classical Prony method via autoregressive model fitting. Best suited for ringdown events where modes decay visibly.

**Algorithm (per window):**

1. Fit AR model of order `p` to the signal via least-squares.
2. Roots of AR polynomial → discrete poles `z_k`.
3. Least-squares fit of amplitudes and phases given the poles.
4. Physical modes extracted from poles.

**Key parameters:** `model_order=0` (auto: `min(N/4, 40)`).

---

### 5. BOP-DMD — Bootstrap Confidence Intervals

**File:** `backend/internal/edmd/bop_dmd.go`

Bagging Optimized DMD. Wraps the EDMD kernel inside a bootstrap resampling loop to quantify eigenvalue uncertainty. Produces 95% confidence intervals on both frequency and damping ratio per track.

**Algorithm (per window):**

1. Run EDMD once on the full window → central estimates.
2. Repeat `B=50` bootstrap iterations:
   - Sample `M = round(0.8·N)` time-column indices with replacement, sort them to preserve temporal ordering.
   - Run `RunSingleWindow` on the sub-sampled data.
   - Associate each bootstrap mode to the nearest central mode (±10% frequency tolerance).
   - Accumulate `(freq, ζ)` into per-mode buckets.
3. Compute 2.5th and 97.5th percentiles for each mode → `freq_ci_lo/hi`, `zeta_ci_lo/hi`.

**Alert logic:** `LOW_DAMP` is raised only when `zeta_ci_hi < 0.05` (upper CI bound still below threshold), eliminating false alarms due to estimation noise.

**Frontend:** CI bands rendered as semi-transparent stacked area series around each BOP-DMD track in the Mode Chart.

---

### 6. ERA+NExT

**File:** `backend/internal/edmd/era.go`

Eigensystem Realization Algorithm (Juang & Pappa, J. Guidance 8(5), 1985) combined with the Natural Excitation Technique (James, Carne & Lauffer, SAND-92-1666, 1992). NExT converts ambient broadband-excited PMU recordings into synthetic free-decay responses via cross-correlation; ERA then extracts modal parameters from those correlation functions. This two-step approach acts as a coherent averaging filter that improves SNR on short or noisy windows — the primary use-case in ORNL/FNET GridEye ambient monitoring practice.

**Algorithm (per window):**

1. Detrend and bandpass-filter all channels.
2. Select the reference channel (highest RMS).
3. **NExT step:** compute unbiased cross-correlations `R_k(τ) = E[x_k(t+τ)·x_ref(t)]` for `τ = 0, 1, …, nLags` (default `nLags = nWin/5`, max 300).
4. **ERA step:** build block-Hankel matrices `H(0)` and `H(1)` of size `(p·nPMUs) × q` from the correlation sequences, where `H(s)[i·nPMUs+ch, j] = R_ch[i+j+s]`.
5. Thin SVD of `H(0)` → truncate to model order `nOrder` (SVs above 1% of max).
6. Reconstruct discrete system matrix: `A = Σ^{−½} · Uₙᵀ · H(1) · Vₙ · Σ^{−½}`.
7. Eigendecompose `A` → continuous modes via `log(λ)/dt`.

**Key parameters:** `window_sec=60`, `step_sec=10`, `n_lags=auto`, `block_rows=auto`, `model_order=auto`.

**Strength:** optimal for passive ambient analysis with no ringdown required; better SNR than SSI-COV on short/noisy windows due to explicit correlation averaging.

---

### 7. ESPRIT

**File:** `backend/internal/edmd/esprit.go`

Estimation of Signal Parameters via Rotational Invariance Techniques (Roy & Kailath, IEEE TASSP 37(7), 1989). LS-ESPRIT variant. Unlike EDMD (which reconstructs the full Koopman operator) or Matrix Pencil (which uses right singular vectors of the Hankel), ESPRIT directly exploits the rotational-invariance between two overlapping sub-arrays of the signal subspace (left singular vectors of the data matrix). The rotation operator Φ is found by least-squares without ever forming the system matrix explicitly — this gives superior numerical conditioning and higher frequency resolution for closely-spaced modes (separation < 0.05 Hz) where EDMD and Matrix Pencil tend to merge two poles into one.

**Algorithm (per channel, per window):**

1. Detrend and bandpass-filter the channel.
2. Build data matrix `D [(L+1) × (N−L)]`: `D[i,j] = x[i+j]`, pencil parameter `L = N/3`.
3. Thin SVD of `D` → left singular vectors `U [(L+1) × r]` (signal subspace; `r` selected by SVD threshold 1e-3).
4. Form shift sub-arrays: `E₁ = U[0:L, :]`, `E₂ = U[1:L+1, :]`.
5. LS-ESPRIT: solve `E₁ · Φ = E₂` → `Φ = pinv(E₁) · E₂`.
6. Eigenvalues of `Φ` → discrete poles → physical modes.
7. Per-channel results are aggregated with `deduplicate(0.05 Hz)` to suppress multi-channel redundancy while preserving anti-phase inter-area modes visible only in individual channels.

**Key parameters:** `window_sec=30`, `step_sec=5`, `model_order=0` (auto).

**Strength:** highest frequency resolution among all parametric methods; use when two inter-area modes are within 0.05 Hz of each other and EDMD/MP report a single merged peak.

---

### 8. Welch PSD

**File:** `backend/internal/edmd/welch.go`

Non-parametric spectral confirmation using Welch's averaged periodogram (Hann window, 50% overlap). Run on all channels simultaneously; element-wise maximum PSD is taken across channels to capture the strongest spectral features.

**Output:** frequency array, PSD curve in dB, and detected local maxima (peaks). Peaks are used as ground truth to confirm or reject parametric mode estimates (spectral confirmation badge in Mode Table).

---

### 9. Mode Shape Extraction

**File:** `backend/internal/edmd/mode_shape.go`

For each Welch-confirmed spectral peak, extracts the spatial distribution (amplitude and phase) of the mode across all PMU sites using a Hann-windowed DFT evaluated at the exact fractional frequency bin.

**Output per mode:**
- `amp_norm`: channel amplitude normalized to the reference (max-amplitude) channel.
- `phase_rad`: phase relative to the reference channel (−π to π).
- `in_phase`: boolean — `|phase| < π/2`.
- `forcing_index`: ratio of sustained to decaying energy; near 1.0 → forced oscillation, near 0 → natural ringdown.
- `forcing_type`: `"natural"` | `"forced"` | `"unknown"`.

---

### 10. STFT Spectrogram

**File:** `backend/internal/streaming/spectrogram.go`

Standard Short-Time Fourier Transform with Hann window. Baseline time-frequency representation used for operator visual inspection.

**Parameters (defaults):** `win_size=256`, `overlap=0.75`.

**Adaptive spatial aggregation:** the window size is chosen dynamically (`adaptiveStftParams`) so the number of time bins stays ≤ 500 regardless of signal length. The frontend applies **band-aware spatial averaging** before sending the signal:
- **Inter-area / Local bands** — all pinned PMU sites are averaged sample-by-sample. Coherent global modes are reinforced while site-local noise cancels (same principle as the FNET/GridEye wide-area sensing system).
- **Sub-sync / Full bands** — a single selected PMU site is used. IBR/SSCI oscillations are geographically localised and averaging would cancel the signature rather than enhance it.

**UTC x-axis:** when `startTs` (Unix epoch of the first sample) is provided, the x-axis labels are formatted as wall-clock `HH:MM:SS UTC` instead of elapsed seconds, matching the Live Waveform time axis.

---

### 11. Synchrosqueezing Transform (SST)

**File:** `backend/internal/streaming/sst.go`

Reassigned spectrogram that concentrates spectral energy onto instantaneous frequency ridges (Daubechies, Lu & Wu, 2011). Produces mode trajectories as sharp lines instead of the blurred bands of STFT.

**Algorithm:**

1. Compute standard STFT `W[t, k]` with Hann window `g(n)`.
2. Simultaneously compute STFT `DW[t, k]` with the derivative window `g'(n) = π/(N−1) · sin(2πn/(N−1))`.
3. Estimate instantaneous frequency at each bin:
   ```
   ω(t, k) = Im[DW[t,k] · conj(W[t,k])] · fs / (2π · |W[t,k]|²)
   ```
   Bins where `|W|²` is below a noise threshold are skipped.
4. Reassign: accumulate `|W[t,k]|²` into the output bin `k' = round(ω(t,k) / Δf)`.
5. Convert to dB. Return in the same `SpectrogramResult` format as STFT.

**Frontend:** toggle between STFT and SST via a two-button control in the Spectrogram panel. No change in rendering logic — same heatmap format.

---

### 12. Variational Mode Decomposition (VMD)

**File:** `backend/internal/edmd/vmd.go`

Adaptive, non-recursive decomposition of a signal into `K` band-limited Intrinsic Mode Functions (IMFs) whose centre frequencies are discovered automatically (Dragomiretskiy & Zosso, IEEE TSP 2014). Unlike EMD, VMD solves a convex variational problem and avoids mode mixing.

**Algorithm (ADMM in the frequency domain):**

1. Forward DFT of input signal: `X[f]`.
2. Normalize frequency axis: `f_k = k/N ∈ [0, 0.5]`.
3. Initialize: `û_k[f] = 0`, `ω_k = k/(2K)` (evenly spaced), `λ[f] = 0`.
4. Iterate until convergence or `MaxIter=500`:
   - **Mode update:** for each mode k:
     ```
     û_k[f] = (X[f] − Σ_{j≠k} û_j[f] + λ[f]/2) / (1 + 2α(f − ω_k)²)
     ```
   - **Centre frequency update** (positive-frequency half only):
     ```
     ω_k = Σ_f |û_k[f]|² · f / Σ_f |û_k[f]|²
     ```
   - **Lagrange multiplier update** (`τ=0` by default — noise-robust mode):
     ```
     λ[f] += τ · (X[f] − Σ_k û_k[f])
     ```
   - **Convergence check:** `Σ_k ‖û_k^new − û_k^old‖² / ‖û_k^old‖² < tol`.
5. IFFT each `û_k` → real-valued IMF `u_k(t)`.
6. Sort IMFs by ascending centre frequency.

**Parameters:** `K=3` (modes), `α=2000` (bandwidth), `τ=0`, `max_iter=500`, `tol=1e-7`.

**Frontend:** dedicated VMD panel with K slider (2–6) and α input. After decomposition, each IMF can be fed into the full multi-method analysis via "▶ Analyze IMFs".

---

### 13. Phase Lead Source Location (PLSL)

**File:** `backend/internal/edmd/plsl.go`

Identifies the forced-oscillation source using only frequency time-series from distributed PMU sites — no active power or voltage angle required. Based on the Cross-Power Spectral Density phase method (NERC Forced Oscillation Monitoring & Mitigation, 2017; Liu et al., IEEE TPWRS 2011).

**Physical principle:** during a forced oscillation at frequency `f₀`, the generating site leads all consumers in phase. The CPSD phase `∠S_{ij}(f₀) = ∠(X_i · conj(X_j))` is positive when site `i` leads site `j`.

**Algorithm:**

1. Remove DC from each site: `Δf_i(t) = f_i(t) − median(f_i)`.
2. Apply 4th-order Butterworth bandpass `[f₀ ± halfBand]` via `FiltFiltBP`.
3. Apply Hann window and FFT each site's signal.
4. For every ordered pair `(i, j)`: compute `φ_{ij} = ∠(X_i[k₀] · conj(X_j[k₀]))` at bin `k₀ ≈ f₀`.
5. Phase-lead score per site: `score_i = Σ_{j≠i} φ_{ij}`.
6. Normalize scores to `[−1, 1]`. Threshold `|score| < 0.15` → `"neutral"`.

**Frontend:** Source Location panel with frequency selector (uses Welch peaks or manual input), half-band control, and a result table with scores. Map overlays colored `CircleMarker` rings — red (source), blue (sink), grey (neutral) — scaled by `|score|`.

---

### 14. Online DMD

**Files:** `backend/internal/streaming/online_dmd.go`, `backend/internal/streaming/broker_client.go`

Rank-1 streaming update of the Koopman operator, enabling mode detection in seconds rather than the 30–60 s required to fill an analysis window.

**State representation:**

For `S` active sites with delay embedding depth `d=4`, the state vector at time `t` is:
```
x(t) = [Δf₁(t), Δf₁(t−1), ..., Δf₁(t−3),
        Δf₂(t), ..., Δf_S(t−3)]    ∈ ℝ^{S·d}
```
where `Δf_i(t) = f_i(t) − f_nominal` (nominal estimated from observed values).

**Rank-1 update (per frame):**
```
A ← A + (x(t) − A·x(t−1)) · x(t−1)ᵀ / (γ + ‖x(t−1)‖²)
```
with forgetting factor `γ = 0.98`.

**Mode extraction (every 30 updates):**

1. Eigendecompose current `A` via `gonum/mat.Eigen`.
2. Map discrete eigenvalues to physical modes: `μ = log(λ) · fs`, `freq = |Im(μ)| / (2π)`, `ζ = −Re(μ) / |μ|`.
3. Filter to `0.05–2.0 Hz`, `|ζ| < 0.5`. Deduplicate conjugate pairs.
4. If modes differ from previous emission by > 5% in frequency or > 2% in damping, broadcast `online_mode_update` via WebSocket.

**Reset policy:** the estimator is reset whenever the set of sites with full delay buffers changes (new site joins or leaves).

**Frontend:** `OnlineModeBar` — a thin strip below the top bar showing live mode chips:
- Cyan: `ζ > 5%` (healthy damping)
- Amber: `0% < ζ ≤ 5%` (low damping)
- Red: `ζ < 0%` (growing oscillation)

---

## Multi-Method Consensus

**File:** `frontend/src/utils/consensus.ts`

After all methods complete, tracks are clustered by frequency proximity (10% tolerance). A cluster where ≥ 2 methods agree on a mode produces a consensus band (semi-transparent overlay in the frequency chart) and a `ConsensusBanner` entry with:
- Combined alert level (worst of participating methods)
- PLSL source badge when the oscillation source has been identified
- BOP-DMD "UNCERTAIN" badge when the damping CI crosses the 5% threshold

---

## Mode Tracking

**File:** `backend/internal/edmd/tracker.go`

Method-agnostic sliding-window track linker. Associates each window's modes to existing tracks using frequency proximity (`track_tol=0.10` = 10%). Tracks are promoted to "persistent" only after surviving `min_windows` consecutive windows (default 3), suppressing transient noise spikes.

**Per-track derived quantities:**
- `freq_band`: `"inter-area"` (< 1 Hz), `"local"` (1–3 Hz), `"sub-sync"` (< 0.1 Hz).
- `trend`: linear slope of damping over the last 10 windows → `"degrading"` / `"improving"` / `"stable"`.
- `min_zeta`: minimum observed damping — primary alert trigger.
- `Alert()`: `"UNSTABLE"` if > 30% of windows show `ζ < 0` AND `min_zeta < −0.01`; `"LOW_DAMP"` if `min_zeta < 0.05`.

---

## Modal Event State Machine

**File:** `backend/internal/api/mode_state_machine.go`

Prevents duplicate event creation and models the full lifecycle of a detected oscillatory mode across successive live analysis calls. Each mode is indexed by a **frequency bin** (`modeKey = round(Hz / 0.05)`) so small drift between windows does not create spurious new entries.

### Lifecycle phases

```
CANDIDATE ──(confirmN calls)──▶ ACTIVE ──(clearN absent)──▶ CLEARED
                                  ▲                              │
                                  └─────(mode returns)────────────
                                  (phaseClearing — grace period)
```

| Phase | Description |
|---|---|
| `CANDIDATE` | Mode seen in the current call but not yet confirmed. No DB write. |
| `ACTIVE` | Confirmed in ≥ `smConfirmN = 2` consecutive calls. DB event created (`actionCreateEvent`). |
| `CLEARING` | Absent in 1–2 calls; re-confirmation returns it to ACTIVE without creating a new event. |
| `CLEARED` | Absent for `smClearN = 3` consecutive calls. DB event closed (`actionClearEvent`). |

### Decisions emitted per call

| Action | When | DB operation |
|---|---|---|
| `actionCreateEvent` | CANDIDATE → ACTIVE | `INSERT INTO events` with `source="live"` |
| `actionUpdateEvent` | ACTIVE, significant change (Δf > 5 % or Δζ > 2 pp) | `UpdateEventEndTime`, `EscalateEventSeverity` if damping < 0 |
| `actionHeartbeat` | ACTIVE, no significant change, > 10 min since last save | `UpdateEventEndTime`, snapshot saved |
| `actionClearEvent` | CLEARED | `CloseEvent` with label including total duration |

**Alert deduplication:** `LOW_DAMP` is raised only when `zeta_ci_hi < 0.05` (BOP-DMD upper CI bound still below threshold), so estimation noise in a single window does not trigger a false alarm.

---

## Historical Event Detection Pipeline

An oscillatory mode must pass **five sequential layers** before it is written to the `events` table. Each layer is independently configurable and rejects false alarms at different time-scales.

```
Live PMU frames (STTP / Broker WebSocket)
        │
        ▼
┌───────────────────────────────────────────┐
│  Layer 1 · Online DMD                     │  backend/internal/streaming/sttp_client.go
│  Rolling 30-sample DMD at each tick       │
│  → spectral_event fired when RMS of       │
│    unstable eigenvalue shift > threshold  │
└──────────────────┬────────────────────────┘
                   │  triggers auto-analysis (or operator triggers manually)
                   ▼
┌───────────────────────────────────────────┐
│  Layer 2 · Multi-method analysis          │  backend/internal/api/analyze.go
│  Ambient: EDMD, SSI, BOP-DMD, ERA, ESPRIT │
│  Historical: + Matrix Pencil, Prony       │
│  Each method returns (freq_hz, zeta,      │
│  amplitude) per window                    │
└──────────────────┬────────────────────────┘
                   │
                   ▼
┌───────────────────────────────────────────┐
│  Layer 3 · Mode Tracking + Alert gates    │  backend/internal/edmd/tracker.go
│  track_tol = 10% freq proximity           │
│  min_windows = 3  (persistence filter)    │
│                                           │
│  Alert() thresholds per track:            │
│  • UNSTABLE : >30% windows ζ < 0          │
│               AND min_zeta < −0.01 (−1%)  │
│  • LOW_DAMP : mean_zeta < 0.05  (5%)      │
│  Tracks below threshold are discarded     │
└──────────────────┬────────────────────────┘
                   │
                   ▼
┌───────────────────────────────────────────┐
│  Layer 4 · Confirmation gates             │  frontend/src/utils/consensus.ts
│                                           │  backend/internal/api/handlers.go
│  Gate A — Welch spectral anchor           │
│    Mode must have a Welch PSD peak within │
│    ±0.1 Hz (non-parametric ground truth)  │
│                                           │
│  Gate B — Multi-method consensus          │
│    ≥ 2 independent methods must agree     │
│    on the mode within 10% tolerance       │
│                                           │
│  Gate C — BOP-DMD CI check               │
│    zeta_ci_hi < 0.05 required for         │
│    LOW_DAMP (upper CI still below 5%)     │
│    eliminates single-window noise spikes  │
└──────────────────┬────────────────────────┘
                   │  confirmed mode passed to SM
                   ▼
┌───────────────────────────────────────────┐
│  Layer 5 · Modal Event State Machine      │  backend/internal/api/mode_state_machine.go
│  Debounce / lifecycle management          │
│                                           │
│  Key bin = round(freq_hz / 0.05)          │
│  smConfirmN = 2  consecutive calls → ACTIVE│
│  smClearN   = 3  absent calls   → CLEARED │
│  smHeartbeat = 10 min between DB saves    │
│  smSigFreq  = 5%  Δf  → significant change│
│  smSigZeta  = 2pp Δζ  → significant change│
│                                           │
│  DB writes:                               │
│  • CANDIDATE→ACTIVE : INSERT events       │
│  • ACTIVE sig change: UPDATE end_time,    │
│                        ESCALATE severity  │
│  • ACTIVE heartbeat : UPDATE end_time     │
│  • CLEARED          : CLOSE event         │
└───────────────────────────────────────────┘
```

### Parameter reference

| Parameter | Value | Layer | Purpose |
|---|---|---|---|
| `track_tol` | 10% | 3 | Frequency proximity for window-to-window track linking |
| `min_windows` | 3 | 3 | Consecutive windows required before a track is promoted |
| UNSTABLE threshold | ζ < −1% in >30% of windows | 3 | Alert for actively growing oscillation |
| LOW_DAMP threshold | mean ζ < 5% | 3 | Alert for under-damped mode |
| Welch anchor tolerance | ±0.1 Hz | 4A | Non-parametric spectral confirmation window |
| Consensus threshold | ≥ 2 methods | 4B | Minimum agreement for mode confirmation |
| BOP-DMD CI gate | `zeta_ci_hi < 0.05` | 4C | Deduplication guard against estimation noise |
| `smConfirmN` | 2 | 5 | Consecutive confirmed calls before DB event is created |
| `smClearN` | 3 | 5 | Consecutive absent calls before event is closed |
| `smHeartbeat` | 10 min | 5 | Maximum gap between `end_time` updates for long-running events |
| `smSigFreq` | 5% | 5 | Frequency shift that triggers a significant-change update |
| `smSigZeta` | 2 pp | 5 | Damping shift that triggers a significant-change update |
| Freq bin resolution | 0.05 Hz | 5 | Bin width for mode identity (tolerates small drift between calls) |

### Trigger sources

Events can be created from three sources, all flowing through Layers 3–5:

| Source | Mechanism |
|---|---|
| **Online DMD auto-trigger** | `spectral_event` fired by `sttp_client.go` when online modes shift; frontend calls `POST /api/analyze` automatically |
| **Operator manual analysis** | Operator clicks Analyze in the UI on a selected time window |
| **Historical STTP load** | `POST /api/sttp/historical` loads a past window; analysis runs immediately with full 7-method suite |

---

## API Reference

Base URL: `http://localhost:8080`

| Method | Path | Description |
|---|---|---|
| `GET` | `/health` | Service liveness probe |
| `GET` | `/api/events` | List historical PMU events |
| `GET` | `/api/events/:id/tracks` | Saved analysis snapshot for one event (tracks, Welch peaks, mode shapes) |
| `POST` | `/api/analyze` | Run modal analysis; body: `{signal, fs, method, config}` |
| `GET` | `/api/stations` | Legacy station list |
| `GET` | `/api/sites` | Live sites from Rust broker |
| `POST` | `/api/spectrogram` | STFT or SST spectrogram; body: `{signal, fs, win_size, overlap, method}` |
| `POST` | `/api/vmd` | VMD decomposition; body: `{signal, fs, config}` |
| `POST` | `/api/plsl` | Source location; body: `{sites, fs, osc_freq_hz, half_band_hz}` |
| `PUT` | `/api/sttp/sites` | Set STTP phasor stream filter |
| `POST` | `/api/sttp/historical` | Load STTP historical window |
| `GET` | `/ws/realtime` | WebSocket — live PMU frames + Online DMD updates |

### `POST /api/analyze` — method values

| Value | Algorithm |
|---|---|
| `"edmd"` | EDMD / Koopman |
| `"mp"` | Matrix Pencil |
| `"ssi"` | SSI-COV |
| `"prony"` | Prony |
| `"bopdmd"` | BOP-DMD (bootstrap CIs) |
| `"era"` | ERA+NExT |
| `"esprit"` | ESPRIT |
| `"all"` | All applicable methods in parallel (ambient: EDMD, SSI, BOP-DMD, ERA, ESPRIT; historical adds MP, Prony) |

### WebSocket message types

| Type | Direction | Description |
|---|---|---|
| `freq_update` | server → client | Live frequency frame per site |
| `online_mode_update` | server → client | Online DMD mode snapshot |
| `alert` | server → client | LOW_DAMP or UNSTABLE alert |
| `playback_frame` | server → client | Event playback frame with progress |
| `playback_done` | server → client | Playback completed |

---

## Frontend Components

| Component | Purpose |
|---|---|
| `TopBar` | System status, site count, alerts badge, nominal Hz toggle |
| `OnlineModeBar` | Live Online DMD mode chips (sub-minute latency) |
| `DraggableWindow` | Floating window shell: drag, proportional resize, snap-to-edge, maximize/minimize, focus stack management |
| `Map` | Grid Status Map — Leaflet map with station markers; MSC-weighted coherence edges (cyan/orange/purple polylines per phase relationship); phase-group site color overlays (cyan = Group A, orange = Group B) when a mode is selected; SVG phasor inset (arrowhead vectors + PMU name tooltip on hover) anchored to bottom-left corner; PLSL source/sink overlays; coherence legend |
| `SiteGrid` | Live site cards with frequency deviation sparkline |
| `StreamingWaveform` | 5-minute sliding ECharts line chart (2 fps, tick-based); summary Δf bar replaces chart legend |
| `Spectrogram` | STFT / SST heatmap with method toggle; band-adaptive PMU averaging; UTC x-axis |
| `SignalChart` | Historical event raw frequency + voltage waveform |
| `ModeChart` | Three-panel ECharts: frequency tracks, damping tracks, KMSCI; BOP-DMD CI bands |
| `ConsensusBanner` | Multi-method agreement summary with alert + PLSL badge |
| `MethodSelector` | Chip toggles for EDMD, MP, SSI, Prony, BOP-DMD, ERA+NExT, ESPRIT |
| `ModeShapeChart` | Site table with 5 columns: SITE · AMPLITUDE (bar) · PHASE (degrees, color-coded) · STATUS (↑ in-phase / ↓ anti) · GROUP (A cyan / B orange); clicking a frequency tab syncs the phasor inset and coherence overlays on the Grid Status Map |
| `WelchPSD` | PSD curve with peak markers |
| `ZetaTrend` | Damping-over-time trend; **Per Run** view (damping per analysis window) and **Continuous CI** view (BOP-DMD 95 % confidence band plotted on a wall-clock time axis using `ciHistory.ts` ring buffer) |
| `InstabilityGauge` | Gauge chart showing real-time composite instability score |
| `VMDPanel` | VMD decomposition controls + IMF waveform chart |
| `SourceLocationPanel` | PLSL frequency selector, result table |
| `SttpHistorical` | STTP historian query form with waveform + spectrogram sub-tabs; band-adaptive PMU averaging |
| `EventList` | Historical event browser — sorted list with severity badges |
| `EventSummaryCard` | Inline event detail: severity, time range, track count summary |
| `AlertBanner` | Sliding alert notifications |

### State management

Zustand store (`useAppStore`) holds all shared state: live frames per site, analysis tracks, Welch peaks, mode shapes, PLSL scores, Online DMD modes, and UI preferences. Components subscribe to individual slices to avoid unnecessary re-renders.

`selectedModeFreq: number | null` is the coordination signal between `ModeShapeChart` and the Grid Status Map. When the operator selects a frequency tab in the Shape panel, `ModeShapeChart` writes the frequency to the store; `Map` reads it to activate the matching coherence edge layer and phasor inset overlay. The value is cleared when `ModeShapeChart` unmounts.

`StreamingWaveform` uses a `setInterval` tick at 2 fps and reads live data through refs, keeping ECharts updates decoupled from the 30+ Hz Zustand write rate.

`ciHistory.ts` — a module-level ring buffer (outside Zustand) for BOP-DMD confidence-interval snapshots. Keyed by 0.10 Hz frequency buckets; retains up to 10 minutes of history. `ZetaTrend` reads it inside a `useMemo([tracks])` callback, so it re-evaluates exactly when a new analysis completes without causing extra re-renders.

---

## Operator Workflow: Verifying a Real Oscillatory Mode

The dashboard is designed around a **layered confirmation** principle: no single indicator is sufficient to declare a mode real. The following checklist guides an operator from the first machine-generated alert through to a confident dispatch decision.

---

### Step 1 — First alert: Online DMD bar

**What to look at:** the thin strip immediately below the top navigation bar.

Mode chips appear within **seconds** of a sustained oscillation (no full 30-second window required). Color coding:

| Color | Damping ratio | Interpretation |
|---|---|---|
| Cyan | ζ > 5 % | Healthy — monitor only |
| Amber | 0 % < ζ ≤ 5 % | Low damping — start verification |
| Red | ζ < 0 % | Growing oscillation — act immediately |

**Decision gate:** an amber or red chip is the trigger to open **Modal Analysis** and run a full analysis. A single chip is not yet confirmation — it could be a transient noise spike or a brief harmonic from a switching event.

---

### Step 2 — Non-parametric confirmation: Welch PSD

**What to look at:** the **Welch PSD** panel inside Modal Analysis.

After clicking **Run All**, the Welch curve appears as the first result. Look for:

- A **distinct spectral peak** at the same frequency indicated by the Online DMD chip.
- The peak should be ≥ 3 dB above the surrounding noise floor.
- A parametric track without a matching Welch peak gets a different visual badge in the Mode Table — do not treat an unconfirmed track as real.

**Confirmation:** a visible Welch peak at the mode frequency is the first hard evidence the oscillation is real energy in the signal, not an artefact of a parametric method.

---

### Step 3 — Multi-method consensus

**What to look at:** the **Consensus Banner** and the **Mode Chart**.

With `method=all`, up to seven algorithms run simultaneously (ambient: EDMD, SSI-COV, BOP-DMD, ERA+NExT, ESPRIT; historical events add Matrix Pencil and Prony). Check:

- **How many methods agree?** A mode confirmed by ≥ 3 methods has strong evidence. Two methods at the same frequency is borderline; one alone is not sufficient.
- **Frequency spread across methods:** methods should cluster within ±10 % of the same frequency. A wide spread suggests instability in the estimates (short data window, low SNR).
- **Damping agreement:** all methods should agree on the sign of ζ. If some show ζ > 0 and others ζ < 0, the confidence is low.

Use the **Method Selector chips** to show/hide individual methods and visually isolate the contested frequency band.

---

### Step 4 — Uncertainty quantification: BOP-DMD confidence interval

**What to look at:** the **Zeta Trend** panel, **Continuous CI** view.

BOP-DMD runs 50 bootstrap resamples per window and reports 95 % confidence bands on the damping ratio. Switch to **Continuous CI** view to see how the band has evolved over successive analysis runs.

Ask these questions:

1. Is the **CI upper bound** (`zeta_ci_hi`) below 5 %? If yes, damping is low even in the most optimistic bootstrap resample — this is a firm `LOW_DAMP` flag.
2. Is the CI **narrowing** over time? Narrowing means the estimator is converging; the mode is stable and real.
3. Is the CI **straddling zero**? If `zeta_ci_lo < 0 < zeta_ci_hi`, the sign of damping is not yet determined — wait for more data or reduce noise with VMD pre-filtering.

A `LOW_DAMP` or `UNSTABLE` alert is only raised when the CI clears the threshold, not just the point estimate, preventing false alarms from single noisy windows.

---

### Step 5 — Spatial coherence: Mode Shape table

**What to look at:** the **Shape** tab inside Modal Analysis → **Mode Shape** panel.

Select the frequency tab matching the mode of interest. The table shows every PMU site:

| Column | What to check |
|---|---|
| **AMPLITUDE** | High-amplitude sites are the most strongly participating — they are the ones most likely involved in the inter-area swing |
| **PHASE** | Near 0° = in-phase with the reference; near ±180° = anti-phase |
| **STATUS** | ↑ in-phase (Group A) vs ↓ anti (Group B) — sites that swing together vs. against each other |
| **GROUP** | A (cyan) / B (orange) — confirms which coherent clusters exist |

**Red flag:** if all sites show the same phase, the "mode" may be a common-mode noise or a measurement artifact at a single substation, not a real inter-area mode.

**Good sign:** a clear split — some sites in Group A, others in Group B — consistent with two coherent areas swinging against each other, which is the physical signature of an inter-area mode.

---

### Step 6 — Geographic visualization: Grid Status Map + Phasor Inset

**What to look at:** the **Grid Status Map** window.

When a frequency tab is selected in Step 5, the map activates automatically:

- **Marker colors** change from white/grey to **cyan (Group A)** or **orange (Group B)** based on phase group.
- **Coherence edges** appear between PMU pairs — line weight proportional to the magnitude-squared coherence (MSC) at the selected frequency:
  - Cyan edge: both sites in Group A (swinging together)
  - Orange edge: both sites in Group B
  - Purple edge: one site in each group (inter-area boundary edge — the most diagnostically significant)

- **Phasor inset** (bottom-left corner) displays each site as a phasor vector. Hover over a phasor to see the PMU name and exact phase angle. Arrowhead direction encodes phase; vector length encodes normalized amplitude.

**Decision gate:** a real inter-area mode shows a clear geographic boundary — one cluster of sites in the north/east swinging against a cluster in the south/west, connected by high-weight purple coherence edges crossing the boundary. A spurious mode or noise artifact shows incoherent or randomly distributed phase assignments.

---

### Step 7 — Coherence quantification

**What to look at:** coherence edge **weights** on the Grid Status Map.

Only edges with MSC ≥ 0.70 are drawn. MSC is the squared magnitude of the cross-spectral density normalized to the auto-spectra — it is 1.0 for perfect linear coherence and 0.0 for independent signals.

- MSC ≥ 0.85 between two sites at the mode frequency: strong evidence they are participating in the same mode.
- MSC 0.70–0.85: moderate coherence — possibly real, possibly a shared harmonic source; cross-check with phase.
- No edge drawn (MSC < 0.70): the pair is not coherently oscillating at this frequency.

An inter-area mode should produce a connected subgraph of high-coherence edges spanning the geographic boundary identified in Step 6.

---

### Step 8 — Nature of excitation: Forcing Index

**What to look at:** the **forcing badge** at the top of the Mode Shape panel.

| Badge | Forcing index | Meaning |
|---|---|---|
| ⚡ FORCED | ≈ 1.0 | Amplitude sustained — an external periodic source is driving the mode |
| ↓ NATURAL | ≈ 0.0 | Amplitude decaying — free oscillation following a disturbance |
| ? UNKNOWN | Intermediate | Insufficient amplitude contrast to classify |

This distinction changes the response:
- **Natural (ringdown):** the disturbance has passed; monitor damping. No active source to locate.
- **Forced:** the source is still active. Proceed to Step 9.

---

### Step 9 — Source identification (forced oscillations only): PLSL

**What to look at:** the **Source Location** panel.

If the forcing badge in Step 8 shows **FORCED**, use PLSL to narrow down the generating site:

1. Set the oscillation frequency to the confirmed mode frequency (auto-populated from Welch peaks).
2. Click **Locate Source**. The panel shows a ranked table of PMU sites by phase-lead score.
3. On the Grid Status Map, site markers update with colored halos: **red = source (leads all others)**, **blue = sink (lags all others)**, grey = neutral.

The source site is the substation or plant most likely containing the forced-oscillation source (a malfunctioning governor, AVR, or HVDC converter). This is the location to dispatch for investigation.

**Important caveats:** PLSL identifies the site with the largest phase lead in the frequency-domain sense, which correlates with the physical source under most inter-area topologies, but can be misleading in meshed networks with similar electrical distances. Treat as a priority for investigation, not a definitive proof.

---

### Step 10 — Trend monitoring: Zeta Trend

**What to look at:** the **Zeta Trend** panel, **Per Run** view.

After confirming the mode is real (Steps 1–7), continue monitoring damping across successive analysis runs:

- **Stable or improving trend:** damping is holding above 5 %; continue monitoring at normal intervals.
- **Degrading trend:** damping is falling toward 0 %; escalate to system operator, consider re-dispatch or load shedding to increase modal damping.
- **ζ crosses zero:** the system is no longer self-damping. This is an emergency condition requiring immediate operator intervention.

The **Continuous CI** view shows whether the degrading trend is statistically significant (CI lower bound falling) or within estimation noise (wide CI with stable center).

---

### Summary checklist

```
[ ] 1. Online DMD chip — amber or red at target frequency
[ ] 2. Welch PSD peak — visible spectral peak ≥ 3 dB above noise
[ ] 3. Multi-method consensus — ≥ 3 methods agree on frequency and sign of ζ
[ ] 4. BOP-DMD CI — upper CI bound below 5 % (LOW_DAMP confirmed)
[ ] 5. Mode Shape table — clear Group A / Group B split across sites
[ ] 6. Grid Status Map — geographic cluster boundary; phasor inset shows bimodal distribution
[ ] 7. Coherence edges — MSC ≥ 0.70 spanning boundary between groups
[ ] 8. Forcing badge — FORCED or NATURAL determines next action
[ ] 9. PLSL (if FORCED) — identify and dispatch to source substation
[ ] 10. Zeta Trend — monitor for degrading trend; escalate if ζ → 0
```

All 10 checks green = mode confirmed, nature understood, source identified. Proceed with operational response.

---

## Data Flow

```
PMU hardware / sim
       │  TCP frames
       ▼
  Rust Broker  ──── WebSocket (/ws/stream) ────▶  BrokerClient (Go goroutine)
                                                         │
                                       ┌─────────────────┼─────────────────────┐
                                       ▼                 ▼                     ▼
                               hub.Broadcast       processODM()          RollingBuffer
                               (freq_update)   (Online DMD rank-1)       (per-site)
                                       │                 │
                                       │           every 30 frames:
                                       │           hub.Broadcast
                                       │           (online_mode_update)
                                       ▼
                              WSHub (buffered ch=64)
                                       │
                               ┌───────▼───────┐
                               │  Browser WS   │
                               │  useWebSocket │
                               └───────┬───────┘
                                       │
                         ┌─────────────┼──────────────────┐
                         ▼             ▼                   ▼
                  applyFreqUpdate  setOnlineModes    (other handlers)
                         │
                    liveFrames[]
                    realtimeFreqs[]
                         │
              ┌──────────┴──────────┐
              ▼                     ▼
       StreamingWaveform       SiteGrid
       (2 fps tick)          (live freq cards)
```

**Historical analysis path:**
```
User clicks "Run All"
       │
  POST /api/analyze  (up to 7 goroutines: EDMD, MP, SSI, Prony, BOP-DMD, ERA+NExT, ESPRIT)
       │
  TrackModes() per method  →  attachBOPCI()
       │
  Welch PSD  →  peak confirmation
  Mode shapes  →  per-peak spatial distribution
       │
  AnalyzeResponse  (tracks[], windows[], welch_psd, mode_shapes)
       │
  Zustand: setTracks / setWindows / setWelchPeaks / setModeShapes
       │
  ModeChart re-renders  →  ConsensusBanner re-renders
```

---

## Development Setup

### Prerequisites

- Docker & Docker Compose
- Go 1.21+ (for local backend development)
- Node.js 20+ (for local frontend development)
- Rust toolchain (only if modifying the broker)

### Quick start (all services via Docker)

```bash
docker compose -f docker-compose.dev.yml up --build
```

Services start in order: `db` → `broker` → `sim` → `api` → `frontend`.

| URL | Service |
|---|---|
| `http://localhost:3000` | Frontend |
| `http://localhost:8080` | Go API |
| `http://localhost:7071` | Rust broker HTTP |

### Environment variables (API)

| Variable | Default | Description |
|---|---|---|
| `DB_URL` | `postgres://pmu:pmu_secret@localhost:5432/pmudb` | TimescaleDB connection string |
| `PORT` | `8080` | API listen port |
| `BROKER_WS_URL` | _(unset)_ | Rust broker WebSocket URL; enables Online DMD when set |
| `STTP_ADDR` | _(unset)_ | STTP historian address; enables phasor stream ingestion |

### Running tests

```bash
cd backend && go test ./...
```

---

## References

- Van Overschee & De Moor — *Subspace Identification for Linear Systems* (1996)
- Juang & Pappa — *An eigensystem realization algorithm for modal parameter identification and model reduction*, J. Guidance 8(5) (1985)
- James, Carne & Lauffer — *The Natural Excitation Technique (NExT) for modal parameter extraction from operating structures*, SAND-92-1666, Sandia National Laboratories (1992)
- Roy & Kailath — *ESPRIT — Estimation of Signal Parameters via Rotational Invariance Techniques*, IEEE TASSP 37(7) (1989)
- Dragomiretskiy & Zosso — *Variational Mode Decomposition*, IEEE TSP (2014)
- Daubechies, Lu & Wu — *Synchrosqueezed wavelet transforms*, Applied and Computational Harmonic Analysis (2011)
- Liu et al. — *A distribution-level PMU and its applications in distribution systems*, IEEE TPWRS (2011)
- NERC — *Forced Oscillation Monitoring & Mitigation* (2017)
- Schmid — *Dynamic mode decomposition of numerical and experimental data*, JFM (2010)
- Proctor, Brunton & Kutz — *Dynamic mode decomposition with control*, SIAM Journal (2016)
