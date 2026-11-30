import type { OnAir, ProtectionDevice, ProtectionStatus, ServiceRedundancy, ServiceSummary } from '@/api/services'
import { HEALTH_META, asHealth } from '@/domain/health'

/*
 * What a service says about its protection (docs/UI_DESIGN.md "Service identity and protection"). The server sends three
 * separate statements in `redundancy` (is there a backup and how good is it; is the service on its main or on a backup; what
 * does each device say); this file only turns them into words, tones and tooltips. Pure functions, no DOM. The words are the
 * ones the Path tab uses (ON BACKUP, STANDBY, MAIN, BACKUP).
 */

export type ChipTone = 'ok' | 'warning' | 'alarm' | 'unknown' | 'info' | 'neutral'
export type ProtectionIconName = 'shield-check' | 'shield-alert' | 'shield-x' | 'shield-question' | 'shield-off' | 'link'

export interface ProtectionChipModel {
  /** The visible words. */
  text: string
  tone: ChipTone
  icon: ProtectionIconName
  /** The tooltip, and the sentence behind the chip. */
  title: string
}

const PROTECTION: Record<ProtectionStatus, Omit<ProtectionChipModel, 'title'> & { title: string }> = {
  protected: { text: 'PROTECTED', tone: 'ok', icon: 'shield-check', title: 'A backup is ready to take over' },
  degraded: {
    text: 'PROTECTION DEGRADED',
    tone: 'warning',
    icon: 'shield-alert',
    title: 'A backup exists but cannot be relied on now: a standby input is lost or degraded, or the standby device cannot be reached',
  },
  lost: { text: 'PROTECTION LOST', tone: 'alarm', icon: 'shield-x', title: 'No input of the redundancy group is healthy' },
  unknown: { text: 'PROTECTION UNKNOWN', tone: 'unknown', icon: 'shield-question', title: 'The monitor cannot tell the state of the redundancy groups' },
  none: { text: 'NOT PROTECTED', tone: 'neutral', icon: 'shield-off', title: 'No backup: no redundancy group with a backup leg and no standby device' },
}

const plural = (n: number, one: string, many: string) => `${String(n)} ${n === 1 ? one : many}`

/**
 * The only redundancy of the service is the URLs of its ABR2TS source (an `input_url` group): no reported switch (the server omits
 * `onAir` and sends no other layer). The device never says which URL is in use, so such a service has no on-air state and its words
 * are about the URLs. Any device the server lists for it is the source's own device and says nothing about a standby.
 */
export const isUrlOnly = (r: ServiceRedundancy): boolean => r.urls !== undefined && r.onAir === undefined && r.layers.every((l) => l.level === 'input_url')

const URLS_TITLE = (u: { configured: number; of: number }) =>
  `${String(u.configured)} of the ${String(u.of)} possible URLs are configured: main, backup, secondary main (backup CDN), secondary backup (backup CDN)`

/** The protection chip: shield glyph, word and tone, so it is never colour alone. */
export function protectionChip(r: ServiceRedundancy): ProtectionChipModel {
  // A source with fewer than four URLs is not "not protected": the chip only says how many URLs are configured.
  if (r.status === 'none' && r.urls && isUrlOnly(r)) {
    return { text: `URLs ${String(r.urls.configured)}/${String(r.urls.of)}`, tone: 'neutral', icon: 'link', title: URLS_TITLE(r.urls) }
  }
  const m = PROTECTION[r.status]
  if (r.status === 'protected' && isUrlOnly(r)) return withCount(r, { ...m, title: 'Fully redundant: backup source and backup CDN at both sources' })
  return withCount(r, m)
}

function withCount(r: ServiceRedundancy, m: ProtectionChipModel): ProtectionChipModel {
  const count = r.status !== 'none' && r.backups > 0 ? `${m.title}. ${plural(r.backups, 'backup', 'backups')}` : m.title
  return { ...m, title: count }
}

/** "1 backup" / "2 backups" for the header; empty for a service without one. */
export const backupCount = (r: ServiceRedundancy): string => (r.status === 'none' || r.backups < 1 ? '' : plural(r.backups, 'backup', 'backups'))

export interface OnAirChipModel {
  text: string
  tone: ChipTone
  /** True for the states that are not the normal one: the row marks them. */
  marked: boolean
  title: string
  /** What carries, short ("MUX 01: backup input 233.33.1.2:50000"); only on a backup. */
  by?: string
  /** For screen readers and the tooltip: the whole sentence. */
  sentence: string
}

/**
 * The on-air chip: ON MAIN, ON BACKUP or ON ALTERNATE, and ON AIR: UNKNOWN for a reported switch whose data is stale (the header shows it;
 * a list row never does, see `ProtectionMarks`). `abnormal` is the service's own `protected` flag in the groups model:
 * the device is configured to return to its main (Revertive, or Mixed on its fallback), so the backup is a warning and not
 * information. A service without a backup says nothing here.
 */
export function onAirChip(r: ServiceRedundancy, abnormal: boolean): OnAirChipModel | undefined {
  if (r.status === 'none' || r.onAir === undefined) return undefined
  const by = r.by && r.by.length > 0 ? r.by.join('; ') : undefined
  const more = r.by && r.by.length > 1 ? ` +${String(r.by.length - 1)}` : ''
  switch (r.onAir) {
    case 'main':
      return { text: 'ON MAIN', tone: 'neutral', marked: false, title: 'The service is carried by its main', sentence: 'On main' }
    case 'backup': {
      const mode = r.mode ? ` (${r.mode})` : ''
      return {
        text: 'ON BACKUP',
        tone: abnormal ? 'warning' : 'info',
        marked: true,
        title: abnormal
          ? `The service runs on a backup and by its configuration it should return to the main${mode}. It is the same service, not another channel`
          : `The service runs on a backup${mode}; that is how this mode works. It is the same service, not another channel`,
        ...(r.by && r.by[0] !== undefined && { by: r.by[0] + more }),
        sentence: `On backup${by ? `: ${by}` : ''}`,
      }
    }
    case 'alternate':
      return { text: 'ON ALTERNATE', tone: 'info', marked: true, title: 'A program-switching alternate is on air: another programme, a deliberate switch', sentence: 'On an alternate programme' }
    default:
      // Only a reported switch can be unknown (its data is stale). The URLs of a source never say which one is in use: that is no state.
      if (!r.layers.some((l) => l.level !== 'input_url' && l.onAir === 'unknown')) return undefined
      return { text: 'ON AIR: UNKNOWN', tone: 'unknown', marked: true, title: 'The device does not say which input carries the service', sentence: 'The carrying input is not known' }
  }
}

export interface DeviceChipModel {
  name: string
  /** "main on air", "standby", "backup on air", "main standby". */
  state: string
  /** "backup input" when the device takes its backup input; empty otherwise. */
  input: string
  /** The device's own health word (OK is not shown). */
  health: ReturnType<typeof asHealth>
  healthLabel: string
  standby: boolean
  title: string
}

const INPUT_WORD: Partial<Record<OnAir, string>> = { backup: 'backup input', alternate: 'alternate input' }

/** One device of the header: "MUX 01 · main on air · WARNING", "MUX 02 · standby · WARNING". Each device says its own state. */
export function deviceChip(d: ProtectionDevice): DeviceChipModel {
  const state = d.carrying ? `${d.role} on air` : d.role === 'backup' ? 'standby' : 'main standby'
  const input = (d.input && INPUT_WORD[d.input]) ?? ''
  const health = asHealth(d.health)
  const legs = (d.legs ?? []).map((l) => `${l.role}${l.index > 0 ? ` #${String(l.index)}` : ''}${l.label ? ` ${l.label}` : ''}: ${l.carrying ? 'carrying' : 'standby'}, ${l.health}`)
  const lines = [`${d.name}: ${state}${input ? `, ${input}` : ''}, ${HEALTH_META[health].label}`, ...(d.reachable ? [] : ['The device cannot be reached']), ...legs]
  return { name: d.name, state, input, health, healthLabel: HEALTH_META[health].label, standby: !d.carrying, title: lines.join('\n') }
}

/** The one-line summary for screen readers and the tooltip of a list row. */
export function protectionSentence(r: ServiceRedundancy, abnormal = false): string {
  const p = protectionChip(r)
  const a = onAirChip(r, abnormal)
  // An unknown on-air state is a header statement; a row says nothing of it.
  const parts = [p.text.toLowerCase(), ...(a && a.tone !== 'unknown' ? [a.sentence.toLowerCase()] : [])]
  const devices = r.devices.map((d) => deviceChip(d).title.split('\n')[0])
  return [parts.join(', '), ...devices].join('. ')
}

/** Does the row mark this service (a protection chip, and an on-backup marker when it is on one)? Not for a service without a backup. */
export const isProtectedRow = (s: Pick<ServiceSummary, 'redundancy'>): boolean => s.redundancy !== undefined && s.redundancy.status !== 'none'
