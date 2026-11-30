import type uPlot from 'uplot'

/*
 * Stand-in for uPlot in tests: jsdom has no canvas, and uPlot draws on one as soon as it is built.
 * It records what the chart component gave it (options, data, visibility) and lets a test fire the
 * hooks a real chart would (cursor move, drag-select, drawClear). Use it with
 *
 *   vi.mock('uplot', async () => ({ default: (await import('@/test/mockUplot')).MockUPlot }))
 */

type Hook = (u: MockUPlot) => void

export class MockUPlot {
  static tzDate = (date: Date, tz: string) => Object.assign(new Date(date), { tz })
  static sync = (key: string) => ({ key })
  static paths = { stepped: (opts?: unknown) => ({ stepped: opts }) }

  opts: uPlot.Options
  data: (number | null | undefined)[][]
  host: HTMLElement
  destroyed = false
  setDataCalls = 0
  size: { width: number; height: number }
  series: { show: boolean }[]
  cursor: { idx: number | null | undefined; left?: number; top?: number } = { idx: undefined }
  /** What the component asked of `setCursor`: the position and whether uPlot would have published it to its sync group. */
  setCursorCalls: { left: number; top: number; fire: boolean | undefined; pub: boolean | undefined }[] = []
  select = { left: 0, top: 0, width: 0, height: 0 }
  bbox = { left: 0, top: 0, width: 1000, height: 100 }
  ctx = {
    save: vi.fn(),
    restore: vi.fn(),
    fillRect: vi.fn(),
    setLineDash: vi.fn(),
    globalAlpha: 1,
    fillStyle: '' as string,
    strokeStyle: '' as string,
    lineWidth: 1,
    // What the `draw` hook of lanes and markers uses: the shapes land in `fill` with the transform in effect.
    translate: vi.fn(),
    beginPath: vi.fn(),
    rect: vi.fn(),
    clip: vi.fn(),
    moveTo: vi.fn(),
    lineTo: vi.fn(),
    stroke: vi.fn(),
    fill: vi.fn(),
    // End-of-line names: the text lands in `fillText`, and every string is 6 px wide per character.
    fillText: vi.fn(),
    measureText: (text: string) => ({ width: text.length * 6 }),
    font: '' as string,
    textAlign: '' as string,
    textBaseline: '' as string,
  }

  constructor(opts: uPlot.Options, data: (number | null | undefined)[][], host: HTMLElement) {
    this.opts = opts
    this.data = data
    this.host = host
    this.size = { width: opts.width, height: opts.height }
    this.series = opts.series.map((s) => ({ show: s.show !== false }))
    host.setAttribute('data-uplot', 'mounted')
    MockUPlot.instances.push(this)
  }

  static instances: MockUPlot[] = []

  setData(data: (number | null | undefined)[][]) {
    this.data = data
    this.setDataCalls++
  }
  setSize(size: { width: number; height: number }) {
    this.size = size
  }
  /** What the component asked of `setSeries`: the legend toggles (`show`) and the hover dimming (`focus`, index null clears it). */
  setSeriesCalls: { i: number | null; o: { show?: boolean; focus?: boolean } }[] = []
  setSeries(i: number | null, o: { show?: boolean; focus?: boolean }) {
    this.setSeriesCalls.push({ i, o })
    const s = i === null ? undefined : this.series[i]
    if (s && o.show !== undefined) s.show = o.show
  }
  /** Moves the crosshair as uPlot does: hidden at left < 0, else on the nearest sample; fires the hook unless told not to. */
  setCursor(pos: { left: number; top: number }, fire?: boolean, pub?: boolean) {
    this.setCursorCalls.push({ ...pos, fire, pub })
    this.cursor.left = pos.left
    this.cursor.top = pos.top
    if (pos.left < 0) this.cursor.idx = null
    else {
      const t = this.posToVal(pos.left)
      const xs = (this.data[0] ?? []) as number[]
      let best = 0
      xs.forEach((x, i) => {
        if (Math.abs(x - t) < Math.abs((xs[best] ?? 0) - t)) best = i
      })
      this.cursor.idx = xs.length > 0 ? best : null
    }
    if (fire !== false) this.fire('setCursor')
  }
  setSelect(sel: { left: number; top: number; width: number; height: number }) {
    this.select = sel
  }
  /** x scale over a 1000 px wide plot. */
  private domain(): [number, number] {
    const range = this.opts.scales?.x?.range
    return typeof range === 'function' ? (range(this as unknown as uPlot, 0, 0, 'x') as [number, number]) : [0, 1]
  }
  posToVal(pos: number) {
    const [a, b] = this.domain()
    return a + (pos / 1000) * (b - a)
  }
  valToPos(val: number, scale?: string) {
    if (scale === 'y') return 100 - val // the tests that read y positions only need them to differ by value
    const [a, b] = this.domain()
    return ((val - a) / (b - a)) * 1000
  }
  destroy() {
    this.destroyed = true
    this.host.removeAttribute('data-uplot')
  }

  /** Fires the hooks of one kind as uPlot would. */
  fire(name: 'setCursor' | 'setSelect' | 'drawClear' | 'draw') {
    const hooks = this.opts.hooks?.[name] as Hook[] | undefined
    hooks?.forEach((h) => { h(this) })
  }
  /** The x range the chart asks for. */
  xRange(): [number, number] {
    return this.domain()
  }
  /** The y range the chart picks for the given data extent. */
  yRange(min: number, max: number): [number, number] {
    const range = this.opts.scales?.y?.range
    return typeof range === 'function' ? (range(this as unknown as uPlot, min, max, 'y') as [number, number]) : [min, max]
  }
}

export const mockPlots = () => MockUPlot.instances
export const lastPlot = (): MockUPlot => {
  const plot = MockUPlot.instances.filter((p) => !p.destroyed).at(-1)
  if (!plot) throw new Error('no uPlot chart is mounted')
  return plot
}
export const resetMockPlots = () => {
  MockUPlot.instances = []
}

/** Stands in for Path2D (jsdom has none) and records the path text of every shape the chart fills; undo with `vi.unstubAllGlobals()`. */
export function stubPath2D(): string[] {
  const shapes: string[] = []
  class RecordingPath2D {
    readonly d: string
    constructor(d: string) {
      this.d = d
      shapes.push(d)
    }
  }
  vi.stubGlobal('Path2D', RecordingPath2D)
  return shapes
}
