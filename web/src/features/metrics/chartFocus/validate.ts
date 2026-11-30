/*
 * The validation of what the address says about the focus view, apart from the chart ids themselves (ids.ts), so that the search
 * validators of the pages can use it without loading the charts.
 */

const MAX_ID = 200

/** A `?focus=` value or a path segment that can be a chart id: short text, never taken as anything else. */
export function validFocusId(v: unknown): string | undefined {
  return typeof v === 'string' && v.trim() !== '' && v.length <= MAX_ID ? v.trim() : undefined
}
