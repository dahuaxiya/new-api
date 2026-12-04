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
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, test } from 'vitest'

import { usageLogSchema } from '../../data/schema'
import { BreakdownRows, LogBreakdown } from '../log-breakdown'

const log = usageLogSchema.parse({
  id: 1,
  user_id: 1,
  created_at: 1,
  type: 2,
  content: '',
  prompt_tokens: 227,
  completion_tokens: 1,
})
const other = {
  usage_semantic: 'anthropic',
  cache_tokens: 60,
  cache_creation_tokens_5m: 17,
}

// 两种上游的输入口径不同，同样的输入上下文必须得到同一个总量。
test.each([
  ['anthropic', 227],
  ['openai', 304],
])('shows 305 total tokens for %s', async (semantic, prompt) => {
  render(
    <LogBreakdown
      log={{ ...log, prompt_tokens: Number(prompt) }}
      other={{ ...other, usage_semantic: String(semantic) }}
      kind='tokens'
    />
  )
  await userEvent
    .setup()
    .click(screen.getByRole('button', { name: 'Token Breakdown' }))
  expect(await screen.findByText('305')).toBeVisible()
  expect(
    screen.getByText('Uncached input').nextElementSibling
  ).toHaveTextContent('227')
})

// 验证截图的实际金额由价格和用量计算，不靠取整后的各分项反推。
test('shows item prices and the subtotal before the discount', () => {
  render(
    <BreakdownRows
      log={log}
      other={{
        ...other,
        model_ratio: 1.5,
        completion_ratio: 5,
        cache_ratio: 0.1,
        cache_creation_ratio_5m: 1.25,
        group_ratio: 0.5,
      }}
      kind='cost'
    />
  )
  expect(
    screen.getByText('Subtotal × billing multiplier').nextElementSibling
  ).toHaveTextContent('$0.001 × 0.5 → < $0.001')
})

// 钱包取整和工具费都保留独立的历史金额，不能套用旧的美元倍率。
test('uses the settled retail counts and tool receipt above the final tier', async () => {
  render(
    <BreakdownRows
      log={log}
      other={{
        ...other,
        retail_currency: 'CNY',
        retail_actual_cny: '0.012004',
        retail_sale_prices: [
          {
            up_to: 8,
            prices: {
              input: '0.3',
              output: '0.7',
              cache_read: '0.1',
              cache_write: '1',
              cache_write_1h: '2',
            },
          },
        ],
        retail_charge_breakdown: {
          context: 10,
          input: 10,
          output: 1,
          cache_read: 0,
          cache_write: 0,
          cache_write_1h: 0,
          token_cny: '0.0000037',
          before_rounding_cny: '0.0120037',
          search: {
            count: 2,
            base_unit: '0.01',
            sale_factor: '0.600',
            unit: '0.006',
            amount: '0.012',
          },
        },
      }}
      kind='cost'
    />
  )
  expect(screen.getByText('¥0.000003')).toBeVisible()
  expect(
    screen.queryByText('10 × ¥0.300/M → ¥0.000003')
  ).not.toBeInTheDocument()
  expect(screen.getByText('0.6×')).toBeVisible()
  await userEvent
    .setup()
    .click(screen.getByRole('button', { name: 'View calculation' }))
  expect(screen.getByText('10 × ¥0.300/M → ¥0.000003')).toBeVisible()
  expect(screen.getByText('¥0.010 × 0.6 → ¥0.006')).toBeVisible()
  expect(screen.getByText('2 × ¥0.006 → ¥0.012')).toBeVisible()
  expect(screen.getByText('¥0.012004')).toBeVisible()
  expect(screen.queryByText('Before wallet rounding')).not.toBeInTheDocument()
  expect(screen.queryByText('¥0.0120037')).not.toBeInTheDocument()
})

// 区分每百万单价、逐项费用和钱包实扣；不足一厘的金额也必须能逐项复算。
test('shows the exact four token charges and the wallet receipt', async () => {
  render(
    <BreakdownRows
      log={log}
      other={{
        ...other,
        retail_currency: 'CNY',
        retail_actual_cny: '0.000778',
        retail_sale_prices: [
          {
            up_to: 200000,
            prices: {
              input: '3',
              output: '15',
              cache_read: '0.3000',
              cache_write: '3.75',
              cache_write_1h: '6',
            },
          },
        ],
        retail_charge_breakdown: {
          sale_factor: '1.000',
          original_cny: '0.00077775',
          context: 304,
          input: 227,
          output: 1,
          cache_read: 60,
          cache_write: 17,
          cache_write_1h: 0,
          token_cny: '0.00077775',
          before_rounding_cny: '0.00077775',
        },
      }}
      kind='cost'
    />
  )
  expect(
    screen.getByText('Original cost').nextElementSibling
  ).toHaveTextContent('¥0.00077775')
  expect(screen.getByText('305')).toBeVisible()
  expect(
    screen.getByRole('row', { name: 'Uncached input 227 ¥0.000681' })
  ).toBeVisible()
  expect(screen.getByText('1×')).toBeVisible()
  expect(screen.getByText('¥0.000015')).toBeVisible()
  await userEvent
    .setup()
    .click(screen.getByRole('button', { name: 'View calculation' }))
  for (const line of [
    '227 × ¥3.000/M → ¥0.000681',
    '1 × ¥15.000/M → ¥0.000015',
    '60 × ¥0.300/M → ¥0.000018',
    '17 × ¥3.750/M → ¥0.00006375',
  ]) {
    expect(screen.getByText(line)).toBeVisible()
  }
  expect(
    screen.getByText('Token subtotal').nextElementSibling
  ).toHaveTextContent('¥0.00077775')
  expect(
    screen.getByText('Actual charge').nextElementSibling
  ).toHaveTextContent('¥0.000778')
})

// 历史日志没有基础价和倍率时，只能按已保存的单价展示，不能再次乘倍率。
test('keeps an older receipt at its recorded unit price', async () => {
  render(
    <BreakdownRows
      log={log}
      other={{
        retail_currency: 'CNY',
        retail_actual_cny: '0.008',
        retail_charge_breakdown: {
          context: 0,
          input: 0,
          output: 0,
          cache_read: 0,
          cache_write: 0,
          cache_write_1h: 0,
          token_cny: '0',
          before_rounding_cny: '0.008',
          search: { count: 2, unit: '0.004', amount: '0.008' },
        },
      }}
      kind='cost'
    />
  )
  expect(
    screen.getByText('Original cost').nextElementSibling
  ).toHaveTextContent('Not recorded')
  expect(screen.getByText('Multiplier').nextElementSibling).toHaveTextContent(
    'Not recorded'
  )
  await userEvent
    .setup()
    .click(screen.getByRole('button', { name: 'View calculation' }))
  expect(
    screen.getByText('Search sale multiplier').nextElementSibling
  ).toHaveTextContent('Not recorded')
  expect(screen.getByText('2 × ¥0.004 → ¥0.008')).toBeVisible()
  expect(
    screen.queryByText('Search base price × sale multiplier')
  ).not.toBeInTheDocument()
})
