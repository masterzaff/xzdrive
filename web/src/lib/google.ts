import { useMutation, useQuery } from '@tanstack/react-query'
import { toast } from 'sonner'
import { api, errorMessage, unwrap } from '../api/client'

/** Where Google sends the browser back to; register it on the OAuth client. */
export const googleRedirectUri = () => `${window.location.origin}/oauth/google`

export function useGoogleClient(enabled: boolean) {
  return useQuery({
    queryKey: ['google-client'],
    queryFn: async () => unwrap(await api.GET('/v1/google/client')),
    enabled,
  })
}

export interface ConnectGoogle {
  name: string
  root: string
  encryptDefault: boolean
  /** Set to save (or replace) the OAuth client first. */
  client?: { clientId: string; clientSecret: string }
}

/** Saves the client if given, then sends the browser to Google's consent page. */
export function useConnectGoogle() {
  return useMutation({
    mutationFn: async (v: ConnectGoogle) => {
      if (v.client) unwrap(await api.PUT('/v1/google/client', { body: v.client }))
      const { authUrl } = unwrap(
        await api.POST('/v1/google/connect', {
          body: { name: v.name, root: v.root, encryptDefault: v.encryptDefault, redirectUri: googleRedirectUri() },
        }),
      )
      window.location.assign(authUrl)
      // Stay pending while the browser leaves.
      await new Promise(() => {})
    },
    onError: (err) => toast.error(errorMessage(err)),
  })
}
