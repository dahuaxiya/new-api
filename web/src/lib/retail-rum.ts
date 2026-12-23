import type { ArmsRum } from '@arms/rum-browser/core'

import { retailOrigin } from './retail-search'

type RumEvent = Parameters<ArmsRum['sendEvent']>[0]
type Visit = { path: string; template: string }

const hangzhouEndpoint =
  /^https:\/\/[a-z0-9-]+\.cn-hangzhou\.log\.aliyuncs\.com\/rum\/web\/v2\?workspace=[\w-]+&service_id=[\w-]+@[\w-]+$/
// 付款返回既有带参数的地址，也有直接回到 /wallet 的情况，整个钱包流程都不采集。
const excludedRoute =
  /^\/(?:sign-in|sign-up|login|register|otp|forgot-password|reset|user\/reset|oauth|sso|sso-verify|wallet|pay|payment|callback|chat2link|setup)(?:\/|$)/i
const allowedCollectors = new Set([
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
 * 只投递约定的字段。SDK 的 snapshots、timing_data 和错误栈也可能包含完整 URL，
 * 仅改写 url 无法去掉这些副本；新增的 SDK 字段默认不透传。
 * @param event 当前批次中的单条事件，跨路由延迟上报时可能自带原视图。
 * @param template SDK 当前视图名，只由路由解析后的模板生成。
 * @return 安全的事件摘要，不支持的事件不进入上报包。
 */
export function summarizeRumEvent(
  event: RumEvent,
  template: string
): Record<string, unknown> | undefined {
  const { event_type, type, event_id, timestamp, times } = event
  const view = event.view && { id: event.view.id, name: event.view.name }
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
    const name = view?.name ?? template
    return {
      ...base,
      ...metrics,
      name,
      url: retailOrigin + name,
      loading_type: type === 'pv' ? event.loading_type : undefined,
    }
  }
  if (event_type !== 'resource' || typeof event.url !== 'string') return
  // 只保留本站构建资源，不把 API、用户上传路径或外站跟踪地址当成静态文件。
  if (
    typeof type !== 'string' ||
    !['js', 'css', 'font', 'image', 'media'].includes(type)
  ) {
    return
  }
  try {
    const url = new URL(event.url)
    if (
      url.origin !== retailOrigin ||
      !/^\/(?:static|brand)\//.test(url.pathname)
    ) {
      return
    }
    return {
      ...base,
      ...metrics,
      name: url.pathname,
      url: url.origin + url.pathname,
      method: 'GET',
    }
  } catch {
    // 资源 URL 无法确认来源时直接忽略，不能回退到原始字符串。
    return
  }
}

/**
 * 与现有统计共用正式站域名和 Do Not Track 检查，只在首个允许的页面加载 SDK。
 * @param endpoint 由构建提供的杭州 Web v2 上报地址，不接受任意采集服务器。
 * @return 接收已解析路由的记录器，未配置或地址不匹配时不订阅。
 */
export function createRetailRumRecorder(
  endpoint?: string
): ((path: string, template: string) => void) | undefined {
  if (!endpoint || !hangzhouEndpoint.test(endpoint)) return

  let active: Visit | undefined
  let loading: Promise<ArmsRum> | undefined
  let client: ArmsRum | undefined
  let lastTemplate: string | undefined
  // 0 表示允许首屏的缓冲性能条目；敏感页期间不接受任何时间戳。
  let allowedFrom = excludedRoute.test(location.pathname) ? Infinity : 0

  /** 监听器跨页面存活，发包前还需检查浏览器是否已经跳转到未解析的新页面。 */
  const isActive = (): boolean =>
    !!active &&
    location.pathname === active.path &&
    navigator.doNotTrack !== '1'

  /** 使用无自动初始化的入口，明确选择采集器，避免加载回放或改写 fetch/XHR。 */
  const initialize = async (): Promise<ArmsRum> => {
    const [{ ArmsRum }, { createBaseCollectors }] = await Promise.all([
      import('@arms/rum-browser/core'),
      import('@arms/rum-browser/collectors/base'),
    ])
    const rum = new ArmsRum()
    await rum.init({
      endpoint,
      env: 'prod',
      trackViewsManually: true,
      trackingConsent: 'not-granted',
      remoteConfig: { enable: false },
      selfMonitor: false,
      replay: false,
      tracing: false,
      collectors: { consoleError: false, click: false, api: false },
      /** 每批只保留匿名会话、手动视图和已筛选的事件，空批次不发请求。 */
      beforeReport(bundle) {
        if (!isActive() || !bundle.view) return false
        const events = []
        for (const event of bundle.events) {
          // 浏览器可能在离开敏感页后才交付首屏性能或延迟的资源条目。
          if ((event.timestamp ?? 0) < allowedFrom) continue
          if (
            allowedFrom &&
            event.event_type === 'view' &&
            event.type !== 'pv'
          ) {
            continue
          }
          const summary = summarizeRumEvent(event, bundle.view.name)
          if (summary) events.push(summary)
        }
        if (!events.length) return false
        // SDK 自建的匿名标识用于统计 UV，不绑定站内账号，也不附加用户属性。
        return {
          workspace: bundle.workspace,
          service_id: bundle.service_id,
          app: bundle.app,
          user: { id: bundle.user.id },
          session: bundle.session,
          view: { id: bundle.view.id, name: bundle.view.name },
          net: {},
          events,
        }
      },
    })
    rum.useCollectors(
      ...createBaseCollectors().filter((item) =>
        allowedCollectors.has(item.name)
      )
    )
    return rum
  }

  /**
   * 同步暂停敏感页的采集，安全页等待 SDK 就绪后再记录。
   * @param path 用于本地导航去重的真实路径，不提交给 SDK。
   * @param template TanStack 的路由模板，不包含动态参数值。
   */
  const record = async (path: string, template: string): Promise<void> => {
    if (
      excludedRoute.test(path) ||
      excludedRoute.test(template) ||
      !/^\/[\w/$.-]*$/.test(template)
    ) {
      active = undefined
      allowedFrom = Infinity
      client?.setTrackingConsent('not-granted')
      return
    }
    if (active?.path === path) return
    if (allowedFrom === Infinity) allowedFrom = Date.now()
    const visit = { path, template }
    active = visit
    loading ??= initialize()
    client = await loading
    // 加载期间旧导航可能已经失效，特别是用户已进入登录或支付流程。
    if (visit !== active || !isActive()) return
    client.setTrackingConsent('granted')
    const name = visit.template
    if (name === lastTemplate) {
      // startView 会按模板去重，但两个不同模型详情页应各算一次 PV。
      client.sendView({ type: 'pv', name, loading_type: 'route_change' })
    } else {
      client.startView(name, {
        loading_type: lastTemplate ? 'route_change' : 'initial_load',
      })
    }
    lastTemplate = name
  }

  return (path, template) => {
    // SDK 加载或初始化失败只关闭本次统计，不阻断导航或其他统计平台。
    void record(path, template).catch(() => {
      active = undefined
    })
  }
}
