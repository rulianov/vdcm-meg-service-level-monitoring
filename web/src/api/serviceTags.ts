import { queryOptions, type QueryClient } from '@tanstack/react-query'
import { apiFetch } from './client'
import { serviceKeys, type ServiceDetail } from './services'

/*
 * Service tags API: `GET /service-tags` lists the tags the services carry (grouped without regard to case, the server picks
 * the spelling) with how many services carry each; `PATCH /services/{id}` with `{ tags }` replaces the tags of a service
 * (engineer or admin). A merged service keeps its tags on every member, and `{id}` can be any member's id.
 */

export interface ServiceTagCount {
  /** Display spelling, chosen by the server. */
  tag: string
  services: number
}

export const serviceTagKeys = {
  all: ['service-tags'] as const,
  list: () => ['service-tags', 'list'] as const,
}

export const serviceTagsQuery = () =>
  queryOptions({
    queryKey: serviceTagKeys.list(),
    queryFn: ({ signal }) => apiFetch<{ tags: ServiceTagCount[] | null }>('/service-tags', { signal }),
    // A Go nil slice is null. Most used first, as the suggestions list them.
    select: (d): ServiceTagCount[] => [...(d.tags ?? [])].sort((a, b) => b.services - a.services || a.tag.localeCompare(b.tag)),
    staleTime: 30_000,
  })

export interface SavedServiceTags {
  /** The canonical id of the service. */
  id: string
  tags: string[]
}

export const saveServiceTags = (id: string, tags: readonly string[], csrfToken: string) =>
  apiFetch<SavedServiceTags>(`/services/${encodeURIComponent(id)}`, { method: 'PATCH', body: { tags }, csrfToken })

/** Every cached detail of this service (the canonical id and any member id the page was opened with). */
function detailsOf(queryClient: QueryClient, canonicalId: string) {
  return queryClient
    .getQueriesData<ServiceDetail>({ queryKey: [...serviceKeys.all, 'detail'] })
    .filter(([, data]) => data?.service.id === canonicalId)
}

/**
 * Puts `tags` on the cached details of the service and returns what undoes it. Used for the optimistic update of a save:
 * the caller restores the snapshot when the server refuses.
 */
export function setCachedServiceTags(queryClient: QueryClient, canonicalId: string, tags: readonly string[]): () => void {
  const before = detailsOf(queryClient, canonicalId)
  for (const [key, data] of before) {
    if (data) queryClient.setQueryData<ServiceDetail>(key, { ...data, service: { ...data.service, tags: [...tags] } })
  }
  return () => {
    for (const [key, data] of before) queryClient.setQueryData(key, data)
  }
}
