import { retailOrigin } from './retail-search'

// 两个站点 ID 都是公开标识；未配置的平台不加载脚本。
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
 * 为两个平台共用同一次路由解析结果，预加载和同路径的参数变化都不重复计算。
 *
 * @param websiteId Umami 的公开站点 UUID，缺失时不影响百度统计。
 * @param baiduId 百度统计代码中 hm.js? 后的公开标识，不是后台数字站点编号。
 * @return 在正式站且至少一个平台启用时返回路由记录函数，否则不订阅路由。
 */
export function installRetailPageviews(
  websiteId: string,
  baiduId: string = import.meta.env.VITE_BAIDU_TONGJI_ID ?? ''
): ((path: string, routeTemplate: string) => void) | undefined {
  if (location.origin !== retailOrigin || navigator.doNotTrack === '1') return

  const umami = installUmamiPageviews(websiteId)
  const baidu = createBaiduRecorder(baiduId)
  if (!umami && !baidu) return

  let lastPath: string | undefined
  return (path, routeTemplate) => {
    if (lastPath === path) return
    lastPath = path
    umami?.(routeTemplate)
    baidu?.(routeTemplate)
  }
}

/**
 * 两个平台只使用外站来源的协议和域名，同站回跳和直接访问不携带来源详情。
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
