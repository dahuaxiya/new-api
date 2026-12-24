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

type BaiduCommand = ['_setReferrerOverride' | '_trackPageview', string]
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
  const pending: [string, string][] = []

  /** 脚本被拦截、静态文档缺失或 SDK 抛错时停止积压，不能退回到主文档统计。 */
  function disable() {
    disabled = true
    pending.length = 0
  }

  /** 必须等自动 PV 初始化完成再写来源，否则排队的 SPA 命令会改掉首访来源。 */
  function flush() {
    if (!client || disabled) return
    try {
      for (const [referrer, url] of pending) {
        client._hmt.push(['_setReferrerOverride', referrer])
        client._hmt.push(['_trackPageview', url])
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
    if (disabled || path === lastPath) return
    lastPath = path
    const template = safeRoute(path)
    if (!template) return
    if (previous) {
      if (pending.length === maxPendingViews) pending.shift()
      pending.push([previous, template])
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
            target._hmt = commands
            const script = doc.createElement('script')
            script.src = `https://hm.baidu.com/hm.js?${siteId}`
            script.async = true
            // 无 Referer 时百度可能返回空脚本，只给 hm.js 提供本站来源。
            script.referrerPolicy = 'strict-origin'
            script.addEventListener('error', disable)
            script.addEventListener('load', () => {
              client = target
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

  /** Google 的命令队列要求写入 arguments 对象，不能直接压入参数数组。 */
  function gtag(..._args: unknown[]) {
    queue.push(arguments)
  }

  return (path) => {
    const page = retailPages.find(
      (item) => item.path === (path.replace(/\/$/, '') || '/')
    )
    if (!page) {
      // 离开公开页就销毁统计文档，避免控制台停留时间算到上一页。
      frame?.remove()
      frame = undefined
      previous = ''
      last = undefined
      return
    }
    if (last === page.path) return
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
      queue = []
      gtag('js', new Date())
      gtag('config', id, {
        ...fields,
        send_page_view: false,
        allow_google_signals: false,
        allow_ad_personalization_signals: false,
      })
      target.addEventListener(
        'load',
        () => {
          const doc = target.contentDocument
          // 旧页面的迟到回调或静态文件缺失时的 SPA 回退都不能启动第二个脚本。
          if (target !== frame || !doc?.head || doc.querySelector('#root')) {
            return
          }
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
    }
    // 脚本被拦截时保留初始化指令，只缓存最近的浏览事件。
    if (loading && queue.length >= maxPendingViews + 2) queue.splice(2, 1)
    gtag('event', 'page_view', fields)
  }
}
