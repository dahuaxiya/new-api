// @vitest-environment-options {"url":"https://luobo.world/"}
import { afterEach, expect, it, vi } from 'vitest'

import { installRetailPageviews } from '../retail-pageviews'
import { summarizeRumEvent } from '../retail-rum'

const endpoint =
  'https://test.cn-hangzhou.log.aliyuncs.com/rum/web/v2?workspace=test&service_id=demo@demo'
type SdkEvent = Parameters<typeof summarizeRumEvent>[0]

/**
 * 模拟应用提供的静态模板，不向 RUM 发送任何导航通知。
 * @param path 不含参数的浏览器路径。
 * @return 测试路由的固定模板。
 */
function match(path: string) {
  return path.startsWith('/pricing/') ? '/pricing/$modelId' : path
}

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
    expect(installRetailPageviews(match, '', '', '')).toBeUndefined()
  }
  vi.stubEnv('VITE_ALIYUN_RUM_ENDPOINT', endpoint)
  vi.stubGlobal('location', { origin: 'https://preview.luobo.world' })
  expect(installRetailPageviews(match, '', '', '')).toBeUndefined()
  vi.unstubAllGlobals()
  vi.stubGlobal('navigator', { doNotTrack: '1' })
  expect(installRetailPageviews(match, '', '', '')).toBeUndefined()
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
  const bundle = 'https://luobo.world/static/js/async/42.0123456789.js'
  expect(summarizeRumEvent({ ...resource, url: bundle }, '/')).toMatchObject({
    url: bundle,
  })
  const image = summarizeRumEvent(
    {
      ...resource,
      type: 'image',
      url: 'https://luobo.world/brand/sk-private.png',
    },
    '/'
  )
  expect(image).toMatchObject({ url: 'https://luobo.world/static/image' })
  expect(JSON.stringify(image)).not.toContain('private')
  for (const url of [
    'bad url',
    'https://external.test/static/a.js',
    'https://luobo.world/api/user',
    'https://luobo.world/static/js/sk-private.js',
    'https://luobo.world/static/js/sk-private.0123456789.js',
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

/** API 只保留同站许可路径，绝不透传请求内容、响应头、快照和点击文本。 */
it.each(['fetch', 'xmlhttprequest'])(
  'filters %s timings and click metadata',
  (type) => {
    const request = {
      event_type: 'resource',
      type,
      method: 'GET',
      duration: 20,
      status_code: 200,
      url: 'https://luobo.world/api/status?key=private',
      message: 'private',
      snapshots: 'private',
      timing_data: 'private',
      headers: { Authorization: 'private' },
      body: 'private',
      response: 'private',
    } as SdkEvent
    const summary = summarizeRumEvent(request, '/')
    expect(summary).toMatchObject({
      name: '/api/status',
      method: 'GET',
      duration: 20,
      status_code: 200,
    })
    expect(JSON.stringify(summary)).not.toContain('private')
    for (const url of [
      '/api/token/',
      '/api/user/self',
      '/api/oauth/redirect',
      '/api/user/pay',
      '/v1/chat/completions',
      'https://example.org/api/status',
    ]) {
      expect(summarizeRumEvent({ ...request, url }, '/')).toBeUndefined()
    }
    const action = summarizeRumEvent(
      {
        event_type: 'action',
        type: 'click',
        name: 'click on button: private',
        target_name: 'private',
        snapshots: 'private',
        properties: { key: 'private' },
      } as SdkEvent,
      '/'
    )
    expect(action).toMatchObject({ name: 'button' })
    expect(JSON.stringify(action)).not.toContain('private')
  }
)

/** 用真实 SDK 监听 History 和点击，不调用应用层 PV 回调；覆盖初始化竞态、敏感页暂停和恢复。 */
it('posts only safe route views and JS summaries across SPA navigation', async () => {
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  const post = vi.fn<typeof fetch>().mockResolvedValue(new Response(null))
  vi.stubGlobal('fetch', post)
  vi.stubEnv('VITE_ALIYUN_RUM_ENDPOINT', endpoint)
  history.replaceState(null, '', '/oauth/private?code=private')
  expect(installRetailPageviews(match, '', '', '')).toBeUndefined()

  /**
   * 仅更新浏览器地址，SDK 应自行触发采集。
   * @param url 含测试敏感数据的站内地址。
   */
  const visit = (url: string): void => {
    history.pushState(null, '', url)
  }
  /** 等待懒加载结束并触发 SDK 的批量上报定时器，不依赖实际网络或固定延时。 */
  const flush = async (): Promise<void> => {
    await vi.dynamicImportSettled()
    await vi.advanceTimersByTimeAsync(2)
    await vi.runOnlyPendingTimersAsync()
  }

  await flush()
  expect(post).not.toHaveBeenCalled()

  visit('/pricing/private?token=private#private')
  await flush()
  expect(post).toHaveBeenCalledTimes(1)
  visit('/pricing/private?tab=private')
  await flush()
  visit('/pricing/other')
  await flush()
  expect(post).toHaveBeenCalledTimes(2)

  // 安全页的 PV 必须独立投递。即使马上进入钱包，已产生的 PV 不能随未发的诊断批次一起丢失。
  visit('/keys')
  await vi.advanceTimersByTimeAsync(2)
  expect(post).toHaveBeenCalledTimes(3)
  window.dispatchEvent(
    new ErrorEvent('error', { error: new RangeError('private') })
  )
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
    visit(`${path}?code=private`)
    await vi.advanceTimersByTimeAsync(2)
    window.dispatchEvent(
      new ErrorEvent('error', { error: new Error('private') })
    )
    await flush()
  }
  expect(post).toHaveBeenCalledTimes(3)

  visit('/docs?key=private')
  await vi.advanceTimersByTimeAsync(2)
  const button = document.createElement('button')
  button.id = 'private'
  button.textContent = 'private'
  document.body.appendChild(button)
  button.click()
  button.remove()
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
    '/keys',
    '/docs',
    'button',
    'TypeError',
  ])
  visit('/sign-in')
})

/** 统计资源被浏览器拦截时，原有百度队列仍能记录后续导航。 */
it('keeps Baidu working if the RUM chunk fails to load', async () => {
  vi.doMock('@arms/rum-browser/core', () => {
    throw new Error('Chunk blocked')
  })
  vi.stubEnv('VITE_ALIYUN_RUM_ENDPOINT', endpoint)
  try {
    const record = installRetailPageviews(match, '', 'a'.repeat(32), '')
    await vi.dynamicImportSettled()
    record?.('/docs')
    expect(
      document.querySelector('iframe[title="Baidu Analytics"]')
    ).not.toBeNull()
  } finally {
    vi.doUnmock('@arms/rum-browser/core')
    document.querySelector('iframe[title="Baidu Analytics"]')?.remove()
  }
})
