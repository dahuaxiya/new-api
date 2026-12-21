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
import userEvent from '@testing-library/user-event'
import { afterEach, assert, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { ApiKeyPricePolicy } from '../api-key-price-policy'

const clients: QueryClient[] = []
const prices = {
  input: '0.00000001',
  output: '6',
  cache_read: '0',
  cache_write: '0',
  cache_write_1h: '0',
}

/** 仅模拟 HTTP 数据，传入映射时模拟已选分组的密钥，保留真实的表单和弹窗行为。 */
function openPolicy(
  empty = false,
  showQuoteChoices = false,
  mappings?: { source: string; target: string }[]
) {
  useAuthStore.getState().auth.setUser({ id: 2, username: 'customer', role: 1 })
  const saved =
    mappings === undefined
      ? {
          revision: 0,
          policy: { caps: {}, accept_floating: false, product_id: '' },
        }
      : {
          revision: 4,
          policy: {
            product_id: 'standard',
            group_current: true,
            model_mappings: mappings,
          },
        }
  vi.spyOn(api, 'get').mockImplementation(async (url) => ({
    data: {
      success: true,
      data: String(url).endsWith('/catalog')
        ? {
            enabled: true,
            version: 1,
            products: [
              {
                id: 'standard',
                name: 'Standard',
                models: empty
                  ? []
                  : [
                      {
                        id: 'gpt-4.1',
                        official_model: 'gpt-4.1',
                        sale_factor: showQuoteChoices ? '0.15' : undefined,
                        tiers: [{ up_to: 1000, prices }],
                      },
                      ...(mappings
                        ? [
                            {
                              id: 'gpt-4.2',
                              kind: 'text',
                              tiers: [{ up_to: 1000, prices }],
                            },
                            { id: 'image-only', kind: 'image', tiers: [] },
                          ]
                        : []),
                    ],
              },
              ...(showQuoteChoices
                ? [
                    {
                      id: 'claude',
                      name: 'Claude',
                      models: [
                        {
                          id: 'claude-sonnet',
                          official_model: 'claude-sonnet',
                          tiers: [{ up_to: 1000, prices }],
                        },
                      ],
                    },
                  ]
                : []),
            ],
          }
        : saved,
    },
  }))
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  const onOpenChange = vi.fn()
  render(
    <QueryClientProvider client={client}>
      <ApiKeyPricePolicy open tokenId={7} onOpenChange={onOpenChange} />
    </QueryClientProvider>
  )
  return onOpenChange
}

afterEach(() => {
  cleanup()
  clients.splice(0).forEach((client) => client.clear())
  vi.restoreAllMocks()
  useAuthStore.getState().auth.reset()
})

it('keeps quoted rates visible and marks groups without a current quote', async () => {
  openPolicy(false, true)
  await userEvent.click(
    await screen.findByRole('combobox', { name: 'Call group' })
  )

  expect(
    screen.getByRole('option', { name: 'Standard · ×0.15' })
  ).toHaveTextContent('×0.15')
  expect(
    screen.getByRole('option', { name: 'Claude, Rate unavailable' })
  ).toHaveTextContent('—')
})

/** Existing keys can select a group directly, including keys without a previous pricing policy. */
it('saves only the selected group and revision without customer budgets or price consent', async () => {
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const close = openPolicy()
  await userEvent.click(
    await screen.findByRole('combobox', { name: 'Call group' })
  )
  await userEvent.click(
    await screen.findByRole('option', { name: /^Standard/ })
  )
  expect(put).not.toHaveBeenCalled()
  expect(screen.queryByText('Use current prices as ceilings')).toBeNull()
  expect(screen.queryByLabelText('Maximum request charge (CNY)')).toBeNull()
  expect(screen.queryByLabelText('Daily budget (CNY, UTC)')).toBeNull()
  expect(screen.queryByRole('switch')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith('/api/retail/keys/7/pricing', {
      expected_revision: 0,
      product_id: 'standard',
    })
  )
  await waitFor(() => expect(close).toHaveBeenCalledWith(false))
})

/** 修改已有目标并添加旧客户端别名，重复来源和未填完的规则均不能保存。 */
it('edits and adds exact mappings for the selected key', async () => {
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  openPolicy(false, false, [{ source: 'old-client', target: 'gpt-4.1' }])
  const target = await screen.findByLabelText('Target model')
  expect(target).toHaveValue('gpt-4.1')
  expect(screen.queryByRole('option', { name: 'image-only' })).toBeNull()
  await userEvent.selectOptions(target, 'gpt-4.2')
  await userEvent.click(screen.getByRole('button', { name: 'Add Mapping' }))
  const save = screen.getByRole('button', { name: 'Save' })
  expect(save).toBeDisabled()
  const second = screen.getAllByLabelText('Request Model')[1]
  const secondTarget = screen.getAllByLabelText('Target model')[1]
  assert.isDefined(second)
  assert.isDefined(secondTarget)
  fireEvent.change(second, { target: { value: 'old-client' } })
  await userEvent.selectOptions(secondTarget, 'gpt-4.1')
  expect(screen.getByRole('alert')).toHaveTextContent(
    'Duplicate source model mappings are not allowed'
  )
  expect(save).toBeDisabled()
  fireEvent.change(second, { target: { value: 'gpt-4.1' } })
  expect(save).toBeDisabled()
  fireEvent.change(second, { target: { value: 'other-client' } })
  expect(put).not.toHaveBeenCalled()
  await userEvent.click(save)
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith('/api/retail/keys/7/pricing', {
      expected_revision: 4,
      policy: {
        product_id: 'standard',
        group_current: true,
        model_mappings: [
          { source: 'old-client', target: 'gpt-4.2' },
          { source: 'other-client', target: 'gpt-4.1' },
        ],
      },
    })
  )
})

/** 已下架的目标保留原名供核对，移除最后一行后恢复无映射的分组策略。 */
it('allows removing a stale target without silently replacing it', async () => {
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  openPolicy(false, false, [{ source: 'old-client', target: 'withdrawn' }])
  expect(await screen.findByLabelText('Target model')).toHaveValue('withdrawn')
  expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled()
  await userEvent.click(screen.getByRole('button', { name: 'Delete mapping' }))
  await userEvent.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith('/api/retail/keys/7/pricing', {
      expected_revision: 4,
      product_id: 'standard',
    })
  )
})

/** 原分组的映射不能继承到新分组。 */
it('clears saved mappings when switching call groups', async () => {
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  openPolicy(false, true, [{ source: 'old-client', target: 'gpt-4.1' }])
  expect(await screen.findByLabelText('Request Model')).toHaveValue(
    'old-client'
  )
  await userEvent.click(screen.getByRole('combobox', { name: 'Call group' }))
  await userEvent.click(await screen.findByRole('option', { name: /^Claude/ }))
  expect(screen.queryByLabelText('Request Model')).toBeNull()
  await userEvent.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith('/api/retail/keys/7/pricing', {
      expected_revision: 4,
      product_id: 'claude',
    })
  )
})

/** A group selection remains a draft on save failure; no success callback or hidden follow-up mutation occurs. */
it('keeps the selected group open when the server rejects the save', async () => {
  vi.spyOn(api, 'put').mockResolvedValue({
    data: {
      success: false,
      message: 'This product or API key is not available to this account',
    },
  })
  const close = openPolicy()
  await userEvent.click(
    await screen.findByRole('combobox', { name: 'Call group' })
  )
  await userEvent.click(
    await screen.findByRole('option', { name: /^Standard/ })
  )
  fireEvent.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(api.put).toHaveBeenCalled())
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Save' })).toBeEnabled()
  )
  expect(close).not.toHaveBeenCalled()
  expect(
    screen.getByRole('combobox', { name: 'Call group' })
  ).toHaveTextContent('Standard')
})
