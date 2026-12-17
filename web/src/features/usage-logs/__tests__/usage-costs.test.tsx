import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, assert, expect, it, vi } from 'vitest'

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
 * @param admin 是否查看全站汇总。
 * @param accounts 模拟管理员可搜到的账号，包含可能重名的昵称。
 * @return 可核对查询条件的请求记录。
 */
function mountCosts(
  rows: UsageCostRow[],
  admin = true,
  accounts = [{ username: 'alice', display_name: '', id: 42 }]
) {
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => ({
    data: {
      success: true,
      data: url.startsWith('/api/user/search')
        ? { items: accounts, total: accounts.length }
        : { rows, as_of: 1797316161 },
    },
  }))
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <UsageCosts identity='viewer:test' admin={admin} />
    </QueryClientProvider>
  )
  return get
}

afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

/** 手机端不依赖横向表头，按金额排序后仍可点选模型缩小账单范围。 */
it('sorts mobile billing cards and filters from the model title', async () => {
  vi.stubGlobal('innerWidth', 390)
  const user = userEvent.setup()
  mountCosts([
    sample,
    { ...sample, group: 'beta', product: 'two', model: 'mini', sales: '2' },
  ])
  const sort = await screen.findByRole('combobox', { name: 'Sort' })
  expect(screen.queryByRole('table')).toBeNull()
  await user.selectOptions(sort, 'sales')
  const models = () =>
    screen.getAllByRole('button', { name: /^(mini|gpt-test)$/ })
  expect(models()[0]).toHaveTextContent('mini')
  await user.click(screen.getByRole('button', { name: 'Ascending' }))
  expect(models()[0]).toHaveTextContent('gpt-test')
  await user.click(models()[0])
  await waitFor(() => expect(screen.queryByText('mini')).toBeNull())
  expect(screen.getByRole('combobox', { name: 'Model name' })).toHaveValue(
    'gpt-test'
  )
})

/** 空状态独立于宽表格，窄窗口不用横向滚动才能看到提示。 */
it('shows an empty result outside the scrollable billing table', async () => {
  mountCosts([])
  expect(await screen.findByText('No results found')).toBeVisible()
  expect(screen.queryByRole('table')).toBeNull()
  expect(screen.getByRole('button', { name: 'Reset' })).toBeEnabled()
})

/** 昵称命中不能被内部用户名二次过滤，选中后其他条件继续按同一账号查询。 */
it('finds an SSO nickname and keeps its ID when the time range changes', async () => {
  const user = userEvent.setup()
  const get = mountCosts([sample], true, [
    { id: 71, username: 'sso_0123456789abcdef', display_name: '小萝卜' },
  ])
  const input = screen.getByRole('combobox', { name: 'Nickname or username' })
  await user.type(input, '萝卜')
  await waitFor(() =>
    expect(get).toHaveBeenCalledWith(
      expect.stringContaining(`keyword=${encodeURIComponent('萝卜')}`)
    )
  )
  await user.click(await screen.findByRole('option', { name: '小萝卜' }))
  expect(input).toHaveValue('小萝卜')
  await waitFor(() =>
    expect(get.mock.calls.at(-1)?.[1]?.params).toMatchObject({ user: '71' })
  )
  await user.selectOptions(
    screen.getByRole('combobox', { name: 'Time range' }),
    'all'
  )
  await user.click(screen.getByRole('button', { name: 'Search' }))
  await waitFor(() =>
    expect(get.mock.calls.at(-1)?.[1]?.params).toMatchObject({
      range: 'all',
      user: '71',
      charges_only: true,
    })
  )
  // 切换视角必须重新查询采购数据，不能把账单里没有的成本当作未核实。
  await user.click(screen.getByRole('tab', { name: 'Business metrics' }))
  await waitFor(() => {
    const params = get.mock.calls.at(-1)?.[1]?.params
    expect(params).toMatchObject({ range: 'all', user: '71' })
    expect(params).not.toHaveProperty('charges_only')
  })
  await user.click(screen.getByRole('tab', { name: 'Customer charges' }))
  await waitFor(() =>
    expect(get.mock.calls.at(-1)?.[1]?.params).toMatchObject({
      user: '71',
      charges_only: true,
    })
  )
  await user.click(screen.getByRole('button', { name: 'Reset' }))
  expect(input).toHaveValue('')
})

/** 防抖结束前按回车也应解析昵称，不能拿输入文本直接查日志。 */
it('resolves a unique name on Enter and clears the selected account', async () => {
  const user = userEvent.setup()
  const get = mountCosts([sample], true, [
    { id: 91, username: 'winter', display_name: '冬天' },
  ])
  const input = screen.getByRole('combobox', { name: 'Nickname or username' })
  await user.type(input, '冬{Enter}')
  await waitFor(() => expect(input).toHaveValue('冬天'))
  await waitFor(() =>
    expect(get.mock.calls.at(-1)?.[1]?.params).toMatchObject({ user: '91' })
  )
  await user.click(
    screen.getByRole('button', { name: 'Clear search: Nickname or username' })
  )
  expect(input).toHaveValue('')
  await waitFor(() => {
    const reports = get.mock.calls.filter(([url]) =>
      url.endsWith('/usage-costs')
    )
    expect(reports.at(-1)?.[1]?.params).toMatchObject({ user: '' })
  })
})

/** 重名时必须明确点选，不能默认使用第一个账号。 */
it('requires an explicit choice between users with the same nickname', async () => {
  const user = userEvent.setup()
  const get = mountCosts([sample], true, [
    { id: 71, username: 'sso_0123456789abcdef', display_name: '小萝卜' },
    { id: 72, username: 'sso_fedcba9876543210', display_name: '小萝卜' },
  ])
  const input = screen.getByRole('combobox', { name: 'Nickname or username' })
  await user.type(input, '小萝卜')
  await user.click(screen.getByRole('button', { name: 'Search' }))
  expect(await screen.findByRole('alert')).toBeInTheDocument()
  expect(
    get.mock.calls.filter(([url]) => url.endsWith('/usage-costs'))
  ).toHaveLength(1)
  await user.click(input)
  await user.click(await screen.findByRole('option', { name: '小萝卜 #72' }))
  expect(input).toHaveValue('小萝卜 #72')
  await waitFor(() =>
    expect(get.mock.calls.at(-1)?.[1]?.params).toMatchObject({ user: '72' })
  )
  expect(screen.queryByRole('alert')).toBeNull()
})

/** 输入没有匹配账号时保留原账单，不把未识别的昵称提交为用户名或空条件。 */
it('keeps the existing report when no user matches the typed name', async () => {
  const user = userEvent.setup()
  const get = mountCosts([sample], true, [])
  const input = screen.getByRole('combobox', { name: 'Nickname or username' })
  await user.type(input, '查无此人{Enter}')
  expect(await screen.findByRole('alert')).toHaveTextContent('No users found')
  expect(
    get.mock.calls.filter(([url]) => url.endsWith('/usage-costs'))
  ).toHaveLength(1)
  expect(screen.getAllByText('alpha').length).toBeGreaterThan(0)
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
  const table = within(screen.getByRole('table'))
  expect(await table.findAllByText('95%')).toHaveLength(2)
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
  expect(within(screen.getByRole('table')).getByText('25%')).toBeInTheDocument()
  expect(get).toHaveBeenCalledTimes(1)
})

/** 同一用户与时间窗口复用完整汇总，刷新后保持筛选，切换用户必须重新查询。 */
it('reuses fresh group totals without mixing users', async () => {
  const user = userEvent.setup()
  const get = mountCosts([
    sample,
    { ...sample, group: 'bravo', product: 'two', model: 'other' },
  ])
  expect(
    await within(screen.getByRole('table')).findByText('bravo')
  ).toBeInTheDocument()
  const submit = screen.getByRole('button', { name: 'Search' })
  await user.type(screen.getByRole('combobox', { name: 'Model name' }), 'GPT')
  await user.keyboard('{Escape}')
  await user.type(screen.getByRole('combobox', { name: 'Group name' }), 'ONE')
  await user.click(submit)
  await waitFor(() => expect(screen.queryByText('bravo')).toBeNull())
  expect(
    within(screen.getByRole('table')).getByText('alpha')
  ).toBeInTheDocument()
  expect(get).toHaveBeenCalledTimes(1)
  await user.click(screen.getByRole('button', { name: 'Refresh' }))
  expect(get).toHaveBeenCalledTimes(2)
  expect(screen.queryByText('bravo')).toBeNull()
  await user.type(
    screen.getByRole('combobox', { name: 'Nickname or username' }),
    '42'
  )
  await user.click(submit)
  await waitFor(() =>
    expect(get.mock.calls.at(-1)?.[1]?.params).toMatchObject({ user: '42' })
  )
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
  await user.type(
    screen.getByRole('combobox', { name: 'Nickname or username' }),
    '42'
  )
  await user.type(screen.getByRole('combobox', { name: 'Model name' }), 'gpt')
  await user.type(screen.getByRole('combobox', { name: 'Group name' }), 'main')
  expect(
    get.mock.calls.filter(([url]) => url.endsWith('/usage-costs'))
  ).toHaveLength(1)
  await user.click(screen.getByRole('button', { name: 'Search' }))
  await waitFor(() =>
    expect(get).toHaveBeenLastCalledWith(
      '/api/retail/admin/usage-costs',
      expect.objectContaining({
        params: {
          range: 'all',
          user: '42',
          charges_only: true,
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
    })
  )
})

/** 两列分别按自己的名称识别厂商，图标不改变按钮读名，也不额外请求全站目录。 */
it('shows provider icons inside the group and model filters in both views', async () => {
  const user = userEvent.setup()
  const get = mountCosts([
    { ...sample, group: 'gpt UF 官 k', model: 'gpt-6.3-astra' },
    { ...sample, group: 'Gemini 【高缓存-稳定】', model: 'gemini-3.8-flash' },
    { ...sample, group: 'deepseek', model: 'deepseek-v4.1-flash' },
    { ...sample, group: 'glm', model: 'glm-5.3-flash' },
    { ...sample, group: '通用分组', model: 'custom-model' },
  ])
  await within(screen.getByRole('table')).findByText('gpt UF 官 k')
  const table = within(screen.getByRole('table'))
  for (const [name, provider] of [
    ['gpt UF 官 k', 'OpenAI'],
    ['gpt-6.3-astra', 'OpenAI'],
    ['Gemini 【高缓存-稳定】', 'Gemini'],
    ['gemini-3.8-flash', 'Gemini'],
    ['deepseek', 'DeepSeek'],
    ['deepseek-v4.1-flash', 'DeepSeek'],
    ['glm', 'Zhipu'],
    ['glm-5.3-flash', 'Zhipu'],
  ]) {
    const button = table.getByRole('button', { name })
    const icon = button.querySelector('[aria-hidden="true"]')
    expect(icon).toHaveAttribute('title', provider)
    await waitFor(() => expect(icon?.querySelector('svg, img')).toBeTruthy())
  }
  for (const name of ['通用分组', 'custom-model']) {
    const button = table.getByRole('button', { name })
    expect(button.querySelector('svg')).not.toBeNull()
  }
  await user.click(screen.getByRole('tab', { name: 'Business metrics' }))
  const businessTable = within(screen.getByRole('table'))
  const group = businessTable.getByRole('button', { name: 'deepseek' })
  const groupIcon = group.querySelector('[aria-hidden="true"]')
  assert(groupIcon)
  await user.click(groupIcon)
  await waitFor(() =>
    expect(
      within(screen.getByRole('table')).queryByText('gpt UF 官 k')
    ).toBeNull()
  )
  expect(get).toHaveBeenCalledTimes(1)
})

/** 个人页的下拉图标复用表格品牌，键盘选中后只提交原始名称。 */
it('shows matching logos in both dropdowns without changing filter values', async () => {
  const user = userEvent.setup()
  const get = mountCosts(
    [{ ...sample, group: 'gpt UF 官 k', model: 'gpt-6.3-astra' }],
    false
  )
  await within(screen.getByRole('table')).findByText('gpt UF 官 k')
  for (const [label, name] of [
    ['Model name', 'gpt-6.3-astra'],
    ['Group name', 'gpt UF 官 k'],
  ]) {
    const input = screen.getByRole('combobox', { name: label })
    await user.click(input)
    const option = await screen.findByRole('option', { name })
    expect(option.querySelector('[aria-hidden="true"]')).toHaveAttribute(
      'title',
      'OpenAI'
    )
    await user.keyboard('{ArrowDown}{Enter}')
    await waitFor(() => expect(input).toHaveValue(name))
  }
  expect(get).toHaveBeenCalledTimes(1)
})

/** 个人视角不请求用户列表和经营数据，点击模型与分组逐步缩小结果而不混入同名前缀。 */
it('limits self queries to personal charges and filters clicked cells exactly', async () => {
  const user = userEvent.setup()
  const get = mountCosts(
    [
      sample,
      { ...sample, model: 'gpt-test-mini' },
      { ...sample, product: 'two', group: 'alpha-plus' },
    ],
    false
  )
  const model = (await screen.findAllByRole('button', { name: 'gpt-test' }))[0]
  expect(screen.queryByRole('tab', { name: 'Business metrics' })).toBeNull()
  expect(
    screen.queryByRole('combobox', { name: 'Nickname or username' })
  ).toBeNull()
  expect(get.mock.calls[0][0]).toBe('/api/retail/usage-costs')
  expect(get.mock.calls[0][1]?.params).not.toHaveProperty('user')
  await user.click(model)
  expect(screen.getByRole('combobox', { name: 'Model name' })).toHaveValue(
    'gpt-test'
  )
  await waitFor(() => expect(screen.queryByText('gpt-test-mini')).toBeNull())
  const filteredTable = within(screen.getByRole('table'))
  await user.click(filteredTable.getAllByRole('button', { name: 'alpha' })[0])
  await waitFor(() =>
    expect(
      within(screen.getByRole('table')).queryByText('alpha-plus')
    ).toBeNull()
  )
  expect(screen.getByRole('combobox', { name: 'Group name' })).toHaveValue(
    'alpha'
  )
  await user.click(
    screen.getByRole('button', { name: 'Clear search: Model name' })
  )
  expect(
    await within(screen.getByRole('table')).findByText('gpt-test-mini')
  ).toBeInTheDocument()
  expect(get).toHaveBeenCalledTimes(1)
})

/** 即使已筛到单行，下拉仍能切换到原始范围中的其他值，无需重新扫描历史。 */
it('applies dropdown choices immediately and keeps alternative models available', async () => {
  const user = userEvent.setup()
  const get = mountCosts([sample, { ...sample, model: 'gpt-test-mini' }])
  await within(screen.getByRole('table')).findByText('gpt-test-mini')
  const input = screen.getByRole('combobox', { name: 'Model name' })
  await user.click(input)
  await user.click(await screen.findByRole('option', { name: 'gpt-test' }))
  await waitFor(() =>
    expect(
      within(screen.getByRole('table')).queryByRole('button', {
        name: 'gpt-test-mini',
      })
    ).toBeNull()
  )
  await user.click(input)
  await user.click(await screen.findByRole('option', { name: 'gpt-test-mini' }))
  expect(
    await within(screen.getByRole('table')).findByRole('button', {
      name: 'gpt-test-mini',
    })
  ).toBeInTheDocument()
  expect(get).toHaveBeenCalledTimes(1)
  await user.click(
    screen.getByRole('combobox', { name: 'Nickname or username' })
  )
  await user.click(await screen.findByRole('option', { name: 'alice' }))
  await waitFor(() =>
    expect(get.mock.calls.at(-1)?.[1]?.params).toMatchObject({ user: '42' })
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

/** 汇总指标必须使用筛选后的行，模型筛选后不能继续显示原范围的总请求量和金额。 */
it('updates summary metrics when a model filter narrows the result', async () => {
  const user = userEvent.setup()
  mountCosts([
    sample,
    {
      ...sample,
      group: 'beta',
      product: 'two',
      model: 'other-model',
      requests: 3,
      input: 2_000_000,
      cached: 1_000_000,
      output: 500,
      sales: '6',
    },
  ])
  const summary = within(
    await screen.findByRole('region', { name: 'Usage costs' })
  )
  expect(await summary.findByText('5')).toBeInTheDocument()
  expect(summary.getByText('¥16')).toBeInTheDocument()

  const modelInput = screen.getByRole('combobox', { name: 'Model name' })
  await user.click(modelInput)
  await user.click(await screen.findByRole('option', { name: 'gpt-test' }))

  await waitFor(() => {
    expect(summary.getByText('2')).toBeInTheDocument()
    expect(summary.getByText('¥10')).toBeInTheDocument()
    expect(summary.getByText('95%')).toBeInTheDocument()
    expect(summary.getByText('1,000,000')).toBeInTheDocument()
  })
})

/** 提交新时间窗口后，概览必须使用新响应里的请求数和缓存量，不能沿用旧窗口。 */
it('updates summary metrics when the time range changes', async () => {
  const user = userEvent.setup()
  const get = mountCosts([{ ...sample, requests: 1149 }], false)
  const initial = within(
    await screen.findByRole('region', { name: 'Usage costs' })
  )
  expect(initial.getByText('1,149')).toBeInTheDocument()
  expect(initial.getByText('95%')).toBeInTheDocument()
  get.mockResolvedValueOnce({
    data: {
      success: true,
      data: {
        rows: [{ ...sample, requests: 92, cached: 700_000 }],
        as_of: 1797316162,
      },
    },
  })

  await user.selectOptions(
    screen.getByRole('combobox', { name: 'Time range' }),
    '1h'
  )
  await user.click(screen.getByRole('button', { name: 'Search' }))

  // 切换窗口会在加载期间卸载概览，不能继续在上个窗口的 DOM 节点里查找。
  await waitFor(() => {
    const summary = within(screen.getByRole('region', { name: 'Usage costs' }))
    expect(summary.getByText('92')).toBeInTheDocument()
    expect(summary.queryByText('1,149')).toBeNull()
    expect(summary.getByText('70%')).toBeInTheDocument()
    expect(summary.queryByText('95%')).toBeNull()
  })
  expect(get.mock.calls.at(-1)?.[1]?.params).toMatchObject({ range: '1h' })
})
