import { useAuthStore } from '@/stores/auth-store'
import {
  analyticsAuthRoute,
  analyticsIdentity,
  useRetailAnalytics,
} from '@/stores/retail-analytics'

import { installRetailRum } from './retail-rum'
import { retailOrigin, retailPages } from './retail-search'
import { installRetailUmami } from './retail-umami'

const maxPendingViews = 16
const sensitiveRoute =
  /^\/(?:otp|forgot-password|reset|user\/reset|oauth|sso|sso-verify|wallet|pay|payment|callback|chat2link|setup)(?:\/|$)/i
export type SafeRoute = (path: string) => string | undefined

/**
 * 各 SDK 独立启动，共用的只有正式站、隐私偏好和路由脱敏规则。
 * @param match 只从路由表取模板；未知路径返回 /404，不能回传实际路径。
 * @param websiteId Umami 的公开站点 UUID，缺失时不影响百度统计。
 * @param baiduId 百度统计代码中 hm.js? 后的公开标识，不是后台数字站点编号。
 * @param googleId GA4 网站数据流的公开衡量 ID，只用于三个搜索落地页。
 * @return 仅百度 SPA 或 GA4 启用时才需要订阅已解析的路由。
 */
export function installRetailPageviews(
  match: (path: string) => string,
  websiteId: string = import.meta.env.VITE_UMAMI_WEBSITE_ID ?? '',
  baiduId: string = import.meta.env.VITE_BAIDU_TONGJI_ID ?? '',
  googleId: string = import.meta.env.VITE_GA4_MEASUREMENT_ID ?? ''
): ((path: string) => void) | undefined {
  if (location.origin !== retailOrigin || navigator.doNotTrack === '1') return

  /**
   * 原始路径和模板都要检查，避免未匹配的支付回跳被当成普通 404。
   * @param path 本站 pathname，不含查询串和片段。
   * @return 仅返回路由表中的静态模式，匹配失败时禁止回退到输入。
   */
  const safeRoute: SafeRoute = (path) => {
    if (!path.startsWith('/') || sensitiveRoute.test(path)) return
    try {
      const template = match(path)
      if (
        /^\/(?!\/)[\w/$.-]*$/.test(template) &&
        !sensitiveRoute.test(template)
      ) {
        return template
      }
    } catch {
      // 畸形编码等匹配错误不能打断页面加载或使原始 URL 进入报表。
    }
  }
  installRetailUmami(websiteId, safeRoute)
  void installRetailRum(
    import.meta.env.VITE_ALIYUN_RUM_ENDPOINT,
    safeRoute
  ).catch(() => {
    // SDK 分块被拦截时只放弃 RUM，不影响另外两个平台。
  })
  const baidu = createBaiduRecorder(baiduId, safeRoute)
  const google = createGoogleRecorder(googleId)
  if (!baidu && !google) return
  return (path) => {
    baidu?.(path)
    google?.(path)
  }
}

/**
 * 各平台只使用外站来源的协议和域名，同站回跳和直接访问不携带来源详情。
 * @return 可直接作为统计来源的站点地址，无法解析或协议不受支持时返回空串。
 */
function externalReferrer(): string {
  try {
    const source = new URL(document.referrer)
    if (
      ['https:', 'http:'].includes(source.protocol) &&
      source.origin !== location.origin
    ) {
      return source.origin
    }
  } catch {
    // 直接访问没有可解析的来源，不能退回到当前页面的完整地址。
  }
  return ''
}

type BaiduCommand =
  | ['_setReferrerOverride' | '_trackPageview', string]
  | ['_setCustomVar', 1, 'luobo_username', string, 3]
type BaiduWindow = Window & {
  _hmt: { push: (command: BaiduCommand) => unknown }
}

/**
 * 百度 hm.js 在初始化时直接读 href、标题和来源，没有逐条发送前的过滤钩子。
 * 让它在空白静态文档内自动采集首访；只有后续 SPA 跳转才调用手动 PV。
 * @param siteId 仅接受百度生成的 32 位十六进制标识。
 * @param safeRoute 将真实路径转换为可统计模板，敏感页不创建统计文档。
 * @return 后续站内访问的记录器；站点未配置或已接入时不重复安装。
 */
function createBaiduRecorder(
  siteId: string,
  safeRoute: SafeRoute
): ((path: string) => void) | undefined {
  if (
    !/^[0-9a-f]{32}$/i.test(siteId) ||
    window.top !== window ||
    '_hmt' in window ||
    document.querySelector('iframe[title="Baidu Analytics"]')
  ) {
    return
  }

  let previous: string | undefined
  let lastPath: string | undefined
  let client: BaiduWindow | undefined
  let disabled = false
  const pending: [string, string, string | undefined][] = []

  /** 脚本被拦截、静态文档缺失或 SDK 抛错时停止积压，不能退回到主文档统计。 */
  function disable() {
    disabled = true
    pending.length = 0
  }

  /** 必须等自动 PV 初始化完成再写来源，否则排队的 SPA 命令会改掉首访来源。 */
  function flush() {
    if (!client || disabled) return
    try {
      for (const [referrer, url, username] of pending) {
        // 当前免费版 hm.js 支持页面级变量。延迟到达的 PV 只有在原账号仍开启关联时才能附加用户名。
        const link = username && username === analyticsIdentity('baidu')
        client._hmt.push(['_setReferrerOverride', referrer])
        if (link) {
          client._hmt.push(['_setCustomVar', 1, 'luobo_username', username, 3])
        }
        client._hmt.push(['_trackPageview', url])
        // 页面级变量仍留在 hm.js 的内存中，必须在下一次计时、退出或换号前立即清掉。
        if (link) {
          client._hmt.push(['_setCustomVar', 1, 'luobo_username', '', 3])
        }
      }
      pending.length = 0
    } catch {
      disable()
    }
  }

  /**
   * 用实际路径去重，两个不同模型即使模板相同也各记一次。
   * @param path 只在内存用于比较的 pathname，不能直接写入 iframe 或 SDK。
   */
  function visit(path: string) {
    if (disabled || path === lastPath || navigator.doNotTrack === '1') return
    lastPath = path
    const template = safeRoute(path)
    if (!template) return
    const username =
      analyticsAuthRoute.test(path) || analyticsAuthRoute.test(template)
        ? undefined
        : analyticsIdentity('baidu')
    if (previous) {
      if (pending.length === maxPendingViews) pending.shift()
      pending.push([previous, template, username])
      previous = template
      flush()
      return
    }
    previous = template
    try {
      const frame = document.createElement('iframe')
      frame.hidden = true
      frame.title = 'Baidu Analytics'
      frame.referrerPolicy = 'no-referrer'
      frame.src = '/retail-analytics.html'
      frame.addEventListener('error', disable)
      frame.addEventListener(
        'load',
        () => {
          try {
            const doc = frame.contentDocument
            const target = frame.contentWindow as BaiduWindow | null
            if (
              !doc?.head ||
              doc.querySelector('#root') ||
              !target ||
              disabled
            ) {
              disable()
              return
            }
            // 只替换子文档地址，不改用户历史、授权码、付款参数或顶层页面的来源策略。
            target.history.replaceState(null, '', template)
            const commands: BaiduCommand[] = [
              ['_setReferrerOverride', externalReferrer()],
            ]
            const script = doc.createElement('script')
            if (username && username === analyticsIdentity('baidu')) {
              commands.push(['_setCustomVar', 1, 'luobo_username', username, 3])
              // 自动首访由脚本执行时读取队列。等待下载期间关闭关联时，不能把旧名字交给迟到的脚本。
              /** 脚本接管前只撤销本次身份命令，保留脱敏来源。 */
              const clear = (): void => {
                if (username !== analyticsIdentity('baidu')) {
                  commands.splice(1, 1)
                }
              }
              const stopAuth = useAuthStore.subscribe(clear)
              const stopPreferences = useRetailAnalytics.subscribe(clear)
              /** 脚本接管或加载失败后，原始队列不再需要监听偏好变化。 */
              const stop = (): void => {
                stopAuth()
                stopPreferences()
              }
              script.addEventListener('load', stop, { once: true })
              script.addEventListener('error', stop, { once: true })
            }
            target._hmt = commands
            script.src = `https://hm.baidu.com/hm.js?${siteId}`
            script.async = true
            // 无 Referer 时百度可能返回空脚本，只给 hm.js 提供本站来源。
            script.referrerPolicy = 'strict-origin'
            script.addEventListener('error', disable)
            script.addEventListener('load', () => {
              client = target
              if (username) {
                client._hmt.push(['_setCustomVar', 1, 'luobo_username', '', 3])
              }
              flush()
            })
            doc.head.appendChild(script)
          } catch {
            disable()
          }
        },
        { once: true }
      )
      document.body.appendChild(frame)
    } catch {
      disable()
    }
  }

  visit(location.pathname)
  return visit
}

/**
 * 让 GA4 的增强型衡量只监听独立文档，不监听主应用的历史记录、表单和点击。
 * @param id 已发布的 GA4 数据流标识，不能用 GTM 容器编号代替。
 * @return 接收真实路径并按搜索页白名单过滤的函数，未启用时返回空。
 */
function createGoogleRecorder(
  id: string
): ((path: string) => void) | undefined {
  if (!/^G-[A-Z0-9]{10}$/.test(id) || window.top !== window) return
  let frame: HTMLIFrameElement | undefined
  let previous = externalReferrer()
  let last: string | undefined
  let queue: IArguments[] = []
  let loading = true
  let linked: string | undefined
  let stopAuth: (() => void) | undefined
  let stopPreferences: (() => void) | undefined

  /**
   * 使用 Google 标签要求的 arguments 队列，不能直接压入参数数组。
   * @param _args 当前独立统计文档的命令及参数，账号只允许通过 set 设置。
   */
  function gtag(..._args: unknown[]) {
    queue.push(arguments)
  }

  /** 切换账号或关闭关联时先清理未消费的配置，再通知运行中的 Google 标签解除关联。 */
  function clearStaleIdentity(): void {
    if (!linked || linked === analyticsIdentity('ga4')) return
    linked = undefined
    if (loading) {
      // 首条 set 还负责禁止自动 PV，不能整条删除。后续 set 只用于换号，撤销时全部丢弃。
      if (queue[0]?.[0] === 'set') delete queue[0][1].user_id
      for (let index = queue.length - 1; index > 0; index--) {
        if (queue[index][0] === 'set') queue.splice(index, 1)
      }
    } else {
      gtag('set', { user_id: null })
    }
  }

  return (path) => {
    const page = retailPages.find(
      (item) => item.path === (path.replace(/\/$/, '') || '/')
    )
    if (!page || navigator.doNotTrack === '1') {
      // 离开公开页就销毁统计文档，避免控制台停留时间算到上一页。
      frame?.remove()
      stopAuth?.()
      stopPreferences?.()
      linked = undefined
      queue = []
      frame = undefined
      previous = ''
      last = undefined
      return
    }
    if (last === page.path) return
    clearStaleIdentity()
    const userId = analyticsIdentity('ga4')
    last = page.path
    const fields = {
      page_location: retailOrigin + page.path,
      page_title: page.title,
      page_referrer: previous,
    }
    previous = fields.page_location
    if (!frame) {
      // about:blank 和 srcdoc 会继承父页面的地址信息，使用无参数的独立静态入口。
      const target = document.createElement('iframe')
      frame = target
      target.hidden = true
      target.title = 'Google Analytics'
      target.referrerPolicy = 'no-referrer'
      target.src = '/retail-analytics.html'
      loading = true
      stopAuth = useAuthStore.subscribe(clearStaleIdentity)
      stopPreferences = useRetailAnalytics.subscribe(clearStaleIdentity)
      linked = userId
      queue = []
      // 站点的 Google 标签在处理 js 时已初始化。只写后续 config 会漏掉 uid，
      // 还会先把统计 iframe 误计为一次浏览。set 的作用域只限这个 GA4 子文档。
      const settings = {
        send_page_view: false,
        allow_google_signals: false,
        allow_ad_personalization_signals: false,
      }
      gtag('set', { ...settings, ...(userId && { user_id: userId }) })
      gtag('js', new Date())
      gtag('config', id, { ...fields, ...settings })
      target.addEventListener(
        'load',
        () => {
          const doc = target.contentDocument
          // 旧页面的迟到回调或静态文件缺失时的 SPA 回退都不能启动第二个脚本。
          if (target !== frame || !doc?.head || doc.querySelector('#root')) {
            return
          }
          clearStaleIdentity()
          const client = target.contentWindow as Window & {
            dataLayer: IArguments[]
          }
          client.dataLayer = queue
          const tag = doc.createElement('script')
          tag.async = true
          tag.src = `https://www.googletagmanager.com/gtag/js?id=${id}`
          tag.addEventListener('load', () => {
            if (target === frame) loading = false
          })
          doc.head.appendChild(tag)
        },
        { once: true }
      )
      document.body.appendChild(target)
    } else if (userId && linked !== userId) {
      // 会话可能晚于首屏恢复。只更新后续事件的身份，不能补报首屏或重复配置标签。
      linked = userId
      gtag('set', { user_id: userId })
    }
    // 脚本被拦截时保留初始化指令，只缓存最近的浏览事件。
    if (loading && queue.length >= maxPendingViews + 3) {
      const oldest = queue.findIndex((command) => command[0] === 'event')
      if (oldest >= 0) queue.splice(oldest, 1)
    }
    gtag('event', 'page_view', fields)
  }
}
