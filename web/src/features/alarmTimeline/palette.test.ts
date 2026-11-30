import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { ALARM_SLOTS, alarmSlot } from './alarmColour'

/*
 * The alarm colours are CSS tokens (styles/tokens.css). This checks them where a screenshot cannot: that all of
 * them are defined in both themes, visible against the surfaces they sit on, and that the alarms of one group
 * stay apart for people with the common colour vision deficiencies.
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

const GROUPS: Record<string, number[]> = {
  P1: [55, 2, 3, 34, 35, 9],
  P2: [929, 933, 934, 800, 75],
}

describe.each(['dark', 'light'] as const)('alarm palette, %s theme', (name) => {
  const t = theme(name)
  const slot = (id: number) => t[`--alarm-${String(alarmSlot(id, ''))}`] ?? ''

  it('defines every slot as a hex colour', () => {
    for (let i = 1; i <= ALARM_SLOTS; i++) expect(t[`--alarm-${String(i)}`], `--alarm-${String(i)}`).toMatch(/^#[0-9a-f]{6}$/i)
  })

  it.each(Array.from({ length: ALARM_SLOTS }, (_, i) => i + 1))('slot %i is visible on the surfaces (3:1, the contrast for graphics)', (i) => {
    for (const bg of ['--bg-canvas', '--bg-surface', '--bg-raised']) {
      expect(contrast(t[`--alarm-${String(i)}`] ?? '', t[bg] ?? ''), bg).toBeGreaterThanOrEqual(3)
    }
  })

  it.each(Object.entries(GROUPS))('the alarms of %s differ for normal vision and for protanopia, deuteranopia and tritanopia', (_group, ids) => {
    for (let i = 0; i < ids.length; i++) {
      for (let j = i + 1; j < ids.length; j++) {
        for (const vision of ['normal', 'protan', 'deutan', 'tritan'] as const) {
          const d = distance(slot(ids[i] ?? 0), slot(ids[j] ?? 0), vision)
          expect(d, `${String(ids[i])} vs ${String(ids[j])} as ${vision}`).toBeGreaterThanOrEqual(15)
        }
      }
    }
  })

  it('has twelve different colours', () => {
    const colours = Array.from({ length: ALARM_SLOTS }, (_, i) => t[`--alarm-${String(i + 1)}`])
    expect(new Set(colours).size).toBe(ALARM_SLOTS)
  })
})
