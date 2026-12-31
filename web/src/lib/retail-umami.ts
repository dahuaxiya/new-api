import { useAuthStore } from '@/stores/auth-store'
import {
  analyticsAuthRoute,
  analyticsIdentity,
  useRetailAnalytics,
} from '@/stores/retail-analytics'

import type { SafeRoute } from './retail-pageviews'
import { retailOrigin } from './retail-search'

const eventPages = {
  registration_success: '/sign-up',
  key_created: '/keys',
  first_model_call: '/',
  topup_success: '/wallet',
}
type RetailEvent = keyof typeof eventPages
type Payload = Record<string, unknown>
type UmamiWindow = Window & {
  umami?: {
    track: (name: RetailEvent) => Promise<unknown>
    identify?: (id: string) => Promise<unknown>
  }
  retailUmamiBeforeSend?: (type: string, payload: Payload) => Payload | false
}
let publish: ((name: RetailEvent) => void) | undefined

/**
 * 业务代码只提交固定事件名，不接受金额、账号、模型名或密钥等附加字段。
 * @param name 已经由服务端确认的业务结果，不能用于按钮点击或发起请求。
 */
export function trackRetailEvent(name: RetailEvent) {
  if (location.origin !== retailOrigin || navigator.doNotTrack === '1') return
  publish?.(name)
}

/**
 * 对已有的账户快照和入账流水做单调去重，第一次观察只设基线，不追报历史。
 * @param kind 请求数只记首次跨零，积分核销和其他充值分别按流水序号、到账时间去重。
 * @param account 仅用于浏览器内隔离账号，不进入任何统计载荷。
 * @param value 服务端确认的非负值；缺失、乱序或重复的快照不改变基线。
 */
export function observeRetailProgress(
  kind: 'requests' | 'vibe' | 'topup',
  account: number | undefined,
  value: number | undefined
) {
  if (
    !publish ||
    location.origin !== retailOrigin ||
    navigator.doNotTrack === '1' ||
    !account ||
    !Number.isSafeInteger(account) ||
    account < 1 ||
    value === undefined ||
    !Number.isSafeInteger(value) ||
    value < 0
  ) {
    return
  }

  // 对调用次数只存是否用过，不保存用量、订单号、余额、Key 或个人资料。
  const key = `luobo:analytics:${kind}:${account}`
  const current = kind === 'requests' ? Math.min(1, value) : value
  /** 先落本地去重标记再通知 SDK；关闭存储或写入失败时，宁可漏报也不反复计数。 */
  function advance() {
    // 排队等锁期间用户可能关闭跟踪，实际读写前再检查一次。
    if (
      !publish ||
      navigator.doNotTrack === '1' ||
      localStorage.getItem('umami.disabled')
    ) {
      return
    }
    // 存储丢失或损坏时按首次观察重新建基线，不能猜成零。
    const previous = Number(localStorage.getItem(key)?.trim() || Number.NaN)
    const hasBaseline = Number.isSafeInteger(previous) && previous >= 0
    if (hasBaseline && current <= previous) return
    localStorage.setItem(key, String(current))
    if (hasBaseline) {
      trackRetailEvent(
        kind === 'requests' ? 'first_model_call' : 'topup_success'
      )
    }
  }
  try {
    // 两个标签页可能同时看到同一笔入账。支持 Web Locks 时串行读写，不让业务等待锁。
    if (navigator.locks) {
      void navigator.locks.request(key, advance).catch(() => {})
    } else {
      advance()
    }
  } catch {
    // 禁止本地存储的浏览器不参与需要去重的转化统计。
  }
}

/**
 * 由 Umami 自己监听首屏、History 和前进后退，萝卜只在发包前重建允许的字段。
 * @param websiteId 零售站的公开 UUID，未配置或已加载时不重复安装。
 * @param safeRoute 只返回路由模板，回调等敏感路径返回空。
 */
export function installRetailUmami(websiteId: string, safeRoute: SafeRoute) {
  const client = window as UmamiWindow
  if (
    !/^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/i.test(websiteId) ||
    client.umami ||
    client.retailUmamiBeforeSend
  ) {
    return
  }

  let lastPath: string | undefined
  let identified: string | undefined
  /**
   * 原生 identify 关联 Sessions；SDK 没有独立的退出接口，清空本地值的请求由下方过滤器丢弃。
   * @param username 只在允许的 PV 上绑定，关闭关联或退出时立即清空，不重发任何 PV。
   */
  function identify(username?: string): void {
    if (identified === username || !client.umami?.identify) return
    identified = username
    try {
      void client.umami.identify(username ?? '').catch(() => {
        if (identified === username) identified = undefined
      })
    } catch {
      identified = undefined
    }
  }
  /** 只清理失效的身份。不能在关联开关或账号变更时把上一个页面归给新账号。 */
  function clearStaleIdentity(): void {
    if (identified && identified !== analyticsIdentity('umami')) identify()
  }
  client.retailUmamiBeforeSend = (type, payload) => {
    if (!payload || navigator.doNotTrack === '1') {
      return false
    }
    const base = {
      website: websiteId,
      hostname: location.hostname,
      language: navigator.language,
      screen: `${window.screen.width}x${window.screen.height}`,
    }
    const { name, url, referrer } = payload
    if (type === 'identify') {
      // 拒绝任意 session data 和 SDK 自带的标题、查询参数、来源等字段。
      const page = safeRoute(location.pathname)
      if (
        !page ||
        analyticsAuthRoute.test(location.pathname) ||
        analyticsAuthRoute.test(page) ||
        !identified ||
        payload.id !== identified ||
        identified !== analyticsIdentity('umami') ||
        payload.data !== undefined
      ) {
        return false
      }
      return { ...base, id: identified, url: page, referrer: '' }
    }
    if (type !== 'event') return false
    if (name !== undefined) {
      // 声明式 DOM 事件会携带 data；不能让页面内容冒充业务成功，或把表单信息带出去。
      if (
        typeof name !== 'string' ||
        !Object.hasOwn(eventPages, name) ||
        payload.data !== undefined
      ) {
        return false
      }
      return {
        ...base,
        name,
        url: eventPages[name as RetailEvent],
        referrer: '',
      }
    }
    if (typeof url !== 'string') return false
    try {
      const page = new URL(url, retailOrigin)
      // SDK 延迟处理快速导航时可能多次读到最后一个 URL，不能按模板去重不同模型。
      if (page.origin !== retailOrigin || page.pathname === lastPath) {
        return false
      }
      lastPath = page.pathname
      const template = safeRoute(page.pathname)
      if (!template) return false
      let source = ''
      if (typeof referrer === 'string' && referrer) {
        const previous = new URL(referrer, retailOrigin)
        if (previous.origin === retailOrigin) {
          source = safeRoute(previous.pathname) ?? ''
        } else if (
          previous.protocol === 'https:' ||
          previous.protocol === 'http:'
        ) {
          source = previous.origin
        }
      }
      // 冷启动在恢复登录前仍发送匿名首访；延迟的历史地址、登录表单和业务事件不带身份。
      const username =
        page.pathname === location.pathname &&
        !analyticsAuthRoute.test(page.pathname) &&
        !analyticsAuthRoute.test(template)
          ? analyticsIdentity('umami')
          : undefined
      identify(username)
      return {
        ...base,
        url: template,
        referrer: source,
        ...(username && { id: username }),
      }
    } catch {
      // 解析失败也绝不回传原始地址、标题或标识。
      return false
    }
  }

  const script = document.createElement('script')
  script.src = 'https://cloud.umami.is/script.js'
  script.async = true
  script.referrerPolicy = 'no-referrer'
  Object.assign(script.dataset, {
    websiteId,
    autoTrack: 'true',
    doNotTrack: 'true',
    excludeSearch: 'true',
    excludeHash: 'true',
    beforeSend: 'retailUmamiBeforeSend',
  })

  // 仅缓存脚本加载前的业务结果。页面访问完全由 SDK 负责，不补发、不猜测首访。
  const pending: RetailEvent[] = []
  publish = (name) => {
    if (pending.length === 16) pending.shift()
    pending.push(name)
  }
  // 登录和刷新会话都带本人累计调用数。外部客户端发起的调用在浏览器下次看到计数变化时确认。
  const unsubscribePreferences =
    useRetailAnalytics.subscribe(clearStaleIdentity)
  const unsubscribe = useAuthStore.subscribe(({ auth }, previous) => {
    clearStaleIdentity()
    if (auth.user && auth.user !== previous.auth.user) {
      observeRetailProgress('requests', auth.user.id, auth.user.request_count)
    }
  })
  /** 脚本加载失败或被拦截时，放弃本页事件，不把失败传播给注册、付款等调用方。 */
  function disable() {
    unsubscribe()
    unsubscribePreferences()
    pending.length = 0
    publish = undefined
  }
  script.addEventListener('error', disable)
  script.addEventListener('load', () => {
    if (!client.umami) {
      disable()
      return
    }
    publish = (name) => {
      try {
        void client.umami?.track(name).catch(disable)
      } catch {
        disable()
      }
    }
    for (const name of pending.splice(0)) trackRetailEvent(name)
  })
  /** 延迟加载期间仍可禁用统计，加载失败也不能影响业务流程。 */
  function load() {
    if (navigator.doNotTrack === '1') {
      disable()
      return
    }
    try {
      document.head.appendChild(script)
    } catch {
      disable()
    }
  }
  // SDK 执行时缓存首访地址，文档就绪后才开始监听 History。回调若在两者之间跳转，
  // 它会一直持有已被过滤的回调地址。仅敏感入口等到 load，普通首访仍立即自动采集。
  if (document.readyState !== 'complete' && !safeRoute(location.pathname)) {
    window.addEventListener('load', load, { once: true })
  } else {
    load()
  }
}
