import { mkdir, readFile, writeFile } from 'node:fs/promises'

import { JSDOM } from 'jsdom'

import {
  applyRetailSearch,
  retailOrigin,
  retailPages,
} from '../src/lib/retail-search.ts'

// 共享的 index.html 仍供托管站及 SPA 回退使用。仅中转站 Nginx 选择这些公开页。
const output = 'dist/retail-search'
await mkdir(output, { recursive: true })
const template = await readFile('dist/index.html', 'utf8')
for (const page of retailPages) {
  const dom = new JSDOM(template)
  const doc = dom.window.document
  doc.documentElement.lang = 'zh-CN'
  const generator = doc.createElement('meta')
  generator.name = 'generator'
  generator.content = doc.title
  doc.head.append(generator)
  applyRetailSearch(doc, page.path, doc.title)

  // 无脚本时也能阅读简介及发现其他入口，保持 React 挂载点为空。
  const fallback = doc.createElement('noscript')
  const heading = doc.createElement('h1')
  heading.textContent = page.title
  const summary = doc.createElement('p')
  summary.textContent = page.description
  fallback.append(heading, summary)
  for (const other of retailPages) {
    if (page === other) continue
    const link = doc.createElement('a')
    link.href = other.path
    link.textContent = other.title.split('｜')[0]
    fallback.append(link, ' ')
  }
  doc.body.prepend(fallback)
  const name = page.path.slice(1) || 'home'
  await writeFile(`${output}/${name}.html`, dom.serialize())
  dom.window.close()
}
await writeFile(
  `${output}/robots.txt`,
  `User-agent: *\nAllow: /\n\nSitemap: ${retailOrigin}/sitemap.xml\n`
)
await writeFile(
  `${output}/sitemap.xml`,
  `<?xml version="1.0" encoding="UTF-8"?>
<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">
${retailPages.map((page) => `  <url><loc>${retailOrigin}${page.path}</loc></url>`).join('\n')}
</urlset>\n`
)
