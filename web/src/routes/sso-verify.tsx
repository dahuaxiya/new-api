import { createFileRoute } from '@tanstack/react-router'
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  type batchAuthorization,
  batchFrameName,
} from '@/features/auth/lib/batch-verification'
import { issuerOrigin, retailOrigin } from '@/features/auth/lib/embedded-login'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { api } from '@/lib/api'
import { resolveAuthentication } from '@/lib/auth-session'
import {
  authResult,
  authRequestOptions,
  AuthOperationError,
} from '@/lib/secure-verification'

/** The issuer collects credentials only after the retail top window starts its own transaction. */
function IssuerVerification() {
  const { t } = useTranslation()
  const { requestVerification, dialogProps } = useSecureVerification()
  const panel = useRef<HTMLDivElement>(null)
  const [attempt, setAttempt] = useState(0)
  const [error, setError] = useState('')
  const [state, setState] = useState('')
  useEffect(() => {
    if (
      location.origin !== issuerOrigin ||
      window.parent === window ||
      window.parent !== window.top ||
      window.name !== batchFrameName
    ) {
      return
    }
    const controller = new AbortController()
    const { signal } = controller
    let started = false
    /** Accept one transaction from the retail parent. A retry must complete a new handshake. */
    async function start(event: MessageEvent) {
      if (
        started ||
        event.source !== window.parent ||
        event.origin !== retailOrigin ||
        event.data?.type !== 'luobo.batch.start'
      ) {
        return
      }
      const auth = event.data.authorization
      if (
        !auth ||
        auth.client_id !== 'retail' ||
        auth.verify !== 'verify' ||
        typeof auth.state !== 'string' ||
        typeof auth.challenge !== 'string' ||
        !/^[A-Za-z0-9_-]{43}$/.test(auth.state) ||
        !/^[A-Za-z0-9_-]{43}$/.test(auth.challenge)
      ) {
        return
      }
      started = true
      const request: ReturnType<typeof batchAuthorization> = {
        state: auth.state,
        challenge: auth.challenge,
        client_id: 'retail',
        verify: 'verify',
      }
      setState(request.state)
      try {
        if ((await resolveAuthentication()).kind !== 'authenticated') {
          throw new Error('Login flow expired. Please sign in again.')
        }
        signal.throwIfAborted()
        const proof = await requestVerification({
          scope: 'site.sso.authorize',
          context: { state: request.state, challenge: request.challenge },
        })
        if (signal.aborted) return
        // A cancelled authenticator leaves the selection intact and offers another attempt.
        if (!proof) throw new Error('Verification failed. Please try again.')
        const result = await authResult<{ redirect_url: string }>(
          api.post('/api/site-sso/authorize', request, {
            ...authRequestOptions,
            headers: { 'X-Security-Proof': proof.proof_token },
            signal,
          })
        )
        signal.throwIfAborted()
        const callback = new URL(result.redirect_url)
        if (
          callback.origin !== retailOrigin ||
          callback.pathname !== '/oauth/site-sso' ||
          callback.searchParams.get('state') !== request.state ||
          !callback.searchParams.get('code')
        ) {
          throw new Error('Verification flow expired')
        }
        window.parent.postMessage(
          {
            type: 'luobo.batch.code',
            state: request.state,
            code: callback.searchParams.get('code'),
          },
          retailOrigin
        )
      } catch (reason) {
        if (!signal.aborted) setError(AuthOperationError.from(reason).message)
      }
    }
    window.addEventListener('message', start)
    window.parent.postMessage({ type: 'luobo.batch.ready' }, retailOrigin)
    return () => {
      controller.abort()
      window.removeEventListener('message', start)
    }
  }, [requestVerification, attempt])
  useEffect(() => {
    if (!state || !panel.current) return
    const element = panel.current
    const measure = () =>
      window.parent.postMessage(
        {
          type: 'luobo.batch.height',
          state,
          height: element.getBoundingClientRect().height,
        },
        retailOrigin
      )
    const observer = new ResizeObserver(measure)
    observer.observe(element)
    measure()
    return () => observer.disconnect()
  }, [state])
  return (
    <div ref={panel} className='space-y-2 p-1'>
      {error ? (
        <>
          <p role='alert'>{t(error)}</p>
          <Button
            variant='outline'
            onClick={() => {
              setError('')
              setAttempt((n) => n + 1)
            }}
          >
            {t('Retry')}
          </Button>
        </>
      ) : (
        <SecureVerificationDialog
          {...dialogProps}
          inlineSubmitLabel={t('Delete selected users')}
        />
      )}
    </div>
  )
}
export const Route = createFileRoute('/sso-verify')({
  component: IssuerVerification,
})
