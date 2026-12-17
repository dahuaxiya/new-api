/** 只有中转站的公开页面使用这些固定地址，托管站和其他部署沿用系统设置。 */
export const retailOrigin = 'https://luobo.world'
export const retailPages = [
  {
    path: '/',
    title: 'luobocode（萝卜）｜GPT、Claude、Gemini API 中转站',
    description:
      'luobocode（萝卜）提供兼容 OpenAI 的 API，用一个地址就能调用 GPT、Claude、Gemini 和 DeepSeek。你可以比较模型价格、创建 API 密钥，查看每次调用的用量和费用。',
  },
  {
    path: '/pricing',
    title: '模型广场｜GPT、Claude、Gemini API 价格对比 · luobocode',
    description:
      '在 luobocode 模型广场查看各分组的 API 价格，对比输入、输出和缓存费用，了解模型的上下文长度和最大输出。',
  },
  {
    path: '/docs',
    title: 'API 接入指南｜配置密钥与请求示例 · luobocode',
    description:
      '按步骤接入 luobocode（萝卜）中转站。了解如何创建 API 密钥、填写接口地址、选择模型并发送第一条请求。',
  },
]

/**
 * 构建首屏与站内跳转共用一份页面信息。只使用固定路径，避免搜索词和登录参数进入分享链接。
 * @param doc 构建时的独立文档或当前浏览器文档。
 * @param pathname 公开站点的路径，不含查询参数和锚点。
 * @param systemName 非公开页面使用的系统名称，可能来自异步刷新的站点设置。
 */
export function applyRetailSearch(
  doc: Document,
  pathname: string,
  systemName: string
) {
  const page = retailPages.find(
    (item) => item.path === (pathname.replace(/\/$/, '') || '/')
  )
  // 返回控制台时也必须清理上一页的规范地址和结构化数据，不能让登录页指向首页。
  doc.head
    .querySelectorAll('[data-retail-search]')
    .forEach((node) => node.remove())
  doc.title = page?.title ?? systemName
  doc.querySelector('meta[name="title"]')?.setAttribute('content', doc.title)
  doc
    .querySelector('meta[name="description"]')
    ?.setAttribute('content', page?.description ?? '')
  if (!page) {
    // 未单独配置摘要的公开页（例如模型详情）仍允许收录。
    if (
      !/^\/(sign-in|sign-up|sso|dashboard|keys|wallet|usage-logs|groups|studio)(\/|$)/.test(
        pathname
      )
    ) {
      return
    }
    const robots = doc.createElement('meta')
    robots.name = 'robots'
    robots.content = 'noindex,follow'
    robots.dataset.retailSearch = ''
    doc.head.append(robots)
    return
  }
  const canonical = doc.createElement('link')
  canonical.rel = 'canonical'
  canonical.href = retailOrigin + page.path
  canonical.dataset.retailSearch = ''
  doc.head.append(canonical)
  for (const [property, content] of Object.entries({
    'og:site_name': 'luobocode',
    'og:type': 'website',
    'og:url': canonical.href,
    'og:title': page.title,
    'og:description': page.description,
    'og:image': `${retailOrigin}/brand/gateway-sculpture.webp`,
  })) {
    const meta = doc.createElement('meta')
    meta.setAttribute('property', property)
    meta.content = content
    meta.dataset.retailSearch = ''
    doc.head.append(meta)
  }
  // WebSite 只在域名根页面声明，给搜索引擎提供站名及中文别称。
  if (page.path === '/') {
    const schema = doc.createElement('script')
    schema.type = 'application/ld+json'
    schema.dataset.retailSearch = ''
    schema.textContent = JSON.stringify({
      '@context': 'https://schema.org',
      '@type': 'WebSite',
      name: 'luobocode',
      alternateName: ['萝卜中转站', '萝卜'],
      url: canonical.href,
      description: page.description,
      inLanguage: 'zh-CN',
    }).replaceAll('<', '\\u003c')
    doc.head.append(schema)
  }
}
