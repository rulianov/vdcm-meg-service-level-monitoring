import type { PathSplice } from '@/api/path'
import type { FlowPill, PillTone } from './flowModel'

/*
 * Splice channels (docs/REDUNDANCY_DELTAS.md section 3): an output service with DPI or LSS configured reports its state live
 * (`Node.splice`). A splice is program insertion, not redundancy: it is drawn as a pill and a sentence, and it never changes
 * a health, a state or a protection. "Insertion active" is information; a last error is a red mark.
 */

/** What a splice channel says about itself, for the panel and the screen reader. A splice is not a failover. */
export function spliceSentence(s: PathSplice): string {
  const state = s.state === 'insertion' ? 'insertion active' : s.state === 'alternate' ? 'on the alternate' : s.state === 'primary' ? 'primary, not inserting' : 'state unknown'
  const bits = [`splice ${s.name || 'channel'}: ${state}`]
  const mode = [s.mode, s.lssMode ? `LSS ${s.lssMode}` : ''].filter(Boolean).join(', ')
  if (mode) bits.push(mode)
  if (s.paused === true) bits.push('paused')
  if (s.lastError) bits.push(`last error ${String(s.lastError)}`)
  if (s.nextSpliceS) bits.push(`next splice in ${String(s.nextSpliceS)} s`)
  return bits.join(', ')
}

/** The pills of a splice channel: its state (INFO while it inserts), and a red mark for a last error. It never changes health. */
export function splicePills(s: PathSplice): FlowPill[] {
  const text = s.state === '' ? 'SPLICE' : `SPLICE: ${s.state}`
  const tone: PillTone = s.state === 'insertion' || s.state === 'alternate' ? 'info' : s.state === '' ? 'unknown' : 'neutral'
  const note = 'A splice is not a failover: it never changes the health of the service.'
  const pills: FlowPill[] = [
    {
      id: `splice:${s.serviceEntityId}`,
      text,
      tone,
      inferred: false,
      title: `${s.state === 'insertion' ? 'Insertion active. ' : ''}${spliceSentence(s)}. ${note}`,
    },
  ]
  if (s.lastError) {
    pills.push({ id: `splice-error:${s.serviceEntityId}`, text: `SPLICE ERROR ${String(s.lastError)}`, tone: 'alarm', inferred: false, title: `The splicer reports error ${String(s.lastError)}. ${note}` })
  }
  return pills
}

