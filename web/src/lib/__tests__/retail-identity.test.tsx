// @vitest-environment-options {"url":"https://luobo.world/"}
import { readFileSync } from 'node:fs'

import { QueryClient } from '@tanstack/react-query'
import { act, cleanup, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { AnalyticsPrivacyCard } from '@/features/security/components/analytics-privacy-card'
import { useAuthStore } from '@/stores/auth-store'
import {
  analyticsIdentity,
  setAccountLinkEnabled,
  useRetailAnalytics,
} from '@/stores/retail-analytics'

import { api } from '../api'
import { installRetailPageviews } from '../retail-pageviews'
import { STATUS_STORAGE_KEY, statusQueryOptions } from '../status-query'

const umamiId = '01234567-89ab-cdef-0123-456789abcdef'
const baiduId = '0123456789abcdef0123456789abcdef'
const googleId = 'G-012345ABCD'
const client = window as Window & {
  umami?: { identify: (id: string) => Promise<void> }
  retailUmamiBeforeSend?: (
    type: string,
    payload: Record<string, unknown>
  ) => unknown
}

/**
 * 用虚构的服务端登录结果测试账号切换，避免让测试靠单独修改用户名获得身份。
 * @param id 当前账号编号。
 * @param username 登录名，刻意不同于昵称和邮箱。
 */
function login(id = 42, username = 'alice'): void {
  const expiry = Math.floor(Date.now() / 1000) + 600
  useAuthStore.getState().auth.setBundle({
    user: {
      id,
      username,
      display_name: 'private',
      email: 'private@example.org',
      role: 1,
    },
    session: {
      sid: 'private-session',
      current: true,
      login_method: 'password',
      ip: '127.0.0.1',
      user_agent: 'test',
      created_at: 1,
      last_active_at: 1,
      expires_at: expiry,
    },
    access_token: 'private-token',
    access_expires_at: expiry,
    token_type: 'Bearer',
  })
}

/** 只安装指定的一个采集器，不访问外部统计服务。
 * @return 隔离文档中的命令队列与 SDK 元素。
 */
function loadFrame() {
  const frame = document.querySelector('iframe')
  if (!frame?.contentDocument || !frame.contentWindow) {
    throw new Error('Missing frame')
  }
  frame.contentDocument.write(
    readFileSync('public/retail-analytics.html', 'utf8')
  )
  frame.dispatchEvent(new Event('load'))
  const script = frame.contentDocument.querySelector('script')
  if (!script) throw new Error('Missing script')
  const child = frame.contentWindow as Window & {
    _hmt: unknown[]
    dataLayer: IArguments[]
  }
  return { child, script }
}

beforeEach(() => {
  useRetailAnalytics.setState({ retailSite: true })
  login()
})

afterEach(() => {
  cleanup()
  vi.useRealTimers()
  vi.unstubAllGlobals()
  vi.unstubAllEnvs()
  vi.restoreAllMocks()
  useAuthStore.getState().auth.reset()
  useRetailAnalytics.setState({ retailSite: false })
  localStorage.clear()
  document
    .querySelector('script[data-website-id]')
    ?.dispatchEvent(new Event('error'))
  document
    .querySelectorAll('iframe,script[data-website-id]')
    .forEach((element) => element.remove())
  delete client.umami
  delete client.retailUmamiBeforeSend
  history.replaceState(null, '', '/')
})

/** 零售站未发布政策时默认关联，不能把默认行为记为用户主动同意。 */
it('links all four services on retail login without a published policy or stored choice', async () => {
  const query = new QueryClient()
  const options = { ...statusQueryOptions, staleTime: 0, retry: false }
  const status = { site_mode: 'retail', privacy_policy_enabled: false }
  useRetailAnalytics.setState({ retailSite: false })
  localStorage.setItem(STATUS_STORAGE_KEY, JSON.stringify(status))
  expect(analyticsIdentity('umami')).toBeUndefined()
  vi.spyOn(api, 'get')
    .mockResolvedValueOnce({ data: { success: true, data: status } })
    .mockRejectedValueOnce(new Error('offline'))
    .mockResolvedValueOnce({
      data: {
        success: true,
        data: { ...status, privacy_policy_enabled: true },
      },
    })
    .mockResolvedValueOnce({
      data: {
        success: true,
        data: { site_mode: 'hosting', privacy_policy_enabled: true },
      },
    })
  await query.fetchQuery(options)
  expect(analyticsIdentity('umami')).toBe('alice')
  expect(analyticsIdentity('baidu')).toBe('alice')
  expect(analyticsIdentity('rum')).toBe('alice')
  expect(analyticsIdentity('ga4')).toBe('42')
  expect(
    Object.keys(localStorage).filter((key) => key.includes('analytics'))
  ).toEqual([])
  await expect(query.fetchQuery(options)).rejects.toThrow('offline')
  expect(analyticsIdentity('umami')).toBeUndefined()
  await query.fetchQuery(options)
  expect(analyticsIdentity('umami')).toBe('alice')
  await query.fetchQuery(options)
  expect(analyticsIdentity('umami')).toBeUndefined()
  query.clear()
})

/** 单个平台的关闭选择跨重新登录保留，不能影响其他平台或同一浏览器中的另一账号。 */
it('defaults switches on and remembers each account and service independently', async () => {
  const user = userEvent.setup()
  const card = render(<AnalyticsPrivacyCard />)
  expect(screen.getAllByRole('switch', { checked: true })).toHaveLength(4)
  expect(screen.queryByRole('link')).toBeNull()
  const toggle = screen.getByRole('switch', { name: 'Umami' })
  await user.click(toggle)
  expect(toggle).not.toBeChecked()
  expect(analyticsIdentity('umami')).toBeUndefined()
  expect(analyticsIdentity('ga4')).toBe('42')
  expect(JSON.stringify(localStorage)).not.toMatch(/alice|private/)
  act(() => login(43, 'bob'))
  expect(toggle).toBeChecked()
  expect(analyticsIdentity('umami')).toBe('bob')
  expect(setAccountLinkEnabled(42, 'umami', true)).toBe(false)
  act(() => useAuthStore.getState().auth.reset())
  expect(analyticsIdentity('umami')).toBeUndefined()
  act(() => login())
  card.rerender(<AnalyticsPrivacyCard showPrivacyPolicy />)
  expect(screen.getByRole('link')).toHaveAttribute('href', '/privacy-policy')
  const restored = screen.getByRole('switch', { name: 'Umami' })
  expect(restored).not.toBeChecked()
  expect(analyticsIdentity('umami')).toBeUndefined()
  await user.click(restored)
  expect(restored).toBeChecked()
  expect(analyticsIdentity('umami')).toBe('alice')
})

/** 不允许分享的用户名仅影响使用姓名字段的三家，DNT 覆盖全部四家。 */
it('shows the actual switches for sensitive names and Do Not Track', () => {
  login(42, 'test@example.org')
  const card = render(<AnalyticsPrivacyCard />)
  expect(screen.getAllByRole('switch', { checked: true })).toEqual([
    screen.getByRole('switch', { name: 'Google Analytics 4' }),
  ])
  expect(analyticsIdentity('ga4')).toBe('42')
  expect(analyticsIdentity('umami')).toBeUndefined()
  expect(analyticsIdentity('rum')).toBeUndefined()
  expect(analyticsIdentity('baidu')).toBeUndefined()
  vi.stubGlobal('navigator', { doNotTrack: '1' })
  card.rerender(<AnalyticsPrivacyCard />)
  expect(screen.getAllByRole('switch', { checked: false })).toHaveLength(4)
  expect(analyticsIdentity('ga4')).toBeUndefined()
})

it.each([
  'test@example.org',
  '13800000000',
  'sk-credential',
  'alpha?token=x',
  'm-138-0000-0000',
])(
  'keeps a sensitive username out of tracking after a rename to %s',
  (username) => {
    login(42, username)
    expect(analyticsIdentity('baidu')).toBeUndefined()
    expect(setAccountLinkEnabled(42, 'rum', true)).toBe(false)
  }
)

it('falls back to anonymous views for DNT, blocked storage and expired credentials', () => {
  vi.stubGlobal('navigator', { doNotTrack: '1' })
  expect(analyticsIdentity('umami')).toBeUndefined()
  vi.unstubAllGlobals()
  vi.spyOn(Storage.prototype, 'getItem').mockImplementationOnce(() => {
    throw new Error('blocked')
  })
  expect(analyticsIdentity('umami')).toBeUndefined()
  expect(analyticsIdentity('umami')).toBe('alice')
  vi.useFakeTimers()
  vi.advanceTimersByTime(601000)
  expect(analyticsIdentity('umami')).toBeUndefined()
  expect(setAccountLinkEnabled(42, 'rum', true)).toBe(false)
  expect(setAccountLinkEnabled(42, 'umami', false)).toBe(true)
})

it('identifies only permitted Umami views and drops SDK identities after logout', () => {
  installRetailPageviews((path) => path, umamiId, '', '')
  const send = client.retailUmamiBeforeSend
  if (!send) throw new Error('Missing privacy filter')
  const links: unknown[] = []
  client.umami = {
    identify: vi.fn(async (id: string) => {
      links.push(send('identify', { id, title: 'private', url: '/?secret' }))
    }),
  }
  /**
   * 模拟被 Umami 捕获的真实页面变化，附带一个不可直接信任的 SDK ID。
   * @param url 当前页路径，可以包含不应发送的参数。
   * @return 发送前过滤器最终返回的载荷。
   */
  const page = (url: string) => {
    history.replaceState(null, '', url)
    return send('event', { url, id: 'forged', title: 'private' })
  }
  useAuthStore.getState().auth.reset()
  expect(page('/')).not.toHaveProperty('id')
  login()
  expect(page('/sign-in')).not.toHaveProperty('id')
  expect(page('/wallet')).toBe(false)
  expect(page('/docs?key=private')).toMatchObject({ id: 'alice', url: '/docs' })
  expect(page('/keys')).toMatchObject({ id: 'alice' })
  expect(links).toHaveLength(1)
  expect(links[0]).toMatchObject({ id: 'alice', url: '/docs' })
  expect(JSON.stringify(links)).not.toMatch(/secret|private|forged/)
  expect(send('identify', { id: 'alice', data: { email: 'private' } })).toBe(
    false
  )
  expect(send('identify', { id: 'forged' })).toBe(false)
  expect(send('event', { name: 'topup_success' })).not.toHaveProperty('id')
  login(43, 'bob')
  expect(links.at(-1)).toBe(false)
  expect(page('/docs')).toMatchObject({ id: 'bob' })
  setAccountLinkEnabled(43, 'umami', false)
  expect(page('/keys')).not.toHaveProperty('id')
  useAuthStore.getState().auth.reset()
  expect(page('/')).not.toHaveProperty('id')
  expect(send('identify', { id: 'bob' })).toBe(false)
})

it('clears delayed Baidu identities and brackets only the current account’s page in page scope', () => {
  const record = installRetailPageviews((path) => path, '', baiduId, '')
  const { child, script } = loadFrame()
  expect(child._hmt).toContainEqual([
    '_setCustomVar',
    1,
    'luobo_username',
    'alice',
    3,
  ])
  record?.('/keys')
  login(43, 'bob')
  script.dispatchEvent(new Event('load'))
  expect(JSON.stringify(child._hmt)).not.toMatch(/alice|bob/)
  record?.('/docs')
  expect(child._hmt.slice(-3)).toEqual([
    ['_setCustomVar', 1, 'luobo_username', 'bob', 3],
    ['_trackPageview', '/docs'],
    ['_setCustomVar', 1, 'luobo_username', '', 3],
  ])
  setAccountLinkEnabled(43, 'baidu', false)
  record?.('/pricing')
  expect(child._hmt.slice(-2)).toEqual([
    ['_setReferrerOverride', '/docs'],
    ['_trackPageview', '/pricing'],
  ])
})

it('uses only the account number in GA4 configuration and resets it without an extra page view', () => {
  const record = installRetailPageviews((path) => path, '', '', googleId)
  record?.('/')
  const { child, script } = loadFrame()
  const commands = () => child.dataLayer.map((item) => [...item])
  expect(commands()[0][0]).toBe('set')
  expect(commands()[0][1]).toMatchObject({
    user_id: '42',
    send_page_view: false,
  })
  script.dispatchEvent(new Event('load'))
  setAccountLinkEnabled(42, 'ga4', false)
  expect(commands().at(-1)).toEqual(['set', { user_id: null }])
  record?.('/docs')
  const views = commands().filter(([type]) => type === 'event')
  expect(views).toHaveLength(2)
  expect(JSON.stringify(views)).not.toContain('user_id')
  expect(JSON.stringify(commands())).not.toMatch(/alice|private/)
  record?.('/keys')
})

/** 首屏匿名时不追补，恢复登录和换号都在下一个公开页应用对应的编号。 */
it('sets the GA4 user ID only for subsequent views after delayed login and switching users', () => {
  useAuthStore.getState().auth.reset()
  const record = installRetailPageviews((path) => path, '', '', googleId)
  record?.('/')
  const { child, script } = loadFrame()
  script.dispatchEvent(new Event('load'))
  login()
  record?.('/docs')
  login(43, 'bob')
  record?.('/pricing')
  const commands = child.dataLayer.map((item) => [...item])
  expect(commands[0][1]).not.toHaveProperty('user_id')
  expect(
    commands
      .slice(3)
      .map(([cmd, args]) => (cmd === 'set' ? args.user_id : args))
  ).toEqual(['page_view', '42', 'page_view', null, '43', 'page_view'])
  record?.('/keys')
})

it('removes a queued Google user ID if logout wins the script load race', () => {
  const record = installRetailPageviews((path) => path, '', '', googleId)
  record?.('/')
  const { child } = loadFrame()
  useAuthStore.getState().auth.reset()
  expect(child.dataLayer[0][1]).not.toHaveProperty('user_id')
  expect(child.dataLayer[0][1]).toHaveProperty('send_page_view', false)
  login(43, 'bob')
  record?.('/pricing')
  useAuthStore.getState().auth.reset()
  expect(JSON.stringify(child.dataLayer)).not.toContain('user_id')
  record?.('/keys')
})

/** 另一标签撤回时，尚未加载的脚本也不能读到已排队的账号编号。 */
it('clears queued identity when another tab turns off linking', () => {
  const record = installRetailPageviews((path) => path, '', '', googleId)
  record?.('/')
  const { child } = loadFrame()
  expect(child.dataLayer[0][1]).toHaveProperty('user_id', '42')
  const key = 'luobo:analytics:link:v1:42:ga4'
  localStorage.setItem(key, '0')
  window.dispatchEvent(new StorageEvent('storage', { key, newValue: '0' }))
  expect(child.dataLayer[0][1]).not.toHaveProperty('user_id')
  record?.('/keys')
})

it('adds a username to the native RUM PV only and stops on withdrawal', async () => {
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  const post = vi.fn<typeof fetch>().mockResolvedValue(new Response(null))
  vi.stubGlobal('fetch', post)
  vi.stubEnv(
    'VITE_ALIYUN_RUM_ENDPOINT',
    'https://test.cn-hangzhou.log.aliyuncs.com/rum/web/v2?workspace=test&service_id=demo@demo'
  )
  installRetailPageviews((path) => path, '', '', '')
  await vi.dynamicImportSettled()
  await vi.advanceTimersByTimeAsync(2)
  history.pushState(null, '', '/docs')
  await vi.advanceTimersByTimeAsync(2)
  window.dispatchEvent(
    new ErrorEvent('error', { error: new TypeError('private') })
  )
  await vi.runOnlyPendingTimersAsync()
  setAccountLinkEnabled(42, 'rum', false)
  history.pushState(null, '', '/keys')
  await vi.advanceTimersByTimeAsync(2)
  const batches = post.mock.calls.map(([, options]) =>
    JSON.parse(String(options?.body))
  )
  expect(
    batches.map((batch) => [batch.events[0].name, batch.user.name])
  ).toEqual([
    ['/', 'alice'],
    ['/docs', 'alice'],
    ['TypeError', undefined],
    ['/keys', undefined],
  ])
  expect(JSON.stringify(batches)).not.toContain('private')
  history.pushState(null, '', '/sign-in')
})
