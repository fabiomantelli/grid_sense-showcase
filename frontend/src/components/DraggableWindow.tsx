import { useRef, useState, useEffect, useCallback } from 'react'

export interface WinState {
  x: number
  y: number
  w: number
  h: number
  minimized: boolean
  maximized: boolean
}

// ── Snap engine (module-level, no React) ─────────────────────────────────────

const SNAP_PX = 14  // attraction radius in pixels

/** Collect all snap-eligible edge positions from sibling windows + canvas bounds. */
function gatherEdges(
  self: HTMLElement,
  parent: HTMLElement,
): { xs: number[]; ys: number[] } {
  const pw = parent.clientWidth
  const ph = parent.clientHeight
  const pr = parent.getBoundingClientRect()
  // Canvas perimeter
  const xs: number[] = [0, pw]
  const ys: number[] = [0, ph]
  // Every edge of every sibling window
  parent.querySelectorAll<HTMLElement>('[data-win-id]').forEach((sib) => {
    if (sib === self) return
    const r = sib.getBoundingClientRect()
    xs.push(r.left - pr.left, r.right - pr.left)
    ys.push(r.top - pr.top,  r.bottom - pr.top)
  })
  return { xs, ys }
}

interface PosSnap { x: number; y: number; guideX?: number; guideY?: number }

/** Snap a move operation: finds the closest edge within SNAP_PX on each axis. */
function snapMove(
  self: HTMLElement, parent: HTMLElement,
  nx: number, ny: number, w: number, h: number,
): PosSnap {
  const { xs, ys } = gatherEdges(self, parent)

  // X-axis — compare left edge and right edge of the dragged window
  let bestDx = SNAP_PX, snapNx = nx, guideX: number | undefined
  for (const ex of xs) {
    const dL = Math.abs(nx - ex)
    if (dL < bestDx) { bestDx = dL; snapNx = ex; guideX = ex }
    const dR = Math.abs(nx + w - ex)
    if (dR < bestDx) { bestDx = dR; snapNx = ex - w; guideX = ex }
  }

  // Y-axis — compare top edge and bottom edge of the dragged window
  let bestDy = SNAP_PX, snapNy = ny, guideY: number | undefined
  for (const ey of ys) {
    const dT = Math.abs(ny - ey)
    if (dT < bestDy) { bestDy = dT; snapNy = ey; guideY = ey }
    const dB = Math.abs(ny + h - ey)
    if (dB < bestDy) { bestDy = dB; snapNy = ey - h; guideY = ey }
  }

  return { x: snapNx, y: snapNy, guideX, guideY }
}

interface SizeSnap { w: number; h: number; guideX?: number; guideY?: number }

/** Snap a resize operation: snaps the right and bottom edges of the window. */
function snapResize(
  self: HTMLElement, parent: HTMLElement,
  winX: number, winY: number,
  nw: number, nh: number,
  minW: number, minH: number,
): SizeSnap {
  const { xs, ys } = gatherEdges(self, parent)

  // Snap right edge (x + nw) to any xs target
  let bestDx = SNAP_PX, snapNw = nw, guideX: number | undefined
  for (const ex of xs) {
    const targetW = ex - winX
    if (targetW < minW) continue
    const d = Math.abs(winX + nw - ex)
    if (d < bestDx) { bestDx = d; snapNw = targetW; guideX = ex }
  }

  // Snap bottom edge (y + nh) to any ys target
  let bestDy = SNAP_PX, snapNh = nh, guideY: number | undefined
  for (const ey of ys) {
    const targetH = ey - winY
    if (targetH < minH) continue
    const d = Math.abs(winY + nh - ey)
    if (d < bestDy) { bestDy = d; snapNh = targetH; guideY = ey }
  }

  return { w: snapNw, h: snapNh, guideX, guideY }
}

// ── Snap guide lines (imperative DOM, created/destroyed during drag) ──────────

interface Guides { vLine: HTMLDivElement; hLine: HTMLDivElement }

function createGuides(parent: HTMLElement): Guides {
  const base =
    'position:absolute;pointer-events:none;z-index:99998;opacity:0;transition:opacity 0.08s ease;'
  const vLine = document.createElement('div')
  vLine.style.cssText =
    base +
    'top:0;bottom:0;width:1px;background:rgba(0,212,255,0.55);' +
    'box-shadow:0 0 8px rgba(0,212,255,0.35);'
  const hLine = document.createElement('div')
  hLine.style.cssText =
    base +
    'left:0;right:0;height:1px;background:rgba(0,212,255,0.55);' +
    'box-shadow:0 0 8px rgba(0,212,255,0.35);'
  parent.appendChild(vLine)
  parent.appendChild(hLine)
  return { vLine, hLine }
}

function applyGuides(guides: Guides, guideX?: number, guideY?: number) {
  if (guideX !== undefined) {
    guides.vLine.style.left = `${guideX}px`
    guides.vLine.style.opacity = '1'
  } else {
    guides.vLine.style.opacity = '0'
  }
  if (guideY !== undefined) {
    guides.hLine.style.top = `${guideY}px`
    guides.hLine.style.opacity = '1'
  } else {
    guides.hLine.style.opacity = '0'
  }
}

function destroyGuides(guides: Guides) {
  guides.vLine.remove()
  guides.hLine.remove()
}

// ── Component ─────────────────────────────────────────────────────────────────

interface Props {
  id: string
  title: string
  defaultState: WinState
  zIndex: number
  isFocused: boolean
  onFocus: () => void
  children: React.ReactNode
  minW?: number
  minH?: number
}

export function DraggableWindow({
  id,
  title,
  defaultState,
  zIndex,
  isFocused,
  onFocus,
  children,
  minW = 220,
  minH = 150,
}: Props) {
  const [state, setState] = useState<WinState>(() => {
    try {
      const raw = localStorage.getItem(`gs_win_${id}`)
      if (raw) return JSON.parse(raw) as WinState
    } catch {}
    return defaultState
  })

  const rootRef = useRef<HTMLDivElement>(null)
  const stateRef = useRef(state)

  useEffect(() => {
    stateRef.current = state
    try { localStorage.setItem(`gs_win_${id}`, JSON.stringify(state)) } catch {}
  }, [state, id])

  // Dispatch resize so embedded Leaflet maps and ECharts redraw after maximize/restore
  useEffect(() => {
    const t = setTimeout(() => window.dispatchEvent(new Event('resize')), 50)
    return () => clearTimeout(t)
  }, [state.maximized])

  // ── Drag with snap ───────────────────────────────────────────────────────────
  const onHeaderMouseDown = useCallback(
    (e: React.MouseEvent<HTMLDivElement>) => {
      if (stateRef.current.maximized) return
      if ((e.target as HTMLElement).closest('button')) return
      e.preventDefault()
      onFocus()

      const el = rootRef.current
      const parent = el?.parentElement
      if (!el || !parent) return

      const startMouseX = e.clientX
      const startMouseY = e.clientY
      const startX = stateRef.current.x
      const startY = stateRef.current.y

      document.body.style.userSelect = 'none'
      document.body.style.cursor = 'grabbing'
      const guides = createGuides(parent)

      const onMove = (me: MouseEvent) => {
        const pw = parent.clientWidth
        const ph = parent.clientHeight
        const { w, h } = stateRef.current

        // Raw position (clamped to keep title bar reachable)
        const rawX = Math.max(-(w - 80), Math.min(startX + (me.clientX - startMouseX), pw - 80))
        const rawY = Math.max(0, Math.min(startY + (me.clientY - startMouseY), ph - 34))

        // Apply snap
        const { x: nx, y: ny, guideX, guideY } = snapMove(el, parent, rawX, rawY, w, h)

        el.style.left = `${nx}px`
        el.style.top  = `${ny}px`

        // Border glow: cyan when snapping, focused-cyan otherwise
        el.style.borderColor = (guideX !== undefined || guideY !== undefined)
          ? 'rgba(0,212,255,0.65)'
          : 'rgba(0,212,255,0.28)'

        applyGuides(guides, guideX, guideY)
        stateRef.current = { ...stateRef.current, x: nx, y: ny }
      }

      const onUp = () => {
        document.body.style.userSelect = ''
        document.body.style.cursor = ''
        el.style.borderColor = ''   // hand back to React
        destroyGuides(guides)
        setState((s) => ({ ...s, x: stateRef.current.x, y: stateRef.current.y }))
        document.removeEventListener('mousemove', onMove)
        document.removeEventListener('mouseup', onUp)
      }

      document.addEventListener('mousemove', onMove)
      document.addEventListener('mouseup', onUp)
    },
    [onFocus],
  )

  // ── Resize with snap ─────────────────────────────────────────────────────────
  const onResizeMouseDown = useCallback(
    (e: React.MouseEvent<HTMLDivElement>) => {
      e.preventDefault()
      e.stopPropagation()

      const el = rootRef.current
      const parent = el?.parentElement
      if (!el || !parent) return

      const startMouseX = e.clientX
      const startMouseY = e.clientY
      const startW = stateRef.current.w
      const startH = stateRef.current.h

      document.body.style.userSelect = 'none'
      document.body.style.cursor = 'se-resize'
      const guides = createGuides(parent)

      const onMove = (me: MouseEvent) => {
        const { x: winX, y: winY } = stateRef.current
        const rawW = Math.max(minW, startW + (me.clientX - startMouseX))
        const rawH = Math.max(minH, startH + (me.clientY - startMouseY))

        const { w: nw, h: nh, guideX, guideY } = snapResize(
          el, parent, winX, winY, rawW, rawH, minW, minH,
        )

        el.style.width  = `${nw}px`
        el.style.height = `${nh}px`

        el.style.borderColor = (guideX !== undefined || guideY !== undefined)
          ? 'rgba(0,212,255,0.65)'
          : 'rgba(0,212,255,0.28)'

        applyGuides(guides, guideX, guideY)
        stateRef.current = { ...stateRef.current, w: nw, h: nh }
      }

      const onUp = () => {
        document.body.style.userSelect = ''
        document.body.style.cursor = ''
        el.style.borderColor = ''
        destroyGuides(guides)
        setState((s) => ({ ...s, w: stateRef.current.w, h: stateRef.current.h }))
        window.dispatchEvent(new Event('resize'))
        document.removeEventListener('mousemove', onMove)
        document.removeEventListener('mouseup', onUp)
      }

      document.addEventListener('mousemove', onMove)
      document.addEventListener('mouseup', onUp)
    },
    [minW, minH],
  )

  const { x, y, w, h, minimized, maximized } = state

  const outerStyle: React.CSSProperties = maximized
    ? { position: 'absolute', inset: 0 }
    : { position: 'absolute', left: x, top: y, width: w, height: minimized ? 'auto' : h }

  return (
    <div
      ref={rootRef}
      data-win-id={id}
      onMouseDown={onFocus}
      style={{
        ...outerStyle,
        zIndex,
        background: '#0f1420',
        border: `1px solid ${isFocused ? 'rgba(0,212,255,0.28)' : '#1e2d45'}`,
        borderRadius: 6,
        display: 'flex',
        flexDirection: 'column',
        overflow: 'hidden',
        boxShadow: isFocused
          ? '0 16px 48px rgba(0,0,0,0.72), 0 0 0 1px rgba(0,212,255,0.07)'
          : '0 4px 20px rgba(0,0,0,0.5)',
        transition: 'box-shadow 0.18s ease, border-color 0.18s ease',
      }}
    >
      {/* ── Title bar / drag handle ─────────────────────────────────────────── */}
      <div
        className={maximized ? undefined : 'win-grab'}
        onMouseDown={onHeaderMouseDown}
        onDoubleClick={() => {
          onFocus()
          setState((s) => ({ ...s, maximized: !s.maximized, minimized: false }))
        }}
        style={{
          display: 'flex',
          alignItems: 'center',
          gap: 6,
          padding: '4px 8px',
          background: isFocused
            ? 'linear-gradient(to right, #0e1c32, #111f3a)'
            : 'linear-gradient(to right, #0d1526, #0f1a2d)',
          borderBottom: '1px solid #1a2236',
          userSelect: 'none',
          flexShrink: 0,
          transition: 'background 0.18s ease',
        }}
      >
        {/* Six-dot grip icon */}
        <svg width="10" height="12" viewBox="0 0 10 12" style={{ flexShrink: 0, opacity: 0.35 }} aria-hidden>
          <circle cx="2.5" cy="2"  r="1.2" fill="#94a3b8" />
          <circle cx="7.5" cy="2"  r="1.2" fill="#94a3b8" />
          <circle cx="2.5" cy="6"  r="1.2" fill="#94a3b8" />
          <circle cx="7.5" cy="6"  r="1.2" fill="#94a3b8" />
          <circle cx="2.5" cy="10" r="1.2" fill="#94a3b8" />
          <circle cx="7.5" cy="10" r="1.2" fill="#94a3b8" />
        </svg>

        <span style={{
          fontSize: 10,
          letterSpacing: '0.09em',
          textTransform: 'uppercase',
          color: isFocused ? '#94a3b8' : '#64748b',
          flex: 1,
          transition: 'color 0.18s ease',
        }}>
          {title}
        </span>

        <WinBtn
          onClick={() => {
            onFocus()
            setState((s) => ({ ...s, minimized: !s.minimized, maximized: false }))
          }}
          title={minimized ? 'Restore' : 'Minimize'}
        >
          <svg width="8" height="2" viewBox="0 0 8 2">
            <line x1="0" y1="1" x2="8" y2="1" stroke="currentColor" strokeWidth="1.5" />
          </svg>
        </WinBtn>

        <WinBtn
          onClick={() => {
            onFocus()
            setState((s) => ({ ...s, maximized: !s.maximized, minimized: false }))
          }}
          title={maximized ? 'Restore' : 'Maximize'}
        >
          {maximized ? (
            <svg width="8" height="8" viewBox="0 0 8 8">
              <rect x="0.5" y="2.5" width="5" height="5" fill="none" stroke="currentColor" strokeWidth="1.2" rx="0.5" />
              <polyline points="2.5,2.5 2.5,0.5 7.5,0.5 7.5,5.5 5.5,5.5" fill="none" stroke="currentColor" strokeWidth="1.2" />
            </svg>
          ) : (
            <svg width="8" height="8" viewBox="0 0 8 8">
              <rect x="0.5" y="0.5" width="7" height="7" fill="none" stroke="currentColor" strokeWidth="1.2" rx="0.5" />
            </svg>
          )}
        </WinBtn>
      </div>

      {/* ── Content ────────────────────────────────────────────────────────────── */}
      {!minimized && (
        <div style={{ flex: 1, overflow: 'hidden', display: 'flex', flexDirection: 'column' }}>
          {children}
        </div>
      )}

      {/* ── Resize handle ──────────────────────────────────────────────────────── */}
      {!maximized && !minimized && (
        <div
          onMouseDown={onResizeMouseDown}
          className="win-resize"
          style={{
            position: 'absolute',
            bottom: 0,
            right: 0,
            width: 18,
            height: 18,
            cursor: 'se-resize',
            zIndex: 1,
            display: 'flex',
            alignItems: 'flex-end',
            justifyContent: 'flex-end',
            padding: '3px',
            opacity: 0.35,
          }}
        >
          <svg width="9" height="9" viewBox="0 0 9 9" aria-hidden>
            <line x1="2" y1="9" x2="9" y2="2" stroke="#475569" strokeWidth="1.3" strokeLinecap="round" />
            <line x1="5" y1="9" x2="9" y2="5" stroke="#475569" strokeWidth="1.3" strokeLinecap="round" />
          </svg>
        </div>
      )}
    </div>
  )
}

function WinBtn({
  onClick,
  title,
  children,
}: {
  onClick: () => void
  title: string
  children: React.ReactNode
}) {
  const [hov, setHov] = useState(false)
  return (
    <button
      onMouseDown={(e) => e.stopPropagation()}
      onClick={onClick}
      title={title}
      onMouseEnter={() => setHov(true)}
      onMouseLeave={() => setHov(false)}
      style={{
        width: 18,
        height: 18,
        padding: 0,
        border: 'none',
        background: hov ? '#253658' : '#192038',
        color: hov ? '#94a3b8' : '#4b6080',
        borderRadius: 3,
        cursor: 'pointer',
        display: 'flex',
        alignItems: 'center',
        justifyContent: 'center',
        flexShrink: 0,
        transition: 'background 0.14s, color 0.14s',
      }}
    >
      {children}
    </button>
  )
}
