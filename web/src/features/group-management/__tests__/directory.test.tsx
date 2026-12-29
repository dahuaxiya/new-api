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
import {
  QueryClient,
  QueryClientProvider,
  useQuery,
} from '@tanstack/react-query'
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import type { ReactNode } from 'react'
import { toast } from 'sonner'
import { afterEach, expect, it, vi } from 'vitest'

import {
  getRetailGroupBindings,
  type RetailBindingState,
  type RetailPriceBook,
} from '@/features/channels/retail-pricing-api'
import { api } from '@/lib/api'

import { GroupOrderDialog } from '../group-order-dialog'
import { PublishedGroupDirectory } from '../published-group-directory'

const policy = {
  margin_bps: 2000,
  receipt_ratio: '1',
  fee_bps: 0,
  buffer_bps: 0,
}
const book: RetailPriceBook = {
  ...policy,
  enabled: true,
  wallet_cny_per_unit: '1',
  models: [],
  rates: [],
  products: [
    {
      id: 'one',
      name: 'claude-normal',
      binding_group: 'claude-normal',
      public: true,
      user_groups: [],
      routes: [
        { channel_id: 2, library_id: 9, rate_id: 'regular', models: {} },
        { channel_id: 5, rate_id: 'backup', models: {} },
      ],
    },
    {
      id: 'empty',
      name: 'private-preview',
      public: false,
      user_groups: [],
      routes: [],
    },
  ],
  group_bindings: [
    {
      channel_id: 5,
      local_group: 'claude-normal',
      upstream_group: 'legacy-cursor',
    },
  ],
}
const site = {
  site_id: 1,
  base_url: 'https://example.invalid',
  name: 'site',
  type: 14,
  models: '',
  has_key: true,
}
const supply: RetailBindingState = {
  sale_policy: policy,
  version: 1,
  server_time: 1,
  bindings: null,
  local_groups: [],
  sync: { enabled: false },
  pricing_ready: true,
  pricing_enabled: true,
  channels: [],
  inventory_keys: [
    { id: 9, name: 'Kiro', owner_site_id: 1, upstream_group: 'kiro-standard' },
  ],
  rate_channels: [
    { ...site, id: 2, status: 1 },
    { ...site, id: 5, status: 2 },
  ],
}
const props = {
  identity: 'test-session',
  version: 1,
  book,
  supply,
  priceError: false,
  supplyError: false,
  retryPrices: vi.fn(),
  retrySupply: vi.fn(),
  onEdit: vi.fn(),
  publishButton: null,
}

/** 每个目录独立使用库存查询缓存，只有打开某把 Key 才会读取编辑资料。 */
function renderDirectory(view: ReactNode) {
  return render(
    <QueryClientProvider client={new QueryClient()}>{view}</QueryClientProvider>
  )
}

/** 移动后保存完整排列，重置则提交空数组让服务端重新归类。 */
it.each([false, true])(
  'saves the display preference (reset: %s)',
  async (reset) => {
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    try {
      renderDirectory(
        <GroupOrderDialog
          state={{
            version: 17,
            server_time: 0,
            book: { ...book, group_display_order: ['empty', 'one'] },
            display_product_ids: ['empty', 'one'],
            default_product_ids: ['one', 'empty'],
          }}
        />
      )
      fireEvent.click(screen.getByRole('button', { name: 'Display order' }))
      const dialog = within(await screen.findByRole('dialog'))
      expect(
        dialog.getByRole('button', { name: 'Save changes' })
      ).toBeDisabled()
      fireEvent.click(
        reset
          ? dialog.getByRole('button', { name: 'Restore defaults' })
          : within(dialog.getAllByRole('listitem')[1]).getByRole('button', {
              name: /Move .* up/,
            })
      )
      expect(dialog.getAllByRole('listitem')[0]).toHaveTextContent(
        'claude-normal'
      )
      fireEvent.click(dialog.getByRole('button', { name: 'Save changes' }))
      await waitFor(() =>
        expect(put).toHaveBeenCalledWith(
          '/api/retail/admin/pricing/group-order',
          {
            expected_version: 17,
            group_display_order: reset ? [] : ['one', 'empty'],
          }
        )
      )
    } finally {
      put.mockRestore()
    }
  }
)

/** 命中备用组时保留整组，每条线路的 Key 与配置状态保持配对。 */
it('keeps both routes and their individual switches when a search matches only the backup', () => {
  renderDirectory(<PublishedGroupDirectory {...props} />)
  fireEvent.change(
    screen.getByRole('textbox', { name: 'Find a group or Key' }),
    { target: { value: 'CuRsOr' } }
  )
  const primary = screen.getByRole('row', { name: /claude-normal.*Kiro/ })
  expect(within(primary).getByText('#9')).toBeVisible()
  expect(within(primary).getByRole('switch')).toBeChecked()
  expect(within(primary).getByText('Enabled')).toBeVisible()
  const backup = screen.getByRole('row', { name: /Channel #5/ })
  expect(within(backup).getByRole('switch')).not.toBeChecked()
  expect(within(backup).getByText('Disabled')).toBeVisible()
  expect(screen.queryByText('private-preview')).not.toBeInTheDocument()
  expect(
    screen.getAllByRole('button', { name: /Configure routes/ })
  ).toHaveLength(1)
})

/** 补充资料读不到时保留价表里的库存编号和旧绑定，不把未知的线路标为已停用或启用。 */
it('keeps the published bindings and offers a retry when supply metadata cannot be read', () => {
  const retrySupply = vi.fn()
  renderDirectory(
    <PublishedGroupDirectory
      {...props}
      supply={undefined}
      supplyError
      retrySupply={retrySupply}
    />
  )
  expect(screen.getByText('#9')).toBeVisible()
  expect(screen.getAllByText('Could not load status')).toHaveLength(2)
  expect(screen.queryByRole('switch')).not.toBeInTheDocument()
  expect(screen.getByText('legacy-cursor')).toBeVisible()
  expect(screen.getByText('No routes configured')).toBeVisible()
  expect(
    screen.queryByRole('button', {
      name: /Configure routes.*private-preview/,
    })
  ).not.toBeInTheDocument()
  fireEvent.click(
    within(screen.getByRole('alert')).getByRole('button', { name: 'Retry' })
  )
  expect(retrySupply).toHaveBeenCalledOnce()
})

/** 搜索无结果可以清空后恢复列表，并继续用库存编号定位目标。 */
it('restores the directory after an empty search and finds a Key by its inventory number', () => {
  renderDirectory(<PublishedGroupDirectory {...props} />)
  const search = screen.getByRole('textbox', { name: 'Find a group or Key' })
  fireEvent.change(search, { target: { value: 'not-a-group' } })
  expect(screen.getByText('No results found')).toBeVisible()
  fireEvent.change(search, { target: { value: '#9' } })
  expect(screen.getByRole('rowheader', { name: 'claude-normal' })).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: 'Clear search' }))
  expect(
    screen.getByRole('rowheader', {
      name: /private-preview.*Restricted access/,
    })
  ).toBeVisible()
})

/** 仅定价的来源、缺价和按线路计价不能被备用 Key 或账号倍率替代。 */
it('shows the published selling factor once for all routes and distinguishes missing and unanchored prices', () => {
  const anchored = {
    ...book.products[0],
    rate_source_channel_id: 10,
    rate_source_key_id: 8,
  }
  const result = renderDirectory(
    <PublishedGroupDirectory
      {...props}
      book={{ ...book, products: [anchored, book.products[1]] }}
      multipliers={{ one: '0.5625' }}
    />
  )
  expect(
    screen.getAllByRole('button', { name: /Selling multiplier.*0.5625×/ })
  ).toHaveLength(1)
  expect(screen.getByText('Pricing only · #8')).toBeVisible()
  expect(screen.getByText('Route-based rate')).toBeVisible()
  result.unmount()
  renderDirectory(
    <PublishedGroupDirectory
      {...props}
      book={{ ...book, products: [anchored] }}
      multipliers={{}}
    />
  )
  expect(screen.getByRole('button', { name: /Rate unavailable/ })).toBeVisible()
})

afterEach(() => {
  vi.restoreAllMocks()
})

/** 修改某一分组的并发不应重发整张价表，也不能顺带执行付费测试。 */
it('saves only an explicit positive integer for the selected group and version', async () => {
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const post = vi
    .spyOn(api, 'post')
    .mockRejectedValue(new Error('unexpected test'))
  const input = structuredClone(book)
  input.products[0].probe_concurrency = 4
  renderDirectory(<PublishedGroupDirectory {...props} book={input} />)
  fireEvent.click(
    screen.getByRole('button', { name: 'Model management · claude-normal' })
  )
  const dialog = within(await screen.findByRole('dialog'))
  const limit = dialog.getByRole('spinbutton', {
    name: 'Concurrent tests per user',
  })
  expect(limit).toHaveValue(4)
  const save = dialog.getByRole('button', { name: 'Save' })
  expect(save).toBeDisabled()
  for (const value of ['0', '2.5', '103', '']) {
    fireEvent.change(limit, { target: { value } })
    expect(limit).toHaveAttribute('aria-invalid', 'true')
    expect(save).toBeDisabled()
  }
  fireEvent.change(limit, { target: { value: '8' } })
  fireEvent.click(save)
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(
      '/api/retail/admin/pricing/probe-concurrency',
      { expected_version: 1, product_id: 'one', probe_concurrency: 8 }
    )
  )
  expect(post).not.toHaveBeenCalled()
})

/** 用与页面相同的查询订阅状态；每次回读走测试服务，区分组件自己翻转与服务端持久化。
 * @param view 可选的共享线路价表；默认使用两条独立线路。
 * @return 订阅本次会话线路状态的分组目录。
 */
function ConnectedDirectory(view: { book?: RetailPriceBook }) {
  const query = useQuery({
    queryKey: ['retail-group-bindings', props.identity],
    queryFn: ({ signal }) => getRetailGroupBindings(signal),
    initialData: supply,
    staleTime: Infinity,
  })
  return (
    <PublishedGroupDirectory
      {...props}
      book={view.book ?? book}
      supply={query.data}
    />
  )
}

/** 同一调用分组有主备两条线路：停用主线须确认，提交真实渠道号，不得误传库存编号或影响备用线。 */
it('confirms disabling the selected channel and reads its status back before enabling it again', async () => {
  let state = supply
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => ({
    data: {
      success: true,
      data: url.endsWith('/credentials')
        ? { version: 1, channels: state.rate_channels, targets: {} }
        : state,
    },
  }))
  const post = vi.spyOn(api, 'post').mockImplementation(async (url, body) => {
    expect(url).toBe('/api/channel/2/status')
    state = {
      ...supply,
      rate_channels: supply.rate_channels?.map((ch) =>
        ch.id === 2
          ? { ...ch, status: (body as { status: number }).status }
          : ch
      ),
    }
    return { data: { success: true, data: true } }
  })
  const client = new QueryClient()
  client.setQueryData(['public-retail-catalog'], { version: 1 })
  render(
    <QueryClientProvider client={client}>
      <ConnectedDirectory />
    </QueryClientProvider>
  )
  const first = screen.getByRole('switch', { name: /claude-normal · #2$/ })
  const backup = screen.getByRole('switch', { name: /claude-normal · #5$/ })
  fireEvent.click(first)
  fireEvent.click(
    within(screen.getByRole('alertdialog')).getByRole('button', {
      name: 'Cancel',
    })
  )
  expect(post).not.toHaveBeenCalled()
  fireEvent.click(first)
  await waitFor(() =>
    expect(
      within(screen.getByRole('alertdialog')).getByRole('button', {
        name: 'Disable',
      })
    ).toBeEnabled()
  )
  fireEvent.click(
    within(screen.getByRole('alertdialog')).getByRole('button', {
      name: 'Disable',
    })
  )
  await waitFor(() => expect(first).not.toBeChecked())
  await waitFor(() =>
    expect(first).not.toHaveAttribute('aria-disabled', 'true')
  )
  expect(backup).not.toBeChecked()
  expect(client.getQueryState(['public-retail-catalog'])?.isInvalidated).toBe(
    true
  )
  fireEvent.click(first)
  await waitFor(() => expect(first).toBeChecked())
  expect(post.mock.calls.map((call) => call[1])).toEqual([
    { status: 2 },
    { status: 1 },
  ])
  expect(
    get.mock.calls.filter(([url]) => url.endsWith('/group-bindings'))
  ).toHaveLength(2)
})

/** 即使另一个调用分组被筛选隐藏，共用同一渠道仍须确认影响范围。 */
it('names other affected groups even when the directory is filtered', () => {
  const extra = {
    ...book.products[0],
    id: 'two',
    name: 'shared',
    binding_group: 'shared',
    routes: [book.products[0].routes[1]],
  }
  const post = vi.spyOn(api, 'post')
  renderDirectory(
    <ConnectedDirectory
      book={{ ...book, products: [...book.products, extra] }}
    />
  )
  fireEvent.change(
    screen.getByRole('textbox', { name: 'Find a group or Key' }),
    { target: { value: 'claude-normal' } }
  )
  fireEvent.click(screen.getByRole('switch', { name: /claude-normal · #5$/ }))
  const dialog = screen.getByRole('alertdialog')
  expect(dialog).toHaveTextContent('claude-normal, shared')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  expect(post).not.toHaveBeenCalled()
})

/** 拒绝写入或服务端状态未改变时保留旧状态；请求中的开关不可再次触发。 */
it.each([false, true])(
  'keeps the previous state when a write fails or its readback disagrees (%s)',
  async (accepted) => {
    let finish!: () => void
    const waiting = new Promise<void>((resolve) => {
      finish = resolve
    })
    const post = vi.spyOn(api, 'post').mockImplementation(async () => {
      await waiting
      return {
        data: {
          success: accepted,
          data: false,
          message: 'Failed to update channel',
        },
      }
    })
    vi.spyOn(api, 'get').mockResolvedValue({
      data: { success: true, data: supply },
    })
    const failure = vi.spyOn(toast, 'error')
    const success = vi.spyOn(toast, 'success')
    renderDirectory(<ConnectedDirectory />)
    const backup = screen.getByRole('switch', { name: /claude-normal · #5$/ })
    fireEvent.click(backup)
    await waitFor(() => expect(backup).toHaveAttribute('aria-disabled', 'true'))
    fireEvent.click(backup)
    finish()
    await waitFor(() => expect(failure).toHaveBeenCalled())
    expect(success).not.toHaveBeenCalled()
    expect(post).toHaveBeenCalledOnce()
    expect(backup).not.toBeChecked()
  }
)

/** 已下架分组可预览删除，仍有用户 Key 时不可确认。 */
it.each([0, 2])(
  'checks %i existing Keys before deleting a withdrawn group',
  async (keys) => {
    const product = { ...book.products[0], withdrawn: true }
    const post = vi.spyOn(api, 'post').mockResolvedValue({
      data: { success: true, data: { keys, version: 7 } },
    })
    renderDirectory(
      <PublishedGroupDirectory
        {...props}
        book={{ ...book, products: [product] }}
        version={7}
      />
    )
    fireEvent.click(
      screen.getByRole('button', { name: 'Delete group · claude-normal' })
    )
    const dialog = screen.getByRole('alertdialog')
    const confirm = within(dialog).getByRole('button', { name: 'Delete group' })
    await waitFor(() =>
      expect(dialog).not.toHaveTextContent('Checking affected API Keys')
    )
    if (keys > 0) {
      expect(confirm).toBeDisabled()
      expect(post).toHaveBeenCalledOnce()
      return
    }
    fireEvent.click(confirm)
    await waitFor(() => expect(dialog).not.toBeInTheDocument())
    expect(post).toHaveBeenLastCalledWith(
      '/api/retail/admin/pricing/group-deletion',
      {
        product_id: product.id,
        expected_version: 7,
        reviewed_keys: 0,
      }
    )
  }
)

/** 预览和取消不改变上架状态；确认必须携带服务端的绑定数与当前价表版本，恢复沿用同一契约。 */
it('previews bound Keys, cancels without saving, then withdraws and relists the same group', async () => {
  const endpoint = '/api/retail/admin/pricing/group-listing'
  const post = vi.spyOn(api, 'post').mockImplementation(async (_url, body) => ({
    data: {
      success: true,
      data: {
        keys: 3,
        version: (body as { expected_version: number }).expected_version,
      },
    },
  }))
  for (const withdrawn of [false, true]) {
    const version = withdrawn ? 8 : 7
    const product = { ...book.products[0], withdrawn }
    const view = renderDirectory(
      <PublishedGroupDirectory
        {...props}
        book={{ ...book, products: [product] }}
        version={version}
      />
    )
    const label = withdrawn ? 'Relist group' : 'Withdraw group'
    const open = screen.getByRole('button', {
      name: `${label} · claude-normal`,
    })
    const preview = {
      product_id: product.id,
      expected_version: version,
      withdrawn: !withdrawn,
      reviewed_keys: undefined,
    }
    fireEvent.click(open)
    await waitFor(() =>
      expect(screen.getByRole('alertdialog')).toHaveTextContent(
        'Bound API Keys: 3'
      )
    )
    expect(post).toHaveBeenLastCalledWith(endpoint, preview)
    fireEvent.click(
      within(screen.getByRole('alertdialog')).getByRole('button', {
        name: 'Cancel',
      })
    )
    await waitFor(() =>
      expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
    )
    expect(post).toHaveBeenCalledTimes(1)
    fireEvent.click(open)
    const dialog = screen.getByRole('alertdialog')
    const save = within(dialog).getByRole('button', { name: label })
    await waitFor(() => expect(save).toBeEnabled())
    fireEvent.click(save)
    await waitFor(() =>
      expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
    )
    expect(post.mock.calls).toEqual([
      [endpoint, preview],
      [endpoint, preview],
      [endpoint, { ...preview, reviewed_keys: 3 }],
    ])
    view.unmount()
    post.mockClear()
  }
})

/** 只按渠道号查找主线路时，同时保留同组备用线路及独立库存编号。 */
it('finds a channel even when its inventory number differs', () => {
  renderDirectory(<PublishedGroupDirectory {...props} />)
  fireEvent.change(
    screen.getByRole('textbox', { name: 'Find a group or Key' }),
    { target: { value: 'Channel #2' } }
  )
  expect(screen.getByText('Channel #2')).toBeVisible()
  expect(screen.getByText('#9')).toBeVisible()
  expect(screen.getByText('Channel #5')).toBeVisible()
  expect(screen.queryByText('private-preview')).toBeNull()
})

/** 仅异常筛选保留缺价组，详情展示模型和原因，清除筛选可回到完整目录。 */
it('filters quote gaps and shows the affected models without flagging private groups', async () => {
  renderDirectory(
    <PublishedGroupDirectory
      {...props}
      diagnostics={
        new Map([
          [
            'one',
            {
              quoted: 0,
              total: 1,
              missing: [{ id: 'text-v1', reason: 'expired' as const }],
            },
          ],
        ])
      }
    />
  )
  fireEvent.click(screen.getByRole('button', { name: /Issues only/ }))
  expect(screen.queryByText('private-preview')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: /Quotable.*0.*1/ }))
  expect(await screen.findByText('text-v1')).toBeVisible()
  expect(
    within(screen.getByRole('dialog')).getByText('Base price expired')
  ).toBeVisible()
})

/** 有备用渠道也不代表承接全部模型，按本站模型逐项核对。 */
it('reports only models losing their last enabled mapping on disable', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        version: 1,
        channels: supply.rate_channels?.map((c) => ({ ...c, status: 1 })),
        targets: { shared: { 5: 'another' } },
      },
    },
  })
  const [main, backup] = book.products[0].routes
  const product: RetailPriceBook['products'][number] = {
    ...book.products[0],
    routes: [
      { ...main, models: { shared: 'one', unique: 'two' } },
      { ...backup, models: { shared: 'another' } },
    ],
  }
  renderDirectory(
    <PublishedGroupDirectory
      {...props}
      book={{ ...book, products: [product] }}
      supply={{
        ...supply,
        rate_channels: supply.rate_channels?.map((ch) => ({
          ...ch,
          status: 1,
        })),
      }}
    />
  )
  fireEvent.click(screen.getByRole('switch', { name: /claude-normal · #2/ }))
  const dialog = within(screen.getByRole('alertdialog'))
  expect(await dialog.findByText('unique')).toBeVisible()
  expect(dialog.queryByText('shared')).toBeNull()
})

/** 全部有价的分组也要能核对广场报价，并能用上游别名定位。 */
it('looks up an upstream model alias and opens the public offer in place', async () => {
  const product = {
    ...book.products[0],
    routes: [{ ...book.products[0].routes[0], models: { local: 'up-alias' } }],
  }
  renderDirectory(
    <PublishedGroupDirectory
      {...props}
      book={{ ...book, products: [product] }}
      diagnostics={new Map([['one', { total: 1, quoted: 1, missing: [] }]])}
      offers={[
        {
          id: 'one',
          name: 'claude-normal',
          models: [
            {
              id: 'local',
              official_model: 'local',
              currency: 'CNY',
              tiers: [],
              valid_until: 20,
              max_output: 0,
              video: { max_duration: 10, prices: { '720p': '0.75' } },
            },
          ],
        },
      ]}
    />
  )
  fireEvent.change(
    screen.getByRole('textbox', { name: 'Find a group or Key' }),
    { target: { value: 'up-alias' } }
  )
  fireEvent.click(screen.getByRole('button', { name: /Quotable.*1.*1/ }))
  expect(await screen.findByText(/up-alias/)).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: /View details.*local/ }))
  expect(
    await screen.findByRole('article', { name: 'local' })
  ).toHaveTextContent('¥0.75')
})

/** 线路开关均已开启时，只有实际出站别名一致的备用线路能承接该模型。 */
it('checks actual model targets before confirming a disable even when the backup switch is on', async () => {
  const [main, backup] = book.products[0].routes
  const product = {
    ...book.products[0],
    routes: [
      { ...main, models: { lost: 'one', safe: 'two' } },
      { ...backup, models: { lost: 'old', safe: 'three' } },
    ],
  }
  const channels = supply.rate_channels?.map((c) => ({ ...c, status: 1 }))
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        version: 1,
        products: [product],
        channels,
        groups: {},
        targets: {
          lost: { 2: 'one', 5: 'changed' },
          safe: { 2: 'two', 5: 'three' },
        },
      },
    },
  })
  renderDirectory(
    <PublishedGroupDirectory
      {...props}
      version={1}
      book={{ ...book, products: [product] }}
      supply={{ ...supply, rate_channels: channels }}
    />
  )
  fireEvent.click(screen.getByRole('switch', { name: /claude-normal · #2/ }))
  const dialog = within(screen.getByRole('alertdialog'))
  expect(await dialog.findByText('lost')).toBeVisible()
  expect(dialog.queryByText('safe')).toBeNull()
  expect(dialog.getByRole('button', { name: 'Disable' })).toBeEnabled()
})

/** 版本错开时不允许按过期影响范围停用。 */
it('blocks a disable when the inventory has moved to a newer book', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        version: 2,
        channels: supply.rate_channels,
        targets: {},
        groups: {},
      },
    },
  })
  renderDirectory(<PublishedGroupDirectory {...props} version={1} />)
  fireEvent.click(screen.getByRole('switch', { name: /claude-normal · #2/ }))
  const dialog = within(screen.getByRole('alertdialog'))
  expect(
    await dialog.findByText('Retail pricing changed. Reload before saving.')
  ).toBeVisible()
  expect(dialog.getByRole('button', { name: 'Disable' })).toBeDisabled()
})
/** 分组名和上游别名都可能误导识别。混合线路要退回占位图，手选则覆盖整个组。 */
it.each([
  ['gpt-6', undefined, 'OpenAI'],
  ['claude-opus', undefined, null],
  ['unrecognized', undefined, null],
  ['unrecognized', 'Gemini.Color', 'Gemini.Color'],
  ['gpt-6', 'not-in-registry', 'OpenAI'],
] as const)(
  'resolves %s with override %s across both routes',
  (second, icon, expected) => {
    const product = book.products[0]
    const input: RetailPriceBook = {
      ...book,
      models: ['gpt-5', second].map((name, i) => ({
        id: String(i),
        official_model: name,
      })) as RetailPriceBook['models'],
      products: [
        {
          ...product,
          icon,
          routes: product.routes.map((route, i) => ({
            ...route,
            models: { [i]: 'claude-remote' },
          })),
        },
      ],
    }
    const { container } = renderDirectory(
      <PublishedGroupDirectory {...props} book={input} />
    )
    const logos = container.querySelectorAll('.gm-group-logo')
    expect(logos).toHaveLength(1)
    expect(logos[0].getAttribute('title')).toBe(expected)
  }
)

/** 模型列表按公开名去重，筛选后的批量下架只提交当前组仍在售的匹配项。 */
it('withdraws only matching listed models across primary and backup routes after review', async () => {
  const input = structuredClone(book)
  const group = input.products[0]
  group.withdrawn_models = ['gemini-off']
  group.routes[0].models = {
    'gemini-a': 'alias',
    'gemini-b': 'b',
    'gemini-off': 'off',
    other: 'other',
  }
  group.routes[1].models = { 'gemini-a': 'backup' }
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  renderDirectory(<PublishedGroupDirectory {...props} book={input} />)
  fireEvent.click(
    screen.getByRole('button', { name: 'Model management · claude-normal' })
  )
  const dialog = within(await screen.findByRole('dialog'))
  expect(dialog.getByText('#5 · backup')).toBeVisible()
  fireEvent.click(dialog.getByRole('checkbox', { name: 'other' }))
  fireEvent.change(dialog.getByRole('searchbox'), {
    target: { value: 'gemini' },
  })
  fireEvent.click(
    dialog.getByRole('checkbox', { name: 'Select all (filtered)' })
  )
  fireEvent.click(dialog.getByRole('button', { name: 'Withdraw models' }))
  const review = within(await screen.findByRole('alertdialog'))
  expect(
    review.getAllByRole('listitem').map((item) => item.textContent)
  ).toEqual(['gemini-a', 'gemini-b'])
  expect(put).not.toHaveBeenCalled()
  fireEvent.click(review.getByRole('button', { name: 'Confirm' }))
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(
      '/api/retail/admin/pricing/model-listing',
      {
        expected_version: 1,
        product_id: 'one',
        models: ['gemini-a', 'gemini-b'],
        withdrawn: true,
      }
    )
  )
  fireEvent.click(
    await dialog.findByRole('button', { name: 'Relist models · gemini-off' })
  )
  fireEvent.click(
    within(await screen.findByRole('alertdialog')).getByRole('button', {
      name: 'Confirm',
    })
  )
  await waitFor(() =>
    expect(put).toHaveBeenLastCalledWith(
      '/api/retail/admin/pricing/model-listing',
      {
        expected_version: 1,
        product_id: 'one',
        models: ['gemini-off'],
        withdrawn: false,
      }
    )
  )
})

/** 一键测试忽略搜索与勾选，只有明确失效的型号能进入批量下架确认。 */
it('tests the entire group without selection and only withdraws confirmed unavailable models', async () => {
  const input = structuredClone(book)
  const group = input.products[0]
  group.withdrawn_models = ['off']
  group.routes[0].models = {
    a: 'alias',
    b: 'b',
    c: 'c',
    d: 'd',
    e: 'e',
    off: 'off',
    image: 'image',
  }
  group.routes[1].models = { a: 'backup-alias' }
  input.models = Object.keys(group.routes[0].models).map((id) => ({
    id,
    kind: id === 'image' ? 'image' : 'text',
    currency: 'USD',
    source: '',
    verified_at: 1,
    valid_until: 2,
    max_output: 100,
    official_model: id,
    tiers: [],
  }))
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const post = vi
    .spyOn(api, 'post')
    .mockRejectedValueOnce({
      response: {
        status: 404,
        data: { error: { code: 'model_not_found', message: 'No such model' } },
      },
    })
    .mockResolvedValueOnce({
      data: { choices: [{ message: { content: ' ' } }] },
    })
    .mockResolvedValueOnce({
      data: { choices: [{ message: { content: 'OK' } }] },
    })
    .mockRejectedValueOnce({
      response: {
        status: 429,
        data: {
          error: { code: 'rate_limit_exceeded', message: 'Rate limited' },
        },
      },
    })
    .mockResolvedValueOnce({
      data: {
        error: { code: 'insufficient_quota', message: 'Insufficient quota' },
      },
    })
  renderDirectory(<PublishedGroupDirectory {...props} book={input} />)
  fireEvent.click(
    screen.getByRole('button', { name: 'Model management · claude-normal' })
  )
  const dialog = within(await screen.findByRole('dialog'))
  expect(
    dialog.getByRole('button', { name: 'Withdraw unavailable models' })
  ).toBeDisabled()
  fireEvent.change(dialog.getByRole('searchbox'), {
    target: { value: 'backup-alias' },
  })
  fireEvent.click(
    dialog.getByRole('button', { name: 'Test all listed text models' })
  )
  const review = within(await screen.findByRole('alertdialog'))
  expect(
    review.getAllByRole('listitem').map((item) => item.textContent)
  ).toEqual(['a', 'b', 'c', 'd', 'e'])
  expect(post).not.toHaveBeenCalled()
  fireEvent.click(review.getByRole('button', { name: 'Confirm' }))
  fireEvent.change(dialog.getByRole('searchbox'), { target: { value: '' } })
  expect(await dialog.findByText('Tests completed: 5 / 5')).toBeVisible()
  expect(dialog.getByText('Success')).toBeVisible()
  expect(dialog.getByText('Empty reply')).toBeVisible()
  expect(dialog.getByText('Rate limited')).toBeVisible()
  expect(dialog.getByText('Insufficient quota')).toBeVisible()
  expect(dialog.getByText('No such model')).toBeVisible()
  expect(post).toHaveBeenCalledTimes(5)
  expect(post).toHaveBeenNthCalledWith(
    1,
    '/api/retail/studio/probe',
    { model: 'a' },
    expect.objectContaining({
      singleUseAuthorization: true,
      headers: { 'X-Retail-Product': 'one' },
    })
  )
  expect(put).not.toHaveBeenCalled()
  fireEvent.click(
    dialog.getByRole('button', { name: 'Withdraw unavailable models (1)' })
  )
  const withdrawal = within(await screen.findByRole('alertdialog'))
  expect(
    withdrawal.getAllByRole('listitem').map((item) => item.textContent)
  ).toEqual(['a · No such model'])
  expect(put).not.toHaveBeenCalled()
  fireEvent.click(withdrawal.getByRole('button', { name: 'Confirm' }))
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(
      '/api/retail/admin/pricing/model-listing',
      {
        expected_version: 1,
        product_id: 'one',
        models: ['a'],
        withdrawn: true,
      }
    )
  )
})
