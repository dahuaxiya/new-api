import { useEffect, useEffectEvent, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { api } from '@/lib/api'
import {
  authRequestOptions,
  authResult,
  AuthOperationError,
} from '@/lib/secure-verification'

import { createOAuthAuthorization } from '../api'
import {
  batchAuthorization,
  batchFrameName,
  batchFramePath,
} from '../lib/batch-verification'
import { issuerOrigin } from '../lib/embedded-login'
import type { SecurityProof } from '../secure-verification/types'

/** Bind the issuer window and code exchange to the exact reviewed selection. */
export function BatchVerificationFrame({
  ids,
  onVerified,
}: {
  ids: number[]
  onVerified: (proof: SecurityProof) => void
}) {
  const { t } = useTranslation()
  const frame = useRef<HTMLIFrameElement>(null)
  const [src, setSrc] = useState('')
  const [height, setHeight] = useState(0)
  const [error, setError] = useState('')
  const [attempt, setAttempt] = useState(0)
  const verified = useEffectEvent(onVerified)
  useEffect(() => {
    const controller = new AbortController()
    const { signal } = controller
    let consumed = false
    let authorization: ReturnType<typeof batchAuthorization> | undefined
    let loadTimer: ReturnType<typeof setTimeout>
    /** Abort pending callbacks before exposing retry so a late result cannot delete anyone. */
    function fail(reason: unknown) {
      if (signal.aborted) return
      controller.abort()
      setError(AuthOperationError.from(reason).message)
    }
    const deadline = setTimeout(
      () => fail(new Error('Verification flow expired')),
      300_000
    )
    /** Only this frame may exchange a code. Discard duplicate messages during the exchange. */
    async function receive(event: MessageEvent) {
      if (
        signal.aborted ||
        !authorization ||
        event.origin !== issuerOrigin ||
        !frame.current ||
        event.source !== frame.current.contentWindow
      ) {
        return
      }
      const data = event.data
      if (data?.type === 'luobo.batch.ready') {
        frame.current.contentWindow?.postMessage(
          { type: 'luobo.batch.start', authorization },
          issuerOrigin
        )
        return
      }
      if (data?.state !== authorization.state) return
      if (data.type === 'luobo.batch.height' && Number.isFinite(data.height)) {
        clearTimeout(loadTimer)
        setHeight(Math.min(640, Math.max(60, Math.ceil(data.height))))
      }
      if (
        data.type !== 'luobo.batch.code' ||
        consumed ||
        typeof data.code !== 'string' ||
        !/^[A-Za-z0-9_-]{43}$/.test(data.code)
      ) {
        return
      }
      consumed = true
      try {
        const proof = await authResult<SecurityProof>(
          api.get('/api/oauth/site-sso', {
            ...authRequestOptions,
            singleUseAuthorization: true,
            disableDuplicate: true,
            signal,
            params: { state: authorization.state, code: data.code },
          })
        )
        signal.throwIfAborted()
        if (
          proof.scope !== 'admin.user.batch_delete' ||
          proof.method !== 'oauth' ||
          !proof.proof_token ||
          !(proof.expires_at * 1000 > Date.now())
        ) {
          throw new Error('Verification flow expired')
        }
        verified(proof)
      } catch (reason) {
        fail(reason)
      }
    }
    window.addEventListener('message', receive)
    setError('')
    setHeight(0)
    setSrc('')
    void createOAuthAuthorization(
      'site-sso',
      'verify',
      { scope: 'admin.user.batch_delete', context: { user_ids: ids } },
      signal
    )
      .then((result) => {
        signal.throwIfAborted()
        authorization = batchAuthorization(
          result.authorizationUrl ?? '',
          result.state
        )
        loadTimer = setTimeout(
          () => fail(new Error('Could not start sign-in. Please try again.')),
          20000
        )
        setSrc(new URL(batchFramePath, issuerOrigin).href)
      })
      .catch(fail)
    return () => {
      controller.abort()
      clearTimeout(loadTimer)
      clearTimeout(deadline)
      window.removeEventListener('message', receive)
    }
  }, [ids, attempt])
  if (error) {
    return (
      <div className='space-y-2'>
        <p role='alert'>{t(error)}</p>
        <Button variant='outline' onClick={() => setAttempt((n) => n + 1)}>
          {t('Retry')}
        </Button>
      </div>
    )
  }
  return (
    <div>
      {!height && <p role='status'>{t('Loading verification methods...')}</p>}
      {src && (
        <iframe
          title={t('Verify unified account')}
          name={batchFrameName}
          ref={frame}
          src={src}
          allow='publickey-credentials-get'
          // The fixed cross-origin issuer needs its own session and scripts for reauthentication.
          // eslint-disable-next-line react/iframe-missing-sandbox
          sandbox='allow-forms allow-scripts allow-same-origin allow-popups allow-popups-to-escape-sandbox'
          style={{ height, visibility: height ? 'visible' : 'hidden' }}
          className='block w-full border-0'
        />
      )}
    </div>
  )
}
