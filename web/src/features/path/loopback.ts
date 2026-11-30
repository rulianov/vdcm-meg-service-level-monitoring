import type { PathLoopback, ServicePath } from '@/api/path'

/*
 * Loopbacks (an internal note that is not part of this repository, internal/path/loopback.go): a device sends a stream (UDP, SRT, RIST, or
 * HTTP through a server it publishes to) and takes the same stream back in on one of its own inputs, for example to watch or re-process
 * what it sends. It is normal and raises nothing. It is not a link between devices and not a step of the path, so it is never a wire: the
 * output (or packager) and the input it joins carry a ↩ LOOPBACK mark, the Path tab lists it in plain words with a link to the service
 * that holds the other end, and "Path as text" says it on both lines.
 */

export const LOOPBACK_MARK = '↩ LOOPBACK'

/** Which end of a loopback an input or output is. */
export type LoopbackEnd = 'output' | 'input'

export interface LoopbackAt {
  loopback: PathLoopback
  end: LoopbackEnd
}

/** The loopbacks of a path by the entity of each end the path holds. */
export function loopbacksByEntity(path: Pick<ServicePath, 'loopbacks'>): Map<string, LoopbackAt[]> {
  const out = new Map<string, LoopbackAt[]>()
  const add = (id: string, at: LoopbackAt) => { out.set(id, [...(out.get(id) ?? []), at]) }
  for (const lb of path.loopbacks ?? []) {
    if (lb.side !== 'input') add(lb.output.entityId, { loopback: lb, end: 'output' })
    if (lb.side !== 'output') add(lb.input.entityId, { loopback: lb, end: 'input' })
  }
  return out
}

const plain = (label: string, dir: 'IN' | 'OUT') => label.replace(new RegExp(`^${dir}\\s+`), '')

/** The output end in words: its address, or "packager <name>" when a packager publishes what the input pulls back. */
const outputWords = (lb: PathLoopback) => (lb.output.kind === 'packager' ? `packager ${lb.output.label.replace(/^PKG\s+/, '')}` : plain(lb.output.label, 'OUT'))

/**
 * What the two ends meet on, when it is not the output's own multicast address (UDP says nothing more): " over SRT 10.0.0.5:34003", or for
 * HTTP " through the server at https://cdn.example.net/hls/news24" (the device publishes there and pulls it back).
 */
export function meetsOn(lb: PathLoopback): string {
  const a = lb.address
  for (const word of ['TS over HTTP ', 'HTTP ']) if (a.startsWith(word)) return ` through the server at ${a.slice(word.length)}`
  return /^(SRT|RIST) /.test(a) ? ` over ${a}` : ''
}

/** "Eunet", "Eunet and AP Bot": the services that hold the other end. */
export function servicesText(lb: PathLoopback): string | undefined {
  const names = (lb.services ?? []).map((s) => s.name || s.id)
  if (names.length === 0) return undefined
  return names.length === 1 ? names[0] : `${names.slice(0, -1).join(', ')} and ${names[names.length - 1] ?? ''}`
}

/**
 * What a loopback means for one of its ends, in plain words: the sentence of the mark on that input or output, of the side panel
 * and of "Path as text".
 */
export function loopbackSentence(lb: PathLoopback, end: LoopbackEnd): string {
  const device = lb.output.vdcmName
  const out = outputWords(lb)
  const inp = plain(lb.input.label, 'IN')
  const svc = servicesText(lb)
  const via = meetsOn(lb)
  if (end === 'output') {
    const where = lb.side === 'both' ? '' : svc ? `, for the service ${svc}` : ', which is part of no service'
    if (lb.output.kind === 'packager') {
      return `Looped back: ${device} also pulls what this packager publishes back in on its own input ${inp}${via}${where}. That return is not a step of this path.`
    }
    return `Looped back: ${device} also takes this output back in on its own input ${inp}${via}${where}. That return is not a step of this path.`
  }
  const from = lb.side === 'both' ? '' : svc ? ` (in the service ${svc})` : ''
  return `Looped back: this input takes back ${device}'s own output ${out}${via}${from}. Nothing else feeds it.`
}

/** The line of the Loopback note above the picture, one per loopback, without the service names (the note links them). */
export function loopbackNoteText(lb: PathLoopback): string {
  const device = lb.output.vdcmName
  const out = outputWords(lb)
  const inp = plain(lb.input.label, 'IN')
  const via = meetsOn(lb)
  switch (lb.side) {
    case 'output':
      return lb.output.kind === 'packager'
        ? `${device} publishes with ${out} and also pulls it back in on its own input ${inp}${via}`
        : `${device} sends ${out} and also takes it back in on its own input ${inp}${via}`
    case 'input':
      return `${device} takes its own output ${out} back in on the input ${inp}${via}, where this path starts`
    default:
      return `${device} takes its own output ${out} back in on its input ${inp}${via}`
  }
}
