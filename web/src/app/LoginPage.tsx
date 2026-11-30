import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useRouter } from '@tanstack/react-router'
import { useEffect, useRef, useState, type SubmitEvent } from 'react'
import { ApiError } from '@/api/client'
import { login, safeRedirect, sessionQuery } from '@/api/session'
import { Button } from '@/components/ui/Button'
import { PRODUCT_NAME } from '@/domain/brand'

function errorMessage(error: unknown): string {
  if (error instanceof ApiError) {
    if (error.status === 401) return 'Invalid username or password.'
    if (error.status === 429) return 'Too many attempts. Wait a moment and try again.'
    if (error.status >= 500) return `The monitor could not sign you in (server error ${error.status}).`
    return error.message
  }
  return 'Could not reach the monitor. Check your network connection.'
}

const field = 'w-full rounded-chip border border-line bg-canvas px-2 py-1.5 text-fg'

export function LoginPage({ redirectTo }: { redirectTo: string | undefined }) {
  const queryClient = useQueryClient()
  const router = useRouter()
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const usernameRef = useRef<HTMLInputElement>(null)
  useEffect(() => {
    usernameRef.current?.focus()
  }, [])

  const signIn = useMutation({
    mutationFn: login,
    meta: { skipUnauthorizedRedirect: true },
    onSuccess: async () => {
      await queryClient.query({ ...sessionQuery, staleTime: 0 })
      router.history.push(safeRedirect(redirectTo))
    },
  })

  function onSubmit(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault()
    signIn.mutate({ username, password })
  }

  return (
    <main className="grid min-h-dvh place-items-center bg-canvas p-4 text-fg">
      <form
        onSubmit={onSubmit}
        aria-labelledby="login-title"
        className="flex w-full max-w-sm flex-col gap-4 rounded-card border border-line bg-surface p-6"
      >
        <h1 id="login-title" className="text-title font-semibold">
          Sign in to {PRODUCT_NAME}
        </h1>
        <div className="flex flex-col gap-1">
          <label htmlFor="login-username" className="font-medium">
            Username
          </label>
          <input
            id="login-username"
            name="username"
            autoComplete="username"
            required
            ref={usernameRef}
            value={username}
            onChange={(e) => {
              setUsername(e.target.value)
            }}
            className={field}
          />
        </div>
        <div className="flex flex-col gap-1">
          <label htmlFor="login-password" className="font-medium">
            Password
          </label>
          <input
            id="login-password"
            name="password"
            type="password"
            autoComplete="current-password"
            required
            value={password}
            onChange={(e) => {
              setPassword(e.target.value)
            }}
            className={field}
          />
        </div>
        {signIn.isError && (
          <p role="alert" className="rounded-chip border border-state-alarm px-2 py-1.5">
            {errorMessage(signIn.error)}
          </p>
        )}
        <Button type="submit" variant="primary" disabled={signIn.isPending}>
          {signIn.isPending ? 'Signing in…' : 'Sign in'}
        </Button>
      </form>
    </main>
  )
}
