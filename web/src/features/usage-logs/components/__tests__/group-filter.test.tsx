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
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import {
  flexRender,
  getCoreRowModel,
  useReactTable,
} from '@tanstack/react-table'
import {
  cleanup,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { usageLogSchema } from '../../data/schema'
import { buildApiParams } from '../../lib/utils'
import { useCommonLogsColumns } from '../columns/common-logs-columns'
import { CommonLogsFilterBar } from '../common-logs-filter-bar'
import { UsageLogsMobileList } from '../usage-logs-mobile-card'
import { UsageLogsProvider, useUsageLogsContext } from '../usage-logs-provider'

const pointerCaptureDescriptor = Object.getOwnPropertyDescriptor(
  HTMLElement.prototype,
  'setPointerCapture'
)

function FilterFixture() {
  const table = useReactTable({
    data: [],
    columns: [],
    getCoreRowModel: getCoreRowModel(),
  })
  return (
    <UsageLogsProvider>
      <CommonLogsFilterBar table={table} />
    </UsageLogsProvider>
  )
}

const userLogDay = new Date(2026, 10, 20)
const usernameLog = usageLogSchema.parse({
  id: 1,
  user_id: 16,
  type: 2,
  content: '',
  created_at: userLogDay.getTime() / 1000,
  username: 'login-name',
  display_name: 'Display Name',
  token_name: 'example-token',
  model_name: 'example-model',
  request_id: 'req-XYZ',
  upstream_request_id: 'upstream-ABC',
  group: 'sample-group',
  session_id: 'Case-Sensitive-Id',
})

function UsernameFixture({ mobile }: { mobile: boolean }) {
  const context = useUsageLogsContext()
  const table = useReactTable({
    data: [usernameLog],
    columns: useCommonLogsColumns(true, false),
    getCoreRowModel: getCoreRowModel(),
  })
  const cells = table
    .getRowModel()
    .rows[0].getVisibleCells()
    .filter(({ column }) =>
      ['group', 'user', 'token_name', 'model_name', 'content'].includes(
        column.id
      )
    )
  return (
    <>
      <CommonLogsFilterBar table={table} />
      {mobile ? (
        <UsageLogsMobileList
          table={table}
          logCategory='common'
          isLoading={false}
        />
      ) : (
        cells.map((cell) => (
          <div key={cell.id}>
            {flexRender(cell.column.columnDef.cell, cell.getContext())}
          </div>
        ))
      )}
      {context.userInfoDialogOpen && (
        <output aria-label='Selected user ID'>{context.selectedUserId}</output>
      )}
    </>
  )
}

/** Render a real log toolbar against site-specific group and model fixtures. */
async function renderFilter(
  initialEntry = '/usage-logs/common',
  groups: Record<string, { desc: string; ratio: number }> | null = {
    default: { desc: '', ratio: 1 },
    premium: { desc: '', ratio: 2 },
  },
  models: string[] | null = ['gpt-6.2-astra', 'claude-opus-5-5'],
  userLayout?: 'desktop' | 'mobile',
  retail = false
) {
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url.startsWith('/api/user/search?')) {
      const items = [
        { id: 21, username: 'sso_21', display_name: '小林' },
        { id: 22, username: 'sso_22', display_name: '小林' },
      ]
      return { data: { success: true, data: { items, total: 2 } } }
    }
    if (url === '/api/channel/search') {
      const items = [{ id: 42, name: '华东线路' }]
      return { data: { success: true, data: { items, total: 1 } } }
    }
    if (url.startsWith('/api/token/?')) {
      const items = [{ name: 'personal-key' }]
      return { data: { success: true, data: { items, total: 1 } } }
    }
    if (url === '/api/user/22/tokens') {
      const items = [
        {
          id: 7,
          name: 'editor',
          key: 'masked',
          status: 1,
          hosting_seat_id: '',
          created_time: 1,
          accessed_time: 1,
          expired_time: -1,
        },
      ]
      return { data: { success: true, data: { items, total: 1 } } }
    }
    if (url === '/api/retail/catalog') {
      return {
        data: {
          success: true,
          data: {
            products: [
              {
                id: 'p1',
                name: 'gpt-50x',
                models: [{ id: 'gpt-6.2-astra', sale_factor: '0.282' }],
              },
            ],
          },
        },
      }
    }
    if (url === '/api/user/models') {
      if (models === null) throw new Error('Models unavailable')
      return { data: { success: true, data: models } }
    }
    if (url === '/api/user/self/groups' || url === '/api/group/') {
      if (groups === null) throw new Error('Group loading failed')
      return {
        data: {
          success: true,
          data: url === '/api/group/' ? Object.keys(groups) : groups,
        },
      }
    }
    return { data: { success: true, data: { quota: 0, rpm: 0, tpm: 0 } } }
  })
  const root = createRootRoute()
  const auth = createRoute({ getParentRoute: () => root, id: '_authenticated' })
  const logs = createRoute({
    getParentRoute: () => auth,
    path: '/usage-logs/$section',
    component: userLayout
      ? () => (
          <UsageLogsProvider>
            <UsernameFixture mobile={userLayout === 'mobile'} />
          </UsageLogsProvider>
        )
      : FilterFixture,
    validateSearch: (search: Record<string, unknown>) => search,
  })
  const router = createRouter({
    routeTree: root.addChildren([auth.addChildren([logs])]),
    history: createMemoryHistory({ initialEntries: [initialEntry] }),
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  if (retail) client.setQueryData(['status'], { site_mode: 'retail' })
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  if (window.matchMedia('(max-width: 640px)').matches) {
    await userEvent.click(
      await screen.findByRole('button', { name: /^Filter/ })
    )
  }
  await screen.findByRole('combobox', { name: 'Group' })
  return router
}

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  useAuthStore.getState().auth.setUser(null)
  if (pointerCaptureDescriptor) {
    Object.defineProperty(
      HTMLElement.prototype,
      'setPointerCapture',
      pointerCaptureDescriptor
    )
  } else {
    Reflect.deleteProperty(HTMLElement.prototype, 'setPointerCapture')
  }
})

it('loads personal groups and filters choices without submitting until Search', async () => {
  const router = await renderFilter()
  const input = screen.getByRole('combobox', { name: 'Group' })
  await userEvent.click(input)
  expect(await screen.findByRole('option', { name: 'default' })).toBeVisible()
  await userEvent.type(input, 'prem')
  expect(
    screen.queryByRole('option', { name: 'default' })
  ).not.toBeInTheDocument()
  await userEvent.click(screen.getByRole('option', { name: 'premium' }))
  expect(input).toHaveValue('premium')
  expect(router.state.location.search).not.toHaveProperty('group')
  await userEvent.click(screen.getByRole('button', { name: 'Search' }))
  await waitFor(() =>
    expect(router.state.location.search).toMatchObject({
      group: 'premium',
      page: 1,
    })
  )
  expect(api.get).toHaveBeenCalledWith('/api/user/self/groups')
  expect(api.get).not.toHaveBeenCalledWith('/api/group/')
})

/** 零售站收起高级区时仍要提示已生效的请求条件，并允许直接移除。 */
it('keeps retail request filters visible while advanced fields are collapsed', async () => {
  const router = await renderFilter(
    '/usage-logs/common?requestId=req-XYZ',
    undefined,
    undefined,
    'desktop',
    true
  )
  const requestField = () =>
    screen.queryByRole('combobox', { name: 'Request ID' })
  expect(requestField()).toBeNull()
  await userEvent.click(screen.getByRole('button', { name: /Expand\s*1/ }))
  expect(requestField()).toHaveValue('req-XYZ')
  await userEvent.click(screen.getByRole('button', { name: /Collapse/ }))
  expect(requestField()).toBeNull()
  await userEvent.click(
    screen.getByRole('button', { name: 'Clear: Request ID' })
  )
  await waitFor(() =>
    expect(router.state.location.search).not.toHaveProperty('requestId')
  )
})

it('offers retail product names and submits the selected name', async () => {
  const router = await renderFilter(
    undefined,
    { retail: { desc: '', ratio: 1 } },
    undefined,
    undefined,
    true
  )
  await userEvent.click(screen.getByRole('combobox', { name: 'Group' }))
  const option = await screen.findByRole('option', { name: 'gpt-50x' })
  expect(within(option).getByText('×0.282')).toBeVisible()
  expect(within(option).getByTitle('OpenAI')).toBeInTheDocument()
  await userEvent.click(option)
  await userEvent.click(screen.getByRole('button', { name: 'Search' }))
  await waitFor(() =>
    expect(router.state.location.search.group).toBe('gpt-50x')
  )
  expect(api.get).not.toHaveBeenCalledWith('/api/user/self/groups')
})

it('loads all groups in the administrator view', async () => {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'admin', role: 10 })
  await renderFilter()
  await userEvent.click(screen.getByRole('combobox', { name: 'Group' }))
  expect(await screen.findByRole('option', { name: 'premium' })).toBeVisible()
  expect(api.get).toHaveBeenCalledWith('/api/group/')
  expect(api.get).not.toHaveBeenCalledWith('/api/user/self/groups')
})

it('confirms a keyboard choice before Enter submits the selected group', async () => {
  const router = await renderFilter()
  const input = screen.getByRole('combobox', { name: 'Group' })
  await userEvent.click(input)
  await screen.findByRole('option', { name: 'default' })
  await userEvent.keyboard('{ArrowDown}{Enter}')
  expect(input).toHaveValue('default')
  expect(input).toHaveAttribute('aria-expanded', 'false')
  expect(router.state.location.search).not.toHaveProperty('group')
  await userEvent.keyboard('{Enter}')
  await waitFor(() =>
    expect(router.state.location.search).toMatchObject({ group: 'default' })
  )
})

it.each([{}, null])(
  'preserves historical input and supports clearing when groups are unavailable (%s)',
  async (groups) => {
    const router = await renderFilter(
      '/usage-logs/common?group=retired',
      groups
    )
    const input = screen.getByRole('combobox', { name: 'Group' })
    expect(input).toHaveValue('retired')
    await userEvent.clear(input)
    await userEvent.type(input, 'historical')
    await userEvent.click(screen.getByRole('button', { name: 'Search' }))
    await waitFor(() =>
      expect(router.state.location.search).toMatchObject({
        group: 'historical',
      })
    )
    await userEvent.clear(input)
    await userEvent.click(screen.getByRole('button', { name: 'Search' }))
    await waitFor(() =>
      expect(router.state.location.search).not.toHaveProperty('group')
    )
  }
)

it('resets the selected group and restores a group from URL navigation', async () => {
  const router = await renderFilter('/usage-logs/common?group=premium')
  const input = screen.getByRole('combobox', { name: 'Group' })
  expect(input).toHaveValue('premium')
  await userEvent.click(screen.getByRole('button', { name: 'Reset' }))
  await waitFor(() => expect(input).toHaveValue(''))
  expect(router.state.location.search).not.toHaveProperty('group')
  await router.history.push('/usage-logs/common?group=retired')
  await waitFor(() => expect(input).toHaveValue('retired'))
})

it('keeps a selected group visible on focus and can clear it without choosing another option', async () => {
  const router = await renderFilter('/usage-logs/common?group=premium')
  const input = screen.getByRole('combobox', { name: 'Group' })
  await userEvent.click(input)
  expect(input).toHaveValue('premium')
  expect(await screen.findByRole('option', { name: 'default' })).toBeVisible()
  await userEvent.clear(input)
  await userEvent.keyboard('{Enter}')
  await waitFor(() =>
    expect(router.state.location.search).not.toHaveProperty('group')
  )
})

it('keeps the compact input and masks the dropdown together with other sensitive filters', async () => {
  await renderFilter()
  const input = screen.getByRole('combobox', { name: 'Group' })
  expect(input.closest('[data-slot="input-group"]')).toHaveClass(
    'h-8',
    'max-sm:h-10'
  )
  await userEvent.click(screen.getByRole('button', { name: /^Hide$/ }))
  await userEvent.click(input)
  const option = await screen.findByRole('option', { name: 'premium' })
  const maskedField = input.closest('.\\[-webkit-text-security\\:disc\\]')
  expect(maskedField).not.toBeNull()
  expect(option.closest('.\\[-webkit-text-security\\:disc\\]')).not.toBeNull()
  await userEvent.keyboard('{Escape}')
  expect(input).toHaveAttribute('aria-expanded', 'false')
  await userEvent.tab()
  expect(screen.queryByRole('listbox')).not.toBeInTheDocument()
})

it('lets mobile users select a long group name inside the filter drawer and submit it', async () => {
  Object.defineProperty(HTMLElement.prototype, 'setPointerCapture', {
    configurable: true,
    value: vi.fn(),
  })
  const originalMatchMedia = window.matchMedia
  vi.spyOn(window, 'matchMedia').mockImplementation((query) => ({
    ...originalMatchMedia(query),
    matches: query === '(max-width: 640px)',
  }))
  const longGroup = 'enterprise-team-with-a-long-group-name'
  const router = await renderFilter('/usage-logs/common', {
    [longGroup]: { desc: '', ratio: 1 },
  })
  const dialog = screen.getByRole('dialog')
  const input = within(dialog).getByRole('combobox', { name: 'Group' })
  await userEvent.click(input)
  const option = await within(dialog).findByRole('option', { name: longGroup })
  expect(option).toBeVisible()
  await userEvent.click(option)
  expect(input).toHaveValue(longGroup)
  expect(dialog).toBeVisible()
  await userEvent.click(within(dialog).getByRole('button', { name: 'Search' }))
  await waitFor(() =>
    expect(router.state.location.search).toMatchObject({ group: longGroup })
  )
  await waitFor(() =>
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  )
})

it.each([1, 10])(
  'excludes only auto from group choices for role %s',
  async (role) => {
    useAuthStore.getState().auth.setUser({ id: 1, username: 'viewer', role })
    const router = await renderFilter('/usage-logs/common', {
      auto: { desc: '', ratio: 1 },
      'auto-team': { desc: '', ratio: 1 },
    })
    const input = screen.getByRole('combobox', { name: 'Group' })
    await userEvent.click(input)
    const option = await screen.findByRole('option', { name: 'auto-team' })
    expect(
      screen.queryByRole('option', { name: 'auto' })
    ).not.toBeInTheDocument()
    await userEvent.click(option)
    await userEvent.click(screen.getByRole('button', { name: 'Search' }))
    await waitFor(() =>
      expect(router.state.location.search).toMatchObject({ group: 'auto-team' })
    )
  }
)

it('keeps historical auto values editable when auto is the only available group', async () => {
  const router = await renderFilter('/usage-logs/common?group=auto', {
    auto: { desc: '', ratio: 1 },
  })
  const input = screen.getByRole('combobox', { name: 'Group' })
  expect(input).toHaveValue('auto')
  await userEvent.click(input)
  expect(screen.queryByRole('option', { name: 'auto' })).not.toBeInTheDocument()
  await userEvent.clear(input)
  await userEvent.type(input, 'retired')
  await userEvent.click(screen.getByRole('button', { name: 'Search' }))
  await waitFor(() =>
    expect(router.state.location.search).toMatchObject({ group: 'retired' })
  )
})

it('searches and chooses a model from the dropdown before applying the filter', async () => {
  const router = await renderFilter()
  const input = screen.getByRole('combobox', { name: 'Model Name' })
  await userEvent.click(input)
  await userEvent.type(input, 'gpt astra')
  await userEvent.click(
    await screen.findByRole('option', { name: 'gpt-6.2-astra' })
  )
  expect(input).toHaveValue('gpt-6.2-astra')
  expect(router.state.location.search).not.toHaveProperty('model')
  await userEvent.click(screen.getByRole('button', { name: 'Search' }))
  await waitFor(() =>
    expect(router.state.location.search).toMatchObject({
      model: 'gpt-6.2-astra',
    })
  )
})

it('preserves historical model input and clears it on reset', async () => {
  const router = await renderFilter('/usage-logs/common?model=retired-model')
  const input = screen.getByRole('combobox', { name: 'Model Name' })
  expect(input).toHaveValue('retired-model')
  await userEvent.clear(input)
  await userEvent.type(input, 'custom-model')
  await userEvent.click(screen.getByRole('button', { name: 'Search' }))
  await waitFor(() =>
    expect(router.state.location.search).toMatchObject({
      model: 'custom-model',
    })
  )
  await userEvent.click(screen.getByRole('button', { name: 'Reset' }))
  await waitFor(() => expect(input).toHaveValue(''))
})

it('selects a model with the keyboard and applies it only after Search', async () => {
  const router = await renderFilter()
  const input = screen.getByRole('combobox', { name: 'Model Name' })
  await userEvent.click(input)
  await userEvent.type(input, 'astra')
  await screen.findByRole('option', { name: 'gpt-6.2-astra' })
  await userEvent.keyboard('{ArrowDown}{Enter}')
  expect(input).toHaveValue('gpt-6.2-astra')
  expect(input).toHaveAttribute('aria-expanded', 'false')
  expect(router.state.location.search).not.toHaveProperty('model')
  await userEvent.click(screen.getByRole('button', { name: 'Search' }))
  await waitFor(() =>
    expect(router.state.location.search).toMatchObject({
      model: 'gpt-6.2-astra',
    })
  )
})

it('keeps custom model searches usable when model choices fail to load', async () => {
  const router = await renderFilter('/usage-logs/common', {}, null)
  const input = screen.getByRole('combobox', { name: 'Model Name' })
  await userEvent.type(input, 'retired-model{Enter}')
  await waitFor(() =>
    expect(router.state.location.search).toMatchObject({
      model: 'retired-model',
    })
  )
})

/** 装饰性品牌图标不应改变候选的读屏名称和排序。 */
it('ranks model name prefixes and clears the input without resetting other filters', async () => {
  const router = await renderFilter(
    '/usage-logs/common?group=premium',
    undefined,
    ['a-gpt', 'gpt-6', 'gpt']
  )
  const input = screen.getByRole('combobox', { name: 'Model Name' })
  await userEvent.type(input, 'gpt')
  const options = screen.getAllByRole('option')
  expect(options).toHaveLength(3)
  expect(options[0]).toHaveAccessibleName('gpt')
  expect(options[1]).toHaveAccessibleName('gpt-6')
  expect(within(options[1]).getAllByTitle('OpenAI').length).toBeGreaterThan(0)
  expect(options[2]).toHaveAccessibleName('a-gpt')
  await userEvent.click(
    screen.getByRole('button', { name: 'Clear search: Model Name' })
  )
  expect(input).toHaveFocus()
  expect(input).toHaveValue('')
  expect(router.state.location.search).toEqual({ group: 'premium' })
})

it('selects and applies a model inside the mobile filter drawer', async () => {
  Object.defineProperty(HTMLElement.prototype, 'setPointerCapture', {
    configurable: true,
    value: vi.fn(),
  })
  const originalMatchMedia = window.matchMedia
  vi.spyOn(window, 'matchMedia').mockImplementation((query) => ({
    ...originalMatchMedia(query),
    matches: query === '(max-width: 640px)',
  }))
  const router = await renderFilter()
  const dialog = screen.getByRole('dialog')
  await userEvent.click(
    within(dialog).getByRole('combobox', { name: 'Model Name' })
  )
  await userEvent.click(
    await within(dialog).findByRole('option', { name: 'gpt-6.2-astra' })
  )
  await userEvent.click(within(dialog).getByRole('button', { name: 'Search' }))
  await waitFor(() =>
    expect(router.state.location.search).toMatchObject({
      model: 'gpt-6.2-astra',
    })
  )
})

/** 手填历史会话不要求当前页有候选，重置后清空草稿。 */
it('shows the session ID filter and applies and resets it', async () => {
  const router = await renderFilter()
  const input = screen.getByRole('combobox', { name: 'Session ID' })
  await userEvent.type(input, 'session-example')
  await userEvent.click(screen.getByRole('button', { name: 'Search' }))
  await waitFor(() =>
    expect(router.state.location.search).toHaveProperty(
      'sessionId',
      'session-example'
    )
  )
  await userEvent.click(screen.getByRole('button', { name: 'Reset' }))
  await waitFor(() => expect(input).toHaveValue(''))
  expect(router.state.location.search).not.toHaveProperty('sessionId')
})

/** 同名用户靠编号区分，提交时仍用日志登录名和渠道数字编号。 */
it('selects a nickname and channel name without submitting labels to logs', async () => {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'admin', role: 10 })
  const router = await renderFilter()
  const user = screen.getByRole('combobox', { name: 'Nickname or username' })
  expect(
    vi.mocked(api.get).mock.calls.some(([url]) => url.includes('/search'))
  ).toBe(false)
  await userEvent.type(user, '小林')
  await userEvent.click(await screen.findByRole('option', { name: /小林 #22/ }))
  expect(user).toHaveValue('小林 #22')
  await userEvent.click(screen.getByRole('button', { name: /^Collapse/ }))
  await userEvent.click(screen.getByRole('button', { name: /^Expand/ }))
  expect(
    screen.getByRole('combobox', { name: 'Nickname or username' })
  ).toHaveValue('小林 #22')
  await userEvent.type(
    screen.getByRole('combobox', { name: 'Channel name or ID' }),
    '华东'
  )
  await userEvent.click(await screen.findByRole('option', { name: /华东线路/ }))
  expect(router.state.location.search).not.toHaveProperty('channel')
  await userEvent.click(screen.getByRole('button', { name: 'Search' }))
  await waitFor(() =>
    expect(router.state.location.search).toMatchObject({
      username: 'sso_22',
      channel: '42',
      page: 1,
    })
  )
  expect(
    screen.getByRole('button', { name: 'Clear: Username' })
  ).toHaveTextContent('小林 #22')
  expect(
    screen.getByRole('button', { name: 'Clear: Channel ID' })
  ).toHaveTextContent('华东线路')
})

/** 选择账号后只提供该账号的令牌名，不将掩码或其他用户的令牌放入候选。 */
it('limits token choices to the selected account even before applying the user filter', async () => {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'admin', role: 10 })
  await renderFilter(undefined, undefined, undefined, 'desktop')
  await userEvent.click(
    screen.getByRole('combobox', { name: 'Nickname or username' })
  )
  await userEvent.click(await screen.findByRole('option', { name: /小林 #22/ }))
  await userEvent.click(screen.getByRole('combobox', { name: 'Token Name' }))
  expect(await screen.findByRole('option', { name: 'editor' })).toBeVisible()
  expect(screen.queryByRole('option', { name: 'example-token' })).toBeNull()
  expect(screen.queryByText('masked')).toBeNull()
})

/** 不把未选中的渠道文本转成 0，避免意外查询全部渠道。 */
it('blocks unresolved channel text but accepts a historical numeric ID', async () => {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'admin', role: 10 })
  const router = await renderFilter()
  const channel = screen.getByRole('combobox', { name: 'Channel name or ID' })
  await userEvent.type(channel, 'unknown{Enter}')
  expect(router.state.location.search).toEqual({})
  await userEvent.clear(channel)
  await userEvent.type(channel, '789{Enter}')
  await waitFor(() => expect(router.state.location.search.channel).toBe('789'))
})

/** 个人视图只取本人令牌名称，不能查询后台用户或渠道。 */
it('offers personal token names without accessing admin directories', async () => {
  useAuthStore.getState().auth.setUser({ id: 8, username: 'client', role: 1 })
  const router = await renderFilter()
  expect(
    screen.queryByRole('combobox', { name: 'Nickname or username' })
  ).toBeNull()
  expect(
    screen.queryByRole('combobox', { name: 'Channel name or ID' })
  ).toBeNull()
  await userEvent.click(screen.getByRole('combobox', { name: 'Token Name' }))
  await userEvent.click(
    await screen.findByRole('option', { name: 'personal-key' })
  )
  await userEvent.click(screen.getByRole('button', { name: 'Search' }))
  await waitFor(() =>
    expect(router.state.location.search.token).toBe('personal-key')
  )
  expect(
    vi
      .mocked(api.get)
      .mock.calls.some(([url]) =>
        /^\/api\/(user\/search|channel|user\/\d+\/tokens)/.test(url)
      )
  ).toBe(false)
})

/** 当前页中的历史值可直接选用，删除单个条件不清空其他筛选。 */
it.each([
  ['Session ID', 'sessionId', 'Case-Sensitive-Id'],
  ['Request ID', 'requestId', 'req-XYZ'],
  ['Upstream Request ID', 'upstreamRequestId', 'upstream-ABC'],
  ['Token Name', 'token', 'example-token'],
])(
  'selects and removes a page suggestion for %s',
  async (label, field, value) => {
    const router = await renderFilter(
      '/usage-logs/common?group=sample-group',
      undefined,
      undefined,
      'desktop'
    )
    await userEvent.click(screen.getByRole('combobox', { name: label }))
    await userEvent.click(await screen.findByRole('option', { name: value }))
    await userEvent.click(screen.getByRole('button', { name: 'Search' }))
    await waitFor(() =>
      expect(router.state.location.search).toHaveProperty(field, value)
    )
    await userEvent.click(
      screen.getByRole('button', { name: `Clear: ${label}` })
    )
    await waitFor(() =>
      expect(router.state.location.search).not.toHaveProperty(field)
    )
    expect(router.state.location.search.group).toBe('sample-group')
  }
)

/** 跨日补结算仍按完整请求 ID 定位；再次点击搜索不能悄悄恢复今天的日期。 */
it('keeps wallet request links date-free unless an explicit bound was selected', async () => {
  const router = await renderFilter('/usage-logs/common?requestId=old-request')
  await userEvent.click(screen.getByRole('button', { name: 'Search' }))
  await waitFor(() =>
    expect(router.state.location.search).toHaveProperty('page', 1)
  )
  const config = { isAdmin: true, page: 1, pageSize: 20 }
  const search = router.state.location.search
  const params = buildApiParams({ ...config, searchParams: search })
  expect(params.request_id).toBe('old-request')
  expect(params.start_timestamp).toBeUndefined()
  expect(params.end_timestamp).toBeUndefined()
  expect(
    vi.mocked(api.get).mock.calls.some(([url]) => url.includes('/stat?'))
  ).toBe(false)
  const bounded = buildApiParams({
    ...config,
    searchParams: { ...search, endTime: 1733300000000 },
  })
  expect(bounded.end_timestamp).toBe(1733300000)
  expect(bounded.start_timestamp).toBeUndefined()
  expect(
    buildApiParams({ ...config, searchParams: {} }).start_timestamp
  ).toBeGreaterThan(0)
})

// The label is a nickname; the request must use the account's recorded login name.
it('opens user details from the avatar and lets the name apply and clear the account filter', async () => {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'admin', role: 10 })
  const router = await renderFilter(
    '/usage-logs/common?page=4&group=retired&startTime=123000&endTime=456000',
    undefined,
    undefined,
    'desktop'
  )
  await userEvent.click(
    screen.getByRole('button', { name: 'User Information: Display Name' })
  )
  expect(screen.getByLabelText('Selected user ID')).toHaveTextContent('16')
  expect(router.state.location.search).not.toHaveProperty('username')

  await userEvent.click(
    screen.getByRole('button', { name: 'View usage logs: Display Name' })
  )
  expect(router.state.location.search).toMatchObject({
    username: 'login-name',
    page: 1,
    group: 'retired',
    startTime: 123000,
    endTime: 456000,
  })
  const clear = await screen.findByRole('button', { name: 'Clear: Username' })
  expect(clear).toHaveTextContent('login-name')
  await userEvent.click(screen.getByRole('button', { name: 'Hide' }))
  expect(clear).not.toHaveTextContent('login-name')
  expect(
    screen.queryByRole('button', { name: /Display Name/ })
  ).not.toBeInTheDocument()
  await userEvent.click(clear)
  expect(router.state.location.search).not.toHaveProperty('username')
  expect(router.state.location.search).toHaveProperty('group', 'retired')
})

it('switches from a historical request to its account logs by tapping the mobile name', async () => {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'admin', role: 10 })
  const router = await renderFilter(
    '/usage-logs/common?requestId=old-request&upstreamRequestId=old-upstream',
    undefined,
    undefined,
    'mobile'
  )
  await userEvent.click(
    screen.getByRole('button', { name: 'View usage logs: Display Name' })
  )
  expect(router.state.location.search).toMatchObject({
    username: 'login-name',
    startTime: userLogDay.getTime(),
    endTime: new Date(2026, 10, 20, 23, 59, 59, 999).getTime(),
  })
  expect(router.state.location.search).not.toHaveProperty('requestId')
  expect(router.state.location.search).not.toHaveProperty('upstreamRequestId')
})

/** 点击名称直接提交原值，清除单项不影响同一批日志的其他条件。 */
it.each(['desktop', 'mobile'] as const)(
  'stacks token and model filters on the current group and date range (%s)',
  async (layout) => {
    const router = await renderFilter(
      '/usage-logs/common?page=4&group=sample-group&startTime=123000&endTime=456000',
      undefined,
      undefined,
      layout
    )
    await userEvent.click(screen.getByText('example-token'))
    expect(router.state.location.search).toMatchObject({
      token: 'example-token',
      page: 1,
    })
    await userEvent.click(screen.getByText('example-model'))
    expect(router.state.location.search).toMatchObject({
      token: 'example-token',
      model: 'example-model',
      group: 'sample-group',
      startTime: 123000,
      endTime: 456000,
    })
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    await userEvent.click(
      screen.getByRole('button', { name: 'Clear: Model Name' })
    )
    expect(router.state.location.search).not.toHaveProperty('model')
    expect(router.state.location.search.token).toBe('example-token')
    await userEvent.click(
      screen.getByRole('button', { name: 'Clear: Token Name' })
    )
    expect(router.state.location.search).not.toHaveProperty('token')
    expect(router.state.location.search.group).toBe('sample-group')
    await userEvent.click(screen.getByRole('button', { name: 'Hide' }))
    expect(screen.queryByRole('button', { name: /example-token/ })).toBeNull()
  }
)

it.each(['desktop', 'mobile'] as const)(
  'keeps session IDs in details and stacks their filter with the group filter (%s)',
  async (layout) => {
    useAuthStore.getState().auth.setUser({ id: 1, username: 'admin', role: 10 })
    const router = await renderFilter(
      '/usage-logs/common?username=login-name&page=4&startTime=123000&endTime=456000',
      undefined,
      undefined,
      layout
    )
    await userEvent.click(
      screen.getByRole('button', { name: 'Filter: Group: sample-group' })
    )
    expect(screen.queryByText('Case-Sensitive-Id')).not.toBeInTheDocument()
    await userEvent.click(screen.getByTitle('Click to view full details'))
    const dialog = await screen.findByRole('dialog')
    await userEvent.click(
      within(dialog).getByRole('button', {
        name: 'Filter: Session ID: Case-Sensitive-Id',
      })
    )
    expect(router.state.location.search).toMatchObject({
      username: 'login-name',
      group: 'sample-group',
      sessionId: 'Case-Sensitive-Id',
      page: 1,
      startTime: 123000,
      endTime: 456000,
    })
    expect(screen.getByRole('combobox', { name: 'Group' })).toHaveValue(
      'sample-group'
    )
    expect(screen.getByRole('combobox', { name: 'Session ID' })).toHaveValue(
      'Case-Sensitive-Id'
    )
    await userEvent.click(screen.getByRole('button', { name: 'Clear: Group' }))
    expect(router.state.location.search).not.toHaveProperty('group')
    expect(router.state.location.search).toMatchObject({
      username: 'login-name',
      sessionId: 'Case-Sensitive-Id',
    })
    await userEvent.click(screen.getByRole('button', { name: 'Hide' }))
    expect(
      screen.queryByRole('button', { name: /Filter: (Group|Session ID)/ })
    ).not.toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: 'Clear: Session ID' })
    ).not.toHaveTextContent('Case-Sensitive-Id')
    expect(
      screen
        .getByRole('combobox', { name: 'Session ID' })
        .closest('[data-slot="input-group"]')
    ).toHaveClass('[-webkit-text-security:disc]')
  }
)

it('closes the details drawer when filtering by session and keeps the group', async () => {
  const router = await renderFilter(
    '/usage-logs/common?group=sample-group',
    undefined,
    undefined,
    'desktop'
  )
  await userEvent.click(screen.getByTitle('Click to view full details'))
  const dialog = await screen.findByRole('dialog')
  await userEvent.click(
    within(dialog).getByRole('button', {
      name: 'Filter: Session ID: Case-Sensitive-Id',
    })
  )
  await waitFor(() =>
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  )
  expect(router.state.location.search).toMatchObject({
    group: 'sample-group',
    sessionId: 'Case-Sensitive-Id',
  })
})
