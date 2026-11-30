import { TriangleAlert } from 'lucide-react'
import { cn } from '@/lib/cn'
import { SHORT_LEVEL, isCompactSelector, modeWord, onAirWords, ruleLines, type Scene } from '../redundancyScene'
import { NumberDisc, StateTag } from './parts'
import { STRIP } from './stripSize'

/*
 * The summary strip above a redundancy card (above the lanes): one chip per selector, "1 INPUT TS  OK  FLOATING  main on air" and the
 * failover rule under it, built from the policy the device reports. A backup that is lost or degraded says which block of its chain is
 * not OK ("Transcode WARNING"). It is a list; each selector also carries its own sentence for a screen reader.
 */
export function RedundancyStrip({ scene }: { scene: Pick<Scene, 'all'> }) {
  return (
    <ul aria-label="Redundancy summary" data-redundancy-strip style={{ gap: STRIP.gap }} className="flex w-full flex-wrap items-start">
      {scene.all.map((p) => {
        const rule = ruleLines(p.g, p.g.policy).join(' · ')
        return (
          <li
            key={p.g.id}
            data-strip-group={p.g.id}
            data-group-tone={p.g.tone}
            className={cn('flex flex-col gap-0.5 rounded-card border bg-surface px-2 py-1 text-data', p.g.tone === 'warning' ? 'border-state-warning' : p.g.tone === 'alarm' ? 'border-state-alarm' : 'border-line')}
            style={{ minHeight: STRIP.chipH }}
          >
            <span className="flex flex-wrap items-center gap-x-1.5 gap-y-0.5">
              {!isCompactSelector(scene, p) && <NumberDisc n={p.no} />}
              <span className="section-label">{SHORT_LEVEL[p.g.level] ?? p.g.level}</span>
              <StateTag g={p.g} />
              <span className="font-semibold">{modeWord(p.g)}</span>
              <span className="text-fg-2">{onAirWords(p)}</span>
            </span>
            <span className="flex flex-wrap items-center gap-x-2 text-[10.5px] leading-[14px] text-fg-2">
              <span>{rule}</span>
              {p.g.issueText && (
                <span data-strip-issue className="inline-flex items-center gap-1 font-semibold text-fg">
                  <TriangleAlert className="size-3 text-state-warning" aria-hidden="true" />
                  {p.g.issueText}
                </span>
              )}
            </span>
          </li>
        )
      })}
    </ul>
  )
}
