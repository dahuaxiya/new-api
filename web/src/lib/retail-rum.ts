import type { ArmsRum } from '@arms/rum-browser/core'

import {
  analyticsAuthRoute,
  analyticsIdentity,
} from '@/stores/retail-analytics'

import type { SafeRoute } from './retail-pageviews'
import { retailOrigin } from './retail-search'

type RumEvent = Parameters<ArmsRum['sendEvent']>[0]

const hangzhouEndpoint =
  /^https:\/\/[a-z0-9-]+\.cn-hangzhou\.log\.aliyuncs\.com\/rum\/web\/v2\?workspace=[\w-]+&service_id=[\w-]+@[\w-]+$/
const publicBundle =
  /^\/static\/(?:js|css)\/(?:async\/)?(?:index|lib-react|vendor-tanstack|vendor-ui-primitives|locale-(?:en|fr|ja|ru|vi|zhCN|zhTW)|\d{1,8})\.[0-9a-f]{10}\.(?:js|css)$/
const allowedApis = new Set([
  '/api/status',
  '/api/notice',
  '/api/home_page_content',
  '/api/pricing',
  '/api/user/models',
  '/api/user/self/groups',
])
const allowedCollectors = new Set([
  'pv-collector',
  'xhr-collector',
  'fetch-collector',
  'click-collector',
  'perf-collector',
  'web-vitals-collector',
  'static-resource-collector',
  'exception-collector',
])
const measurements = [
  'dom_interactive',
  'dom_content_loaded',
  'dom_complete',
  'load_event',
  'first_paint',
  'first_contentful_paint',
  'first_byte_duration',
  'largest_contentful_paint',
  'first_input_delay',
  'first_input_time',
  'cumulative_layout_shift',
  'interaction_to_next_paint',
  'loading_time',
  'duration',
  'size',
  'transfer_size',
  'connect_duration',
  'ssl_duration',
  'dns_duration',
  'redirect_duration',
  'download_duration',
  'status_code',
  'success',
]

/**
 * 只对明确允许的同站接口采集耗时，避免 SDK 克隆模型流、令牌或支付响应。
 * @param value 浏览器请求地址，允许 SDK 传入相对地址或绝对地址。
 * @return 去掉参数后的固定路径，不受信任的地址返回空。
 */
function apiPath(value: string): string | undefined {
  try {
    const url = new URL(value, location.href)
    if (url.origin === retailOrigin && allowedApis.has(url.pathname)) {
      return url.pathname
    }
  } catch {
    // SDK 过滤器遇到异常默认放行，必须在这里显式收敛为拒绝。
  }
}

/**
 * 只投递约定的字段。SDK 的 snapshots、timing_data 和错误栈也可能包含完整 URL，
 * 仅改写 url 无法去掉这些副本；新增的 SDK 字段默认不透传。
 * @param event 当前批次中的单条事件，跨路由延迟上报时可能自带原视图。
 * @param template 事件所属视图的安全模板，不能直接使用批次或事件中的原始视图名。
 * @return 安全的事件摘要，不支持的事件不进入上报包。
 */
export function summarizeRumEvent(
  event: RumEvent,
  template: string
): Record<string, unknown> | undefined {
  const { event_type, type, event_id, timestamp, times } = event
  const view = event.view && { id: event.view.id, name: template }
  const base = { event_type, type, event_id, timestamp, times, view }
  if (event_type === 'exception' && type === 'error') {
    // 异常文本可能直接包含接口返回、用户输入或密钥，仅保留标准类型和出错位置。
    const name =
      typeof event.name === 'string' &&
      /^(?:Type|Range|Reference|Syntax|URI|Eval|Aggregate)?Error$/.test(
        event.name
      )
        ? event.name
        : 'Error'
    return {
      ...base,
      name,
      message: name,
      source:
        event.source === 'onUnhandledRejection' ? event.source : 'onError',
      line: typeof event.line === 'number' ? event.line : undefined,
      column: typeof event.column === 'number' ? event.column : undefined,
    }
  }

  const metrics = Object.fromEntries(
    measurements
      .filter((key) => typeof event[key] === 'number')
      .map((key) => [key, event[key]])
  )
  if (
    event_type === 'view' &&
    (type === 'pv' || type === 'perf' || type === 'webvitals')
  ) {
    const loadingType =
      event.loading_type === 'initial_load' ? 'initial_load' : 'route_change'
    return {
      ...base,
      ...metrics,
      name: template,
      url: retailOrigin + template,
      loading_type: type === 'pv' ? loadingType : undefined,
    }
  }
  if (event_type === 'action' && type === 'click') {
    // SDK 默认名称含按钮文案，XPath 和快照还可能复制链接、密钥或账号，仅保留控件类型。
    const control =
      typeof event.name === 'string' &&
      /^click on (?:[\w-]+-)?(button|a|input|select|option|textarea)(?::|$)/.exec(
        event.name
      )
    return { ...base, ...metrics, name: control ? control[1] : 'click' }
  }
  if (event_type !== 'resource' || typeof event.url !== 'string') return
  if (type === 'fetch' || type === 'xmlhttprequest') {
    // 出站再校验一次，不能依赖 SDK 预过滤；只留枚举方法和量化结果。
    const name = apiPath(event.url)
    if (!name || (event.method !== 'GET' && event.method !== 'POST')) return
    return {
      ...base,
      ...metrics,
      name,
      url: retailOrigin + name,
      method: event.method,
    }
  }
  // 只保留本站构建资源，不把 API、用户上传路径或外站跟踪地址当成静态文件。
  if (
    typeof type !== 'string' ||
    !['js', 'css', 'font', 'image', 'media'].includes(type)
  ) {
    return
  }
  try {
    const url = new URL(event.url)
    if (url.origin !== retailOrigin) return
    // 只有构建入口和公开分块保留文件名。字体和图片按类别汇总，不能让动态路径混入性能报表。
    let name = url.pathname
    if (/^\/(?:brand|static\/(?:font|image|svg))\//.test(name)) {
      if (type !== 'font' && type !== 'image') return
      name = `/static/${type}`
    } else if (name !== '/static/js/main.js' && !publicBundle.test(name)) return
    return {
      ...base,
      ...metrics,
      name,
      url: url.origin + name,
      method: 'GET',
    }
  } catch {
    // 资源 URL 无法确认来源时直接忽略，不能回退到原始字符串。
    return
  }
}

/**
 * 首屏即启动原生 History、性能、接口和点击采集，敏感页面在 SDK 内暂停上报。
 * @param endpoint 由构建提供的杭州 Web v2 上报地址，不接受任意采集服务器。
 * @param safeRoute 路由表脱敏函数，不依赖 React 挂载或异步页面解析。
 * @return 完成 SDK 初始化，不等待采集和网络上报。
 */
export async function installRetailRum(
  endpoint: string | undefined,
  safeRoute: SafeRoute
): Promise<void> {
  if (!endpoint || !hangzhouEndpoint.test(endpoint)) return

  /**
   * 同时校验真实路径和固定模板，避免别名绕过表单页面的限制。
   * @param path 当前浏览器路径，不含查询串。
   * @return 可用于性能统计的模板，未允许时返回空。
   */
  function permitted(path: string) {
    const template = safeRoute(path)
    if (
      template &&
      !analyticsAuthRoute.test(path) &&
      !analyticsAuthRoute.test(template) &&
      navigator.doNotTrack !== '1'
    ) {
      return template
    }
  }

  /**
   * 延迟事件也必须使用路由表中的模板，不能仅凭本地序号信任 SDK 给出的旧视图。
   * @param name 批次或单条事件上的视图名。
   * @return 去掉导航序号的安全模板；带原始动态参数的视图不投递。
   */
  function viewTemplate(name: string): string | undefined {
    const template = /^(\/[\w/$.-]*)#\d+$/.exec(name)?.[1]
    if (template && permitted(template) === template) return template
  }

  let allowedFrom = permitted(location.pathname) ? 0 : Infinity
  let lastPath: string | undefined
  let viewUsername: string | undefined
  let sequence = 0
  const [{ ArmsRum }, { createBaseCollectors }] = await Promise.all([
    import('@arms/rum-browser/core'),
    import('@arms/rum-browser/collectors/base'),
  ])
  const rum = new ArmsRum()
  await rum.init({
    endpoint,
    env: 'prod',
    spaMode: 'history',
    trackingConsent: allowedFrom === Infinity ? 'not-granted' : 'granted',
    remoteConfig: { enable: false },
    selfMonitor: false,
    replay: false,
    tracing: false,
    collectors: {
      consoleError: false,
      click: true,
      api: {
        filters: [
          (url: string) => !apiPath(url) || !permitted(location.pathname),
        ],
      },
    },
    /**
     * SDK 按视图名称去重。同一路径改参数不算新访问，不同模型详情仍应各计一次。
     * @param url 原生采集器捕获的完整浏览器地址，仅在本地解析。
     * @return 带本地序号的安全模板，敏感页返回不允许上报的占位符。
     */
    parseViewName(url) {
      const path = new URL(url, retailOrigin).pathname
      const template = permitted(path)
      if (!template) {
        lastPath = undefined
        allowedFrom = Infinity
        rum.setTrackingConsent('not-granted')
        return 'excluded'
      }
      if (allowedFrom === Infinity) {
        // 跨过敏感页后丢弃先前缓冲的性能条目，不能把它们挂到新的安全页面。
        allowedFrom = Date.now()
        rum.setTrackingConsent('granted')
      }
      if (path !== lastPath) {
        sequence++
        // 仅使用原生视图创建时可关联的账号，不用 setUser 回填登录前的匿名行为。
        viewUsername = analyticsIdentity('rum')
      }
      lastPath = path
      return `${template}#${sequence}`
    },
    /**
     * 逐条重建事件和归属视图，避免跨页面批次带回旧 URL 或用户上下文。
     * @param bundle SDK 按会话组装的待发数据，不直接透传。
     * @return 仅当前独立 PV 可以携带用户名，性能和交互批次继续匿名。
     */
    beforeReport(bundle) {
      if (!bundle.view || !permitted(location.pathname)) return false
      const name = viewTemplate(bundle.view.name)
      if (!name) return false
      const events = []
      for (const event of bundle.events) {
        if ((event.timestamp ?? 0) < allowedFrom) continue
        if (allowedFrom && event.event_type === 'view' && event.type !== 'pv') {
          continue
        }
        const template = event.view ? viewTemplate(event.view.name) : name
        if (!template) continue
        const summary = summarizeRumEvent(event, template)
        if (summary) events.push(summary)
      }
      if (!events.length) return false
      const currentPV =
        bundle.view.name === `${name}#${sequence}` &&
        bundle.events.length === 1 &&
        bundle.events[0].event_type === 'view' &&
        bundle.events[0].type === 'pv'
      const username =
        currentPV && viewUsername === analyticsIdentity('rum')
          ? viewUsername
          : undefined
      return {
        workspace: bundle.workspace,
        service_id: bundle.service_id,
        app: bundle.app,
        user: { id: bundle.user.id, ...(username && { name: username }) },
        session: { id: bundle.session.id },
        view: { id: bundle.view.id, name },
        net: {},
        events,
      }
    },
  })
  for (const collector of createBaseCollectors()) {
    if (!allowedCollectors.has(collector.name)) continue
    if (collector.name !== 'pv-collector') {
      rum.useCollectors(collector)
      continue
    }
    // 每条资源事件都会重置 SDK 的批量定时器，而进入敏感页必须清空未发批次。
    // 仅让原生 PV 走 SDK 的单条发送通道，仍经过同意状态、采样和 beforeReport。
    rum.useCollectors({
      name: collector.name,
      /**
       * 保留原生 History 监听和视图生命周期，不另外创建或补发 PV。
       * @param context 当前 SDK 实例提供的采集上下文。
       * @param send SDK 的事件入口，不能绕过它直接发请求。
       */
      setup(context, send) {
        collector.setup(context, (event, options) => {
          send(event, { ...options, single: true })
        })
      },
      destroy: collector.destroy.bind(collector),
    })
  }
}
