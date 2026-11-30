import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { HOP_HUES, hopVar, mixHex } from './chartTheme'
import { MIX_STEPS } from './overview'

/*
 * The four hop hues of the overview charts are CSS tokens (styles/tokens.css, --hop-1 to --hop-4). This checks
 * them where a screenshot cannot: defined in both themes, visible against the surfaces, kept apart for people with
 * the common colour vision deficiencies, and clear of the severity colours that paint incident marks on the same
 * charts. The method is the one of features/alarmTimeline/palette.test.ts.
 */

const CSS = readFileSync(join(import.meta.dirname, '..', '..', 'styles', 'tokens.css'), 'utf8')

function theme(name: 'dark' | 'light'): Record<string, string> {
  const out: Record<string, string> = {}
  for (const [, selector, body] of CSS.matchAll(/([^{}]+)\{([^}]*)\}/g)) {
    if (!(selector ?? '').includes(`[data-theme='${name}']`)) continue
    for (const [, key, value] of (body ?? '').matchAll(/(--[\w-]+):\s*(#[0-9a-fA-F]{6})\b/g)) if (key && value) out[key] = value
  }
  return out
}

const rgb = (h: string) => [1, 3, 5].map((i) => parseInt(h.slice(i, i + 2), 16) / 255) as [number, number, number]
const lin = (c: number) => (c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4)
const luminance = (h: string) => {
  const [r, g, b] = rgb(h).map(lin) as [number, number, number]
  return 0.2126 * r + 0.7152 * g + 0.0722 * b
}
const contrast = (a: string, b: string) => {
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x) as [number, number]
  return (hi + 0.05) / (lo + 0.05)
}

type Vision = 'normal' | 'protan' | 'deutan' | 'tritan'
// Machado, Oliveira and Fernandes 2009, full severity, applied to linear RGB.
const MATRIX: Record<Exclude<Vision, 'normal'>, number[][]> = {
  protan: [[0.152286, 1.052583, -0.204868], [0.114503, 0.786281, 0.099216], [-0.003882, -0.048116, 1.051998]],
  deutan: [[0.367322, 0.860646, -0.227968], [0.280085, 0.672501, 0.047413], [-0.01182, 0.04294, 0.968881]],
  tritan: [[1.255528, -0.076749, -0.178779], [-0.078411, 0.930809, 0.147602], [0.004733, 0.691367, 0.3039]],
}
function lab(h: string, vision: Vision): [number, number, number] {
  const l = rgb(h).map(lin) as [number, number, number]
  const [r, g, b] = vision === 'normal' ? l : (MATRIX[vision].map((row) => Math.min(1, Math.max(0, (row[0] ?? 0) * l[0] + (row[1] ?? 0) * l[1] + (row[2] ?? 0) * l[2]))) as [number, number, number])
  const x = (r * 0.4124 + g * 0.3576 + b * 0.1805) / 0.95047
  const y = r * 0.2126 + g * 0.7152 + b * 0.0722
  const z = (r * 0.0193 + g * 0.1192 + b * 0.9505) / 1.08883
  const f = (v: number) => (v > 0.008856 ? Math.cbrt(v) : 7.787 * v + 16 / 116)
  return [116 * f(y) - 16, 500 * (f(x) - f(y)), 200 * (f(y) - f(z))]
}
const distance = (a: string, b: string, v: Vision) => {
  const [p, q] = [lab(a, v), lab(b, v)]
  return Math.hypot(p[0] - q[0], p[1] - q[1], p[2] - q[2])
}

const VISIONS = ['normal', 'protan', 'deutan', 'tritan'] as const
/** Distance in CIELAB between two hop hues under each vision; below this a viewer would have to guess. */
const MIN_DISTANCE = 15
const TOKENS = Array.from({ length: HOP_HUES }, (_, i) => `--hop-${String(i + 1)}`)

describe('hop colours', () => {
  it('are the hop tokens in path order, repeating after the fourth, and never an alarm colour', () => {
    expect([0, 1, 2, 3, 4, 5].map(hopVar)).toEqual(['var(--hop-1)', 'var(--hop-2)', 'var(--hop-3)', 'var(--hop-4)', 'var(--hop-1)', 'var(--hop-2)'])
    expect([0, 1, 2, 3].map(hopVar).join()).not.toMatch(/alarm|sev|series/)
  })
})

describe.each(['dark', 'light'] as const)('hop palette, %s theme', (name) => {
  const t = theme(name)
  const hues = TOKENS.map((k) => t[k] ?? '')

  it('defines every hop hue as a hex colour', () => {
    for (const [i, h] of hues.entries()) expect(h, TOKENS[i]).toMatch(/^#[0-9a-f]{6}$/i)
  })

  it.each(TOKENS.map((k, i) => [k, i] as const))('%s is visible on the surfaces (3:1, the contrast for graphics)', (_token, i) => {
    for (const bg of ['--bg-canvas', '--bg-surface', '--bg-raised']) expect(contrast(hues[i] ?? '', t[bg] ?? ''), bg).toBeGreaterThanOrEqual(3)
  })

  it('keeps the four hop hues apart for normal vision and for protanopia, deuteranopia and tritanopia', () => {
    for (let i = 0; i < hues.length; i++) {
      for (let j = i + 1; j < hues.length; j++) {
        for (const vision of VISIONS) {
          expect(distance(hues[i] ?? '', hues[j] ?? '', vision), `${TOKENS[i] ?? ''} vs ${TOKENS[j] ?? ''} as ${vision}`).toBeGreaterThanOrEqual(MIN_DISTANCE)
        }
      }
    }
  })

  it('keeps the lightness steps of one hue apart from each other, and visible on the surface', () => {
    for (const hue of hues) {
      const steps = MIX_STEPS.map((m) => mixHex(hue, m))
      for (let i = 0; i < steps.length; i++) {
        for (let j = i + 1; j < steps.length; j++) expect(distance(steps[i] ?? '', steps[j] ?? '', 'normal'), `${steps[i] ?? ''} vs ${steps[j] ?? ''}`).toBeGreaterThanOrEqual(8)
        expect(contrast(steps[i] ?? '', t['--bg-surface'] ?? ''), steps[i]).toBeGreaterThanOrEqual(2.2)
      }
    }
  })

  it('stays clear of the severity colours that paint incident marks on the same charts', () => {
    for (const [i, hue] of hues.entries()) {
      for (const sev of ['--sev-critical', '--sev-major', '--sev-minor']) expect(distance(hue, t[sev] ?? '', 'normal'), `${TOKENS[i] ?? ''} vs ${sev}`).toBeGreaterThanOrEqual(25)
    }
  })
})
