import { OVERVIEW_FAMILIES } from '../overview'

/*
 * The charts of the Summary's "Service overview" can be hidden like the charts of a section. They have no panel id from the
 * server, so they get one here: `overview:<family>`. This is also what the display preferences list under "Summary".
 */

export const overviewId = (family: string): string => `overview:${family}`

export const OVERVIEW_PANELS: readonly { id: string; title: string }[] = OVERVIEW_FAMILIES.map((f) => ({ id: f.id, title: f.title }))

/** What the explorer lends to the Summary it holds: which overview charts the reader hid, and the means to hide one or fold the block. */
export interface SummaryApi {
  /** Ids (`overview:<family>`) that are not drawn. */
  hidden: ReadonlySet<string>
  hide: (id: string) => void
  /** The "Service overview" block is open (the reader can fold it). */
  overviewOpen: boolean
  setOverviewOpen: (open: boolean) => void
}

/** A chart of the overview that exists for this service, for the Hidden list. */
export interface SummaryChart {
  id: string
  title: string
}
