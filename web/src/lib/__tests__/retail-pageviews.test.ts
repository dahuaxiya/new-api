// @vitest-environment-options {"url":"https://luobo.world/"}
import { readFileSync } from 'node:fs'

import { afterEach, expect, it, vi } from 'vitest'

import { installRetailPageviews } from '../retail-pageviews'

const baiduId = '0123456789abcdef0123456789abcdef'
const umamiId = '01234567-89ab-cdef-0123-456789abcdef'
const client = window as Window & {
  _hmt?: unknown
  umami?: { track: (payload: unknown) => Promise<void> }
}
const baiduScript = 'script[src^="https://hm.baidu.com/hm.js?"]'
const umamiScript = 'script[src="https://cloud.umami.is/script.js"]'

afterEach(() => {
  document
    .querySelectorAll(`${baiduScript},${umamiScript}`)
    .forEach((script) => {
      script.remove()
    })
  delete client._hmt
  delete client.umami
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  vi.unstubAllEnvs()
  history.replaceState(null, '', '/')
})

/** 未设置或误填百度后台数字 ID 时，不请求百度脚本。 */
it.each(['', '16847648', `${baiduId}&extra=1`])(
  'disables Baidu when the public tracker ID is invalid: %s',
  (invalidId) => {
    expect(installRetailPageviews('', invalidId)).toBeUndefined()
    expect(document.querySelector(baiduScript)).toBeNull()
  }
)

/** 未配置百度时，原来的 Umami 采集入口保持可用。 */
it('keeps Umami active when Baidu is not configured', () => {
  vi.stubEnv('VITE_BAIDU_TONGJI_ID', '')
  installRetailPageviews(umamiId)?.('/', '/')
  expect(document.querySelector(umamiScript)).not.toBeNull()
  expect(document.querySelector(baiduScript)).toBeNull()
})

/** 两个平台都尊重请勿追踪，避免在脚本加载时就产生请求。 */
it('skips both scripts when Do Not Track is enabled', () => {
  vi.stubGlobal('navigator', { doNotTrack: '1' })
  expect(installRetailPageviews(umamiId, baiduId)).toBeUndefined()
  expect(document.querySelector(`${baiduScript},${umamiScript}`)).toBeNull()
})

/** 即使构建产物带有两个统计 ID，本地和其他站点也不应该加载脚本。 */
it.each(['http://localhost:3000', 'https://preview.luobo.world'])(
  'skips both scripts on %s',
  (origin) => {
    vi.stubGlobal('location', { origin })
    expect(installRetailPageviews(umamiId, baiduId)).toBeUndefined()
    expect(document.querySelector(`${baiduScript},${umamiScript}`)).toBeNull()
  }
)

/** 首屏和站内导航按真实路径去重，报表只收到模板，不含动态参数。 */
it('queues one native Baidu PV per path and sends only route templates', () => {
  vi.stubEnv('VITE_BAIDU_TONGJI_ID', baiduId)
  history.replaceState(null, '', '/?source=test')
  const record = installRetailPageviews('')
  record?.('/', '/')
  record?.('/', '/')
  record?.('/pricing/first', '/pricing/$modelId')
  record?.('/pricing/second', '/pricing/$modelId')
  expect(document.querySelectorAll(baiduScript)).toHaveLength(1)
  const script = document.querySelector<HTMLScriptElement>(baiduScript)
  expect(script?.src).toBe(`https://hm.baidu.com/hm.js?${baiduId}`)
  expect(script?.referrerPolicy).toBe('strict-origin')
  expect(client._hmt).toEqual([
    ['_setAutoPageview', false],
    ['_setReferrerOverride', ''],
    ['_trackPageview', '/'],
    ['_setReferrerOverride', '/'],
    ['_trackPageview', '/pricing/$modelId'],
    ['_setReferrerOverride', '/pricing/$modelId'],
    ['_trackPageview', '/pricing/$modelId'],
  ])
})

/** 首次外部来源只保留站点地址，同站回跳和非网页来源都要显式清空。 */
it.each([
  ['https://example.org/path?source=test', 'https://example.org'],
  ['https://luobo.world/oauth/site-sso?code=temporary', ''],
  ['about:blank', ''],
])('sanitizes the Baidu referrer for %s', (referrer, expected) => {
  vi.spyOn(document, 'referrer', 'get').mockReturnValue(referrer)
  installRetailPageviews('', baiduId)?.('/docs', '/docs/')
  expect(client._hmt).toContainEqual(['_setReferrerOverride', expected])
})

/** 授权、重置和支付回调不初始化脚本，正常页面仍可开启采集。 */
it('delays Baidu until navigation leaves sensitive callback pages', () => {
  const record = installRetailPageviews('', baiduId)
  history.replaceState(null, '', '/oauth/site-sso?code=temporary')
  record?.('/oauth/site-sso', '/oauth/$provider')
  history.replaceState(null, '', '/user/reset?token=temporary')
  record?.('/user/reset', '/user/reset')
  history.replaceState(null, '', '/wallet?pay=success')
  record?.('/wallet', '/wallet/')
  expect(document.querySelector(baiduScript)).toBeNull()
  history.replaceState(null, '', '/docs')
  record?.('/docs', '/docs/')
  expect(client._hmt).toContainEqual(['_trackPageview', '/docs/'])
})

/** 百度 SDK 接管全局队列后，后续导航应投递给新接口。 */
it('uses the live Baidu queue after the SDK takes over', () => {
  const record = installRetailPageviews('', baiduId)
  record?.('/', '/')
  const push = vi.fn()
  client._hmt = { push }
  record?.('/docs', '/docs/')
  expect(push.mock.calls).toEqual([
    [['_setReferrerOverride', '/']],
    [['_trackPageview', '/docs/']],
  ])
})

/** 脚本一直没有加载时，只保留首屏设置和最近 16 对来源与 PV。 */
it('bounds buffered pageviews without dropping the privacy settings', () => {
  const record = installRetailPageviews('', baiduId)
  record?.('/', '/')
  for (let index = 0; index < 16; index++) {
    record?.(`/pricing/${index}`, '/pricing/$modelId')
  }
  expect(client._hmt).toHaveLength(33)
  expect(client._hmt).toContainEqual(['_setAutoPageview', false])
  expect(client._hmt).not.toContainEqual(['_setReferrerOverride', ''])
  expect(client._hmt).toContainEqual(['_setReferrerOverride', '/'])
  expect(client._hmt).not.toContainEqual(['_trackPageview', '/'])
})

/** 同一文档只允许一个百度队列，已有的安装不能被另一个路由监听器覆盖。 */
it('avoids a second script and duplicate PV for an existing Baidu queue', () => {
  const record = installRetailPageviews('', baiduId)
  record?.('/', '/')
  expect(installRetailPageviews('', baiduId)).toBeUndefined()
  expect(document.querySelectorAll(baiduScript)).toHaveLength(1)
  expect(client._hmt).toHaveLength(3)
})

/** 百度被拦截后停止缓冲，但不能让另一个平台漏掉后续路由。 */
it('keeps reporting to Umami after Baidu fails to load', async () => {
  const record = installRetailPageviews(umamiId, baiduId)
  record?.('/', '/')
  document.querySelector(baiduScript)?.dispatchEvent(new Event('error'))
  const track = vi.fn().mockResolvedValue(undefined)
  client.umami = { track }
  document.querySelector(umamiScript)?.dispatchEvent(new Event('load'))
  record?.('/docs', '/docs/')
  await vi.waitFor(() => {
    expect(track).toHaveBeenCalledWith(
      expect.objectContaining({ url: '/docs/', referrer: '/' })
    )
  })
  expect(client._hmt).toEqual([])
})

const googleId = 'G-012345ABCD'
const googleFrame = 'iframe[src="/retail-analytics.html"]'

/** 生产域名之外、请勿追踪或误填容器编号时，不创建 Google 文档。 */
it('respects GA4 deployment and tracking boundaries', () => {
  expect(installRetailPageviews('', '', 'GTM-012345ABCD')).toBeUndefined()
  vi.stubGlobal('location', { origin: 'https://host.luobo.world' })
  expect(installRetailPageviews('', '', googleId)).toBeUndefined()
  vi.unstubAllGlobals()
  vi.stubGlobal('navigator', { doNotTrack: '1' })
  expect(installRetailPageviews('', '', googleId)).toBeUndefined()
})

/** 只允许固定的规范页面进入独立统计文档，离开后即使脚本迟到也不再启动。 */
it('reports public GA4 pages once without callback or search parameters', () => {
  vi.stubEnv('VITE_GA4_MEASUREMENT_ID', googleId)
  vi.spyOn(document, 'referrer', 'get').mockReturnValue(
    'https://search.example/q?secret'
  )
  const record = installRetailPageviews('', '')
  history.replaceState(null, '', '/?secret#token')
  record?.('/', '/')
  record?.('/pricing/', '/pricing')
  record?.('/pricing', '/pricing')
  record?.('/docs', '/docs/')
  const frame = document.querySelector<HTMLIFrameElement>(googleFrame)
  if (!frame?.contentDocument) throw new Error('missing GA4 frame')
  // jsdom 不会加载子文档资源，使用真实静态文件模拟浏览器解析完成。
  frame.contentDocument.write(
    readFileSync('public/retail-analytics.html', 'utf8')
  )
  expect(frame.referrerPolicy).toBe('no-referrer')
  frame.dispatchEvent(new Event('load'))
  expect(document.querySelector('script[src*="googletagmanager"]')).toBeNull()
  expect(frame.contentDocument?.querySelector('script')?.src).toContain(
    googleId
  )
  const client = frame.contentWindow as Window & { dataLayer: IArguments[] }
  const events = client.dataLayer.map((args) => [...args])
  expect(events[1][2]).toMatchObject({
    send_page_view: false,
    allow_google_signals: false,
  })
  expect(JSON.stringify(events)).not.toMatch(/secret|token/)
  expect(events.slice(2).map((event) => event[2].page_location)).toEqual([
    'https://luobo.world/',
    'https://luobo.world/pricing',
    'https://luobo.world/docs',
  ])
  expect(events[2][2].page_referrer).toBe('https://search.example')
  for (const path of [
    '/wallet',
    '/keys',
    '/sign-in',
    '/usage-logs/common',
    '/pricing/private',
  ]) {
    record?.(path, '/')
    expect(document.querySelector(googleFrame)).toBeNull()
  }
  record?.('/docs', '/docs/')
  const next = document.querySelector<HTMLIFrameElement>(googleFrame)
  if (!next) throw new Error('missing second GA4 frame')
  expect(next).not.toBe(frame)
  const doc = next.contentDocument
  record?.('/dashboard', '/dashboard')
  next.dispatchEvent(new Event('load'))
  expect(doc?.querySelector('script')).toBeNull()
})
