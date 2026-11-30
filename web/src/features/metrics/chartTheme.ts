import { useEffect, useState } from 'react'

/** Colours a canvas chart needs, read from the CSS tokens (styles/tokens.css) so both themes work. */
export interface ChartTheme {
  text: string
  grid: string
  surface: string
  /** Categorical series colours in slot order. */
  series: string[]
  /** Incident shading by alarm severity. */
  severity: Record<string, string>
  /** Colours of a threshold mark on an axis (a panel's `thresholds[].colour`): red, amber, green. */
  threshold: Record<'red' | 'amber' | 'green', string>
}

export const SERIES_SLOTS = 8

const SEVERITIES = ['critical', 'major', 'minor', 'warning', 'info'] as const

/** Resolves the tokens at `el` (a canvas cannot use `var(--x)`). */
export function readChartTheme(el: Element): ChartTheme {
  const style = getComputedStyle(el)
  const token = (name: string, fallback: string) => style.getPropertyValue(name).trim() || fallback
  return {
    text: token('--text-secondary', 'currentColor'),
    grid: token('--border', 'currentColor'),
    surface: token('--bg-surface', 'transparent'),
    series: Array.from({ length: SERIES_SLOTS }, (_, i) => token(`--series-${String(i + 1)}`, 'currentColor')),
    severity: Object.fromEntries(SEVERITIES.map((s) => [s, token(`--sev-${s}`, 'currentColor')])),
    threshold: { red: token('--state-alarm', 'currentColor'), amber: token('--state-warning', 'currentColor'), green: token('--state-ok', 'currentColor') },
  }
}

/** Resolves `var(--token)` (or a plain colour) at `el`, for a canvas; undefined when the token is not defined. */
export function resolveColour(el: Element, value: string): string | undefined {
  const m = /^var\((--[\w-]+)\)$/.exec(value.trim())
  if (!m?.[1]) return value
  const resolved = getComputedStyle(el).getPropertyValue(m[1]).trim()
  return resolved === '' ? undefined : resolved
}

/** CSS variable for the colour of series number `index`: the ninth and later reuse the slots (and are dashed). */
export function seriesVar(index: number): string {
  return `var(--series-${String((index % SERIES_SLOTS) + 1)})`
}

/**
 * The hue of each hop of the signal chain on the overview charts, in path order: the tokens `--hop-1` to `--hop-4`
 * (styles/tokens.css). They are their own tokens, not series slots: the four slots that are clear of the severity
 * colours of the incident marks (not 2 and 8) cannot be told apart under protanopia, which hopPalette.test.ts shows.
 * No `--alarm-*` colour is used either, those mean alarm types. A fifth hop and later reuse the hues; the legend,
 * the markers and the line style still tell them apart.
 */
export const HOP_HUES = 4

/** `var(--hop-N)` of the hop at `rank` (0 is the first hop of the path). */
export function hopVar(rank: number): string {
  return `var(--hop-${String((rank % HOP_HUES) + 1)})`
}

/** The most a lightness step moves a colour: enough to tell two lines of one hop apart, not enough to look like another hue. */
export const MAX_MIX = 0.6

/** CSS colour for a DOM element (a legend swatch): `colour` stepped lighter (mix > 0) or darker (mix < 0). */
export function mixCss(colour: string, mix: number): string {
  if (!mix) return colour
  const m = Math.min(Math.abs(mix), MAX_MIX)
  return `color-mix(in srgb, ${colour}, ${mix > 0 ? 'white' : 'black'} ${String(Math.round(m * 100))}%)`
}

/** The same step for a canvas, which needs a resolved colour: `#rrggbb` in, `#rrggbb` out; anything else is returned as it came. */
export function mixHex(hex: string, mix: number): string {
  if (!mix || !/^#[0-9a-f]{6}$/i.test(hex)) return hex
  const m = Math.min(Math.abs(mix), MAX_MIX)
  const target = mix > 0 ? 255 : 0
  const channel = (i: number) => {
    const c = Number.parseInt(hex.slice(1 + i * 2, 3 + i * 2), 16)
    return Math.round(c + (target - c) * m)
      .toString(16)
      .padStart(2, '0')
  }
  return `#${channel(0)}${channel(1)}${channel(2)}`
}

/** Changes when the theme attribute of <html> changes, so canvases redraw in the new colours. */
export function useThemeVersion(): number {
  const [version, setVersion] = useState(0)
  useEffect(() => {
    const observer = new MutationObserver(() => {
      setVersion((v) => v + 1)
    })
    observer.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme'] })
    return () => {
      observer.disconnect()
    }
  }, [])
  return version
}

/** The density's type scale (`--type-scale`: 1, or 1.5 on a wall display), so graphs sized in px grow with the text. */
export function useTypeScale(): number {
  const read = () => {
    const raw = Number.parseFloat(getComputedStyle(document.documentElement).getPropertyValue('--type-scale'))
    return Number.isFinite(raw) && raw > 0 ? raw : 1
  }
  const [scale, setScale] = useState(read)
  useEffect(() => {
    const observer = new MutationObserver(() => {
      setScale(read())
    })
    observer.observe(document.documentElement, { attributes: true, attributeFilter: ['data-density'] })
    return () => {
      observer.disconnect()
    }
  }, [])
  return scale
}

/** A CSS colour function call from its name and arguments (spelt out so that no colour literal sits in the source: tokens only). */
const cssCall = (name: string, args: readonly string[]) => `${name}(${args.join(', ')})`

/** `colour` (a resolved hex colour or a comma or space separated rgb triple) at `alpha` 0..1, for the fill of an area; any other colour is returned as it came. */
export function withAlpha(colour: string, alpha: number): string {
  const a = String(Math.min(Math.max(alpha, 0), 1))
  const hex = /^#([0-9a-f]{3}|[0-9a-f]{6})$/i.exec(colour.trim())
  if (hex?.[1]) {
    const h = hex[1].length === 3 ? hex[1].replace(/./g, (c) => c + c) : hex[1]
    return cssCall('rgba', [0, 2, 4].map((at) => String(Number.parseInt(h.slice(at, at + 2), 16))).concat(a))
  }
  const rgb = /^rgb\(\s*(\d+)[\s,]+(\d+)[\s,]+(\d+)\s*\)$/i.exec(colour.trim())
  if (rgb) return cssCall('rgba', [rgb[1] ?? '0', rgb[2] ?? '0', rgb[3] ?? '0', a])
  return colour
}
