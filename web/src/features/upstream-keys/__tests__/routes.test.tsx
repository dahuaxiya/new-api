import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { InventoryPanel } from '..'

/** 同一个库存编号与不相关的渠道号相同，另有已下架的引用和独立的定价渠道。 */
function setup() {
  const channels = [11, 10, 4].map((id) => ({
    id,
    site_id: id === 11 ? 4 : id,
    name: `Line ${id}`,
    status: id === 4 ? 2 : 1,
    has_key: id !== 4,
    library_id: id === 11 ? 10 : undefined,
    models: 'local',
  }))
  const product = {
    id: 'one',
    name: 'Gemini-螃蟹',
    binding_group: 'gemini-ultra',
    rate_source_channel_id: 4,
    routes: [
      { channel_id: 11, models: { local: 'remote', alone: 'alone' } },
      { channel_id: 10, models: { local: 'other' } },
    ],
  }
  const inventory = {
    version: 2,
    channels,
    groups: {},
    targets: { local: { 11: 'stale', 10: 'other' }, alone: { 11: 'alone' } },
    products: [
      product,
      {
        ...product,
        id: 'old',
        name: 'Gemini-Ultra',
        withdrawn: true,
        routes: [{ channel_id: 99, models: { other: 'old' } }],
      },
    ],
    bindings: [],
  }
  const library = {
    channels,
    groups: {},
    keys: [{ name: 'Saved', owner_site_id: 4, id: 10 }],
    uses: { 10: [11] },
  }
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => ({
    data: {
      success: true,
      data: url.endsWith('credentials') ? inventory : library,
    },
  }))
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <InventoryPanel identity='staff' />
    </QueryClientProvider>
  )
  return get
}
afterEach(() => {
  vi.restoreAllMocks()
})

/** 点击编号只按渠道查找，搜索、切换筛选与返回库存不丢条件。 */
it('opens exactly the selected channel from a saved Key and restores the saved Key search', async () => {
  const user = userEvent.setup()
  const get = setup()
  const input = screen.getByRole('textbox', { name: 'Find a group or Key' })
  await user.type(input, 'Saved')
  expect(get.mock.calls.some(([url]) => url.endsWith('credentials'))).toBe(
    false
  )
  await user.click(
    await screen.findByRole('button', { name: 'Supply routes · Channel #11' })
  )
  expect(await screen.findByText('Line 11')).toBeVisible()
  expect(screen.queryByRole('article', { name: 'Channel #10' })).toBeNull()
  expect(screen.getByText('stale')).toBeVisible()
  await user.click(screen.getByRole('tab', { name: 'Inventory Key' }))
  expect(
    screen.getByRole('textbox', { name: 'Find a group or Key' })
  ).toHaveValue('Saved')
})

/** 仅使用可匹配模型统计单线风险，分组过滤不应把未启用的供货或定价引用算作备用。 */
it('filters by aliases, separates stale targets and single routes, and clears an empty result', async () => {
  setup()
  fireEvent.click(screen.getByRole('tab', { name: 'Supply routes' }))
  const toggle = await screen.findByRole('button', {
    name: /Mapping issues.*1/,
  })
  fireEvent.click(toggle)
  expect(screen.queryByText('alone')).toBeNull()
  expect(toggle).toHaveAttribute('aria-pressed', 'true')
  expect(screen.queryByRole('article', { name: 'Channel #10' })).toBeNull()
  expect(screen.getByText('Line 11')).toBeVisible()
  fireEvent.change(
    screen.getByRole('textbox', { name: 'Group, model, Key or channel' }),
    { target: { value: 'other' } }
  )
  expect(screen.getByText('No matching channels')).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: 'Clear filters' }))
  fireEvent.click(screen.getByRole('button', { name: /No matching backup.*2/ }))
  expect(screen.getByRole('article', { name: 'Channel #10' })).toBeVisible()
  expect(screen.getByText('Line 11')).toBeVisible()
  expect(screen.queryByRole('article', { name: 'Channel #4' })).toBeNull()
  fireEvent.change(
    screen.getByRole('textbox', { name: 'Group, model, Key or channel' }),
    { target: { value: 'alone' } }
  )
  expect(screen.queryByRole('article', { name: 'Channel #10' })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Disable · Channel #11' }))
  expect(within(screen.getByRole('dialog')).getByText(/alone/)).toBeVisible()
})

/** 读取失败时隐藏旧操作，重试后保留筛选并显示缺失引用。 */
it('allows retry after a failed inventory read and retains missing references', async () => {
  const get = setup()
  await screen.findByText(/Saved/)
  get.mockRejectedValueOnce(new Error('unavailable'))
  fireEvent.click(screen.getByRole('tab', { name: 'Supply routes' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Retry' }))
  expect(await screen.findByText(/#99/)).toBeVisible()
  expect(
    screen.getByRole('button', { name: 'Enable · Channel #4' })
  ).toBeDisabled()
})
