import { queryOptions } from '@tanstack/react-query'
import { apiFetch } from './client'

/*
 * Device tags API (`GET /api/v1/device-tags`): the tags the devices carry, grouped without regard to case (the server
 * picks the spelling shown), with how many devices carry each, and how many carry none. Read-only: a tag exists when a
 * device carries it, so it is created by typing it into a device's Tags field and goes away with its last device.
 */

export interface DeviceTag {
  /** Display spelling, chosen by the server. */
  tag: string
  /** Live (not removed) devices that carry it. */
  devices: number
}

export interface DeviceTagList {
  /** Sorted by the server. */
  tags: DeviceTag[]
  /** Live devices without any tag. */
  untagged: number
}

export const deviceTagKeys = {
  all: ['device-tags'] as const,
  list: () => ['device-tags', 'list'] as const,
}

export const deviceTagsQuery = () =>
  queryOptions({
    queryKey: deviceTagKeys.list(),
    queryFn: ({ signal }) => apiFetch<DeviceTagList>('/device-tags', { signal }),
    staleTime: 30_000,
  })

/** The limits the server puts on the tags of one device (400 with a message beyond them). */
export const TAG_LIMITS = { perDevice: 20, length: 40 } as const
