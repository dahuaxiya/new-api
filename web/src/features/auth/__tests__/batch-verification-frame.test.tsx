import { act, cleanup, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { createOAuthAuthorization } from '../api'
import { BatchVerificationFrame } from '../components/batch-verification-frame'
import { issuerOrigin } from '../lib/embedded-login'

vi.mock('../api', () => ({ createOAuthAuthorization: vi.fn() }))
const state = 'S'.repeat(43)
const code = 'C'.repeat(43)

/** Open a synthetic verification transaction without contacting an issuer. */
async function setup() {
  vi.mocked(createOAuthAuthorization).mockResolvedValue({
    state,
    authorizationUrl: `${issuerOrigin}/sso?client_id=retail&verify=verify&state=${state}&challenge=${'H'.repeat(43)}`,
  })
  const verified = vi.fn()
  const view = render(
    <BatchVerificationFrame ids={[7, 12]} onVerified={verified} />
  )
  const frame = (await screen.findByTitle(
    'Verify unified account'
  )) as HTMLIFrameElement
  if (!frame.contentWindow) throw new Error('Missing verification frame')
  return { ...view, verified, source: frame.contentWindow }
}
/** Deliver a callback as a browser event so source, origin and transaction are checked together. */
function deliver(source: Window, origin = issuerOrigin, transaction = state) {
  window.dispatchEvent(
    new MessageEvent('message', {
      source,
      origin,
      data: { type: 'luobo.batch.code', code, state: transaction },
    })
  )
}
afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

/** Ignore callbacks from any other window, origin or transaction, and ignore repeat delivery. */
it('exchanges one matching callback for the reviewed batch', async () => {
  const { source, verified } = await setup()
  const proof = {
    scope: 'admin.user.batch_delete',
    method: 'oauth',
    proof_token: 'synthetic-proof',
    expires_at: Date.now() / 1000 + 60,
  }
  const exchange = vi
    .spyOn(api, 'get')
    .mockResolvedValue({ data: { success: true, data: proof } })
  act(() => {
    deliver(window)
    deliver(source, 'https://example.test')
    deliver(source, issuerOrigin, 'X'.repeat(43))
  })
  expect(exchange).not.toHaveBeenCalled()
  act(() => {
    deliver(source)
    deliver(source)
  })
  await waitFor(() => expect(verified).toHaveBeenCalledWith(proof))
  expect(exchange).toHaveBeenCalledTimes(1)
  expect(verified).toHaveBeenCalledTimes(1)
})
/** Closing the dialog during the exchange must suppress an already in-flight success. */
it('does not finish deletion after closing the dialog', async () => {
  const { source, verified, unmount } = await setup()
  let resolve!: (value: { data: unknown }) => void
  const exchange = new Promise<{ data: unknown }>((done) => {
    resolve = done
  })
  vi.spyOn(api, 'get').mockReturnValue(exchange)
  act(() => deliver(source))
  unmount()
  await act(async () => {
    resolve({
      data: {
        success: true,
        data: {
          scope: 'admin.user.batch_delete',
          method: 'oauth',
          proof_token: 'old',
          expires_at: Date.now() / 1000 + 60,
        },
      },
    })
    await exchange
  })
  expect(verified).not.toHaveBeenCalled()
})
