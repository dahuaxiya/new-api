import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { WalletLedger } from '../wallet-ledger'

/** 用户只看到一次消费，能展开看退回，并从余额卡定位跨日未结算请求。 */
it('shows the final charge once and opens all outstanding holds from the balance card', async () => {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  const auth = useAuthStore.getState().auth
  useAuthStore.setState({
    auth: { ...auth, user: { id: 1, username: 'tester', role: 1 } },
  })
  const common = {
    after: 93611394,
    at: 1795575907,
    source: 5,
    key: 'request',
    reference: 'request',
  }
  vi.spyOn(api, 'get').mockImplementation(async (_, config) => ({
    data: {
      success: true,
      data: {
        available: 93611394,
        today: 9350,
        pending: 73050000,
        quota_per_unit: 500000,
        more: (config?.params as { days?: number } | undefined)?.days !== 1,
        trend: {
          from:
            1795570000 -
            (((config?.params as { days?: number } | undefined)?.days ?? 1) -
              1) *
              86400,
          to: common.at,
          points: [{ at: common.at, after: common.after }],
        },
        events: [
          (config?.params as { view?: string } | undefined)?.view === 'pending'
            ? {
                ...common,
                kind: 'pending',
                delta: -73050000,
                held: 73050000,
                actual: null,
              }
            : {
                ...common,
                kind: 'settle',
                delta: -9350,
                actual: 9350,
                held: 75288,
              },
        ],
      },
    },
  }))
  const router = createRouter({
    routeTree: createRootRoute({ component: WalletLedger }),
    history: createMemoryHistory(),
  })
  const page = render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  const user = userEvent.setup()
  try {
    await user.click(
      await screen.findByRole('button', {
        name: /Spending.*\+¥0\.131876.*Actual charge ¥0\.0187/,
      })
    )
    const sheet = await screen.findByRole('dialog')
    // 详情按「预留 − 退回 = 实扣」排列，运算符和金额要一起出现，用户才能直接对上账。
    expect(within(sheet).getByText('¥0.150576')).toBeVisible()
    expect(within(sheet).getByText('− ¥0.131876')).toBeVisible()
    expect(within(sheet).getByText('= ¥0.0187')).toBeVisible()
    expect(within(sheet).getByText('¥0.0187')).toBeVisible()
    expect(within(sheet).getByText('+¥0.131876')).toBeVisible()
    await user.keyboard('{Escape}')
    const chart = screen.getByRole('slider').closest('.wl-chart')
    if (!chart) throw new Error('Missing wallet chart')
    const start = chart.querySelector('footer time')?.textContent
    await user.click(screen.getByRole('button', { name: '7 days' }))
    expect(
      (await screen.findByRole('slider'))
        .closest('.wl-chart')
        ?.querySelector('footer time')?.textContent
    ).not.toBe(start)
    expect(screen.queryByText('Older records not loaded yet')).toBeNull()
    await user.click(
      screen.getByRole('button', { name: 'Awaiting settlement ¥146.10' })
    )
    expect(
      await screen.findByText('Outstanding holds across all dates')
    ).toBeVisible()
    expect(
      await screen.findByRole('button', {
        name: /Awaiting settlement.*¥146\.1.*¥187\.222788/,
      })
    ).toBeVisible()
    expect(
      screen.queryByRole('button', {
        name: /Spending.*\+¥0\.131876.*Actual charge ¥0\.0187/,
      })
    ).toBeNull()
  } finally {
    page.unmount()
    client.clear()
    useAuthStore.setState({ auth })
  }
})

/** 管理员即使具有全站订单权限，从用户页打开也只能看到该用户的订单和跨日预留。 */
it('keeps admin orders and outstanding holds scoped to the selected user', async () => {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  const auth = useAuthStore.getState().auth
  useAuthStore.setState({
    auth: { ...auth, user: { id: 1, username: 'operator', role: 100 } },
  })
  const get = vi.spyOn(api, 'get').mockImplementation(async (url, config) => {
    const data = url.includes('view=orders')
      ? {
          total: 1,
          items: [
            {
              id: 3,
              user_id: 42,
              trade_no: 'WP-alice-only',
              create_time: 1795575907,
              status: 'pending',
              payment_method: 'alipay_official',
              amount: 1,
              money: 9.83,
            },
          ],
        }
      : {
          available: 100000,
          today: 0,
          pending: 500000,
          quota_per_unit: 500000,
          more: false,
          events: [],
        }
    return { data: { success: true, data }, config }
  })
  const router = createRouter({
    routeTree: createRootRoute({
      component: () => (
        <WalletLedger owner={{ id: 42, display_name: 'Alice' }} />
      ),
    }),
    history: createMemoryHistory(),
  })
  const page = render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  const user = userEvent.setup()
  try {
    expect(
      await screen.findByRole('heading', { name: 'Wallet details · Alice' })
    ).toBeVisible()
    await user.click(
      await screen.findByRole('button', { name: /Awaiting settlement ¥1\.00/ })
    )
    expect(
      await screen.findByText('Outstanding holds across all dates')
    ).toBeVisible()
    await user.click(screen.getByRole('button', { name: 'Top-up history' }))
    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByText('Top-up history · Alice')).toBeVisible()
    expect(dialog).not.toHaveTextContent('#42')
    expect(await within(dialog).findByText('WP-alice-only')).toBeVisible()
    expect(within(dialog).getByText('¥9.83')).toBeVisible()
    expect(
      within(dialog).queryByRole('button', { name: 'Complete Order' })
    ).toBeNull()
    expect(
      get.mock.calls.some(
        ([, cfg]) =>
          (cfg?.params as { view?: string } | undefined)?.view === 'pending'
      )
    ).toBe(true)
    expect(
      get.mock.calls.every(
        ([url]) => url.split('?')[0] === '/api/user/42/wallet-history'
      )
    ).toBe(true)
  } finally {
    page.unmount()
    client.clear()
    get.mockRestore()
    useAuthStore.setState({ auth })
  }
})
