import { useMutation, useQueryClient } from '@tanstack/react-query'
import { CircleCheck, FolderOpen, Pause, Upload, X } from 'lucide-react'
import { useId, useRef, useState } from 'react'
import { ApiError } from '@/api/client'
import { useSession } from '@/api/session'
import {
  deletePackage,
  formatBytes,
  upgradeKeys,
  uploadPackage,
  versionFromFileName,
  type Storage,
  type UpgradePackage,
  type UploadProgress,
} from '@/api/upgrade'
import { Button } from '@/components/ui/Button'

function errorText(e: unknown): string {
  if (e instanceof ApiError) return e.problem?.errors?.[0]?.message ?? e.message
  return e instanceof Error ? e.message : 'Could not reach the monitor.'
}

const isAbort = (e: unknown) => typeof e === 'object' && e !== null && (e as { name?: unknown }).name === 'AbortError'

/** Where "New upgrade" starts; the done state of an upload points there. */
export const NEW_UPGRADE_ID = 'new-upgrade'

export interface PackageUploadProps {
  storage: Storage
  packages: UpgradePackage[]
  /** The user wants an incomplete upload gone (the page asks for confirmation and deletes it). */
  onDiscard: (p: UpgradePackage) => void
}

/**
 * The package upload (docs/DESIGN_VDCM_UPGRADE.md §6). Two steps, each with one obvious button: "Choose installer file…"
 * opens the system file picker (the native input is hidden: it renders as plain text and nobody sees it is clickable),
 * then "Upload" sends it. Choosing a file does not start the upload: the version and the SHA-256 are entered first and a
 * 3 GB transfer should begin on a deliberate click. A stopped upload (Pause, a dropped connection, a reload) stays on the
 * monitor and continues from where it stopped when the same file is chosen again.
 */
export function PackageUpload({ storage, packages, onDiscard }: PackageUploadProps) {
  const ids = useId()
  const session = useSession()
  const queryClient = useQueryClient()
  const fileRef = useRef<HTMLInputElement>(null)
  const [file, setFile] = useState<File | undefined>(undefined)
  const [sha, setSha] = useState('')
  const [version, setVersion] = useState('')
  const [versionTyped, setVersionTyped] = useState(false)
  const [progress, setProgress] = useState<UploadProgress | undefined>(undefined)
  const [cancelled, setCancelled] = useState<'deleted' | 'kept' | undefined>(undefined)
  const abort = useRef<AbortController | undefined>(undefined)
  const cancelling = useRef(false)

  const partials = packages.filter((p) => p.state === 'uploading')
  const resumable = file === undefined ? undefined : partials.find((p) => p.fileName === file.name && p.sizeBytes === file.size)
  const sameNameOtherSize = file !== undefined && resumable === undefined && partials.some((p) => p.fileName === file.name)

  const upload = useMutation({
    mutationFn: async () => {
      if (file === undefined) throw new Error('Choose a file first.')
      abort.current = new AbortController()
      const made: { id?: string } = {}
      try {
        return await uploadPackage(file, {
          csrfToken: session.csrfToken,
          sha256: sha.trim().toLowerCase(),
          version: version.trim(),
          ...(resumable !== undefined && { resumeId: resumable.id }),
          signal: abort.current.signal,
          onProgress: setProgress,
          onPackage: (p) => {
            made.id = p.id
          },
        })
      } catch (e) {
        // Cancel (not Pause): the part already sent is thrown away.
        if (cancelling.current && made.id !== undefined) {
          try {
            await deletePackage(made.id, session.csrfToken)
            setCancelled('deleted')
          } catch {
            setCancelled('kept')
          }
        } else if (cancelling.current) {
          setCancelled('deleted')
        }
        throw e
      }
    },
    onSettled: () => {
      void queryClient.invalidateQueries({ queryKey: upgradeKeys.packages })
      void queryClient.invalidateQueries({ queryKey: upgradeKeys.storage })
    },
    onSuccess: () => {
      setFile(undefined)
      setSha('')
      setVersion('')
      setVersionTyped(false)
      if (fileRef.current) fileRef.current.value = ''
    },
  })

  const uploading = upload.isPending
  const notZip = file !== undefined && !/\.zip$/i.test(file.name)
  const shaOK = sha.trim() === '' || /^[0-9a-fA-F]{64}$/.test(sha.trim())
  // A resumed upload already holds its first part on the disk, so only the rest has to fit.
  const stillNeeded = file === undefined ? 0 : file.size - (resumable?.receivedBytes ?? 0)
  const tooBig = file !== undefined && file.size > storage.maxPackageBytes
  const noRoom = file !== undefined && storage.freeBytes - stillNeeded < storage.minFreeBytes
  // The version and the checksum were given when a resumed upload started; they cannot change now.
  const shownVersion = resumable !== undefined ? (resumable.version ?? '') : version
  const shownSha = resumable !== undefined ? (resumable.expectedSha256 ?? '') : sha
  const needsVersion = resumable === undefined && version.trim() === ''

  const blocker =
    file === undefined
      ? 'Choose the installer file first.'
      : notZip
        ? 'Only a .zip installer can be uploaded.'
        : tooBig
          ? `The file is larger than the ${formatBytes(storage.maxPackageBytes)} the monitor accepts.`
          : noRoom
            ? 'Not enough free space on the package disk for this file. Delete old packages first.'
            : needsVersion
              ? 'Enter the version it installs.'
              : !shaOK
                ? 'A SHA-256 is 64 hexadecimal characters.'
                : undefined
  const canUpload = blocker === undefined && !uploading
  const hintId = `${ids}-hint`
  const paused = upload.isError && isAbort(upload.error) && cancelled === undefined
  const failed = upload.isError && !isAbort(upload.error)
  const done = upload.isSuccess ? upload.data : undefined
  const percent = progress !== undefined && progress.total > 0 ? Math.floor((100 * progress.sent) / progress.total) : 0

  const choose = (f: File | undefined) => {
    if (f === undefined) return
    setFile(f)
    setProgress(undefined)
    setCancelled(undefined)
    upload.reset()
    if (!versionTyped) setVersion(versionFromFileName(f.name))
  }

  return (
    <form
      aria-label="Upload a package"
      className="flex flex-col gap-3 rounded-card border border-line p-3"
      onSubmit={(e) => {
        e.preventDefault()
        if (canUpload) {
          cancelling.current = false
          setCancelled(undefined)
          upload.mutate()
        }
      }}
    >
      {/* Step 1: the file. The native input stays out of sight; this button is the way in (keyboard and screen reader too). */}
      <input
        ref={fileRef}
        type="file"
        accept=".zip,application/zip"
        aria-label="Installer file"
        tabIndex={-1}
        className="hidden"
        onChange={(e) => {
          choose(e.target.files?.[0])
          // So that choosing the same file again (after a Pause or a failure) still reports a change.
          e.target.value = ''
        }}
      />
      <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
        <Button
          variant={file === undefined ? 'primary' : 'secondary'}
          disabled={uploading}
          onClick={() => {
            fileRef.current?.click()
          }}
        >
          <FolderOpen className="size-4" aria-hidden="true" />
          {file === undefined ? 'Choose installer file…' : 'Choose another file…'}
        </Button>
        <p className="min-w-0 flex-1 basis-60 break-all" aria-live="polite">
          {file === undefined ? (
            <span className="text-fg-2">No file chosen. It is the .zip installer from the vendor software portal.</span>
          ) : (
            <>
              <span className="font-medium">{file.name}</span> <span className="num text-data text-fg-2">{formatBytes(file.size)}</span>
            </>
          )}
        </p>
      </div>

      {partials.length > 0 && file === undefined && !uploading && (
        <div role="status" className="flex flex-col gap-1 rounded-chip border border-state-warning px-2 py-1.5">
          <p>
            {partials.length === 1 ? 'An upload was not finished.' : `${partials.length} uploads were not finished.`} To continue, choose the same file again:
            the monitor keeps what it received and the upload goes on from there.
          </p>
          <ul className="flex flex-col gap-0.5">
            {partials.map((p) => (
              <li key={p.id} className="flex flex-wrap items-center gap-x-2">
                <span className="min-w-0 break-all font-medium">{p.fileName}</span>
                <span className="num text-data text-fg-2">
                  {formatBytes(p.receivedBytes)} of {formatBytes(p.sizeBytes)} received
                </span>
                <Button
                  variant="ghost"
                  aria-label={`Discard the partial upload of ${p.fileName}`}
                  onClick={() => {
                    onDiscard(p)
                  }}
                >
                  Discard
                </Button>
              </li>
            ))}
          </ul>
        </div>
      )}
      {resumable !== undefined && !uploading && (
        <p role="status" className="text-fg-2">
          This is the file of an unfinished upload: {formatBytes(resumable.receivedBytes)} of {formatBytes(resumable.sizeBytes)} is already on the monitor.
          Resume sends only the rest.
        </p>
      )}
      {sameNameOtherSize && !uploading && (
        <p role="status" className="text-fg-2">
          An unfinished upload has this name but another size, so it was another file. This one starts a new upload.
        </p>
      )}

      {/* Step 2: what it is, then Upload. */}
      <div className="flex flex-wrap items-end gap-3">
        <label className="flex flex-col gap-1">
          <span className="text-data text-fg-2">Version it installs (required)</span>
          <input
            value={shownVersion}
            disabled={uploading || resumable !== undefined}
            onChange={(e) => {
              setVersion(e.target.value)
              setVersionTyped(true)
            }}
            placeholder="26.1.3"
            maxLength={64}
            className="w-32 rounded-chip border border-line bg-surface px-2 py-1 disabled:opacity-60"
          />
        </label>
        <label className="flex min-w-0 flex-1 basis-80 flex-col gap-1">
          <span className="text-data text-fg-2">SHA-256 from the release notes (recommended)</span>
          <input
            value={shownSha}
            disabled={uploading || resumable !== undefined}
            onChange={(e) => {
              setSha(e.target.value)
            }}
            aria-invalid={!shaOK}
            spellCheck={false}
            className="rounded-chip border border-line bg-surface px-2 py-1 font-mono text-data disabled:opacity-60"
          />
        </label>
      </div>

      {!uploading && (
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
          <Button type="submit" variant={file === undefined ? 'secondary' : 'primary'} disabled={!canUpload} aria-describedby={blocker === undefined ? undefined : hintId}>
            <Upload className="size-4" aria-hidden="true" />
            {resumable !== undefined || paused ? 'Resume upload' : 'Upload'}
          </Button>
          {blocker !== undefined && (
            <p id={hintId} className={file !== undefined && (notZip || tooBig || noRoom || !shaOK) ? 'text-state-alarm' : 'text-fg-2'}>
              {blocker}
            </p>
          )}
        </div>
      )}

      {uploading && (
        <div className="flex flex-col gap-2">
          <div className="flex flex-wrap items-center gap-3">
            <span className="font-medium">Uploading…</span>
            <Button
              onClick={() => {
                abort.current?.abort()
              }}
            >
              <Pause className="size-4" aria-hidden="true" />
              Pause
            </Button>
            <Button
              variant="ghost"
              onClick={() => {
                cancelling.current = true
                abort.current?.abort()
              }}
            >
              <X className="size-4" aria-hidden="true" />
              Cancel and discard
            </Button>
          </div>
          <p className="text-data text-fg-2">Keep this page open. Pause keeps what was sent; Cancel deletes it.</p>
        </div>
      )}
      {progress !== undefined && (done === undefined || uploading) && (
        <div className="flex flex-col gap-1">
          <div
            role="progressbar"
            aria-label="Upload progress"
            aria-valuemin={0}
            aria-valuemax={progress.total}
            aria-valuenow={progress.sent}
            aria-valuetext={`${formatBytes(progress.sent)} of ${formatBytes(progress.total)}`}
            className="h-2 w-full overflow-hidden rounded-full bg-surface"
          >
            <div className="h-full bg-accent" style={{ width: `${progress.total > 0 ? (100 * progress.sent) / progress.total : 0}%` }} />
          </div>
          <span className="num text-data text-fg-2">
            {formatBytes(progress.sent)} of {formatBytes(progress.total)} ({percent}%)
            {progress.retries > 0 ? ` · ${progress.retries} retr${progress.retries === 1 ? 'y' : 'ies'} after a dropped connection` : ''}
          </span>
        </div>
      )}

      {paused && progress !== undefined && (
        <p role="status" className="rounded-chip border border-state-warning px-2 py-1.5">
          Paused at {formatBytes(progress.sent)} of {formatBytes(progress.total)}. The monitor keeps it. Press Resume upload to go on; after a reload, choose the same file
          again first.
        </p>
      )}
      {cancelled === 'deleted' && (
        <p role="status" className="rounded-chip border border-line px-2 py-1.5">
          Upload cancelled. What had been sent was deleted from the monitor.
        </p>
      )}
      {cancelled === 'kept' && (
        <p role="alert" className="rounded-chip border border-state-warning px-2 py-1.5">
          Upload cancelled, but the monitor could not delete the part it received. Delete it in the list below.
        </p>
      )}
      {failed && (
        <p role="alert" className="rounded-chip border border-state-alarm px-2 py-1.5">
          {errorText(upload.error)}
          {resumable !== undefined ? ' What was received is kept; Resume upload continues from there.' : ''}
        </p>
      )}
      {done !== undefined && (
        <div role="status" className="flex flex-col gap-2 rounded-chip border border-state-ok px-2 py-1.5">
          <p className="flex flex-wrap items-center gap-x-2">
            <CircleCheck className="size-4 shrink-0 text-state-ok" aria-hidden="true" />
            <span className="font-medium text-state-ok">Upload complete and checked.</span>
            <span className="min-w-0 break-all">
              {done.fileName}
              {done.version !== undefined && done.version !== '' ? `, version ${done.version}` : ''} · {formatBytes(done.sizeBytes)}
            </span>
          </p>
          <p className="break-all text-data text-fg-2">
            {done.expectedSha256 !== undefined && done.expectedSha256 !== ''
              ? 'The SHA-256 matches the one you entered: '
              : 'No SHA-256 was entered to compare with. The monitor computed: '}
            <span className="font-mono">{done.sha256}</span>
          </p>
          <p>
            Next: under New upgrade, choose the devices and a strategy.{' '}
            <Button
              className="ml-1"
              onClick={() => {
                const target = document.getElementById(NEW_UPGRADE_ID)
                target?.scrollIntoView({ block: 'start' })
                target?.focus()
              }}
            >
              Go to New upgrade
            </Button>
          </p>
        </div>
      )}
    </form>
  )
}
