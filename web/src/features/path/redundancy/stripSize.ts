import { SHORT_LEVEL, modeWord, onAirWords, ruleLines, type Scene, type SceneGroup } from '../redundancyScene'

/*
 * The size of the summary strip (one chip per selector, shared by the designs), counted from its text so that the card is as tall as
 * the strip needs: the layout never waits for the browser (the same rule as the group box of the classic card).
 */

export const STRIP = { chipH: 46, gap: 8, pad: 12, charW: 6.3, fixedW: 96 } as const

/** The two lines of a chip: what the selector is and what is on air; the rule and the problem. */
function stripLines(p: SceneGroup): { head: string; rule: string } {
  const head = `${SHORT_LEVEL[p.g.level] ?? p.g.level} ${p.g.stateText} ${modeWord(p.g)} ${onAirWords(p)}`
  const rule = [ruleLines(p.g, p.g.policy).join(' · '), p.g.issueText ?? ''].filter(Boolean).join(' · ')
  return { head, rule }
}

function chipWidth(p: SceneGroup): number {
  const { head, rule } = stripLines(p)
  return Math.max(head.length * STRIP.charW + STRIP.fixedW, rule.length * 6.1 + 28)
}

/** Height of the strip for a card of this width; 0 when there is no selector. */
export function stripHeight(scene: Pick<Scene, 'all'>, width: number): number {
  if (scene.all.length === 0) return 0
  let rows = 1
  let used = 0
  for (const p of scene.all) {
    const w = Math.min(chipWidth(p), width)
    if (used > 0 && used + w + STRIP.gap > width) {
      rows++
      used = 0
    }
    used += w + STRIP.gap
  }
  return rows * STRIP.chipH + (rows - 1) * STRIP.gap
}
