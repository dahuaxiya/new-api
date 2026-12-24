// @vitest-environment-options {"url":"https://luobo.world/"}
import { cleanup, render } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { issuerOrigin } from '@/features/auth/lib/embedded-login'
import { EmbeddedLogin } from '@/features/auth/sign-in/components/embedded-login'
import { createApiKey } from '@/features/keys/api'

import { api, getSelf } from '../api'
import { installRetailPageviews } from '../retail-pageviews'
import { observeRetailProgress, trackRetailEvent } from '../retail-umami'

const navigate = vi.hoisted(() => vi.fn())
vi.mock('@tanstack/react-router', async (original) => ({
  ...(await original<typeof import('@tanstack/react-router')>()),
  useNavigate: () => navigate,
}))

const track = vi.fn().mockResolvedValue(undefined)
const client = window as Window & {
  umami?: { track: typeof track }
  retailUmamiBeforeSend?: (
    type: string,
    payload: Record<string, unknown>
  ) => unknown
}
let script: HTMLScriptElement

beforeEach(() => {
  installRetailPageviews(
    () => '/',
    '01234567-89ab-cdef-0123-456789abcdef',
    '',
    ''
  )
  const installed = document.querySelector<HTMLScriptElement>(
    'script[data-website-id]'
  )
  if (!installed) throw new Error('missing Umami script')
  script = installed
  client.umami = { track }
})

afterEach(() => {
  cleanup()
  script.dispatchEvent(new Event('error'))
  script.remove()
  delete client.umami
  delete client.retailUmamiBeforeSend
  localStorage.clear()
  vi.restoreAllMocks()
  vi.clearAllMocks()
  vi.unstubAllGlobals()
})

/** 普通登录跳转、同源其他窗口、错误来源及重复消息都不产生注册成功。 */
it('counts a confirmed registration only from the current issuer form', () => {
  const page = render(
    <EmbeddedLogin registration url={`${issuerOrigin}/sign-up`} />
  )
  const source = page.container.querySelector('iframe')?.contentWindow
  if (!source) throw new Error('missing registration frame')
  /**
   * 模拟身份站给父页面的消息，不携带真实凭据。
   * @param sender 浏览器消息来源窗口。
   * @param origin 发送站点。
   * @param registered 仅服务端注册成功才有的标记。
   */
  function deliver(sender: Window, origin: string, registered?: boolean) {
    window.dispatchEvent(
      new MessageEvent('message', {
        source: sender,
        origin,
        data: { type: 'luobo.form.sign-in', registered },
      })
    )
  }
  script.dispatchEvent(new Event('load'))
  deliver(window, issuerOrigin, true)
  deliver(source, 'https://example.org', true)
  expect(navigate).not.toHaveBeenCalled()
  deliver(source, issuerOrigin)
  expect(navigate).toHaveBeenCalledWith({ to: '/sign-in' })
  expect(track).not.toHaveBeenCalled()
  deliver(source, issuerOrigin, true)
  deliver(source, issuerOrigin, true)
  expect(track.mock.calls).toEqual([['registration_success']])
})

/** 创建失败不统计；慢脚本加载后只收到固定事件名，不收到请求或响应里的 Key。 */
it('counts key creation only on business success and drops all other fields', async () => {
  vi.spyOn(api, 'post')
    .mockResolvedValueOnce({ data: { success: false } })
    .mockResolvedValueOnce({
      data: { success: true, data: { key: 'sk-private' } },
    })
  const form = {
    name: 'private',
    remain_quota: 0,
    expired_time: -1,
    unlimited_quota: true,
    model_limits_enabled: false,
    model_limits: '',
    allow_ips: '',
    allow_user_quota_query: false,
    group: 'private',
    auto_groups: [],
    cross_group_retry: false,
  }
  await createApiKey(form)
  await createApiKey(form)
  expect(track).not.toHaveBeenCalled()
  script.dispatchEvent(new Event('load'))
  expect(track.mock.calls).toEqual([['key_created']])
  const send = client.retailUmamiBeforeSend
  if (!send) throw new Error('missing Umami privacy filter')
  for (const name of [
    'registration_success',
    'key_created',
    'first_model_call',
    'topup_success',
  ]) {
    const event = {
      name,
      url: '/wallet?order=private',
      title: 'private',
      referrer: 'private',
    }
    const payload = send('event', event)
    expect(payload).toMatchObject({ name, referrer: '' })
    expect(JSON.stringify(payload)).not.toContain('private')
    expect(send('event', { ...event, data: { key: 'sk-private' } })).toBeFalsy()
  }
})

/** 同一账号从零跨到正数才算首次调用，变化较慢的旧响应和历史账号不能重记。 */
it('observes first model use from the authenticated account counter only once', async () => {
  script.dispatchEvent(new Event('load'))
  const get = vi.spyOn(api, 'get')
  for (const [id, count, success] of [
    [1, 0, true],
    [2, 3, true],
    [1, 1, false],
    [1, 2, true],
    [1, 0, true],
    [1, 3, true],
  ]) {
    get.mockResolvedValueOnce({
      data: { success, data: { id, request_count: count } },
    })
    await getSelf()
    if (!success || id === 2) expect(track).not.toHaveBeenCalled()
  }
  expect(track.mock.calls).toEqual([['first_model_call']])
})

/** 首次查看历史入账仅设基线，跨账号、刷新、乱序或重复轮询都不得当成新付款。 */
it('reports only newly observed wallet credits and respects tracking denial', () => {
  script.dispatchEvent(new Event('load'))
  observeRetailProgress('vibe', 31, 35)
  observeRetailProgress('vibe', 32, 65)
  observeRetailProgress('topup', 31, 0)
  expect(track).not.toHaveBeenCalled()
  for (const sequence of [35, 33, 36, 36]) {
    observeRetailProgress('vibe', 31, sequence)
  }
  observeRetailProgress('topup', 31, 1700000000)
  vi.stubGlobal('navigator', { doNotTrack: '1' })
  observeRetailProgress('vibe', 31, 37)
  trackRetailEvent('registration_success')
  expect(track.mock.calls).toEqual([['topup_success'], ['topup_success']])
})
