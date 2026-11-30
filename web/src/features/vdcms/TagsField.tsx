import { useQuery } from '@tanstack/react-query'
import { useId } from 'react'
import { deviceTagsQuery, TAG_LIMITS } from '@/api/deviceTags'
import { cn } from '@/lib/cn'
import { normalizeTag } from '@/lib/deviceTags/filter'
import { FieldFrame, control, describedBy } from './fields'
import { parseTags } from './formState'

/** The most suggestions listed at once. */
const MAX_SUGGESTIONS = 8

interface TagsFieldProps {
  /** The tags as typed: separated by commas. */
  value: string
  onChange: (value: string) => void
  error?: string
  className?: string
}

/**
 * The Tags input of the device form: free text separated by commas, with the tags other devices carry offered below it
 * (from `GET /device-tags`, as the server spells them). Choosing one completes the word being typed. A tag exists as soon as
 * a device carries it, so typing a new one is all it takes to create it.
 */
export function TagsField({ value, onChange, error, className }: TagsFieldProps) {
  const id = useId()
  const known = useQuery(deviceTagsQuery())
  const hint = `Separate with commas. Up to ${TAG_LIMITS.perDevice} tags of ${TAG_LIMITS.length} characters; upper and lower case are the same tag.`

  const cut = value.lastIndexOf(',')
  const entered = parseTags(cut < 0 ? '' : value.slice(0, cut))
  const word = normalizeTag(cut < 0 ? value : value.slice(cut + 1))
  const suggestions = (known.data?.tags ?? [])
    .filter((t) => !entered.some((e) => normalizeTag(e) === normalizeTag(t.tag)))
    .filter((t) => word === '' || normalizeTag(t.tag).includes(word))
    .slice(0, MAX_SUGGESTIONS)

  return (
    <FieldFrame id={id} label="Tags" hint={hint} error={error} className={className}>
      <input
        id={id}
        type="text"
        value={value}
        onChange={(e) => {
          onChange(e.target.value)
        }}
        aria-invalid={error !== undefined}
        aria-describedby={describedBy(id, hint, error)}
        autoComplete="off"
        autoCapitalize="off"
        spellCheck={false}
        className={control}
      />
      {suggestions.length > 0 && (
        <div role="group" aria-label="Tags other devices carry" className="flex flex-wrap items-center gap-1.5">
          <span className="text-data text-fg-2">In use:</span>
          {suggestions.map((t) => (
            <button
              key={t.tag}
              type="button"
              title={`${t.devices} ${t.devices === 1 ? 'device' : 'devices'}`}
              onClick={() => {
                onChange(`${[...entered, t.tag].join(', ')}, `)
              }}
              className={cn('inline-flex items-center gap-1 rounded-chip border border-line bg-surface px-1.5 py-0.5 text-data hover:bg-raised')}
            >
              {t.tag}
              <span className="num text-fg-2">{t.devices}</span>
            </button>
          ))}
        </div>
      )}
    </FieldFrame>
  )
}
