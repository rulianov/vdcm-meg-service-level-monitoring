import {
  HA_DISMISS_NOTE_MAX,
  type HaDismissedSuggestion,
  type HaGroup,
  type HaGroupCreateRequest,
  type HaGroupUpdateRequest,
  type HaMemberSpec,
  type HaSuggestion,
  type HaSuggestionConfirmRequest,
} from '@/api/haGroups'
import type { Vdcm } from '@/api/vdcms'
import { hasRole, type Role } from '@/domain/roles'

/**
 * `GET|POST /ha-groups`, `PATCH|DELETE /ha-groups/{id}`, `GET /ha-groups/suggestions` and
 * `POST /ha-groups/suggestions/{id}/confirm`, `POST /ha-groups/suggestions/{id}/dismiss`, `GET /ha-groups/suggestions/dismissed` and
 * `DELETE /ha-groups/suggestions/dismissed/{id}` of the monitor (internal/correlation/http.go; docs/DESIGN_HA_SINGLE_PLACE.md).
 * Only answers when the test gives `haGroups`, so the notification pickers keep using the list of `fakeNotifyApi` otherwise.
 *
 * A change of membership also moves the devices' `ha` (groupId, role, groupName, groupType, state), as the server's one
 * membership function does. A group is checked like `correlation.ValidateGroup`: a pair has one main and one backup and no
 * member or spare; a device is in one group at most.
 */
export interface FakeHaGroupsEnv {
  role: Role
  unauthorized: () => boolean
  vdcms: () => Vdcm[]
}

const problem = (status: number, detail: string) =>
  new Response(JSON.stringify({ title: String(status), status, detail }), {
    status,
    headers: { 'Content-Type': 'application/problem+json' },
  })

export function haGroupFixture(patch: Partial<HaGroup> & { id: string }): HaGroup {
  return {
    name: `group-${patch.id}`,
    type: 'pair',
    mode: 'active_standby',
    detected: false,
    members: [],
    spares: 0,
    spareTotal: 1,
    activeLegs: [],
    ...patch,
  }
}

const validMembers = (type: string, members: HaMemberSpec[]): string | undefined => {
  const roles = type === 'pair' ? ['main', 'backup'] : ['main', 'backup', 'member', 'spare']
  if (members.some((m) => !roles.includes(m.role)))
    return type === 'pair'
      ? 'invalid HA group: a pair uses the roles main and backup'
      : 'invalid HA group: role must be main, backup, member or spare'
  if (type === 'pair' && (members.filter((m) => m.role === 'main').length > 1 || members.filter((m) => m.role === 'backup').length > 1)) {
    return 'invalid HA group: a pair has one main and one backup'
  }
  return undefined
}

export function createHaGroupsApi(initial: HaGroup[] | undefined, env: FakeHaGroupsEnv, initialSuggestions: HaSuggestion[] = []) {
  const groups: HaGroup[] = structuredClone(initial ?? [])
  const suggestions: HaSuggestion[] = structuredClone(initialSuggestions)
  /** Dismissed suggestions: the server never proposes them again, whatever their evidence, until they are restored. */
  const dismissed: HaDismissedSuggestion[] = []
  const stash = new Map<string, HaSuggestion>()
  let next = 1

  /** The one membership function: the group's members and the devices' `ha` always agree. */
  function setMembers(group: HaGroup, members: HaMemberSpec[]) {
    for (const v of env.vdcms()) {
      if (v.ha.groupId === group.id && !members.some((m) => m.vdcmId === v.id)) {
        v.ha = { groupId: null, role: 'standalone', state: 'standalone' }
      }
    }
    group.members = members.map((m) => {
      const v = env.vdcms().find((x) => x.id === m.vdcmId)
      if (v) v.ha = { groupId: group.id, role: m.role, groupName: group.name, groupType: group.type, state: 'member' }
      return { vdcmId: m.vdcmId, name: v?.name ?? m.vdcmId, role: m.role, active: null, reachable: true, state: 'unknown' as const }
    })
    // Devices that are in a group are not proposed again.
    for (let i = suggestions.length - 1; i >= 0; i--) {
      if (suggestions[i]?.members.some((m) => members.some((x) => x.vdcmId === m.vdcmId))) suggestions.splice(i, 1)
    }
  }
  const takenElsewhere = (members: HaMemberSpec[], groupId?: string) =>
    members.find((m) => {
      const g = env.vdcms().find((x) => x.id === m.vdcmId)?.ha.groupId
      return g !== null && g !== undefined && g !== groupId
    })
  return {
    groups,
    suggestions,
    dismissed,
    handle(method: string, path: string, body: unknown): Response | null {
      if (initial === undefined || !/^\/ha-groups(\/|$)/.test(path)) return null
      if (env.unauthorized()) return problem(401, 'authentication required')
      const id = path.split('/').filter(Boolean)[1]
      if (method === 'GET' && id === undefined) return Response.json({ items: groups, total: groups.length })
      if (!hasRole(env.role, 'engineer')) return problem(403, 'your role does not allow this action')
      if (id === 'suggestions') {
        const [, , sid, action] = path.split('/').filter(Boolean)
        if (method === 'GET' && sid === undefined) return Response.json({ items: suggestions, total: suggestions.length })
        if (sid === 'dismissed') {
          if (method === 'GET' && action === undefined) return Response.json({ items: dismissed, total: dismissed.length })
          if (method !== 'DELETE' || action === undefined) return problem(405, 'method not allowed')
          const at = dismissed.findIndex((d) => d.id === action)
          if (at < 0) return problem(404, 'no such dismissed suggestion')
          dismissed.splice(at, 1)
          const back = stash.get(action)
          if (back) suggestions.push(back)
          stash.delete(action)
          return new Response(null, { status: 204 })
        }
        const found = suggestions.find((x) => x.id === sid)
        if (method === 'POST' && action === 'dismiss') {
          if (!found) return problem(404, 'no such suggestion')
          const note = ((body ?? {}) as { note?: string }).note ?? ''
          if (note.length > HA_DISMISS_NOTE_MAX) return problem(422, `note: at most ${HA_DISMISS_NOTE_MAX} characters`)
          dismissed.unshift({
            id: found.id,
            members: found.members.map((m) => ({ vdcmId: m.vdcmId, name: m.name })),
            note,
            dismissedBy: 'tester',
            dismissedAt: '2026-11-14T10:00:00Z',
          })
          stash.set(found.id, found)
          suggestions.splice(suggestions.indexOf(found), 1)
          return Response.json(dismissed[0])
        }
        if (method !== 'POST' || action !== 'confirm') return problem(405, 'method not allowed')
        if (!found) return problem(404, 'no such suggestion')
        const b = (body ?? {}) as HaSuggestionConfirmRequest
        const name = b.name ?? found.members.map((m) => m.name).join(' + ')
        if (groups.some((g) => g.name === name)) return problem(409, 'an HA group with this name exists')
        const members = found.members.map((m, i) => ({
          vdcmId: m.vdcmId,
          role: m.role || (found.type === 'pair' ? (i === 0 ? 'main' : 'backup') : 'member'),
        }))
        const created = haGroupFixture({ id: `new${next++}`, name, type: found.type, mode: b.mode ?? 'active_standby' })
        setMembers(created, members)
        groups.push(created)
        return Response.json(created, { status: 201 })
      }
      if (method === 'POST' && id === undefined) {
        const b = body as HaGroupCreateRequest
        if (b.mode === 'active_active' && b.type !== 'pair')
          return problem(422, 'invalid HA group: only a pair (1:1) can be active_active; a pool is always active_standby')
        if (groups.some((g) => g.name === b.name)) return problem(409, 'an HA group with this name exists')
        const invalid = validMembers(b.type, b.members)
        if (invalid) return problem(422, invalid)
        const taken = takenElsewhere(b.members)
        if (taken) return problem(409, `device ${taken.vdcmId} is already in an HA group`)
        const created = haGroupFixture({ id: `new${next++}`, name: b.name, type: b.type, mode: b.mode ?? 'active_standby' })
        setMembers(created, b.members)
        groups.push(created)
        return Response.json(created, { status: 201 })
      }
      const group = groups.find((g) => g.id === id)
      if (!group) return problem(404, 'no such HA group')
      if (method === 'PATCH') {
        const b = body as HaGroupUpdateRequest
        if (b.mode !== undefined && !['active_standby', 'active_active'].includes(b.mode))
          return problem(422, 'invalid HA group: mode must be active_standby or active_active')
        if (b.mode === 'active_active' && group.type !== 'pair')
          return problem(422, 'invalid HA group: only a pair (1:1) can be active_active; a pool is always active_standby')
        if (b.name !== undefined && groups.some((g) => g !== group && g.name === b.name))
          return problem(409, 'an HA group with this name exists')
        if (b.members !== undefined) {
          const invalid = validMembers(group.type, b.members)
          if (invalid) return problem(422, invalid)
          const taken = takenElsewhere(b.members, group.id)
          if (taken) return problem(409, `device ${taken.vdcmId} is already in an HA group`)
        }
        if (b.name !== undefined) group.name = b.name
        if (b.members !== undefined) setMembers(group, b.members)
        else if (b.name !== undefined)
          group.members.forEach((m) => {
            const v = env.vdcms().find((x) => x.id === m.vdcmId)
            if (v) v.ha.groupName = group.name
          })
        if (b.mode !== undefined) {
          group.mode = b.mode
          if (b.mode === 'active_active') delete group.modeHint
        }
        return Response.json(group)
      }
      if (method === 'DELETE') {
        setMembers(group, [])
        groups.splice(groups.indexOf(group), 1)
        return new Response(null, { status: 204 })
      }
      return problem(405, 'method not allowed')
    },
  }
}
