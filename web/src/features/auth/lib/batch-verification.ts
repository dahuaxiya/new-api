import { issuerOrigin } from './embedded-login'

export const batchFrameName = 'luobo-batch-verification'
export const batchFramePath = '/sso-verify'
const token = /^[A-Za-z0-9_-]{43}$/

/** Only pass the fixed issuer's verification transaction to the embedded form. */
export function batchAuthorization(raw: string, state: string) {
  const url = new URL(raw)
  const challenge = url.searchParams.get('challenge') ?? ''
  if (
    url.origin !== issuerOrigin ||
    url.pathname !== '/sso' ||
    url.searchParams.get('state') !== state ||
    !token.test(state) ||
    !token.test(challenge) ||
    url.searchParams.get('client_id') !== 'retail' ||
    url.searchParams.get('verify') !== 'verify'
  ) {
    throw new Error('Verification flow expired')
  }
  return { state, challenge, client_id: 'retail', verify: 'verify' } as const
}
