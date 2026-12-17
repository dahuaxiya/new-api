import { expect, it } from 'vitest'

import { applyRetailSearch } from './retail-search'

/** 模拟首次加载后站点设置晚到，再从公开页进入控制台并返回。 */
it('keeps public titles on status refresh without leaking metadata across routes', () => {
  const doc = new DOMParser().parseFromString(
    '<title>New API</title><meta name="description" content="Old">',
    'text/html'
  )
  applyRetailSearch(doc, '/', 'cached')
  applyRetailSearch(doc, '/', 'updated')
  expect(doc.title).toContain('luobocode')
  expect(doc.title).toContain('API 中转站')
  const schemas = doc.querySelectorAll('script[type="application/ld+json"]')
  expect(schemas).toHaveLength(1)
  expect(JSON.parse(schemas[0].textContent ?? '{}')).toMatchObject({
    name: 'luobocode',
    url: 'https://luobo.world/',
  })
  applyRetailSearch(doc, '/pricing/', 'updated')
  expect(doc.querySelector('script')).toBeNull()
  expect(doc.querySelector('link[rel=canonical]')?.getAttribute('href')).toBe(
    'https://luobo.world/pricing'
  )
  expect(
    doc.querySelector('meta[name=description]')?.getAttribute('content')
  ).toContain('模型广场')
  applyRetailSearch(doc, '/keys', 'updated')
  expect(doc.title).toBe('updated')
  expect(doc.querySelector('link[rel=canonical],meta[property]')).toBeNull()
  expect(
    doc.querySelector('meta[name=robots]')?.getAttribute('content')
  ).toContain('noindex')
  applyRetailSearch(doc, '/docs', 'updated')
  expect(doc.querySelector('meta[name=robots]')).toBeNull()
  expect(
    doc.querySelector('meta[property="og:url"]')?.getAttribute('content')
  ).toBe('https://luobo.world/docs')
})
