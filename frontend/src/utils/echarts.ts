/**
 * Keeps an ECharts tooltip (rendered via appendToBody) within the browser
 * viewport. Pass this as tooltip.position in any ECharts option object.
 *
 * size.contentSize can be [0, 0] before the tooltip DOM is fully measured
 * (first render, dynamic content changes). Reading dom.offsetWidth/Height
 * gives the actual rendered dimensions and prevents the tooltip from
 * overshooting the right or bottom edge.
 */
export function tooltipPosition(
  point: number[],
  _params: unknown,
  dom: HTMLElement | null,
  _rect: unknown,
  size: { contentSize: number[] },
): number[] {
  const [x, y] = point
  // Prefer live DOM measurement; fall back to ECharts estimate, then a safe default.
  const tw = dom?.offsetWidth  || size.contentSize[0] || 220
  const th = dom?.offsetHeight || size.contentSize[1] || 100
  const m = 12
  let left = x + m
  let top  = y + m
  if (left + tw + m > window.innerWidth)  left = Math.max(m, x - tw - m)
  if (top  + th + m > window.innerHeight) top  = Math.max(m, y - th - m)
  return [left, top]
}
