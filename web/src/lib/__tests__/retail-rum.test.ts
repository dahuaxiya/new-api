// @vitest-environment-options {"url":"https://luobo.world/"}
import { afterEach, expect, it, vi } from 'vitest'

import { installRetailPageviews } from '../retail-pageviews'
import { summarizeRumEvent } from '../retail-rum'

const endpoint =
  'https://test.cn-hangzhou.log.aliyuncs.com/rum/web/v2?workspace=test&service_id=demo@demo'
type SdkEvent = Parameters<typeof summarizeRumEvent>[0]

afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllEnvs()
  vi.unstubAllGlobals()
  history.replaceState(null, '', '/')
  localStorage.clear()
})

/** 关闭配置、其他站点和访客拒绝跟踪时，不能仅因为启用了 RUM 就订阅路由。 */
it('does not enable RUM for invalid endpoints, other sites or DNT', () => {
  for (const invalid of [
    '',
    `${endpoint}&extra=1`,
    endpoint.replace('aliyuncs.com', 'example.com'),
  ]) {
    vi.stubEnv('VITE_ALIYUN_RUM_ENDPOINT', invalid)
    expect(installRetailPageviews('', '', '')).toBeUndefined()
  }
  vi.stubEnv('VITE_ALIYUN_RUM_ENDPOINT', endpoint)
  vi.stubGlobal('location', { origin: 'https://preview.luobo.world' })
  expect(installRetailPageviews('', '', '')).toBeUndefined()
  vi.unstubAllGlobals()
  vi.stubGlobal('navigator', { doNotTrack: '1' })
  expect(installRetailPageviews('', '', '')).toBeUndefined()
})

/** 原始导航快照和来源可能各自带有参数，只保留模板和数值指标。 */
it('replaces page URLs with the template and drops embedded navigation data', () => {
  const summary = summarizeRumEvent(
    {
      event_type: 'view',
      type: 'perf',
      name: '/chat/private',
      url: 'https://luobo.world/chat/private?token=private#private',
      referrer: 'https://example.com/private',
      snapshots: '{"name":"private"}',
      properties: { account: 'private' },
      first_paint: 122,
      dom_complete: 'private',
    } as SdkEvent,
    '/chat/$chatId'
  )
  expect(summary).toMatchObject({
    url: 'https://luobo.world/chat/$chatId',
    first_paint: 122,
  })
  expect(JSON.stringify(summary)).not.toContain('private')
})

/** 保留同站静态资源状态码和耗时，不透传资源原始 Timing JSON。 */
it('keeps only local static resource timings and status without query or hash', () => {
  const resource = {
    event_type: 'resource',
    type: 'js',
    url: 'https://luobo.world/static/js/main.js?key=private#private',
    timing_data: '{"name":"private"}',
    status_code: 404,
    success: 0,
    duration: 123,
  } as SdkEvent
  const summary = summarizeRumEvent(resource, '/')
  expect(summary).toMatchObject({
    url: 'https://luobo.world/static/js/main.js',
    status_code: 404,
    success: 0,
    duration: 123,
  })
  expect(JSON.stringify(summary)).not.toContain('private')
  for (const url of [
    'bad url',
    'https://external.test/static/a.js',
    'https://luobo.world/api/user',
  ]) {
    expect(summarizeRumEvent({ ...resource, url }, '/')).toBeUndefined()
  }
})

/** 错误文本、调用栈和非标准错误名都可能包含业务信息。 */
it('limits JS errors to standard error classes and numeric locations', () => {
  const error = {
    event_type: 'exception',
    type: 'error',
    name: 'private',
    message: 'private',
    stack: 'private',
    file: 'private',
    line: 12,
  } as SdkEvent
  const summary = summarizeRumEvent(error, '/')
  expect(summary).toMatchObject({ name: 'Error', message: 'Error', line: 12 })
  expect(JSON.stringify(summary)).not.toContain('private')
  expect(summarizeRumEvent({ type: 'replay' }, '/')).toBeUndefined()
})

/** 用真实 SDK 组包，只在 fetch 边界截获；覆盖初始化竞态、敏感页暂停和恢复。 */
it('posts only safe route views and JS summaries across SPA navigation', async () => {
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  const post = vi.fn<typeof fetch>().mockResolvedValue(new Response(null))
  vi.stubGlobal('fetch', post)
  vi.stubEnv('VITE_ALIYUN_RUM_ENDPOINT', endpoint)
  const record = installRetailPageviews('', '', '')
  expect(record).toBeDefined()

  /** 切换浏览器地址后模拟 TanStack 的 onResolved，不把参数传给记录器。 */
  const visit = (url: string, template: string): void => {
    history.replaceState(null, '', url)
    record?.(location.pathname, template)
  }
  /** 等待懒加载结束并触发 SDK 的批量上报定时器，不依赖实际网络或固定延时。 */
  const flush = async (): Promise<void> => {
    await vi.dynamicImportSettled()
    await vi.runOnlyPendingTimersAsync()
  }

  visit('/sign-in?code=private', '/sign-in')
  visit('/', '/')
  visit('/oauth/private?code=private', '/oauth/$provider')
  await flush()
  expect(post).not.toHaveBeenCalled()

  visit('/pricing/private?token=private#private', '/pricing/$modelId')
  await flush()
  expect(post).toHaveBeenCalledTimes(1)
  visit('/pricing/private?tab=private', '/pricing/$modelId')
  visit('/pricing/other', '/pricing/$modelId')
  await flush()
  expect(post).toHaveBeenCalledTimes(2)

  // 安全页上尚未提交的事件也应在进入敏感页时清空，而不是在返回后再发。
  visit('/keys', '/keys')
  await vi.dynamicImportSettled()
  for (const path of [
    '/wallet',
    '/wallet/recharge',
    '/sso',
    '/sso-verify',
    '/reset',
    '/user/reset',
    '/otp',
    '/sign-in',
  ]) {
    visit(`${path}?code=private`, path)
    window.dispatchEvent(
      new ErrorEvent('error', { error: new Error('private') })
    )
    await flush()
  }
  expect(post).toHaveBeenCalledTimes(2)

  visit('/docs?key=private', '/docs')
  await vi.dynamicImportSettled()
  window.dispatchEvent(
    new ErrorEvent('error', { error: new TypeError('private') })
  )
  await flush()
  const events = post.mock.calls.flatMap(([url, options]) => {
    expect(url).toBe(endpoint)
    const body = String(options?.body)
    expect(body).not.toContain('private')
    const payload = JSON.parse(body)
    expect(Object.keys(payload.user)).toEqual(['id'])
    return payload.events as SdkEvent[]
  })
  expect(events.map((event) => event.name)).toEqual([
    '/pricing/$modelId',
    '/pricing/$modelId',
    '/docs',
    'TypeError',
  ])
  visit('/sign-in', '/sign-in')
})

/** 统计资源被浏览器拦截时，原有百度队列仍能记录后续导航。 */
it('keeps Baidu working if the RUM chunk fails to load', async () => {
  vi.doMock('@arms/rum-browser/core', () => {
    throw new Error('Chunk blocked')
  })
  vi.stubEnv('VITE_ALIYUN_RUM_ENDPOINT', endpoint)
  const client = window as Window & { _hmt?: unknown }
  try {
    const record = installRetailPageviews('', 'a'.repeat(32), '')
    record?.('/', '/')
    await vi.dynamicImportSettled()
    record?.('/docs', '/docs')
    expect(client._hmt).toContainEqual(['_trackPageview', '/docs'])
  } finally {
    vi.doUnmock('@arms/rum-browser/core')
    document.querySelector('script[src^="https://hm.baidu.com/"]')?.remove()
    delete client._hmt
  }
})
