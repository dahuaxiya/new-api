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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  fireEvent,
  render,
  screen,
  within,
  waitFor,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState, type ComponentProps } from 'react'
import { afterEach, expect, it, vi } from 'vitest'

import { defaultBillingSettings } from '@/features/system-settings/billing/defaults'
import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { GroupWorkspace } from '..'
import { RetailGroupLaunch } from '../retail-group-launch'

const settings = { ...defaultBillingSettings, GroupRatio: '{"default":1}' }

/** 模拟外层路由控制的页签状态，表单和查询走生产组件。
 * @return 当前测试登录会话的分组工作区。
 */
function Workspace() {
  const [section, setSection] = useState<'pricing' | 'routes'>('routes')
  const [tab, setTab] =
    useState<ComponentProps<typeof GroupWorkspace>['tab']>('routes')
  return (
    <GroupWorkspace
      identity='11:undefined'
      tab={tab}
      section={section}
      onTabChange={(next, view) => {
        setTab(next)
        setSection(view ?? 'routes')
      }}
      settings={settings}
    />
  )
}

afterEach(() => {
  vi.restoreAllMocks()
  useAuthStore.getState().auth.reset()
})

/** 离开倍率表后，路由页只保留上架操作；回到倍率表时草稿仍在。 */
it('keeps unsaved account ratios while switching tabs and exposes Save only in the accounts panel', async () => {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  })
  client.setQueryData(['status'], { site_mode: 'retail' })
  useAuthStore.getState().auth.setUser({ id: 11, username: 'staff', role: 100 })
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    let data: unknown = { version: 1, book: { products: [] } }
    if (url.endsWith('/group-bindings')) {
      data = { inventory_keys: [], channels: [] }
    }
    if (url.endsWith('/model_pricing')) {
      data = {
        entries: [],
        options: {
          'billing_setting.billing_mode': '{}',
          'billing_setting.billing_expr': '{}',
          'billing_setting.plugin_billing_expr': '{}',
        },
      }
    }
    return { data: { success: true, data } }
  })
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={client}>
      <Workspace />
    </QueryClientProvider>
  )
  const accounts = screen.getByRole('tab', { name: 'Account groups' })
  const routes = screen.getByRole('tab', { name: 'Call group routes' })
  expect(routes).toHaveAttribute('aria-selected', 'true')
  await user.click(accounts)
  const ratio = await screen.findByRole('spinbutton', {
    name: 'Ratio',
  })
  fireEvent.change(ratio, { target: { value: '0.8' } })
  await user.click(routes)
  expect(
    screen.queryByRole('button', { name: 'Save group settings' })
  ).not.toBeInTheDocument()
  expect(
    screen.getByRole('button', { name: 'Publish a call group' })
  ).toBeVisible()
  await user.click(accounts)
  expect(screen.getByRole('spinbutton', { name: 'Ratio' })).toHaveValue(0.8)
  expect(
    screen.getByRole('button', { name: 'Save group settings' })
  ).toBeVisible()
})

/** 路由行必须打开同一库存编号，显式保存只修改该 Key，关闭后仍保留分组的搜索结果。 */
it('edits a saved Key from its group, keeps the filter, and finds the same Key under the inventory tab', async () => {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  })
  client.setQueryData(['status'], { site_mode: 'retail' })
  useAuthStore.getState().auth.setUser({ id: 11, username: 'staff', role: 100 })
  const entry = {
    id: 9,
    name: 'Kiro',
    owner_site_id: 2,
    upstream_group: 'kiro-a',
    version: 1,
  }
  const channel = {
    id: 2,
    site_id: 2,
    status: 1,
    library_id: 9,
    name: 'Example',
    base_url: 'https://example.invalid',
    has_key: true,
  }
  const product = {
    id: 'normal',
    name: 'claude-normal',
    binding_group: 'claude-normal',
    public: true,
    rate_source_channel_id: 2,
    routes: [{ channel_id: 2, library_id: 9, models: {} }],
  }
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    let data: unknown = {
      version: 1,
      book: { products: [product] },
      sale_multipliers: { normal: '0.5625' },
    }
    if (url.endsWith('/key-library')) {
      data = {
        keys: [{ ...entry }],
        channels: [channel],
        uses: { 9: [2] },
        groups: { 2: entry.upstream_group },
        consumers: { 2: ['claude-normal'] },
        site_rates: { 2: [] },
        stamp: 'one',
      }
    } else if (url.endsWith('/group-bindings')) {
      data = { channels: [channel], inventory_keys: [{ ...entry }] }
    }
    return { data: { success: true, data } }
  })
  const put = vi.spyOn(api, 'put').mockImplementation(async (_url, body) => {
    entry.upstream_group = (body as { upstream_group: string }).upstream_group
    return { data: { success: true } }
  })
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={client}>
      <Workspace />
    </QueryClientProvider>
  )
  const filter = await screen.findByRole('textbox', {
    name: 'Find a group or Key',
  })
  await user.type(filter, '#9')
  await user.click(screen.getByRole('button', { name: 'Edit Key · Kiro #9' }))
  const dialog = within(await screen.findByRole('dialog'))
  const upstream = dialog.getByRole('combobox', { name: 'Upstream group' })
  fireEvent.change(upstream, { target: { value: 'kiro-b' } })
  await user.keyboard('{Escape}')
  expect(upstream).toHaveValue('kiro-b')
  expect(dialog.getByRole('button', { name: 'Save' })).toBeDisabled()
  await user.click(dialog.getByRole('checkbox'))
  await user.click(dialog.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  )
  expect(put).toHaveBeenCalledWith(
    '/api/retail/admin/key-library',
    expect.objectContaining({
      id: 9,
      upstream_group: 'kiro-b',
      confirm_groups: { 2: 'kiro-a' },
      key: '',
    }),
    expect.anything()
  )
  expect(await screen.findByText('kiro-b')).toBeVisible()
  expect(filter).toHaveValue('#9')
  await user.click(screen.getByRole('tab', { name: 'Upstream Keys' }))
  await user.type(
    await screen.findByRole('textbox', { name: 'Find a group or Key' }),
    'claude-normal'
  )
  expect(
    await screen.findByRole('button', { name: 'Edit Key · Kiro #9' })
  ).toBeVisible()
  await user.click(screen.getByRole('tab', { name: 'Call group routes' }))
  expect(
    screen.getByRole('textbox', { name: 'Find a group or Key' })
  ).toHaveValue('#9')
})

/** 广场先收到新版本时应补读管理员快照。服务端仍落后时同一版本不重复请求。 */
it('rechecks both admin snapshots once when the public version advances', async () => {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  })
  client.setQueryData(['status'], { site_mode: 'retail' })
  useAuthStore.getState().auth.setUser({ id: 11, username: 'root', role: 100 })
  const calls = { pricing: 0, supply: 0 }
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    let data: unknown = { enabled: true, products: [], version: 2 }
    if (url.endsWith('/pricing')) {
      data = {
        version: ++calls.pricing,
        book: { enabled: true, products: [], models: [] },
      }
    }
    if (url.endsWith('/group-bindings')) {
      data = { version: ++calls.supply, channels: [] }
    }
    return { data: { success: true, data } }
  })
  render(
    <QueryClientProvider client={client}>
      <Workspace />
    </QueryClientProvider>
  )
  await waitFor(() => expect(calls).toEqual({ pricing: 2, supply: 2 }))
  expect(await screen.findByText('Price version 2')).toBeVisible()
  client.clear()
})

/** 未归因的缺价跳到精确商品和模型，同一渠道上相近名称的其他商品不会混入。 */
it('opens only the affected model and product from an unexplained missing quote', async () => {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  })
  client.setQueryData(['status'], { site_mode: 'retail' })
  useAuthStore.getState().auth.setUser({ id: 11, username: 'staff', role: 100 })
  const channel = {
    id: 11,
    site_id: 11,
    name: 'Site',
    status: 1,
    has_key: true,
    library_id: 10,
  }
  const product = {
    id: 'one',
    name: 'Gemini-螃蟹',
    public: true,
    binding_group: 'gemini-ultra',
    routes: [
      { channel_id: 11, models: { local: 'expected', normal: 'normal' } },
    ],
  }
  const products = [
    product,
    {
      ...product,
      id: 'two',
      name: 'Gemini-Ultra',
      binding_group: 'gemini ultra',
      public: false,
    },
  ]
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    let data: unknown = {
      version: 1,
      enabled: true,
      products: [{ id: 'one', models: [{ id: 'normal' }] }],
    }
    if (url.endsWith('/pricing')) {
      data = {
        version: 1,
        book: {
          enabled: true,
          products,
          models: [],
          rates: [],
          group_bindings: [],
          receipt_ratio: '1',
          margin_bps: 0,
          fee_bps: 0,
          buffer_bps: 0,
        },
      }
    }
    if (url.endsWith('/group-bindings')) {
      data = { version: 1, channels: [channel] }
    }
    if (url.endsWith('/credentials')) {
      data = {
        version: 1,
        channels: [channel],
        targets: { local: { 11: 'actual' }, normal: { 11: 'normal' } },
        groups: {},
        products,
      }
    }
    return { data: { success: true, data } }
  })
  const user = userEvent.setup()
  render(
    <QueryClientProvider client={client}>
      <Workspace />
    </QueryClientProvider>
  )
  await user.click(
    await screen.findByRole('button', { name: /Quotable.*Gemini-螃蟹/ })
  )
  await user.click(
    await screen.findByRole('button', { name: 'Supply routes · local' })
  )
  const row = within(
    await screen.findByRole('article', { name: 'Channel #11' })
  )
  expect(row.getByText('actual')).toBeVisible()
  expect(row.queryByText('normal')).toBeNull()
  expect(row.queryByText(/Gemini-Ultra/)).toBeNull()
  // 无同步绑定时不展示空入口。返回仍应保留原定位。
  expect(screen.queryByRole('button', { name: 'Sync bindings' })).toBeNull()
  await user.click(screen.getByRole('button', { name: 'Automatic pricing' }))
  expect(
    await screen.findByRole('tab', { name: 'Automatic pricing' })
  ).toHaveAttribute('aria-selected', 'true')
  expect(
    within(screen.getByRole('region', { name: 'Rates and sync' })).getByText(
      'Gemini-螃蟹 · local'
    )
  ).toBeVisible()
  await user.click(screen.getByRole('tab', { name: 'Upstream Keys' }))
  expect(row.getByText('actual')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Clear filters' }))
  expect(row.getByText(/Gemini-Ultra/)).toBeVisible()
})
/** 编辑时区分明确恢复自动的空串与旧客户端未提交的字段，确保预览与发布一致。 */
it.each([
  ['Claude.Color', 'Detect automatically', ''],
  ['', 'Gemini · Full color', 'Gemini.Color'],
])(
  'saves a group logo change from %s to %s',
  async (icon, choice, expected) => {
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity } },
    })
    client.setQueryData(['status'], { site_mode: 'retail' })
    useAuthStore
      .getState()
      .auth.setUser({ id: 11, username: 'staff', role: 100 })
    const channel = {
      id: 1,
      site_id: 1,
      library_id: 3,
      status: 1,
      name: 'Site',
      base_url: 'https://example.invalid',
    }
    const product = {
      id: 'p',
      name: 'mix',
      icon,
      public: true,
      binding_group: 'mix',
      rate_source_channel_id: 1,
      rate_source_key_id: 3,
      routes: [{ channel_id: 1, library_id: 3, models: {} }],
    }
    vi.spyOn(api, 'get').mockImplementation(async (url) => ({
      data: {
        success: true,
        data: url.endsWith('/pricing')
          ? { version: 1, book: { products: [product] } }
          : {
              version: 1,
              inventory_keys: [
                {
                  id: 3,
                  owner_site_id: 1,
                  name: 'Inventory',
                  upstream_group: 'mix',
                },
              ],
              channels: [channel],
              rate_channels: [channel],
              sale_policy: { margin_bps: 1500 },
              local_groups: [],
              pricing_enabled: true,
              sync: {
                enabled: true,
                snapshot: { groups: [{ group: 'mix', multiplier: '1' }] },
              },
            },
      },
    }))
    const post = vi
      .spyOn(api, 'post')
      .mockResolvedValueOnce({
        data: { success: true, data: { review: 'test', rows: [] } },
      })
      .mockResolvedValueOnce({
        data: { success: true, data: { applied: true } },
      })
    render(
      <QueryClientProvider client={client}>
        <RetailGroupLaunch />
      </QueryClientProvider>
    )
    const user = userEvent.setup()
    await user.click(
      await screen.findByRole('button', {
        name: /Configure routes.*mix/,
      })
    )
    const field = await screen.findByRole('combobox', { name: 'Group logo' })
    await user.click(field)
    await user.type(field, choice)
    await user.click(await screen.findByRole('option', { name: choice }))
    await user.click(
      screen.getByRole('button', { name: 'Preview CNY selling prices' })
    )
    await waitFor(() => expect(field).toBeDisabled())
    await user.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(post).toHaveBeenCalledTimes(2))
    expect(post.mock.calls[0][1]).toMatchObject({ icon: expected, review: '' })
    expect(post.mock.calls[1][1]).toMatchObject({
      icon: expected,
      review: 'test',
    })
  }
)
