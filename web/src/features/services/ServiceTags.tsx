import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Pencil, X } from 'lucide-react'
import { useEffect, useId, useRef, useState, type KeyboardEvent } from 'react'
import { ApiError } from '@/api/client'
import { saveServiceTags, serviceTagKeys, setCachedServiceTags } from '@/api/serviceTags'
import { serviceKeys, type ServiceSummary } from '@/api/services'
import { useSession } from '@/api/session'
import { Button } from '@/components/ui/Button'
import { hasRole } from '@/domain/roles'
import { cn } from '@/lib/cn'
import { SERVICE_TAG_LIMITS, addTag, normaliseTags, sameTagList } from '@/lib/serviceTags'
import { useTagSuggest } from './tagSuggest'

const chip = 'inline-flex max-w-48 items-center gap-1 rounded-chip border border-line bg-surface px-1.5 py-0.5 text-data text-fg'

/** The server's words for a refused or failed save: its message for the `tags` field, else what it said. */
export function saveTagsError(error: unknown): string {
  if (!(error instanceof ApiError)) return 'Could not reach the monitor to save the tags.'
  if (error.status === 403) return 'Your role does not allow you to change service tags.'
  const field = error.problem?.errors?.find((e) => e.field === 'tags') ?? error.problem?.errors?.[0]
  if (field) return field.message
  return error.status === 400 ? error.message : `Could not save the tags: ${error.message}`
}

interface EditorProps {
  initial: readonly string[]
  /** Why the last save failed: the editor opens again with what was typed and says so. */
  error: string | null
  /** How many services get these tags (a merged service puts them on every member). */
  services: number
  onSave: (tags: string[]) => void
  onCancel: () => void
}

/**
 * The inline editor: chips with a × each, a text field that takes a tag on Enter or a comma, Backspace on the empty field
 * takes the last one back, Escape leaves without saving. Suggestions are the tags other services carry. The changes are
 * kept here until Save (or Enter on the empty field).
 */
function Editor({ initial, error, services, onSave, onCancel }: EditorProps) {
  const id = useId()
  const inputRef = useRef<HTMLInputElement>(null)
  const [tags, setTags] = useState<string[]>(() => [...initial])
  const [draft, setDraft] = useState('')
  const [refused, setRefused] = useState<string | null>(null)

  useEffect(() => {
    inputRef.current?.focus()
  }, [])

  const suggest = useTagSuggest({
    draft,
    taken: tags,
    onPick: (tag) => {
      add(tag)
    },
  })

  /** Adds one typed tag; false when it breaks a limit (the reason is shown). */
  function add(raw: string): boolean {
    const result = addTag(tags, raw)
    if ('problem' in result) {
      setRefused(result.problem)
      return false
    }
    setRefused(null)
    setTags(result.tags)
    setDraft('')
    return true
  }

  function type(value: string) {
    suggest.typed()
    setRefused(null)
    if (!value.includes(',')) {
      setDraft(value)
      return
    }
    // A comma ends a tag; pasted text with several commas gives several tags. The last piece stays in the field.
    const pieces = value.split(',')
    const rest = pieces.pop() ?? ''
    let next = tags
    for (const [i, piece] of pieces.entries()) {
      const result = addTag(next, piece)
      if ('problem' in result) {
        setTags(next)
        setDraft([...pieces.slice(i), rest].join(', '))
        return
      }
      next = result.tags
    }
    setTags(next)
    setDraft(rest.trimStart())
  }

  function submit() {
    let final = tags
    if (draft.trim() !== '') {
      const result = addTag(tags, draft)
      if ('problem' in result) {
        setRefused(result.problem)
        return
      }
      final = result.tags
    }
    onSave(final)
  }

  function onInputKeyDown(e: KeyboardEvent<HTMLInputElement>) {
    if (suggest.onKeyDown(e)) return
    if (e.key === 'Enter') {
      e.preventDefault()
      if (draft.trim() !== '') add(draft)
      else submit() // Enter on the empty field saves
    } else if (e.key === 'Backspace' && draft === '' && tags.length > 0) {
      e.preventDefault()
      setTags(tags.slice(0, -1))
      setRefused(null)
    }
  }

  // The problem with what is typed now, said as it is typed (too long, or no room), and the one of the last attempt.
  const typed = draft.trim() === '' ? undefined : addTag(tags, draft)
  const problem = refused ?? (typed && 'problem' in typed ? typed.problem : null)
  const hint = `Enter or a comma adds a tag, Backspace takes the last one back, Escape cancels. Up to ${String(SERVICE_TAG_LIMITS.perService)} tags of ${String(SERVICE_TAG_LIMITS.length)} characters; upper and lower case are the same tag.${services > 1 ? ` The tags go on all ${String(services)} services of this merged service.` : ''}`

  return (
    // Escape is handled on the field, the chips' buttons and Save (all real controls); this only listens for it on the way up.
    // eslint-disable-next-line jsx-a11y/no-noninteractive-element-interactions
    <div
      role="group"
      aria-label="Edit service tags"
      className="flex w-full max-w-xl flex-col gap-1"
      onKeyDown={(e) => {
        if (e.key === 'Escape') {
          e.preventDefault()
          onCancel()
        }
      }}
    >
      <div className="flex flex-wrap items-center gap-1 rounded-card border border-line bg-canvas p-1 focus-within:border-accent">
        {tags.map((t) => (
          <span key={t} className={chip}>
            <span className="truncate" title={t}>
              {t}
            </span>
            <button
              type="button"
              aria-label={`Remove ${t}`}
              onClick={() => {
                setTags(tags.filter((x) => x !== t))
                setRefused(null)
                inputRef.current?.focus()
              }}
              className="inline-flex shrink-0 rounded-chip text-fg-2 hover:text-fg"
            >
              <X aria-hidden="true" className="size-3" />
            </button>
          </span>
        ))}
        <div className="relative min-w-28 flex-1">
          <input
            ref={inputRef}
            type="text"
            aria-label="Add a service tag"
            value={draft}
            placeholder={tags.length === 0 ? 'Add a tag' : ''}
            autoComplete="off"
            autoCapitalize="off"
            spellCheck={false}
            aria-invalid={problem !== null}
            aria-describedby={`${id}-hint${problem !== null ? ` ${id}-problem` : ''}`}
            {...suggest.inputProps}
            onChange={(e) => {
              type(e.target.value)
            }}
            onKeyDown={onInputKeyDown}
            className="w-full bg-transparent px-1 py-0.5 text-fg placeholder:text-fg-muted focus:outline-none"
          />
          {suggest.listbox}
        </div>
      </div>
      <p id={`${id}-hint`} className="text-data text-fg-2">
        {hint}
      </p>
      {problem !== null && (
        <p id={`${id}-problem`} role="status" className="text-data text-state-alarm">
          {problem}
        </p>
      )}
      {error !== null && (
        <p role="alert" className="text-data text-state-alarm">
          {error}
        </p>
      )}
      <div className="flex gap-2">
        <Button variant="primary" onClick={submit}>
          Save
        </Button>
        <Button onClick={onCancel}>Cancel</Button>
      </div>
    </div>
  )
}

/**
 * The service tags of a service in its header: chips for everyone, and for an engineer or admin an inline editor behind an
 * Edit button. A save shows the new tags at once and goes back to the old ones, with the server's message, when it is refused.
 * Service tags are the ones put on the service; the tags of the devices it runs on are a different thing, with their own label.
 */
export function ServiceTags({ service }: { service: ServiceSummary }) {
  const session = useSession()
  const queryClient = useQueryClient()
  const canEdit = hasRole(session.role, 'engineer')
  const labelId = useId()
  const editButton = useRef<HTMLButtonElement>(null)
  const [editing, setEditing] = useState(false)
  const [failure, setFailure] = useState<{ tags: string[]; message: string } | null>(null)
  const wasEditing = useRef(false)

  const save = useMutation({
    mutationFn: (tags: string[]) => saveServiceTags(service.id, tags, session.csrfToken),
    onMutate: async (tags) => {
      await queryClient.cancelQueries({ queryKey: [...serviceKeys.all, 'detail'] })
      return { undo: setCachedServiceTags(queryClient, service.id, tags) }
    },
    onSuccess: (saved) => {
      setCachedServiceTags(queryClient, saved.id, saved.tags)
    },
    onError: (error, tags, context) => {
      context?.undo()
      setFailure({ tags, message: saveTagsError(error) })
      setEditing(true)
    },
    onSettled: () => {
      void queryClient.invalidateQueries({ queryKey: serviceKeys.all })
      void queryClient.invalidateQueries({ queryKey: serviceTagKeys.all })
    },
  })

  // Back on the Edit button when the editor closes, so the keyboard does not start over from the top of the page.
  useEffect(() => {
    if (wasEditing.current && !editing) editButton.current?.focus()
    wasEditing.current = editing
  }, [editing])

  const shown = save.isPending ? save.variables : service.tags

  if (canEdit && editing) {
    return (
      <Editor
        key={failure?.message ?? 'edit'}
        initial={failure?.tags ?? service.tags}
        error={failure?.message ?? null}
        services={service.memberCount}
        onCancel={() => {
          setFailure(null)
          setEditing(false)
        }}
        onSave={(tags) => {
          setFailure(null)
          setEditing(false)
          if (sameTagList(normaliseTags(tags), service.tags)) return
          save.mutate(tags)
        }}
      />
    )
  }
  if (!canEdit && shown.length === 0) return null
  return (
    <span className="inline-flex flex-wrap items-center gap-1.5" aria-busy={save.isPending}>
      <span id={labelId}>Service tags</span>
      {shown.length > 0 ? (
        <ul aria-labelledby={labelId} className={cn('inline-flex flex-wrap gap-1', save.isPending && 'opacity-70')}>
          {shown.map((t) => (
            <li key={t} className={chip}>
              <span className="truncate" title={t}>
                {t}
              </span>
            </li>
          ))}
        </ul>
      ) : (
        <span className="text-fg-muted">none</span>
      )}
      {canEdit && (
        <button
          ref={editButton}
          type="button"
          aria-disabled={save.isPending}
          aria-label={shown.length > 0 ? 'Edit service tags' : 'Add service tags'}
          onClick={() => {
            if (save.isPending) return
            setFailure(null)
            setEditing(true)
          }}
          className="inline-flex items-center gap-1 rounded-chip px-1 text-accent hover:underline aria-disabled:opacity-50"
        >
          <Pencil aria-hidden="true" className="size-3" />
          {shown.length > 0 ? 'Edit' : 'Add tags'}
        </button>
      )}
    </span>
  )
}
