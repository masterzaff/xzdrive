import { useQueryClient } from '@tanstack/react-query'
import { Link, useNavigate } from '@tanstack/react-router'
import { useEffect, useRef, useState } from 'react'
import { toast } from 'sonner'
import { api, errorMessage, unwrap } from '../api/client'
import { Spinner } from '../lib/ui'

/** Google redirects here with ?state&code (or ?error) after the consent screen. */
export function GoogleCallbackPage({ state, code, error }: { state?: string; code?: string; error?: string }) {
  const navigate = useNavigate()
  const qc = useQueryClient()
  const [problem, setProblem] = useState<string | null>(
    error === 'access_denied'
      ? 'Google access was not granted.'
      : error
        ? `Google returned an error: ${error}`
        : !state || !code
          ? 'This page needs the code Google sends back. Start again from “Add a drive”.'
          : null,
  )
  const started = useRef(false)

  useEffect(() => {
    // The code is single-use: don't send it twice (StrictMode runs effects twice).
    if (started.current || error || !state || !code) return
    started.current = true
    ;(async () => {
      try {
        const m = unwrap(await api.POST('/v1/google/connect/finish', { body: { state, code } }))
        await qc.invalidateQueries({ queryKey: ['mounts'] })
        toast.success(`Connected Google Drive as “${m.name}”`)
        navigate({ to: '/files/$', params: { _splat: m.name }, replace: true })
      } catch (err) {
        setProblem(errorMessage(err))
      }
    })()
  }, [state, code, error, navigate, qc])

  return (
    <div className="mx-auto mt-16 max-w-md px-4">
      <div className="rounded-lg border border-line bg-surface p-6">
        <h1 className="mb-3 text-lg font-semibold tracking-tight">
          {problem ? 'Couldn’t connect Google Drive' : 'Google Drive'}
        </h1>
        {problem ? (
          <div className="space-y-3">
            <p className="text-sm text-muted">{problem}</p>
            <Link to="/files/$" params={{ _splat: '' }} className="inline-block text-sm underline">
              Back to drives
            </Link>
          </div>
        ) : (
          <div className="flex items-center gap-3 text-sm">
            <Spinner className="size-4 text-muted" />
            Connecting Google Drive…
          </div>
        )}
      </div>
    </div>
  )
}
