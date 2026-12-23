import { createRetailRumRecorder } from './retail-rum'
import { retailOrigin, retailPages } from './retail-search'

// 站点 ID 均为公开标识；未配置的平台不加载脚本。
export const retailWebsiteId = import.meta.env.VITE_UMAMI_WEBSITE_ID ?? ''
const maxPendingViews = 16

type UmamiFields = {
  website: string
  hostname: string
  language: string
  screen: string
}
type Tracker = {
  track: (
    page: UmamiFields & { url: string; referrer: string }
  ) => Promise<unknown>
}

/**
 * 统计平台共用同一次路由解析结果，预加载和同路径的参数变化都不重复计算。
 *
 * @param websiteId Umami 的公开站点 UUID，缺失时不影响百度统计。
 * @param baiduId 百度统计代码中 hm.js? 后的公开标识，不是后台数字站点编号。
 * @param googleId GA4 网站数据流的公开衡量 ID，只用于三个搜索落地页。
 * @return 在正式站且至少一个平台启用时返回路由记录函数，否则不订阅路由。
 */
export function installRetailPageviews(
  websiteId: string,
  baiduId: string = import.meta.env.VITE_BAIDU_TONGJI_ID ?? '',
  googleId: string = import.meta.env.VITE_GA4_MEASUREMENT_ID ?? ''
): ((path: string, routeTemplate: string) => void) | undefined {
  if (location.origin !== retailOrigin || navigator.doNotTrack === '1') return

  const umami = installUmamiPageviews(websiteId)
  const baidu = createBaiduRecorder(baiduId)
  const google = createGoogleRecorder(googleId)
  const rum = createRetailRumRecorder(import.meta.env.VITE_ALIYUN_RUM_ENDPOINT)
  if (!umami && !baidu && !google && !rum) return

  let lastPath: string | undefined
  return (path, routeTemplate) => {
    // RUM 的性能和异常监听跨路由存活，敏感页也必须通知它暂停。
    rum?.(path, routeTemplate)
    if (lastPath === path) return
    lastPath = path
    umami?.(routeTemplate)
    baidu?.(routeTemplate)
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
  | ['_setAutoPageview', false]
  | ['_setReferrerOverride' | '_trackPageview', string]

/**
 * 延迟到首个可统计的页面再加载百度脚本，避免回调页直接初始化第三方 SDK。
 * @param siteId 仅接受百度生成的 32 位十六进制标识。
 * @return 向百度原生队列写入路由模板的函数，站点未配置或已接入时不重复安装。
 */
function createBaiduRecorder(
  siteId: string
): ((routeTemplate: string) => void) | undefined {
  const client = window as Window & {
    _hmt?: { push: (command: BaiduCommand) => unknown }
  }
  if (!/^[0-9a-f]{32}$/i.test(siteId) || client._hmt) return

  const commandsPerPage = 2
  let previous = externalReferrer()
  let queue: BaiduCommand[] | undefined
  let disabled = false
  return (routeTemplate) => {
    // 授权、重置链接和付款返回页可能携带一次性参数，不用它们初始化或触发统计。
    if (
      disabled ||
      /^\/(?:oauth|sso|sso-verify|reset|user\/reset)(?:\/|$)/.test(
        routeTemplate
      ) ||
      (location.search && /^\/wallet(?:\/|$)/.test(routeTemplate))
    ) {
      return
    }

    try {
      if (!queue) {
        // 先关掉自动首屏，避免百度脚本初始化和路由解析各记一次 PV。
        if (client._hmt) return
        queue = [['_setAutoPageview', false]]
        client._hmt = queue
        const script = document.createElement('script')
        script.src = `https://hm.baidu.com/hm.js?${siteId}`
        script.async = true
        // 站点默认不发 Referer，百度会返回空脚本。只为 hm.js 提供来源站点，不带路径和参数。
        script.referrerPolicy = 'strict-origin'
        script.addEventListener('error', () => {
          disabled = true
          queue?.splice(0)
        })
        document.head.appendChild(script)
      }
      // SDK 接管前只保留最近的访问，成对丢弃来源和 PV，保留首条禁用自动首屏的命令。
      if (
        client._hmt === queue &&
        queue.length >= 1 + commandsPerPage * maxPendingViews
      ) {
        queue.splice(1, commandsPerPage)
      }
      // 百度默认可能用当前完整地址作为首次 PV 的来源，空来源也要显式覆盖。
      client._hmt?.push(['_setReferrerOverride', previous])
      client._hmt?.push(['_trackPageview', routeTemplate])
      previous = routeTemplate
    } catch {
      // 第三方脚本被拦截或执行失败时，不能打断导航或影响 Umami。
      disabled = true
    }
  }
}

/**
 * 初始化独立的 Umami 发送队列，百度统计不依赖该脚本的加载结果。
 * @param websiteId 当前零售站的公开 Umami UUID。
 * @return 只接收路由模板的发送函数，标识无效时关闭 Umami。
 */
function installUmamiPageviews(
  websiteId: string
): ((routeTemplate: string) => void) | undefined {
  if (!/^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/i.test(websiteId)) return

  const script = document.createElement('script')
  script.src = 'https://cloud.umami.is/script.js'
  script.async = true
  script.referrerPolicy = 'no-referrer'
  script.dataset.websiteId = websiteId
  // 自动监听 History 会与路由事件重复，也可能读到付款或登录回调中的参数。
  script.dataset.autoTrack = 'false'
  const pending: { url: string; referrer: string }[] = []
  let tracker: Tracker | undefined
  let previous = externalReferrer()
  let sending = false
  let disabled = false

  /** 串行发送，避免首次请求还未取得访客缓存时，后续跳转先行发送。统计失败不阻塞页面。 */
  async function flush() {
    if (!tracker || sending) return
    sending = true
    try {
      while (pending.length) {
        const page = pending.shift()
        if (!page) break
        // 只发送路由模板和来源模板，防止 SDK 默认载荷带上页面标题、完整 URL 或查询参数。
        await tracker.track({
          website: websiteId,
          hostname: location.hostname,
          language: navigator.language,
          screen: `${window.innerWidth}x${window.innerHeight}`,
          ...page,
        })
      }
    } catch {
      /* 统计不可用时不重试本次事件，以免重复记账。 */
    } finally {
      sending = false
    }
  }
  script.addEventListener('load', () => {
    tracker = (window as Window & { umami?: Tracker }).umami
    if (tracker) void flush()
  })
  script.addEventListener('error', () => {
    disabled = true
    pending.length = 0
  })
  document.head.appendChild(script)
  return (routeTemplate) => {
    if (disabled) return
    // 脚本慢或被拦截时限制积压，路由永远不用等待统计服务。
    if (pending.length === maxPendingViews) pending.shift()
    pending.push({ url: routeTemplate, referrer: previous })
    previous = routeTemplate
    void flush()
  }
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
