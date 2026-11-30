import { apiFetch } from './client'

/*
 * Bulk acknowledge of incidents and alarms (docs/API_SPEC.md §3.4, internal/query/ackbulk.go). Operator and above.
 * One request is one transaction; what cannot be acknowledged is reported per id, never silently dropped.
 */

export type AckKind = 'incident' | 'alarm'

/** The most ids one request may carry. */
export const MAX_BULK_ACK = 200

export type BulkStatus = 'acknowledged' | 'already_acknowledged' | 'ended' | 'not_found'

export interface BulkItem {
  id: string
  status: BulkStatus
  message?: string
}

export interface BulkCounts {
  requested: number
  acknowledged: number
  alreadyAcknowledged: number
  /** A resolved incident, a cleared alarm. */
  ended: number
  notFound: number
}

export interface BulkResponse {
  results: BulkItem[]
  counts: BulkCounts
  acknowledged: string[]
  alreadyAcknowledged: string[]
  skipped: string[]
  /** Only for acknowledge-by-filter: how many the filter matched. */
  matching?: number
}

const base = (kind: AckKind) => (kind === 'incident' ? '/incidents' : '/alarms')

export const ackBulk = (kind: AckKind, ids: readonly string[], comment: string | undefined, csrfToken: string) =>
  apiFetch<BulkResponse>(`${base(kind)}/ack`, { method: 'POST', body: { ids, ...(comment && { comment }) }, csrfToken })

/** The query parameters of the list, each with its values: what the server evaluates again. */
export type MatchFilter = Record<string, string[]>

export interface MatchPreview {
  matching: number
  limit: number
  /** More than `limit` match: the server refuses; narrow the filters. */
  tooMany: boolean
  /** What the operator has to type to confirm, `ACK <matching>`. */
  confirmPhrase: string
  sample: { id: string; title: string }[]
}

export const previewAckMatching = (kind: AckKind, filter: MatchFilter, csrfToken: string, signal?: AbortSignal) =>
  apiFetch<MatchPreview>(`${base(kind)}/ack-matching`, { method: 'POST', body: { filter, dryRun: true }, csrfToken, ...(signal && { signal }) })

export const ackMatching = (
  kind: AckKind,
  filter: MatchFilter,
  expectedCount: number,
  confirm: string,
  comment: string | undefined,
  csrfToken: string,
) =>
  apiFetch<BulkResponse>(`${base(kind)}/ack-matching`, {
    method: 'POST',
    body: { filter, expectedCount, confirm, ...(comment && { comment }) },
    csrfToken,
  })

export const bulkKeys = {
  preview: (kind: AckKind, filter: MatchFilter) => ['ack-matching', kind, filter] as const,
}

/** What the report shows per id: the server's statuses, and `not_sent` for ids a failed request never reached. */
export type ReportStatus = BulkStatus | 'not_sent'

export interface ReportItem {
  id: string
  status: ReportStatus
  message?: string
}

export interface ChunkedAck {
  results: ReportItem[]
  /** Set when a request failed: the ids after it were not sent, those before it were acknowledged as reported. */
  error?: unknown
}

/**
 * Acknowledges any number of ids in requests of at most MAX_BULK_ACK, one after the other. Each request is its own
 * transaction. If one fails, the ids that were not sent are reported as such with the error, never dropped.
 */
export async function ackBulkChunked(kind: AckKind, ids: readonly string[], comment: string | undefined, csrfToken: string): Promise<ChunkedAck> {
  const results: ReportItem[] = []
  for (let at = 0; at < ids.length; at += MAX_BULK_ACK) {
    const chunk = ids.slice(at, at + MAX_BULK_ACK)
    try {
      const res = await ackBulk(kind, chunk, comment, csrfToken)
      results.push(...res.results)
    } catch (error) {
      for (const id of ids.slice(at)) results.push({ id, status: 'not_sent' })
      return { results, error }
    }
  }
  return { results }
}
