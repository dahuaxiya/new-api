import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import type { UsageCostRow } from '../usage-cost-table'
import UsageCosts from '../usage-costs'

const sample: UsageCostRow = {
  group: 'alpha',
  product: 'one',
  model: 'gpt-test',
  requests: 2,
  input: 1_000_000,
  cached: 950_000,
  output: 200,
  sales: '10',
  confirmed: 1,
  cost: null,
  profit: null,
}

/** 只模拟网络请求，保留表单、查询、排序及切换视角的真实交互。
 * @param rows 每次成功查询返回的结算汇总行。
 * @return 可核对查询条件的请求记录。
 */
function mountCosts(rows: UsageCostRow[]) {
  const get = vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { rows, as_of: 1797316161 } },
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <UsageCosts identity='root:test' active />
    </QueryClientProvider>
  )
  return get
}

afterEach(() => {
  vi.restoreAllMocks()
})

/** 价格按数值而非字符串排序，未核实的采购不能显示为零或虚构毛利。 */
it('sorts amounts numerically and shows margins only on covered rows', async () => {
  const user = userEvent.setup()
  const get = mountCosts([
    sample,
    {
      ...sample,
      group: 'bravo',
      product: 'two',
      sales: '2',
      confirmed: 2,
      cost: '1.5',
      profit: '0.5',
    },
  ])
  expect(await screen.findAllByText('95%')).toHaveLength(2)
  const sort = screen.getByRole('button', { name: 'Per 1M input' })
  await user.click(sort)
  const first = screen.getAllByRole('row')[1].textContent
  await user.click(sort)
  expect(screen.getAllByRole('row')[1].textContent).not.toBe(first)
  expect(screen.getAllByRole('row')[1].textContent).toContain('bravo')
  await user.click(screen.getByRole('tab', { name: 'Business metrics' }))
  const partial = within(screen.getByRole('row', { name: /alpha/ }))
  expect(partial.getByText('50%')).toBeInTheDocument()
  expect(partial.getAllByText('—')).toHaveLength(3)
  expect(screen.getByText('25%')).toBeInTheDocument()
  expect(get).toHaveBeenCalledTimes(1)
})

/** 同一用户与时间窗口复用完整汇总，刷新后保持筛选，切换用户必须重新查询。 */
it('reuses fresh group totals without mixing users', async () => {
  const user = userEvent.setup()
  const get = mountCosts([
    sample,
    { ...sample, group: 'bravo', product: 'two', model: 'other' },
  ])
  expect(await screen.findByText('bravo')).toBeInTheDocument()
  const submit = screen.getByRole('button', { name: 'Search' })
  await user.type(screen.getByLabelText('Model name'), 'GPT')
  await user.type(screen.getByLabelText('Group name'), 'ONE')
  await user.click(submit)
  await waitFor(() => expect(screen.queryByText('bravo')).toBeNull())
  expect(screen.getByText('alpha')).toBeInTheDocument()
  expect(get).toHaveBeenCalledTimes(1)
  await user.click(screen.getByRole('button', { name: 'Refresh' }))
  expect(get).toHaveBeenCalledTimes(2)
  expect(screen.queryByText('bravo')).toBeNull()
  await user.type(screen.getByLabelText('Username or user ID'), '42')
  await user.click(submit)
  await waitFor(() => expect(get).toHaveBeenCalledTimes(3))
  expect(get.mock.calls.at(-1)?.[1]?.params).toMatchObject({ user: '42' })
})

/** 全历史不带自定义时间，用户和分组等条件一起提交；清空后回到近一天。 */
it('combines all-history filters and resets the submitted query', async () => {
  const user = userEvent.setup()
  const get = mountCosts([])
  expect(await screen.findByText('No results found')).toBeInTheDocument()
  await user.selectOptions(
    screen.getByRole('combobox', { name: 'Time range' }),
    'all'
  )
  await user.type(screen.getByLabelText('Username or user ID'), '42')
  await user.type(screen.getByLabelText('Model name'), 'gpt')
  await user.type(screen.getByLabelText('Group name'), 'main')
  expect(get).toHaveBeenCalledTimes(1)
  await user.click(screen.getByRole('button', { name: 'Search' }))
  await waitFor(() =>
    expect(get).toHaveBeenLastCalledWith(
      '/api/retail/admin/usage-costs',
      expect.objectContaining({
        params: {
          range: 'all',
          group: 'main',
          model: 'gpt',
          user: '42',
          start: undefined,
          end: undefined,
        },
      })
    )
  )
  await user.click(screen.getByRole('button', { name: 'Reset' }))
  await waitFor(() =>
    expect(get.mock.calls.at(-1)?.[1]?.params).toMatchObject({
      range: '24h',
      user: '',
      model: '',
      group: '',
    })
  )
})

/** 自定义时间倒置时不能放宽为全历史，修正后传入本地时间对应的 Unix 秒。 */
it('blocks reversed time ranges and treats zero input as undefined', async () => {
  const user = userEvent.setup()
  const get = mountCosts([{ ...sample, input: 0, cached: 0 }])
  expect(await screen.findAllByText('—')).toHaveLength(2)
  await user.selectOptions(
    screen.getByRole('combobox', { name: 'Time range' }),
    'custom'
  )
  const start = '2026-12-15T11:30'
  const end = '2026-12-15T12:30'
  fireEvent.change(screen.getByLabelText('Start Time'), {
    target: { value: end },
  })
  fireEvent.change(screen.getByLabelText('End Time'), {
    target: { value: start },
  })
  await user.click(screen.getByRole('button', { name: 'Search' }))
  expect(await screen.findByRole('alert')).toBeInTheDocument()
  expect(get).toHaveBeenCalledTimes(1)
  fireEvent.change(screen.getByLabelText('Start Time'), {
    target: { value: start },
  })
  fireEvent.change(screen.getByLabelText('End Time'), {
    target: { value: end },
  })
  await user.click(screen.getByRole('button', { name: 'Search' }))
  await waitFor(() =>
    expect(get.mock.calls.at(-1)?.[1]?.params).toMatchObject({
      range: 'custom',
      start: Date.parse(start) / 1000,
      end: Date.parse(end) / 1000,
    })
  )
})
