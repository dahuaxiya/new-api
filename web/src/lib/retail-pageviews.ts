// 站点 ID 是公开标识。在取得站点所有者的 ID 前保持关闭；此处不存放账号令牌。
export const retailWebsiteId = import.meta.env.VITE_UMAMI_WEBSITE_ID ?? ''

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
 * 为零售站安装站内路由浏览量采集，并尊重浏览器的请勿追踪设置。
 *
 * @param websiteId Umami Cloud 为 luobo.world 创建后提供的公开站点 ID；为空或格式不符时禁用采集。
 * @return 只在正式零售域名和有效站点 ID 下返回记录函数；其他环境返回 undefined。
 */
export function installRetailPageviews(websiteId: string) {
  if (
    location.hostname !== 'luobo.world' ||
    navigator.doNotTrack === '1' ||
    !/^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/i.test(websiteId)
  )
    return

  const script = document.createElement('script')
  script.src = 'https://cloud.umami.is/script.js'
  script.async = true
  script.referrerPolicy = 'no-referrer'
  script.dataset.websiteId = websiteId
  // 自动监听 History 会与路由事件重复，也可能读到付款或登录回调中的参数。
  script.dataset.autoTrack = 'false'
  const pending: { url: string; referrer: string }[] = []
  let tracker: Tracker | undefined
  let lastPath: string | undefined
  let previous = ''
  let sending = false
  let disabled = false
  try {
    // 首次访问只保留外部来源站点；同站来源可能包含账户、会话或支付信息。
    const source = new URL(document.referrer)
    if (
      ['https:', 'http:'].includes(source.protocol) &&
      source.origin !== location.origin
    )
      previous = source.origin
  } catch {
    /* 直接访问没有来源。 */
  }

  /** 串行发送，避免首次请求还未取得访客缓存时，后续跳转先行发送。统计失败不阻塞页面。 */
  async function flush() {
    if (!tracker || sending) return
    sending = true
    try {
      while (pending.length) {
        const page = pending.shift()!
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
  script.onload = () => {
    tracker = (window as Window & { umami?: Tracker }).umami
    if (tracker) void flush()
  }
  script.onerror = () => {
    disabled = true
    pending.length = 0
  }
  document.head.appendChild(script)
  return (path: string, routeTemplate: string) => {
    if (disabled || lastPath === path) return
    lastPath = path
    // 脚本慢或被拦截时限制积压，路由永远不用等待统计服务。
    if (pending.length === 16) pending.shift()
    pending.push({ url: routeTemplate, referrer: previous })
    previous = routeTemplate
    void flush()
  }
}
