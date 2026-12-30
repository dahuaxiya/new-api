import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'

import { SidebarProvider } from '@/components/ui/sidebar'
import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { AppHeader } from '../app-header'
import { PublicLayout } from '../public-layout'

let client: QueryClient
afterEach(() => {
  cleanup()
  vi.unstubAllEnvs()
  client?.clear()
  useAuthStore.getState().auth.reset()
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
})

/**
 * 用同一份站点配置验证公共页和控制台顶栏。
 * @param siteMode 站点模式，仅零售站提供下载入口。
 * @param pathname 初始路由，控制台使用带侧栏上下文的真实顶栏。
 * @return 已装载的内存路由。
 */
async function renderHeader(siteMode = '', pathname = '/') {
  client = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  })
  client.setQueryData(['status'], { site_mode: siteMode })
  useSystemConfigStore
    .getState()
    .setConfig({ systemName: 'luobocode · 中转站' })
  // 测试不挂载加载站点配置的根布局，需显式结束加载才能验证真实的头像菜单。
  useSystemConfigStore.getState().setLoading(false)
  const router = createRouter({
    routeTree: createRootRoute({
      component: () =>
        pathname === '/dashboard' ? (
          <SidebarProvider>
            <AppHeader showNotifications={false} />
          </SidebarProvider>
        ) : (
          <PublicLayout
            showNotifications={false}
            showThemeSwitch={false}
            headerProps={{ showLanguageSwitcher: false }}
          >
            <p>Home content</p>
          </PublicLayout>
        ),
    }),
    history: createMemoryHistory({ initialEntries: [pathname] }),
  })
  await router.load()
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  return router
}

/** 下载中心排在使用文档之后，可直接打开，展开菜单时不重复展示。 */
it.each([
  { pathname: '/docs', signedIn: false },
  { pathname: '/docs', signedIn: true },
  { pathname: '/dashboard', signedIn: true },
])(
  'places Download Center after the user guide at $pathname with signedIn=$signedIn',
  async ({ pathname, signedIn }) => {
    const user = userEvent.setup()
    const url = 'https://download.luobo.world/'
    vi.stubEnv('VITE_CODEX_DOWNLOAD_URL', url)
    if (signedIn) {
      useAuthStore
        .getState()
        .auth.setUser({ id: 23, username: 'test', role: 1 })
    }
    await renderHeader('retail', pathname)
    const header = within(screen.getByRole('banner'))
    const link = header.getByRole('link', { name: 'Download Center' })
    const guide = header.getByRole('link', { name: 'User guide' })
    const links = header.getAllByRole('link')
    expect(links.indexOf(link)).toBeGreaterThan(links.indexOf(guide))
    expect(link).toHaveTextContent('Download Center')
    expect(link).toHaveAttribute('href', url)
    expect(link).toHaveAttribute('target', '_blank')
    expect(link).toHaveAttribute('rel', 'noopener noreferrer')
    expect(header.queryByRole('button', { name: 'More' })).toBeNull()
    if (signedIn) {
      await user.click(header.getAllByRole('button', { name: 'My account' })[0])
      const menu = within(await screen.findByRole('menu'))
      expect(
        menu.queryByRole('menuitem', { name: 'Download Center' })
      ).toBeNull()
    } else {
      await user.click(
        header.getByRole('button', { name: 'Toggle navigation menu' })
      )
      expect(screen.getByRole('link', { name: 'Download Center' })).toBe(link)
    }
  }
)

/** 托管站或未启用有效地址时，顶栏和菜单都不展示下载入口。 */
it.each([
  ['hosting', 'https://download.luobo.world/'],
  ['retail', ''],
  ['retail', 'http://download.luobo.world/'],
  ['retail', 'https://'],
])('omits the download on %s with URL "%s"', async (mode, url) => {
  vi.stubEnv('VITE_CODEX_DOWNLOAD_URL', url)
  await renderHeader(mode, '/docs')
  expect(screen.queryByRole('button', { name: 'More' })).toBeNull()
  fireEvent.click(
    screen.getByRole('button', { name: 'Toggle navigation menu' })
  )
  expect(screen.queryByRole('link', { name: 'Download Center' })).toBeNull()
})

/** 关闭菜单时内容必须不可聚焦，展开状态和正文滚动锁与按钮状态同步。 */
it('keeps a closed mobile menu inert and restores it when opened', async () => {
  await renderHeader()
  const toggle = screen.getByRole('button', { name: 'Toggle navigation menu' })
  const menu = document.querySelector(
    `[id="${toggle.getAttribute('aria-controls')}"]`
  )
  expect(menu).toHaveAttribute('inert')
  expect(toggle).toHaveAttribute('aria-expanded', 'false')
  fireEvent.click(toggle)
  expect(menu).not.toHaveAttribute('inert')
  expect(toggle).toHaveAttribute('aria-expanded', 'true')
  expect(document.body.style.overflow).toBe('hidden')
  fireEvent.click(toggle)
  expect(menu).toHaveAttribute('inert')
  expect(document.body.style.overflow).toBe('')
})

/** 零售首页自动弹出活动，游客可复制、关闭并从页头重新打开。 */
it.each([false, true])(
  'automatically opens a single retail promotion with signed-in=%s and allows copying and reopening',
  async (signedIn) => {
    const user = userEvent.setup()
    const write = vi
      .spyOn(navigator.clipboard, 'writeText')
      .mockResolvedValue(undefined)
    const post = vi.spyOn(api, 'post')
    if (signedIn) {
      useAuthStore.getState().auth.setBundle({
        access_token: 'test',
        token_type: 'Bearer',
        access_expires_at: 1,
        user: { id: 23, username: 'test', role: 1 },
        session: {
          sid: 'promotion-test',
          current: true,
          login_method: 'password',
          ip: '',
          user_agent: '',
          created_at: 1,
          last_active_at: 1,
          expires_at: 2,
        },
      })
    }
    await renderHeader('retail')

    expect(
      await screen.findByRole('dialog', {
        name: 'Add us on WeChat for ¥3 credit',
      })
    ).toBeVisible()
    expect(screen.getAllByRole('dialog')).toHaveLength(1)
    expect(screen.getByText('kele33669901')).toBeVisible()
    await user.click(screen.getByRole('button', { name: 'Copy WeChat ID' }))
    await waitFor(() =>
      expect(screen.getByRole('status')).toHaveTextContent('Copied')
    )
    expect(write).toHaveBeenCalledWith('kele33669901')
    expect(post).not.toHaveBeenCalled()

    await user.click(screen.getByRole('button', { name: 'Close' }))
    const promotion = screen.getByRole('button', {
      name: 'Add us on WeChat for ¥3 credit',
    })
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    await user.click(promotion)
    expect(
      screen.getByRole('dialog', { name: 'Add us on WeChat for ¥3 credit' })
    ).toBeVisible()
    await user.click(screen.getByRole('button', { name: 'Close' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    const toggle = screen.getByRole('button', {
      name: 'Toggle navigation menu',
    })
    await user.click(toggle)
    // 单元测试不加载 Tailwind 样式，校验隐藏状态类，实际可见性由浏览器验证。
    expect(promotion.parentElement).toHaveClass('invisible')
    await user.click(toggle)
    expect(promotion.parentElement).not.toHaveClass('invisible')
  }
)

/** 托管站和其他公共页不展示仅适用于零售首页的活动。 */
it.each([
  ['hosting', '/'],
  ['retail', '/pricing'],
])('omits the promotion for %s at %s', async (siteMode, pathname) => {
  await renderHeader(siteMode, pathname)
  expect(
    screen.queryByRole('button', { name: 'Add us on WeChat for ¥3 credit' })
  ).toBeNull()
})
