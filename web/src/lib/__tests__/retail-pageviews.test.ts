// @vitest-environment-options {"url":"https://luobo.world/"}
import { readFileSync } from 'node:fs'

import { afterEach, expect, it, vi } from 'vitest'

import { installRetailPageviews as install } from '../retail-pageviews'

const baiduId = '0123456789abcdef0123456789abcdef'
const umamiId = '01234567-89ab-cdef-0123-456789abcdef'
const client = window as Window & {
  _hmt?: unknown
  retailUmamiBeforeSend?: (
    type: string,
    payload: Record<string, unknown>
  ) => unknown
  umami?: { track: (payload: unknown) => Promise<void> }
}
const baiduFrame = 'iframe[title="Baidu Analytics"]'
const baiduScript = 'script[src^="https://hm.baidu.com/hm.js?"]'
const umamiScript = 'script[src="https://cloud.umami.is/script.js"]'

/**
 * 用固定路由模拟 TanStack 的同步模板匹配，不触发路由解析事件。
 * @param websiteId 测试用的 Umami 公开标识。
 * @param siteId 百度公开标识，省略时读取构建设置。
 * @param measurementId Google 公开标识，省略时读取构建设置。
 * @return 只供百度 SPA 和 GA 使用的导航回调。
 */
function installRetailPageviews(
  websiteId: string,
  siteId?: string,
  measurementId?: string
) {
  return install(
    (path) => {
      if (path.startsWith('/pricing/') && path !== '/pricing/') {
        return '/pricing/$modelId'
      }
      return ['/', '/pricing', '/pricing/', '/docs', '/sign-in'].includes(path)
        ? path
        : '/404'
    },
    websiteId,
    siteId,
    measurementId
  )
}

/**
 * jsdom 不加载 iframe 文档，手动交付真实静态页面并模拟 SDK 接管队列。
 * @return 独立统计文档的窗口与 hm.js 元素。
 */
function loadBaiduFrame() {
  const frame = document.querySelector<HTMLIFrameElement>(baiduFrame)
  if (!frame?.contentDocument || !frame.contentWindow) {
    throw new Error('missing Baidu frame')
  }
  frame.contentDocument.write(
    readFileSync('public/retail-analytics.html', 'utf8')
  )
  expect(frame.referrerPolicy).toBe('no-referrer')
  const child = frame.contentWindow as Window & { _hmt: unknown[] }
  frame.dispatchEvent(new Event('load'))
  const script =
    frame.contentDocument.querySelector<HTMLScriptElement>(baiduScript)
  if (!script) throw new Error('missing hm.js')
  return { child, script }
}

afterEach(() => {
  document
    .querySelectorAll(`${baiduScript},${umamiScript},iframe`)
    .forEach((script) => {
      script.remove()
    })
  delete client._hmt
  delete client.retailUmamiBeforeSend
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

/** 只启用 Umami 不必订阅路由。自动事件、来源、额外字段都经过同一出站边界。 */
it('lets Umami track history directly and replaces its default payload', () => {
  expect(installRetailPageviews(umamiId, '', '')).toBeUndefined()
  const script = document.querySelector<HTMLScriptElement>(umamiScript)
  expect(script?.dataset).toMatchObject({
    autoTrack: 'true',
    excludeSearch: 'true',
    excludeHash: 'true',
    doNotTrack: 'true',
    beforeSend: 'retailUmamiBeforeSend',
  })
  expect(script?.referrerPolicy).toBe('no-referrer')
  const send = client.retailUmamiBeforeSend
  if (!send) throw new Error('missing Umami privacy filter')
  const page = {
    url: 'https://luobo.world/pricing/private?key=private#private',
    referrer: 'https://search.example/path?code=private',
    title: 'private',
    id: 'private',
    data: { key: 'private' },
    website: 'private',
  }
  const payload = send('event', page)
  expect(payload).toMatchObject({
    website: umamiId,
    url: '/pricing/$modelId',
    referrer: 'https://search.example',
  })
  expect(JSON.stringify(payload)).not.toContain('private')
  expect(send('event', { ...page, url: '/pricing/private?tab=2' })).toBeFalsy()
  expect(
    send('event', { ...page, url: '/pricing/other', referrer: page.url })
  ).toMatchObject({ url: '/pricing/$modelId', referrer: '/pricing/$modelId' })
  for (const url of [
    '/wallet?pay=private',
    '/OAuth/site?code=private',
    '/user/reset',
    '//example.org/path',
  ]) {
    expect(send('event', { url })).toBeFalsy()
  }
  expect(
    send('event', { url: '/docs', referrer: '/oauth/hidden?code=private' })
  ).toMatchObject({ url: '/docs', referrer: '' })
  expect(send('identify', page)).toBeFalsy()
  expect(send('event', { ...page, name: 'private' })).toBeFalsy()
})

/** 授权回调在 load 前转到登录时，不能让 SDK 缓存回调地址并漏掉登录页。 */
it('starts Umami after an early callback redirect without manually sending a PV', () => {
  const ready = vi
    .spyOn(document, 'readyState', 'get')
    .mockReturnValue('interactive')
  history.replaceState(null, '', '/oauth/site-sso?code=private')
  expect(installRetailPageviews(umamiId, '', '')).toBeUndefined()
  expect(document.querySelector(umamiScript)).toBeNull()
  history.replaceState(null, '', '/sign-in')
  ready.mockReturnValue('complete')
  window.dispatchEvent(new Event('load'))
  expect(document.querySelectorAll(umamiScript)).toHaveLength(1)
  expect(
    client.retailUmamiBeforeSend?.('event', { url: location.href })
  ).toMatchObject({ url: '/sign-in' })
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

/** 百度自动首访只看到隔离文档的模板地址，加载中的后续导航不能覆盖首访来源。 */
it('uses a clean Baidu automatic landing page and queues only subsequent SPA views', () => {
  vi.stubEnv('VITE_BAIDU_TONGJI_ID', baiduId)
  history.replaceState(null, '', '/?source=private#private')
  const record = installRetailPageviews('')
  const { child, script } = loadBaiduFrame()
  expect(child.location.href).toBe('https://luobo.world/')
  expect(location.href).toBe('https://luobo.world/?source=private#private')
  expect(client._hmt).toBeUndefined()
  expect(script.src).toBe(`https://hm.baidu.com/hm.js?${baiduId}`)
  expect(script.referrerPolicy).toBe('strict-origin')
  record?.('/')
  record?.('/')
  record?.('/pricing/first')
  record?.('/pricing/second')
  expect(child._hmt).toEqual([['_setReferrerOverride', '']])
  script.dispatchEvent(new Event('load'))
  expect(child._hmt).toEqual([
    ['_setReferrerOverride', ''],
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
  installRetailPageviews('', baiduId)
  expect(loadBaiduFrame().child._hmt).toEqual([
    ['_setReferrerOverride', expected],
  ])
})

/** 授权、重置和支付回调不初始化脚本，正常页面仍可开启采集。 */
it('delays Baidu until navigation leaves sensitive callback pages', () => {
  history.replaceState(null, '', '/oauth/site-sso?code=temporary')
  const record = installRetailPageviews('', baiduId)
  record?.('/user/reset')
  record?.('/wallet')
  expect(document.querySelector(baiduFrame)).toBeNull()
  record?.('/docs')
  const { child, script } = loadBaiduFrame()
  expect(child.location.pathname).toBe('/docs')
  script.dispatchEvent(new Event('load'))
  expect(child._hmt).toEqual([['_setReferrerOverride', '']])
})

/** 百度 SDK 接管全局队列后，后续导航应投递给新接口。 */
it('uses the live Baidu queue after the SDK takes over', () => {
  const record = installRetailPageviews('', baiduId)
  const { child, script } = loadBaiduFrame()
  child._hmt = []
  const push = vi.spyOn(child._hmt, 'push')
  script.dispatchEvent(new Event('load'))
  record?.('/docs')
  expect(push.mock.calls).toEqual([
    [['_setReferrerOverride', '/']],
    [['_trackPageview', '/docs']],
  ])
})

/** 脚本一直没有加载时，只保留首屏设置和最近 16 对来源与 PV。 */
it('bounds buffered pageviews without dropping the privacy settings', () => {
  const record = installRetailPageviews('', baiduId)
  const { child, script } = loadBaiduFrame()
  for (let index = 0; index < 17; index++) {
    record?.(`/pricing/${index}`)
  }
  script.dispatchEvent(new Event('load'))
  expect(child._hmt).toHaveLength(33)
  expect(child._hmt[0]).toEqual(['_setReferrerOverride', ''])
  expect(child._hmt).not.toContainEqual(['_setReferrerOverride', '/'])
})

/** 同一文档只允许一个百度队列，已有的安装不能被另一个路由监听器覆盖。 */
it('avoids a second script and duplicate PV for an existing Baidu queue', () => {
  installRetailPageviews('', baiduId)
  expect(installRetailPageviews('', baiduId)).toBeUndefined()
  expect(document.querySelectorAll(baiduFrame)).toHaveLength(1)
  expect(loadBaiduFrame().child._hmt).toHaveLength(1)
})

/** 百度被拦截后停止缓冲，但不能让另一个平台漏掉后续路由。 */
it('keeps reporting to Umami after Baidu fails to load', () => {
  const record = installRetailPageviews(umamiId, baiduId)
  const { child, script } = loadBaiduFrame()
  script.dispatchEvent(new Event('error'))
  record?.('/docs')
  expect(
    client.retailUmamiBeforeSend?.('event', { url: '/docs' })
  ).toMatchObject({ url: '/docs' })
  expect(child._hmt).toHaveLength(1)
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
  record?.('/')
  record?.('/pricing/')
  record?.('/pricing')
  record?.('/docs')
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
  // 线上标签在 js 指令时即可能自动记录页面，禁止自动 PV 必须先于初始化。
  expect(events.slice(0, 3).map(([command]) => command)).toEqual([
    'set',
    'js',
    'config',
  ])
  expect(events[0][1]).toMatchObject({
    send_page_view: false,
    allow_google_signals: false,
  })
  expect(events[0][1]).not.toHaveProperty('user_id')
  expect(events[2][2]).toHaveProperty('send_page_view', false)
  expect(JSON.stringify(events)).not.toMatch(/secret|token/)
  expect(events.slice(3).map((event) => event[2].page_location)).toEqual([
    'https://luobo.world/',
    'https://luobo.world/pricing',
    'https://luobo.world/docs',
  ])
  expect(events[3][2].page_referrer).toBe('https://search.example')
  for (const path of [
    '/wallet',
    '/keys',
    '/sign-in',
    '/usage-logs/common',
    '/pricing/private',
  ]) {
    record?.(path)
    expect(document.querySelector(googleFrame)).toBeNull()
  }
  record?.('/docs')
  const next = document.querySelector<HTMLIFrameElement>(googleFrame)
  if (!next) throw new Error('missing second GA4 frame')
  expect(next).not.toBe(frame)
  const doc = next.contentDocument
  record?.('/dashboard')
  next.dispatchEvent(new Event('load'))
  expect(doc?.querySelector('script')).toBeNull()
})
