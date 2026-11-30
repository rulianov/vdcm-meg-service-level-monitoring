import { useQuery } from '@tanstack/react-query'
import { useRouter } from '@tanstack/react-router'
import { useCallback, useMemo, useSyncExternalStore } from 'react'
import { sessionQuery } from '@/api/session'
import { TAGS_KEY, UNTAGGED, describeSelection, formatTags, listSelection, normalizeTag, parseTags, titleScope } from '@/lib/deviceTags/filter'
import { isDevicesPath } from '@/lib/deviceTags/router'
import { saveStoredTags } from '@/lib/deviceTags/storage'

type Router = ReturnType<typeof useRouter>

/** Pathname and `tags` of the current location as one string, so that a snapshot is stable between changes. */
function key(router: Router | undefined): string {
  if (!router) return '[]'
  const { pathname, search } = router.state.location as { pathname: string; search: Record<string, unknown> }
  return JSON.stringify([pathname, parseTags(search[TAGS_KEY])])
}

export interface TagFilter {
  /** The selected tags from the URL (`none` = Untagged); empty for "All tags". */
  tags: readonly string[]
  /** Something is selected, whether or not this page applies it. */
  selected: boolean
  /** On a Devices page: the selection stays in the URL but the list shows every device. */
  onDevices: boolean
  /** The selection filters what this page shows. */
  applied: boolean
  /** The pill's text: "All tags", "Dallas", "Untagged", "lab +1". */
  label: string
  /** All selected tags, for a tooltip: "lab, dallas". */
  list: string
  /** For a sentence: "devices tagged Lab, Dallas +1", or "untagged devices". */
  scope: string
  /** The path being shown. */
  pathname: string
}

/** "devices tagged Lab", "devices tagged Lab, Dallas +1", "untagged devices". */
export function scopeOf(tags: readonly string[]): string {
  if (tags.length === 1 && tags[0] === UNTAGGED) return 'untagged devices'
  return `devices tagged ${titleScope(tags)}`
}

const NONE: TagFilter = { tags: [], selected: false, onDevices: false, applied: false, label: 'All tags', list: '', scope: 'all devices', pathname: '' }

/** The tag filter of the URL. Works without a router (a component rendered alone): then nothing is selected. */
export function useTagFilter(): TagFilter {
  const router = useRouter({ warn: false }) as Router | undefined
  const subscribe = useCallback(
    (notify: () => void) => (router ? router.subscribe('onResolved', notify) : () => undefined),
    [router],
  )
  const snapshot = useSyncExternalStore(subscribe, () => key(router), () => '[]')
  return useMemo(() => {
    const [pathname, tags] = JSON.parse(snapshot) as [string?, string[]?]
    if (pathname === undefined || tags === undefined) return NONE
    const onDevices = isDevicesPath(pathname)
    return {
      tags,
      selected: tags.length > 0,
      onDevices,
      applied: tags.length > 0 && !onDevices,
      label: describeSelection(tags),
      list: listSelection(tags),
      scope: scopeOf(tags),
      pathname,
    }
  }, [snapshot])
}

export interface TagActions {
  /** Select exactly these tags (empty: All). Pushes a history entry and remembers the choice for next time. */
  setTags: (tags: readonly string[]) => void
  /** Add one tag to the selection (no-op when it is in already). */
  add: (tag: string) => void
  /** Take one tag out of the selection. */
  remove: (tag: string) => void
  /** Add the tag, or take it out when it is selected. */
  toggle: (tag: string) => void
  /** "Show all devices". */
  clear: () => void
}

/** The actions on the tag filter. Each reads the router when called, so identities are stable. */
export function useTagActions(): TagActions {
  const router = useRouter({ warn: false }) as Router | undefined
  const user = useQuery({ ...sessionQuery, enabled: false }).data?.user.username ?? 'anonymous'
  return useMemo(() => {
    const current = (): string[] => (router ? parseTags((router.state.location.search as Record<string, unknown>)[TAGS_KEY]) : [])
    const setTags = (tags: readonly string[]) => {
      saveStoredTags(user, tags)
      if (!router) return
      const next = formatTags(tags)
      if (formatTags(current()) === next) return
      void router.navigate({
        to: '.',
        search: ((prev: Record<string, unknown>) => ({ ...prev, [TAGS_KEY]: next })) as never,
        resetScroll: false,
      })
    }
    const has = (tag: string) => current().some((t) => normalizeTag(t) === normalizeTag(tag))
    const add = (tag: string) => {
      if (!has(tag)) setTags([...current(), tag])
    }
    const remove = (tag: string) => {
      setTags(current().filter((t) => normalizeTag(t) !== normalizeTag(tag)))
    }
    return {
      setTags,
      add,
      remove,
      toggle: (tag) => {
        if (has(tag)) remove(tag)
        else add(tag)
      },
      clear: () => {
        setTags([])
      },
    }
  }, [router, user])
}
