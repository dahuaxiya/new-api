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
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { PublicHeader } from '../public-header'

let client: QueryClient
afterEach(() => {
  cleanup()
  client?.clear()
  useAuthStore.getState().auth.reset()
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
})

/**
 * 渲染真实公共页头，状态缓存隔离站点模式，确保推广走游客入口。
 * @param siteMode 站点模式，只有零售站首页显示微信推广。
 * @param pathname 当前公共页面路径。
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
  const router = createRouter({
    routeTree: createRootRoute({
      component: () => (
        <PublicHeader
          showNotifications={false}
          showLanguageSwitcher={false}
          showThemeSwitch={false}
        />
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

/** 游客可以从首页推广复制微信号，只有真实复制成功才出现成功反馈。 */
it('lets a retail visitor open the credit promotion and copy the WeChat ID', async () => {
  const user = userEvent.setup()
  const write = vi
    .spyOn(navigator.clipboard, 'writeText')
    .mockResolvedValue(undefined)
  const post = vi.spyOn(api, 'post')
  await renderHeader('retail')

  await user.click(
    screen.getByRole('button', { name: 'Add us on WeChat for ¥3 credit' })
  )
  expect(
    screen.getByRole('dialog', { name: 'Add us on WeChat for ¥3 credit' })
  ).toBeVisible()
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
  const toggle = screen.getByRole('button', { name: 'Toggle navigation menu' })
  await user.click(toggle)
  // 单元测试不加载 Tailwind 样式，校验隐藏状态类，实际可见性由浏览器验证。
  expect(promotion.parentElement).toHaveClass('invisible')
  await user.click(toggle)
  expect(promotion.parentElement).not.toHaveClass('invisible')
})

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
