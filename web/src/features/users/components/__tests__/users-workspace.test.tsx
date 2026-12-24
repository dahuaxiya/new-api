import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'

import { useDataTable } from '@/components/data-table'
import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import type { HostingSummary } from '../../hosting-api'
import type { User } from '../../types'
import { HostingCell, HostingConnection } from '../hosting-cells'
import { HostingTermNotice } from '../hosting-term-notice'
import { RechargeWorkspace } from '../recharge-stream'
import { useUsersColumns } from '../users-columns'
import { UsersMobileCard } from '../users-mobile-card'
import { UsersProvider, useUsers } from '../users-provider'

const clients: QueryClient[] = []
/** 每个用例创建独立查询缓存和管理员状态，测试结束时清理。 */
function renderWorkspace(children: React.ReactNode) {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100 })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  return render(
    <QueryClientProvider client={client}>
      <UsersProvider>{children}</UsersProvider>
    </QueryClientProvider>
  )
}

afterEach(() => {
  cleanup()
  clients.splice(0).forEach((c) => c.clear())
  useAuthStore.getState().auth.reset()
  vi.restoreAllMocks()
})

/** 管理员从全站流水点进用户后，核销记录仍显示同一笔到账，不能显示为零元支付或可补单。 */
it('shows Vibe credits alongside Alipay prices and opens the same read-only credit by user', async () => {
  const credit = {
    id: -1,
    user_id: 42,
    display_name: 'buyer',
    status: 'success',
    amount: 0,
    money: 0,
    credit_quota: 25_000_000,
    trade_no: `VP${'b'.repeat(64)}`,
    payment_method: 'vibe_points',
    payment_provider: 'vibe_points',
    create_time: 123,
  }
  const order = {
    id: 1,
    user_id: 43,
    display_name: 'other',
    status: 'pending',
    money: 12,
    trade_no: 'cash-order',
    payment_method: 'alipay_official',
    payment_provider: 'alipay_official',
    create_time: 122,
  }
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    const scoped =
      url.startsWith('/api/user/42/wallet-history?') &&
      url.includes('view=orders')
    if (!scoped && url !== '/api/user/recharge-stream') {
      throw new Error('Unexpected history scope')
    }
    const items = scoped ? [credit] : [credit, order]
    return { data: { success: true, data: { items, total: items.length } } }
  })
  renderWorkspace(
    <RechargeWorkspace
      view='recharge-stream'
      onChange={vi.fn()}
      onBack={vi.fn()}
    />
  )
  const table = within(
    await screen.findByRole('table', { name: 'Recharge ledger' })
  )
  expect(table.getByText('Vibe Pay points')).toBeVisible()
  expect(table.getByText(/Amount credited.*¥50\.00/)).toBeVisible()
  expect(table.getByText('¥12.00')).toBeVisible()
  fireEvent.click(table.getByRole('button', { name: 'buyer' }))
  const dialog = within(await screen.findByRole('dialog'))
  expect(await dialog.findByText(credit.trade_no)).toBeVisible()
  expect(dialog.getByText('¥50.00')).toBeVisible()
  expect(dialog.queryByText('Payment')).not.toBeInTheDocument()
  expect(dialog.queryByText('Complete Order')).not.toBeInTheDocument()
})

/** 只有积分到账的用户有充值记录，但不可把钱包额度计入支付宝实付。 */
it('separates verified credit from cash in the per-user recharge overview', async () => {
  const figures = {
    paid: 2,
    pending: 0,
    credit: 50_000_000,
    cents: 0,
    missing: 0,
  }
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        ...figures,
        payers: 1,
        users: 1,
        unit: 500_000,
        items: [{ ...figures, id: 42, display_name: 'buyer' }],
      },
    },
  })
  renderWorkspace(
    <RechargeWorkspace view='recharges' onChange={vi.fn()} onBack={vi.fn()} />
  )
  const row = within(await screen.findByRole('row', { name: /buyer/ }))
  expect(row.getByText('¥100.00')).toBeVisible()
  expect(row.getByText('¥0.00')).toBeVisible()
  expect(row.getByText('2')).toBeVisible()
  expect(
    screen.queryByText('Orders without credit receipts')
  ).not.toBeInTheDocument()
})

/** 多账号行分别显示自己的实例和出口，同名槽位也不得复用首账号信息。 */
it('multiple hosted accounts keep their own slot and outbound connection', () => {
  render(
    <HostingCell
      kind='account'
      summary={{
        user_id: 2,
        status: 'active',
        seats: [
          {
            binding_id: 'one',
            valid: true,
            instance_id: 'bw',
            instance_name: 'Bandwagon',
            slot_id: 'same-slot',
            binding: {
              state: 'active',
              account_label: 'GPT owner',
              platform: 'codex',
              plan: 'pro',
              paused: false,
            },
            connection: {
              status: 'configured',
              exit_id: 'same-exit',
              exit_name: 'BW IPv6',
              exit_type: 'socks5',
            },
          },
          {
            binding_id: 'two',
            valid: true,
            instance_id: 'cc',
            instance_name: 'CloudCone',
            slot_id: 'same-slot',
            binding: {
              state: 'active',
              account_label: 'Claude owner',
              platform: 'claude',
              plan: 'max',
              paused: false,
            },
            connection: {
              status: 'configured',
              exit_id: 'same-exit',
              exit_name: 'CC IPv6',
              exit_type: 'socks5',
            },
          },
        ],
      }}
    />
  )
  const gpt = within(screen.getByRole('listitem', { name: 'GPT owner' }))
  const claude = within(screen.getByRole('listitem', { name: 'Claude owner' }))
  expect(gpt.getByText('Bandwagon / same-slot')).toBeInTheDocument()
  expect(gpt.getByText('BW IPv6 · SOCKS5')).toBeInTheDocument()
  expect(gpt.queryByText('CC IPv6 · SOCKS5')).not.toBeInTheDocument()
  expect(claude.getByText('CloudCone / same-slot')).toBeInTheDocument()
  expect(claude.getByText('CC IPv6 · SOCKS5')).toBeInTheDocument()
})

/** 后端读取失败、未配置、已禁用和未分配是不同状态，管理员不能被误导为可以直连。 */
it('connection read failure stays distinct from no configured connection or no slot', () => {
  const view = render(
    <HostingConnection
      summary={{
        instance_id: 'cc',
        slot_id: 'slot',
        connection: { status: 'unavailable' },
      }}
    />
  )
  expect(screen.getByText('Connection details unavailable')).toBeInTheDocument()
  expect(
    screen.queryByText('No outbound connection configured')
  ).not.toBeInTheDocument()
  view.rerender(
    <HostingConnection
      summary={{ slot_id: 'slot', connection: { status: 'unconfigured' } }}
    />
  )
  expect(
    screen.getByText('No outbound connection configured')
  ).toBeInTheDocument()
  view.rerender(
    <HostingConnection
      summary={{
        slot_id: 'slot',
        connection: {
          status: 'disabled',
          exit_id: 'proxy',
          exit_name: 'Saved exit',
        },
      }}
    />
  )
  expect(screen.getByText('Saved exit')).toBeInTheDocument()
  expect(screen.getByText('Outbound connection disabled')).toBeInTheDocument()
  view.rerender(<HostingConnection summary={{}} />)
  expect(screen.getByText('Slot not assigned')).toBeInTheDocument()
  expect(screen.queryByText('Saved exit')).not.toBeInTheDocument()
})

it('未设期限提示使用服务端总数，点击后交给列表切换筛选', async () => {
  const get = vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { total: 27, items: [{ id: 2 }] } },
  })
  const show = vi.fn()
  renderWorkspace(<HostingTermNotice onShowUndated={show} />)
  expect(
    await screen.findByText('27 users have no hosting term')
  ).toBeInTheDocument()
  expect(get.mock.calls[0][0]).toContain('hosting=undated')
  fireEvent.click(screen.getByRole('button', { name: 'View and set terms' }))
  expect(show).toHaveBeenCalledOnce()
})

it('没有未设期限用户时不显示需要处理的提示', async () => {
  const get = vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { total: 0, items: [] } },
  })
  renderWorkspace(<HostingTermNotice onShowUndated={vi.fn()} />)
  await waitFor(() => expect(get).toHaveBeenCalledOnce())
  expect(screen.queryByRole('complementary')).not.toBeInTheDocument()
})

it('统计请求失败时不显示错误的全站数量', async () => {
  const get = vi.spyOn(api, 'get').mockRejectedValue(new Error('unavailable'))
  renderWorkspace(<HostingTermNotice onShowUndated={vi.fn()} />)
  await waitFor(() => expect(get).toHaveBeenCalledOnce())
  expect(screen.queryByRole('complementary')).not.toBeInTheDocument()
})

/** 使用真实用户列和管理上下文，验证手机卡片未丢失管理入口。 */
function MobileFixture() {
  const columns = useUsersColumns()
  const user: User = {
    id: 2,
    username: 'Example',
    display_name: 'Example',
    role: 1,
    status: 1,
    group: 'default',
    quota: 100,
    used_quota: 0,
    request_count: 0,
    hosting: { user_id: 2, status: 'undated', source: 'legacy' },
  }
  const { table } = useDataTable({
    data: [user],
    columns,
    initialColumnVisibility: { role: false, group: false },
  })
  const { currentRow, open } = useUsers()
  return (
    <>
      <UsersMobileCard row={table.getRowModel().rows[0]} />
      <output>
        {open === 'update' ? `Editing user ${currentRow?.id}` : ''}
      </output>
    </>
  )
}

it('手机卡片显示真实状态并通过原管理入口选中正确用户', () => {
  renderWorkspace(<MobileFixture />)
  expect(screen.getByRole('article', { name: 'Example' })).toBeInTheDocument()
  expect(screen.getByText('Hosting term not set')).toBeInTheDocument()
  fireEvent.click(screen.getByRole('button', { name: /^Manage$/ }))
  expect(screen.getByText('Editing user 2')).toBeInTheDocument()
})

it('过期和未知官方读数不绘制可用额度条，已知零余额仍显示 0%', () => {
  const summary = {
    user_id: 2,
    status: 'active',
    quota: {
      bound: true,
      windows: [
        { id: '5h', remaining_percent: 0, reset_at: '2099-01-01T00:00:00Z' },
        { id: '7d', remaining_percent: 98, reset_at: '2000-01-01T00:00:00Z' },
      ],
    },
  } as HostingSummary
  const view = render(<HostingCell kind='quota' summary={summary} />)
  expect(screen.getAllByRole('progressbar')).toHaveLength(1)
  expect(screen.getByText('0%')).toBeInTheDocument()
  expect(screen.getByText('Unknown')).toBeInTheDocument()
  view.rerender(<HostingCell kind='quota' />)
  expect(screen.queryByRole('progressbar')).not.toBeInTheDocument()
  expect(screen.getByText('Hosting status unavailable')).toBeInTheDocument()
})

it('永久托管在用户列表显示永久标记而不是 Unix 起点日期', () => {
  render(
    <HostingCell
      kind='term'
      summary={{
        user_id: 2,
        status: 'active',
        source: 'hosting',
        slot_id: 'fixture',
        grant: {
          user_id: 2,
          starts_at: 1,
          ends_at: -1,
          retention_days: 7,
          enabled: true,
          note: '',
        },
        binding: null,
        quota: null,
      }}
    />
  )
  expect(screen.getByText(/1\/1 · Permanent hosting/)).toBeInTheDocument()
  expect(screen.getByText('Hosting active')).toBeInTheDocument()
})
