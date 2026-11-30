import { readdirSync, readFileSync, statSync } from 'node:fs'
import { join, relative } from 'node:path'

const SRC = join(import.meta.dirname, '..')
const TOKENS = join(SRC, 'styles', 'tokens.css')

/** Literal colours: hex, colour functions, and Tailwind default-palette classes. */
const COLOUR_LITERALS = [
  /#[0-9a-fA-F]{3,8}\b/,
  /\b(?:rgba?|hsla?|hwb|lab|lch|oklab|oklch)\(/,
  /\b(?:bg|text|border|fill|stroke|ring|outline|from|via|to|shadow|divide|accent|caret|decoration)-(?:slate|gray|zinc|neutral|stone|red|orange|amber|yellow|lime|green|emerald|teal|cyan|sky|blue|indigo|violet|purple|fuchsia|pink|rose|white|black)(?:-\d{2,3})?\b/,
]

export function findColourLiterals(source: string): string[] {
  return COLOUR_LITERALS.flatMap((re) => {
    const m = re.exec(source)
    return m ? [m[0]] : []
  })
}

function walk(dir: string): string[] {
  return readdirSync(dir).flatMap((name) => {
    const path = join(dir, name)
    return statSync(path).isDirectory() ? walk(path) : [path]
  })
}

describe('colours only through tokens', () => {
  it('detects literals (control)', () => {
    expect(findColourLiterals('className="bg-[#fff]"')).not.toEqual([])
    expect(findColourLiterals('style={{ color: "rgb(1 2 3)" }}')).not.toEqual([])
    expect(findColourLiterals('className="text-red-500"')).not.toEqual([])
    expect(findColourLiterals('className="bg-surface text-fg" href="#main"')).toEqual([])
  })

  it('no file under src/ except tokens.css and tests contains a literal colour', () => {
    const offenders = walk(SRC)
      .filter((f) => /\.(tsx?|css|html)$/.test(f))
      .filter((f) => f !== TOKENS && !/\.test\.tsx?$/.test(f))
      .flatMap((f) => {
        const found = findColourLiterals(readFileSync(f, 'utf8'))
        return found.length ? [`${relative(SRC, f)}: ${found.join(', ')}`] : []
      })
    expect(offenders).toEqual([])
  })
})

// --- Contrast (WCAG 2.x) -------------------------------------------------------------

function blockTokens(theme: 'dark' | 'light'): Record<string, string> {
  const css = readFileSync(TOKENS, 'utf8')
  const tokens: Record<string, string> = {}
  for (const [, selector, body] of css.matchAll(/([^{}]+)\{([^}]*)\}/g)) {
    if (!selector?.includes(`[data-theme='${theme}']`) || !body) continue
    for (const [, name, value] of body.matchAll(/(--[\w-]+):\s*(#[0-9a-fA-F]{6})\b/g)) {
      if (name && value) tokens[name] = value
    }
  }
  return tokens
}

function luminance(hex: string): number {
  const [r, g, b] = [1, 3, 5].map((i) => {
    const c = parseInt(hex.slice(i, i + 2), 16) / 255
    return c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4
  }) as [number, number, number]
  return 0.2126 * r + 0.7152 * g + 0.0722 * b
}

function contrast(a: string, b: string): number {
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x) as [number, number]
  return (hi + 0.05) / (lo + 0.05)
}

function labOf(hex: string): [number, number, number] {
  const lin = [1, 3, 5].map((i) => {
    const c = parseInt(hex.slice(i, i + 2), 16) / 255
    return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4
  }) as [number, number, number]
  const [r, g, b] = lin
  const x = (r * 0.4124 + g * 0.3576 + b * 0.1805) / 0.95047
  const y = r * 0.2126 + g * 0.7152 + b * 0.0722
  const z = (r * 0.0193 + g * 0.1192 + b * 0.9505) / 1.08883
  const f = (v: number) => (v > 0.008856 ? Math.cbrt(v) : 7.787 * v + 16 / 116)
  return [116 * f(y) - 16, 500 * (f(x) - f(y)), 200 * (f(y) - f(z))]
}

/** CIE76 colour distance: a rough "can these two be told apart" measure. */
function labDistance(a: string, b: string): number {
  const [l1, a1, b1] = labOf(a)
  const [l2, a2, b2] = labOf(b)
  return Math.hypot(l1 - l2, a1 - a2, b1 - b2)
}

const HEALTH = ['alarm', 'warning', 'ok', 'unknown', 'maintenance'].map((s) => `--state-${s}`)
const SEVERITY = ['critical', 'major', 'minor', 'warning', 'info'].map((s) => `--sev-${s}`)
const ETR290 = ['p1', 'p2', 'p3'].map((p) => `--etr-${p}`)

describe.each(['dark', 'light'] as const)('%s theme tokens match UI_DESIGN §3.1 and meet AA', (theme) => {
  const t = blockTokens(theme)

  it('defines every token', () => {
    for (const name of [
      '--bg-canvas', '--bg-surface', '--bg-raised', '--border', '--text-primary', '--text-secondary',
      '--text-muted', '--accent', '--on-state', ...HEALTH, ...SEVERITY,
    ]) {
      expect(t[name], name).toMatch(/^#[0-9a-fA-F]{6}$/)
    }
  })

  it.each(['--bg-canvas', '--bg-surface'])('primary and secondary text reach 4.5:1 on %s', (bg) => {
    expect(contrast(t['--text-primary'] ?? '', t[bg] ?? '')).toBeGreaterThanOrEqual(4.5)
    expect(contrast(t['--text-secondary'] ?? '', t[bg] ?? '')).toBeGreaterThanOrEqual(4.5)
  })

  it('text on the raised layer reaches 4.5:1', () => {
    expect(contrast(t['--text-primary'] ?? '', t['--bg-raised'] ?? '')).toBeGreaterThanOrEqual(4.5)
    expect(contrast(t['--text-secondary'] ?? '', t['--bg-raised'] ?? '')).toBeGreaterThanOrEqual(4.5)
  })

  it('accent (links, focus ring) reaches 4.5:1 on surface and 3:1 on canvas', () => {
    expect(contrast(t['--accent'] ?? '', t['--bg-surface'] ?? '')).toBeGreaterThanOrEqual(4.5)
    expect(contrast(t['--accent'] ?? '', t['--bg-canvas'] ?? '')).toBeGreaterThanOrEqual(3)
  })

  it.each([...HEALTH, ...SEVERITY, ...ETR290])('%s is visible (>= 4.5:1 on surface and canvas, >= 3:1 on raised)', (name) => {
    expect(contrast(t[name] ?? '', t['--bg-surface'] ?? '')).toBeGreaterThanOrEqual(4.5)
    expect(contrast(t[name] ?? '', t['--bg-canvas'] ?? '')).toBeGreaterThanOrEqual(4.5)
    expect(contrast(t[name] ?? '', t['--bg-raised'] ?? '')).toBeGreaterThanOrEqual(3)
  })

  it.each([...HEALTH, ...SEVERITY])('the knocked-out glyph on %s fill reaches 3:1', (name) => {
    expect(contrast(t['--on-state'] ?? '', t[name] ?? '')).toBeGreaterThanOrEqual(3)
  })

  it('the ETR 290 group colours are not severity colours and differ from each other (CIE76 distance >= 25)', () => {
    const near = (a: string, b: string) => labDistance(t[a] ?? '', t[b] ?? '')
    for (const e of ETR290) {
      for (const other of [...SEVERITY, ...ETR290].filter((o) => o !== e)) {
        expect(near(e, other), `${e} vs ${other}`).toBeGreaterThanOrEqual(25)
      }
    }
  })
})

describe('dark theme values from the spec', () => {
  it('matches the published table exactly', () => {
    const t = blockTokens('dark')
    expect(t).toMatchObject({
      '--bg-canvas': '#0b0f14', '--bg-surface': '#121821', '--bg-raised': '#1a2230', '--border': '#263041',
      '--text-primary': '#e6ebf2', '--text-secondary': '#9aa7b8', '--text-muted': '#66748a', '--accent': '#4c9aff',
      '--state-alarm': '#f2495c', '--state-warning': '#ffb020', '--state-ok': '#3dd68c',
      '--state-unknown': '#8b95a7', '--state-maintenance': '#a78bfa',
      '--sev-critical': '#f2495c', '--sev-major': '#ff7a45', '--sev-minor': '#ffd23f',
      '--sev-warning': '#5bc0eb', '--sev-info': '#8b95a7',
    })
  })

  it('matches the light values from §3.1', () => {
    expect(blockTokens('light')).toMatchObject({
      '--bg-canvas': '#f5f7fa', '--bg-surface': '#ffffff', '--border': '#d9dee7',
      '--text-primary': '#111827', '--text-secondary': '#4b5563', '--text-muted': '#8a94a6', '--accent': '#1d6fe0',
    })
  })
})
