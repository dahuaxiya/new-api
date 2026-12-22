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
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { RetailPricing, SellingPricePreview } from '../retail-pricing'

const clients: QueryClient[] = []
const book = {
  enabled: false,
  wallet_cny_per_unit: '1',
  receipt_ratio: '1',
  margin_bps: 2000,
  fee_bps: 0,
  buffer_bps: 0,
  models: [],
  products: [],
  rates: [],
}

const readyBook = {
  ...book,
  models: [{ id: 'gpt-6.1-sol' }],
  products: [
    { id: 'normal', name: 'Normal', user_groups: ['default'], routes: [] },
  ],
}
const priceRows = [{ product: 'Normal', model: 'gpt-6.1-sol', available: true }]

/** Mount the group's pricing panel with only the HTTP boundary replaced. */
async function openPricing(manual = true) {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100 })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  render(
    <QueryClientProvider client={client}>
      <RetailPricing />
    </QueryClientProvider>
  )
  fireEvent.click(screen.getByRole('tab', { name: 'Automatic pricing' }))
  if (manual) {
    fireEvent.click(await screen.findByText('Manual price book settings'))
  }
}

afterEach(() => {
  cleanup()
  clients.splice(0).forEach((client) => client.clear())
  vi.restoreAllMocks()
  useAuthStore.getState().auth.reset()
})

/** 视频复核必须展示所有分辨率的每秒售价，不能显示成每百万 token。 */
it('shows every video resolution and its per-second selling price', () => {
  render(
    <SellingPricePreview
      rows={[
        {
          product: 'Grok Ultra',
          model: 'grok-imagine-video',
          available: true,
          video: {
            max_duration: 15,
            prices: { '480p': '0.15', '720p': '0.18' },
          },
        },
      ]}
    />
  )
  expect(screen.getByText('480p · ¥0.15 / second')).toBeInTheDocument()
  expect(screen.getByText('720p · ¥0.18 / second')).toBeInTheDocument()
  expect(
    screen.queryByText('Selling prices · CNY per million tokens')
  ).not.toBeInTheDocument()
})

/** 空草稿可以预览，但不能再被描述为可用价表发布。 */
it('keeps empty draft publication blocked after a successful empty preview', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { version: 4, book } },
  })
  vi.spyOn(api, 'post').mockResolvedValue({ data: { success: true, data: [] } })
  await openPricing()
  fireEvent.click(
    await screen.findByRole('button', { name: 'Preview CNY selling prices' })
  )
  await screen.findByText('No products configured')
  expect(
    screen.getByRole('button', { name: 'Publish price book' })
  ).toBeDisabled()
})

/** Publish calculates a fresh draft, displays it in the modal, and never writes on cancel. */
it('automatically previews on publish and confirms exactly the reviewed draft', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { version: 4, book: readyBook } },
  })
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true, data: priceRows } })
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  await openPricing()
  fireEvent.click(
    await screen.findByRole('button', { name: 'Publish price book' })
  )
  await screen.findByRole('alertdialog')
  expect(
    screen.getByText('Selling prices · CNY per million tokens')
  ).toBeVisible()
  expect(post).toHaveBeenCalledTimes(1)
  expect(put).not.toHaveBeenCalled()
  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  expect(put).not.toHaveBeenCalled()
  fireEvent.change(screen.getByLabelText('Upstream group multipliers (JSON)'), {
    target: { value: '[{"id":"test","multiplier":"0.4"}]' },
  })
  fireEvent.click(screen.getByRole('button', { name: 'Publish price book' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Publish' }))
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith('/api/retail/admin/pricing', {
      expected_version: 4,
      book: { ...readyBook, rates: [{ id: 'test', multiplier: '0.4' }] },
    })
  )
})

/** A response for an earlier draft cannot authorize publication of subsequent edits. */
it('blocks confirmation when the draft changes during automatic preview', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { version: 4, book: readyBook } },
  })
  let resolve: ((value: unknown) => void) | undefined
  vi.spyOn(api, 'post').mockImplementation(
    () =>
      new Promise((done) => {
        resolve = done
      })
  )
  const put = vi.spyOn(api, 'put')
  await openPricing()
  fireEvent.click(
    await screen.findByRole('button', { name: 'Publish price book' })
  )
  await waitFor(() => expect(resolve).toBeDefined())
  fireEvent.change(screen.getByLabelText('CNY per existing wallet unit'), {
    target: { value: '2' },
  })
  resolve?.({ data: { success: true, data: priceRows } })
  expect(await screen.findByRole('button', { name: 'Publish' })).toBeDisabled()
  expect(put).not.toHaveBeenCalled()
})

it('rejects malformed JSON without sending a price preview', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { version: 4, book } },
  })
  const post = vi.spyOn(api, 'post')
  await openPricing()
  fireEvent.change(
    await screen.findByLabelText('Upstream group multipliers (JSON)'),
    { target: { value: '{invalid' } }
  )
  fireEvent.click(
    screen.getByRole('button', { name: 'Preview CNY selling prices' })
  )
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'Import valid JSON arrays before previewing'
  )
  expect(post).not.toHaveBeenCalled()
})

/** Independently saved margin invalidates old catalog previews without discarding local edits. */
it('blocks an existing catalog draft after saving following margin', async () => {
  vi.spyOn(api, 'get').mockImplementation(async (url) => ({
    data: {
      success: true,
      data: url.endsWith('group-bindings')
        ? {
            version: 4,
            server_time: 1800000000,
            bindings: [],
            local_groups: ['default'],
            channels: [],
            sync: { enabled: false },
            pricing_ready: false,
            pricing_enabled: false,
            sale_policy: {
              receipt_ratio: '1',
              margin_bps: 2000,
              fee_bps: 0,
              buffer_bps: 0,
            },
          }
        : { version: 4, book: readyBook },
    },
  }))
  vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: true, data: priceRows },
  })
  vi.spyOn(api, 'put').mockResolvedValue({
    data: { success: true, data: { version: 5 } },
  })
  await openPricing()
  fireEvent.change(
    await screen.findByLabelText('CNY per existing wallet unit'),
    { target: { value: '2' } }
  )
  fireEvent.click(
    screen.getByRole('button', { name: 'Preview CNY selling prices' })
  )
  await waitFor(() =>
    expect(
      screen.getByRole('button', { name: 'Publish price book' })
    ).toBeEnabled()
  )
  fireEvent.click(screen.getByRole('tab', { name: 'Sync bindings' }))
  fireEvent.change(screen.getByLabelText('Target margin (%)'), {
    target: { value: '25' },
  })
  fireEvent.click(
    screen.getByRole('button', { name: 'Save bindings and margin' })
  )
  fireEvent.click(await screen.findByRole('button', { name: 'Confirm save' }))
  fireEvent.click(await screen.findByRole('tab', { name: 'Automatic pricing' }))
  await waitFor(() =>
    expect(
      screen.getByRole('button', { name: 'Preview CNY selling prices' })
    ).toBeDisabled()
  )
  expect(
    screen.getByRole('button', { name: 'Publish price book' })
  ).toBeDisabled()
  expect(screen.getByLabelText('CNY per existing wallet unit')).toHaveValue('2')
  expect(screen.getByRole('alert')).toHaveTextContent(
    'Bindings saved. Refresh pricing before publishing the existing draft.'
  )
})

it('hides editing controls when the price book cannot be loaded', async () => {
  vi.spyOn(api, 'get').mockRejectedValue(new Error('Unavailable'))
  await openPricing(false)
  expect(
    await screen.findByText('Unable to load retail pricing')
  ).toBeInTheDocument()
  expect(
    screen.queryByRole('button', { name: 'Publish price book' })
  ).not.toBeInTheDocument()
})

/** Importing a file is optional and hidden from the following workflow by default. */
it('keeps manual multiplier imports collapsed and explains that following needs no file', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { version: 4, book } },
  })
  await openPricing()
  await screen.findByText('Manual multipliers · other suppliers')
  expect(screen.getByLabelText('Import multiplier file')).not.toBeVisible()
  const manual = screen
    .getByText('Manual multipliers · other suppliers')
    .closest('details')
  expect(manual).not.toHaveAttribute('open')
  fireEvent.click(screen.getByText('Advanced settings'))
  fireEvent.click(screen.getByText('Manual multipliers · other suppliers'))
  expect(manual).toHaveAttribute('open')
  expect(screen.getByLabelText('Import multiplier file')).toBeVisible()
  expect(
    screen.getByText(
      'Only for suppliers without automatic following. Bound Xingxing channels do not need this file or JSON.'
    )
  ).toBeVisible()
})

/** Generating a proposal must not publish or consent to spending. */
it('generates a local official catalog and explains account-group mismatches before publication', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: { version: 4, book, account_group: 'default' },
    },
  })
  const proposal = {
    ...readyBook,
    products: [
      { id: 'normal', name: 'Normal', user_groups: ['gpt-normal'], routes: [] },
    ],
  }
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      data: {
        version: 4,
        book: proposal,
        excluded: [
          {
            channel_id: 1,
            model: 'unknown-alias',
            reason: 'official_price_missing_or_expired',
          },
        ],
      },
    },
  })
  const put = vi.spyOn(api, 'put')
  await openPricing()
  fireEvent.click(
    await screen.findByRole('button', {
      name: 'Generate official prices and routes',
    })
  )
  await screen.findByText('1 models · 1 plans')
  expect(screen.getByText(/Your account is in default/)).toBeInTheDocument()
  expect(screen.getByLabelText('Official model catalog (JSON)')).toHaveValue(
    JSON.stringify(proposal.models, null, 2)
  )
  expect(
    screen.getByRole('switch', { name: 'Accept new priced requests' })
  ).not.toBeChecked()
  expect(
    screen.getByRole('button', { name: 'Publish price book' })
  ).toBeEnabled()
  expect(
    screen.getByRole('button', { name: 'Generate official prices and routes' })
  ).toBeDisabled()
  fireEvent.click(screen.getByText('Skipped 1 model entries'))
  expect(screen.getByText(/unknown-alias/)).toBeVisible()
  expect(post).toHaveBeenCalledWith(
    '/api/retail/admin/pricing/official-draft',
    { expected_version: 4 }
  )
  expect(put).not.toHaveBeenCalled()
})

/** 已访问过同步页后再从报价诊断跳转，必须切到定价页，后退时还原同步页。 */
it('follows pricing links after the rates panel has mounted', () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { version: 4, book } },
  })
  const client = new QueryClient()
  clients.push(client)
  const panel = (section: 'pricing' | 'routes') => (
    <QueryClientProvider client={client}>
      <RetailPricing section={section} />
    </QueryClientProvider>
  )
  const { rerender } = render(panel('routes'))
  rerender(panel('pricing'))
  expect(
    screen.getByRole('tab', { name: 'Automatic pricing' })
  ).toHaveAttribute('aria-selected', 'true')
  rerender(panel('routes'))
  expect(screen.getByRole('tab', { name: 'Sync bindings' })).toHaveAttribute(
    'aria-selected',
    'true'
  )
})

/** 新站没有正式价表，Go 返回 null 切片，管理员仍能进入初始配置。 */
it('opens an uninitialized price book without enabling sync', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        version: 0,
        server_time: 100,
        book: { ...book, models: null, products: null, rates: null },
      },
    },
  })
  await openPricing(false)
  expect(
    await screen.findByRole('button', { name: 'Sync official prices' })
  ).toBeDisabled()
  expect(screen.getByText('Manual price book settings')).toBeVisible()
})

/** 官网变化只能确认已展示的完整候选，不能用现价或只提交其中一档。 */
it('reviews and applies both official tiers using the observed timestamp', async () => {
  const prices = {
    input: '4',
    output: '20',
    cache_read: '0.4',
    cache_write: '5',
    cache_write_1h: '10',
  }
  const tiers = [
    { up_to: 272000, prices },
    { up_to: 1050000, prices: { ...prices, input: '8', output: '30' } },
  ]
  const latest = [
    { up_to: 272000, prices: { ...prices, input: '5', output: '30' } },
    { up_to: 1050000, prices: { ...prices, input: '10', output: '45' } },
  ]
  const id = 'gpt-5.6-sol'
  const check = {
    pending: true,
    checked_at: 95,
    latest_verified_at: 95,
    latest_valid_until: 200,
    latest_tiers: latest,
    change_bps: 5000,
  }
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        version: 7,
        server_time: 100,
        book: {
          ...book,
          enabled: true,
          models: [
            {
              id,
              official_model: id,
              price_mode: 'official',
              currency: 'USD',
              valid_until: 90,
              tiers,
            },
          ],
          official_price_checks: { [id]: check },
        },
      },
    },
  })
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true, data: { version: 8 } } })
  await openPricing(false)
  fireEvent.click(await screen.findByRole('button', { name: 'Review price' }))
  expect(
    await screen.findByRole('table', { name: 'Context limit 272000' })
  ).toHaveTextContent('20')
  expect(
    screen.getByRole('table', { name: 'Context limit 1050000' })
  ).toHaveTextContent('45')
  expect(put).not.toHaveBeenCalled()
  fireEvent.click(screen.getByRole('button', { name: 'Apply official price' }))
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith('/api/retail/admin/pricing/model-price', {
      expected_version: 7,
      model: id,
      mode: 'official',
      observed_at: 95,
      tiers: latest,
    })
  )
})

/** 价格复核以逐档输入和当前值对照，不暴露原始价表 JSON。 */
it('edits manual token prices by tier and submits the opened version', async () => {
  const model = {
    id: 'gpt-5.6-sol',
    kind: 'text',
    price_mode: 'manual',
    official_model: 'gpt-5.6-sol',
    currency: 'USD',
    source: 'https://example.com/pricing',
    verified_at: 20,
    valid_until: 200,
    max_output: 1024,
    tiers: [
      {
        up_to: 128,
        prices: {
          input: '4',
          output: '20',
          cache_read: '0.4',
          cache_write: '5',
          cache_write_1h: '8',
        },
      },
    ],
  }
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        version: 7,
        server_time: 100,
        book: { ...book, enabled: true, models: [model], products: [] },
      },
    },
  })
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true, data: { version: 8 } } })
  await openPricing(false)
  fireEvent.click(await screen.findByRole('button', { name: 'Edit price' }))
  expect(
    await screen.findByRole('table', { name: 'Context limit 128' })
  ).toBeInTheDocument()
  expect(screen.getByLabelText('Input · 128')).toHaveValue('4')
  fireEvent.change(screen.getByLabelText('Input · 128'), {
    target: { value: '5' },
  })
  fireEvent.click(screen.getByRole('button', { name: 'Save manual price' }))
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith('/api/retail/admin/pricing/model-price', {
      expected_version: 7,
      model: model.id,
      mode: 'manual',
      days: 30,
      tiers: [{ up_to: 128, prices: { ...model.tiers[0].prices, input: '5' } }],
      video_prices: undefined,
    })
  )
})

/** 手动视频价逐分辨率校验，空价禁止提交。 */
it('edits video tariffs per resolution and blocks a blank price', async () => {
  const model = {
    id: 'grok-imagine-video',
    kind: 'video',
    price_mode: 'manual',
    official_model: 'grok-imagine-video',
    currency: 'USD',
    source: 'https://example.com/pricing',
    verified_at: 20,
    valid_until: 200,
    max_output: 0,
    tiers: [],
    video: { max_duration: 15, prices: { '480p': '0.1', '720p': '0.12' } },
  }
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        version: 7,
        server_time: 100,
        book: { ...book, models: [model], products: [] },
      },
    },
  })
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true, data: { version: 8 } } })
  await openPricing(false)
  fireEvent.click(await screen.findByRole('button', { name: 'Edit price' }))
  expect(await screen.findByLabelText('720p')).toHaveValue('0.12')
  fireEvent.change(screen.getByLabelText('720p'), { target: { value: '' } })
  expect(
    screen.getByRole('button', { name: 'Save manual price' })
  ).toBeDisabled()
  fireEvent.change(screen.getByLabelText('720p'), { target: { value: '0.15' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save manual price' }))
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(
      '/api/retail/admin/pricing/model-price',
      expect.objectContaining({
        expected_version: 7,
        model: model.id,
        mode: 'manual',
        video_prices: { '480p': '0.1', '720p': '0.15' },
      })
    )
  )
})

/** 同步阈值和立即同步使用各自受版本保护的后台接口。 */
it('saves the review threshold and starts an immediate sync', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        version: 9,
        server_time: 100,
        book: { ...book, enabled: true, models: [], products: [] },
      },
    },
  })
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true, data: { version: 10 } } })
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true, data: 'task-1' } })
  await openPricing(false)
  fireEvent.click(
    await screen.findByRole('button', { name: /Review threshold/ })
  )
  const thresholdInput = screen.getByRole('alertdialog').querySelector('input')
  if (!thresholdInput) throw new Error('Threshold input is missing')
  fireEvent.change(thresholdInput, { target: { value: '12.5' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(
      '/api/retail/admin/pricing/official-threshold',
      { expected_version: 9, threshold_bps: 1250 }
    )
  )
  fireEvent.click(screen.getByRole('button', { name: 'Sync official prices' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith('/api/retail/admin/pricing/official-sync')
  )
})

/** 同版刷新也必须真正重建表单，否则预览和文本会继续指向已经放弃的草稿。 */
it('discards a draft only after confirmation even on the same price version', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { version: 4, book: readyBook } },
  })
  await openPricing()
  const label = 'CNY per existing wallet unit'
  fireEvent.change(screen.getByLabelText(label), { target: { value: '3' } })
  fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  expect(screen.getByLabelText(label)).toHaveValue('3')
  fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
  fireEvent.click(screen.getByRole('button', { name: 'Discard changes' }))
  await waitFor(() => expect(screen.getByLabelText(label)).toHaveValue('1'))
})

/** 到期与手动跟价分开筛选，搜索同一组不会把旧模型误认为有效的官方价格。 */
it('combines group lookup with expired and non-following base prices', async () => {
  const models = [
    { id: 'old', valid_until: 10, price_mode: 'official' },
    { id: 'current', valid_until: 10 + 48 * 3600, price_mode: 'official' },
    { id: 'later', valid_until: 11 + 48 * 3600, price_mode: 'official' },
    { id: 'supplier', valid_until: 11, price_mode: 'upstream' },
    { id: 'manual', valid_until: 11, price_mode: 'manual' },
  ]
  const products = [
    {
      id: 'p',
      name: 'Test Group',
      public: true,
      routes: [{ models: { old: 'up', current: 'other', manual: 'custom' } }],
    },
  ]
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        version: 8,
        server_time: 10,
        book: { ...book, products, models },
      },
    },
  })
  await openPricing(false)
  // 到期边界按服务端时间计算，独立续期的线路单价不参与全局预警。
  const alert = await screen.findByText('Base prices expiring within 48 hours')
  expect(alert.parentElement).toHaveTextContent('current')
  expect(alert.parentElement).toHaveTextContent('manual')
  expect(alert.parentElement).not.toHaveTextContent(/old|later|supplier ·/)
  fireEvent.change(
    await screen.findByRole('searchbox', { name: 'Search models' }),
    { target: { value: 'test group' } }
  )
  fireEvent.click(screen.getByRole('button', { name: /Base price expired/ }))
  expect(screen.getByText('old')).toBeVisible()
  expect(screen.queryByText('manual')).toBeNull()
  fireEvent.click(
    screen.getByRole('button', { name: 'Models outside automatic pricing' })
  )
  expect(screen.getByText('manual')).toBeVisible()
  expect(screen.queryByText('current')).toBeNull()
})
