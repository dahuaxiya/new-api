/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { QueryClientProvider } from '@tanstack/react-query'
import { RouterProvider, createRouter } from '@tanstack/react-router'
import { StrictMode } from 'react'
import ReactDOM from 'react-dom/client'

import { installBuildMetadata } from '@/lib/build-metadata'
import { applyFaviconToDom } from '@/lib/dom-utils'
import '@/lib/dayjs'
import { initializeFrontendCache } from '@/lib/frontend-cache'
import { createAppQueryClient } from '@/lib/query-client'
import { installRetailPageviews } from '@/lib/retail-pageviews'
import { applyRetailSearch, retailOrigin } from '@/lib/retail-search'
import { readCachedStatus, statusQueryOptions } from '@/lib/status-query'

import { DirectionProvider } from './context/direction-provider'
import { FontProvider } from './context/font-provider'
import { ThemeProvider } from './context/theme-provider'
import i18n from './i18n/config'
import { toIntlLocale } from './i18n/languages'
// Generated Routes
import { routeTree } from './routeTree.gen'

// Styles
import './styles/index.css'

// Ensure VChart theme is initialized before any chart mounts (prevents white default theme flash)
// VChart theme is driven by our ThemeProvider (html.light/html.dark) via per-chart `theme` prop.
initializeFrontendCache()
installBuildMetadata()

const queryClient = createAppQueryClient(() => {
  void router.navigate({ to: '/500' })
})

// Create a new router instance
const router = createRouter({
  routeTree,
  context: { queryClient },
  defaultPreload: 'intent',
  defaultPreloadStaleTime: 0,
})

// SDK 在首屏守卫和接口请求前启动。同步匹配只用于隐藏动态参数，不触发预加载或导航。
const recordPageview = installRetailPageviews((pathname) => {
  const [, params, route] = router.getMatchedRoutes(pathname)
  return !route || (route.path !== '/' && params['**'])
    ? '/404'
    : route.fullPath
})
if (recordPageview) {
  // 只有百度后续 SPA 浏览和原有 GA4 落地页需要已完成的导航。
  router.subscribe('onResolved', ({ toLocation }) => {
    recordPageview(toLocation.pathname)
  })
}

// 成功、错误和已登录分支都要释放首帧。密码表单交给布局，在真实插画解码后接管。
if (document.querySelector('#retail-arrival-frame')) {
  const unsubscribe = router.subscribe('onResolved', ({ toLocation }) => {
    if (toLocation.pathname === '/sign-in') return
    window.dispatchEvent(new Event('retail-arrival-ready'))
    unsubscribe()
  })
}

// Register the router instance for type safety
declare module '@tanstack/react-router' {
  interface Register {
    router: typeof router
  }
}

// Render the app
const rootElement = document.querySelector<HTMLElement>('#root')
if (!rootElement) {
  throw new Error('Root element not found')
}
/** 系统名可能在跳转后才返回，始终按当前地址更新标题，防止迟到的响应覆盖公开页。 */
;(function initSystemBranding() {
  try {
    if (typeof window === 'undefined' || typeof document === 'undefined') return
    const retail = window.location.origin === retailOrigin
    let systemName = 'luobocode · 中转站'
    /** 缓存和网络响应复用同一入口，其他站点继续显示自己的系统名称。 */
    const apply = (name: string) => {
      if (retail) {
        systemName = name
        applyRetailSearch(document, window.location.pathname, name)
        return
      }
      document.title = name
      const metaTitle = document.querySelector(
        'meta[name="title"]'
      ) as HTMLMetaElement | null
      if (metaTitle) metaTitle.setAttribute('content', name)
    }
    if (retail) {
      // 直接进入页面、历史记录跳转和应用内导航都要更新，预加载不改当前页面。
      apply(systemName)
      router.subscribe('onResolved', () => apply(systemName))
      /** 标注实际界面语言，同时保留用户在站内切换语言的选择。 */
      const syncLanguage = (language: string) => {
        document.documentElement.lang = toIntlLocale(language) ?? 'zh-CN'
      }
      i18n.on('languageChanged', syncLanguage)
      if (i18n.resolvedLanguage) syncLanguage(i18n.resolvedLanguage)
    }
    // Cache-first
    const cached = readCachedStatus()
    if (cached?.system_name) apply(cached.system_name as string)
    if (cached?.logo) applyFaviconToDom(cached.logo as string)

    // Background refresh through the shared cache. This primes ['status']
    // before React mounts, so the root guard and every status consumer reuse
    // this one request instead of firing their own. `fetchStatus` owns the
    // localStorage write and the system-config store sync.
    queryClient
      .ensureQueryData(statusQueryOptions)
      .then((s) => {
        if (s?.system_name) apply(s.system_name as string)
        if (s?.logo) applyFaviconToDom(s.logo as string)
      })
      .catch(() => {
        /* empty */
      })
  } catch {
    /* empty */
  }
})()
if (!rootElement.innerHTML) {
  const root = ReactDOM.createRoot(rootElement)
  root.render(
    <StrictMode>
      <QueryClientProvider client={queryClient}>
        <ThemeProvider>
          <FontProvider>
            <DirectionProvider>
              <RouterProvider router={router} />
            </DirectionProvider>
          </FontProvider>
        </ThemeProvider>
      </QueryClientProvider>
    </StrictMode>
  )
}
