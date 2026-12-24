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
  act,
  fireEvent,
  cleanup,
  render,
  screen,
  within,
  waitFor,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { Toaster, toast } from 'sonner'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { getRetailCatalog } from '@/features/channels/retail-pricing-api'
import zh from '@/i18n/locales/zh.json'
import { api } from '@/lib/api'
import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import { apiKeySchema, type ApiKey } from '../../types'
import { ApiKeyQuotaCell } from '../api-key-quota-cell'
import { ApiKeysProvider, useApiKeys } from '../api-keys-provider'
import { ApiKeysTable } from '../api-keys-table'
import { RetailKeyGroupCell } from '../retail-key-group-cell'

const now = 1_700_000_000_000
const key = apiKeySchema.parse({
  id: 7,
  name: 'production',
  key: 'demo********1234',
  status: 1,
  remain_quota: 40_000_000,
  used_quota: 60_000_000,
  unlimited_quota: false,
  expired_time: -1,
  created_time: 0,
  accessed_time: 0,
  group: 'default',
  model_limits_enabled: false,
})
const i18n = createInstance()
await i18n.init({
  lng: 'en',
  resources: { en: { translation: {} } },
  initAsync: false,
})
const clients: QueryClient[] = []

function renderQuota(apiKey: ApiKey = key) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, enabled: false } },
  })
  clients.push(client)
  return render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <ApiKeyQuotaCell apiKey={apiKey} now={now} />
      </QueryClientProvider>
    </I18nextProvider>
  )
}

beforeEach(() => {
  vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
  localStorage.clear()
  useSystemConfigStore
    .getState()
    .setConfig({ currency: { ...DEFAULT_CURRENCY_CONFIG } })
  vi.spyOn(api, 'get').mockResolvedValue({ data: { success: true, data: {} } })
})
afterEach(() => {
  cleanup()
  toast.dismiss()
  localStorage.clear()
  clients.splice(0).forEach((client) => client.clear())
  useSystemConfigStore
    .getState()
    .setConfig({ currency: { ...DEFAULT_CURRENCY_CONFIG } })
})

it('renders standalone remaining and used amounts without repeating currency', () => {
  renderQuota()
  const trigger = screen.getByRole('button', {
    name: /Remaining 80; Remaining percentage 40%; Used amount 120/,
  })
  expect(trigger).toHaveTextContent('80120')
  expect(trigger).not.toHaveTextContent(/Remaining|Used amount/)
  expect(
    trigger.querySelector('[data-slot="api-key-quota-values"]')
  ).toHaveClass('grid-cols-2')
  expect(within(trigger).getByText('80')).toHaveClass('text-left')
  expect(within(trigger).getByText('120')).toHaveClass('text-right')
  expect(trigger.parentElement).toHaveClass('max-w-45')
  expect(trigger).not.toHaveTextContent('$')
  expect(trigger.querySelector('svg')).toBeNull()
  expect(screen.getByRole('progressbar')).toHaveAttribute('aria-valuenow', '40')
})

it.each([
  ['unused', 500000, 0, 100, 'text-emerald-500'],
  ['low remaining', 150000, 350000, 30, 'text-amber-500'],
  ['critical remaining', 50000, 450000, 10, 'text-rose-500'],
  ['exhausted', 0, 500000, 0, null],
  ['overdrawn', -50000, 500000, 0, null],
  ['zero total', 0, 0, 0, null],
  ['negative total', -500000, 100000, 0, null],
])(
  'renders the %s progress without invalid values or hiding negative balances',
  (_label, remaining, used, percentage, color) => {
    renderQuota({ ...key, remain_quota: remaining, used_quota: used })
    const button = screen.getByRole('button')
    const progress = screen.getByRole('progressbar')
    expect(progress).toHaveAttribute('aria-valuenow', String(percentage))
    if (color) expect(progress).toHaveClass(color)
    if (remaining < 0) {
      expect(
        within(button).getByText(remaining === -500000 ? '-1' : '-0.1')
      ).toHaveClass('text-destructive')
    }
  }
)

it('shows unlimited with cumulative usage and explains it on demand', async () => {
  renderQuota({ ...key, unlimited_quota: true })
  const button = screen.getByRole('button', { name: /Unlimited/ })
  expect(button).toHaveTextContent('Unlimited')
  expect(button).toHaveTextContent('Unlimited120')
  expect(button).not.toHaveTextContent(/Remaining|Used amount/)
  expect(within(button).getByText('Unlimited')).toHaveClass('text-left')
  expect(screen.queryByRole('progressbar')).not.toBeInTheDocument()
  await userEvent.click(button)
  const detail = await screen.findByRole('dialog')
  expect(within(detail).getByText('120')).toBeInTheDocument()
  expect(detail).toHaveTextContent(
    'This API key has no quota limit. Requests still require available wallet or subscription quota.'
  )
})

it('keeps small custom-currency amounts exact and shows full values in the detail', async () => {
  useSystemConfigStore.getState().setConfig({
    currency: {
      ...DEFAULT_CURRENCY_CONFIG,
      quotaDisplayType: 'CUSTOM',
      customCurrencySymbol: '🐱',
    },
  })
  renderQuota({ ...key, remain_quota: 1900, used_quota: 1100 })
  const button = screen.getByRole('button')
  expect(button).toHaveTextContent('0.0038')
  expect(button).not.toHaveTextContent('🐱')
  await userEvent.click(button)
  const detail = await screen.findByRole('dialog')
  expect(within(detail).getByText('0.0022')).toBeInTheDocument()
  expect(within(detail).getByText('0.006')).toBeInTheDocument()
})

it.each([
  ['disabled', { status: 2 }],
  ['expired status', { status: 3 }],
  ['exhausted status', { status: 4 }],
  ['expired timestamp', { expired_time: now / 1000 - 1 }],
])('renders the %s progress bar in a neutral color', (_label, overrides) => {
  renderQuota({ ...key, ...overrides })
  expect(screen.getByRole('progressbar')).toHaveClass(
    'text-muted-foreground/60'
  )
})

it('recalculates the progress when remaining quota is edited', () => {
  const { rerender } = render(
    <I18nextProvider i18n={i18n}>
      <ApiKeyQuotaCell apiKey={key} now={now} />
    </I18nextProvider>
  )
  expect(screen.getByRole('progressbar')).toHaveAttribute('aria-valuenow', '40')
  rerender(
    <I18nextProvider i18n={i18n}>
      <ApiKeyQuotaCell
        apiKey={{ ...key, remain_quota: 90_000_000 }}
        now={now}
      />
    </I18nextProvider>
  )
  expect(screen.getByRole('progressbar')).toHaveAttribute('aria-valuenow', '60')
  expect(screen.getByText('180')).toBeInTheDocument()
})

it('opens details with the keyboard and restores focus when Escape closes them', async () => {
  renderQuota()
  const user = userEvent.setup()
  const button = screen.getByRole('button')
  act(() => button.focus())
  await user.keyboard('{Enter}')
  const detail = await screen.findByRole('dialog')
  expect(within(detail).getByText('80')).toBeInTheDocument()
  expect(within(detail).getByText('120')).toBeInTheDocument()
  expect(within(detail).getByText('200')).toBeInTheDocument()
  expect(within(detail).getByText('Remaining percentage')).toBeInTheDocument()
  expect(within(detail).getByText('40%')).toBeInTheDocument()
  await user.keyboard('{Escape}')
  await waitFor(() =>
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  )
  expect(button).toHaveFocus()
})

it('keeps a long amount within its column while showing the full amount in details', async () => {
  renderQuota({ ...key, remain_quota: 123456789000000, used_quota: 0 })
  const button = screen.getByRole('button')
  expect(button).toHaveClass('w-full', 'min-w-0')
  expect(within(button).getByText('246,913,578')).toHaveClass('truncate')
  await userEvent.click(button)
  expect(
    within(await screen.findByRole('dialog')).getAllByText('246,913,578')
  ).toHaveLength(2)
})

function KeysPage() {
  return (
    <ApiKeysProvider>
      <ApiKeysTable />
      <Toaster />
    </ApiKeysProvider>
  )
}

async function renderKeysPage(
  status = 1,
  overrides: Partial<ApiKey> = {},
  systemStatus: Record<string, unknown> = {}
) {
  let currentKey = { ...key, status, ...overrides }
  vi.mocked(api.get).mockImplementation(async (url) => {
    if (url === '/api/retail/catalog') {
      return { data: { success: true, data: { products: [] } } }
    }
    if (url === `/api/retail/keys/${currentKey.id}/pricing`) {
      return { data: { success: true, data: { revision: 0, policy: {} } } }
    }
    if (url.startsWith('/api/token/')) {
      return {
        data: { success: true, data: { items: [currentKey], total: 1 } },
      }
    }
    return { data: { success: true, data: { default: { ratio: 1 } } } }
  })
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: { success: true, data: { key: 'fake-key-for-test-only' } },
  })
  const put = vi.spyOn(api, 'put').mockImplementation(async (_url, data) => {
    const update = data as { id: number; status: number }
    currentKey = { ...currentKey, status: update.status }
    return { data: { success: true, data: currentKey } }
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  client.setQueryData(['status'], systemStatus)
  clients.push(client)
  const root = createRootRoute()
  const auth = createRoute({ getParentRoute: () => root, id: '_authenticated' })
  const keysRoute = createRoute({
    getParentRoute: () => auth,
    path: 'keys/',
    component: KeysPage,
  })
  const router = createRouter({
    routeTree: root.addChildren([auth.addChildren([keysRoute])]),
    history: createMemoryHistory({ initialEntries: ['/keys/'] }),
  })
  await router.load()
  render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </I18nextProvider>
  )
  await screen.findByText(currentKey.name)
  return { post, put }
}

it('keeps identity, route and spending first; details do not fetch a secret', async () => {
  const { post } = await renderKeysPage()
  const headers = screen
    .getAllByRole('columnheader')
    .map((cell) => cell.textContent?.trim())
  expect(headers.slice(1)).toEqual([
    'Name',
    'API Key',
    'Group / Multiplier',
    'Total usage',
    'Status',
    'Last Used',
    'Created',
    'Actions',
  ])
  const trigger = screen.getByRole('button', { name: 'Details' })
  trigger.focus()
  await userEvent.keyboard('{Enter}')
  const details = await screen.findByRole('dialog')
  for (const label of ['Created', 'Expires', 'Models', 'IP Restriction']) {
    expect(within(details).getByText(label)).toBeVisible()
  }
  await userEvent.keyboard('{Escape}')
  await waitFor(() => expect(trigger).toHaveFocus())
  expect(post).not.toHaveBeenCalled()
})

/** 第二个接口分页里放入两笔不足一分钱的用量，首屏应按原始金额排序。 */
it('sorts the complete masked list before pagination and restores default order', async () => {
  await renderKeysPage()
  const rows = Array.from({ length: 102 }, (_, i) => ({
    ...key,
    id: 500 + i,
    name: `Key ${i + 1}`,
    used_quota: Math.max(0, i - 99),
    accessed_time: i === 100 ? now : 0,
    created_time: i ? now + i : 0,
  }))
  const read = vi.mocked(api.get).mockImplementation(async (url) => {
    if (!url.startsWith('/api/token/')) {
      return { data: { success: true, data: {} } }
    }
    const params = new URL(url, 'https://example.org').searchParams
    const size = Number(params.get('size')),
      offset = (Number(params.get('p')) - 1) * size
    return {
      data: {
        success: true,
        data: { items: rows.slice(offset, offset + size), total: rows.length },
      },
    }
  })
  const header = (name: string) => screen.getByRole('columnheader', { name })
  const clickHeader = (name: string) =>
    fireEvent.click(within(header(name)).getByRole('button'))
  const first = () => screen.getAllByRole('row')[1]
  clickHeader('Total usage')
  await waitFor(() =>
    expect(within(first()).getByText('Key 102')).toBeVisible()
  )
  expect(header('Total usage')).toHaveAttribute('aria-sort', 'descending')
  expect(read.mock.calls.some(([url]) => url.includes('p=2&size=100'))).toBe(
    true
  )
  clickHeader('Last Used')
  expect(within(first()).getByText('Key 101')).toBeVisible()
  clickHeader('Created')
  expect(within(first()).getByText('Key 102')).toBeVisible()
  expect(
    within(first()).getByText(/\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}/)
  ).toHaveAttribute('datetime', new Date((now + 101) * 1000).toISOString())
  clickHeader('Created')
  expect(within(first()).getByText('Key 2')).toBeVisible()
  clickHeader('Name')
  expect(within(first()).getByText('Key 1')).toBeVisible()
  clickHeader('Name')
  expect(within(first()).getByText('Key 102')).toBeVisible()
  clickHeader('Name')
  expect(header('Name')).not.toHaveAttribute('aria-sort')
})

it.each([
  [true, 125, '<¥0.01', '¥0.00025'],
  [false, 0, '¥0.00', '¥0.00'],
  [true, 4999, '<¥0.01', '¥0.009998'],
  [true, 5000, '¥0.01', '¥0.01'],
  [true, 617283, '¥1.23', '¥1.234566'],
] as const)(
  'shows lifetime retail spending for unlimited=%s',
  async (unlimited, used, amount, exactAmount) => {
    await renderKeysPage(1, {
      service_mode: 'retail',
      used_quota: used,
      unlimited_quota: unlimited,
    })
    expect(
      screen.getByRole('columnheader', { name: 'Total usage' })
    ).toBeVisible()
    expect(
      screen.getByTitle('Includes pending reservations')
    ).toHaveTextContent(amount)
    await userEvent.click(screen.getByRole('button', { name: 'Details' }))
    const details = await screen.findByRole('dialog')
    expect(
      within(details).getByText(exactAmount, { exact: true })
    ).toBeVisible()
  }
)

it('keeps last use and details accessible with legacy hidden date preferences', async () => {
  localStorage.setItem(
    'api-keys:column-visibility',
    JSON.stringify({
      created_time: false,
      accessed_time: false,
      expired_time: false,
      group: false,
    })
  )
  await renderKeysPage()
  expect(screen.getByRole('columnheader', { name: 'Last Used' })).toBeVisible()
  expect(screen.getByRole('columnheader', { name: 'Created' })).toBeVisible()
  expect(
    screen.queryByRole('columnheader', { name: 'Group / Multiplier' })
  ).not.toBeInTheDocument()
  expect(screen.getByRole('button', { name: 'Details' })).toBeVisible()
})

it.each([
  [1, 'Disable', 2, 'Disabled'],
  [2, 'Enable', 1, 'Enabled'],
])(
  'toggles status %s from the menu without fetching a full key',
  async (status, action, nextStatus, nextLabel) => {
    const { post, put } = await renderKeysPage(status)
    const user = userEvent.setup()
    expect(screen.queryByRole('button', { name: action })).toBeNull()
    await user.click(screen.getByRole('button', { name: 'Open menu' }))
    const item = screen.getByRole('menuitem', { name: action })
    act(() => item.focus())
    await user.keyboard('{Enter}')
    await waitFor(() =>
      expect(put).toHaveBeenCalledWith('/api/token/?status_only=true', {
        id: 7,
        status: nextStatus,
      })
    )
    await screen.findByText(nextLabel)
    expect(post).not.toHaveBeenCalled()
  }
)

it('keeps expired status when the server refuses reactivation', async () => {
  const { put, post } = await renderKeysPage(3)
  put.mockResolvedValue({ data: { success: false, message: 'Token expired' } })
  await userEvent.click(screen.getByRole('button', { name: 'Open menu' }))
  await userEvent.click(screen.getByRole('menuitem', { name: 'Enable' }))
  await screen.findByText('Token expired')
  expect(screen.getByText('Expired')).toBeInTheDocument()
  expect(screen.queryByText('Enabled')).not.toBeInTheDocument()
  expect(post).not.toHaveBeenCalled()
})

it.each([true, false])(
  'fetches a full key only on explicit copy and honors permission success=%s',
  async (success) => {
    const user = userEvent.setup()
    const { post } = await renderKeysPage()
    post.mockResolvedValue(
      success
        ? { data: { success: true, data: { key: 'fake-key-for-test-only' } } }
        : { data: { success: false, message: 'Verification required' } }
    )
    const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue()
    await user.click(screen.getByRole('button', { name: 'Open menu' }))
    expect(post).not.toHaveBeenCalled()
    await user.click(screen.getByRole('menuitem', { name: 'Copy Key' }))
    await waitFor(() => expect(post).toHaveBeenCalledWith('/api/token/7/key'))
    if (success) {
      await waitFor(() =>
        expect(copy).toHaveBeenCalledWith('sk-fake-key-for-test-only')
      )
    } else {
      await screen.findByText('Verification required')
      expect(copy).not.toHaveBeenCalled()
    }
  }
)

it('opens an AstrLink link with fetched group models for an unlimited key', async () => {
  const user = userEvent.setup()
  const openSpy = vi.spyOn(window, 'open').mockImplementation(() => null)
  const { post } = await renderKeysPage(
    1,
    {
      name: '测试gpt',
      group: 'gpt-ultrafast',
      model_limits_enabled: false,
      model_limits: '',
    },
    {
      system_name: 'New API',
      server_address: 'https://relay.example.com/',
    }
  )
  const getSpy = vi.mocked(api.get)
  const previousImpl = getSpy.getMockImplementation()
  getSpy.mockImplementation(async (url, config) => {
    if (url === '/api/user/models') {
      return {
        data: { success: true, data: ['gpt-5.4', 'gpt-5.4-mini'] },
      }
    }
    return previousImpl
      ? previousImpl(url, config)
      : { data: { success: true, data: {} } }
  })

  try {
    await user.click(screen.getByRole('button', { name: 'Open menu' }))
    expect(post).not.toHaveBeenCalled()
    await user.click(screen.getByRole('menuitem', { name: 'AstrLink' }))

    await waitFor(() => expect(post).toHaveBeenCalledWith('/api/token/7/key'))
    await waitFor(() => expect(openSpy).toHaveBeenCalledTimes(1))
    expect(getSpy).toHaveBeenCalledWith('/api/user/models', {
      params: { group: 'gpt-ultrafast' },
    })

    const [openedUrl, target, features] = openSpy.mock.calls[0]
    expect(target).toBe('_blank')
    expect(features).toBe('noopener')
    expect(String(openedUrl)).toMatch(/^astrlink:\/\/v1\/providers\/import\?/)
    const params = new URLSearchParams(
      String(openedUrl).slice('astrlink://v1/providers/import?'.length)
    )
    expect(params.get('kind')).toBe('newapi')
    expect(params.get('name')).toBe('New API - 测试gpt')
    expect(params.get('base_url')).toBe('https://relay.example.com')
    expect(params.get('api_key')).toBe('sk-fake-key-for-test-only')
    expect(params.get('models')).toBe('gpt-5.4,gpt-5.4-mini')
  } finally {
    openSpy.mockRestore()
  }
})

it('uses explicit model limits for AstrLink without fetching user models', async () => {
  const user = userEvent.setup()
  const openSpy = vi.spyOn(window, 'open').mockImplementation(() => null)
  const { post } = await renderKeysPage(
    1,
    {
      name: '限定模型',
      group: 'default',
      model_limits_enabled: true,
      model_limits: 'gpt-5.4,claude-sonnet-4-6',
    },
    {
      system_name: 'New API',
      server_address: 'https://relay.example.com/',
    }
  )
  const getSpy = vi.mocked(api.get)
  getSpy.mockClear()

  try {
    await user.click(screen.getByRole('button', { name: 'Open menu' }))
    await user.click(screen.getByRole('menuitem', { name: 'AstrLink' }))

    await waitFor(() => expect(post).toHaveBeenCalledWith('/api/token/7/key'))
    await waitFor(() => expect(openSpy).toHaveBeenCalledTimes(1))
    expect(getSpy).not.toHaveBeenCalledWith(
      '/api/user/models',
      expect.anything()
    )
    expect(getSpy).not.toHaveBeenCalledWith('/api/user/models')

    const params = new URLSearchParams(
      String(openSpy.mock.calls[0][0]).slice(
        'astrlink://v1/providers/import?'.length
      )
    )
    expect(params.get('models')).toBe('gpt-5.4,claude-sonnet-4-6')
  } finally {
    openSpy.mockRestore()
  }
})

it('merges models across custom auto_groups and still opens AstrLink if model lookup fails', async () => {
  const user = userEvent.setup()
  const openSpy = vi.spyOn(window, 'open').mockImplementation(() => null)
  await renderKeysPage(
    1,
    {
      name: '自动分组',
      group: 'auto',
      auto_groups: ['vip', 'default'],
      model_limits_enabled: false,
    },
    {
      server_address: 'https://relay.example.com',
    }
  )
  const getSpy = vi.mocked(api.get)
  const previousImpl = getSpy.getMockImplementation()
  getSpy.mockImplementation(async (url, config) => {
    if (url === '/api/user/models') {
      const group = (config as { params?: { group?: string } } | undefined)
        ?.params?.group
      if (group === 'vip') {
        return { data: { success: true, data: ['claude-opus-4-6', 'gpt-5.4'] } }
      }
      if (group === 'default') {
        return { data: { success: true, data: ['gpt-5.4', 'deepseek-chat'] } }
      }
    }
    return previousImpl
      ? previousImpl(url, config)
      : { data: { success: true, data: {} } }
  })

  try {
    await user.click(screen.getByRole('button', { name: 'Open menu' }))
    await user.click(screen.getByRole('menuitem', { name: 'AstrLink' }))

    await waitFor(() => expect(openSpy).toHaveBeenCalledTimes(1))
    const params = new URLSearchParams(
      String(openSpy.mock.calls[0][0]).slice(
        'astrlink://v1/providers/import?'.length
      )
    )
    expect(params.get('models')).toBe('claude-opus-4-6,gpt-5.4,deepseek-chat')

    // Degrade cleanly if model lookup rejects on a later click.
    openSpy.mockClear()
    getSpy.mockImplementation(async (url, config) => {
      if (url === '/api/user/models') {
        throw new Error('network error')
      }
      return previousImpl
        ? previousImpl(url, config)
        : { data: { success: true, data: {} } }
    })
    await user.click(screen.getByRole('button', { name: 'Open menu' }))
    await user.click(screen.getByRole('menuitem', { name: 'AstrLink' }))
    await waitFor(() => expect(openSpy).toHaveBeenCalledTimes(1))
    const degradedParams = new URLSearchParams(
      String(openSpy.mock.calls[0][0]).slice(
        'astrlink://v1/providers/import?'.length
      )
    )
    expect(degradedParams.has('models')).toBe(false)
  } finally {
    openSpy.mockRestore()
  }
})

it('does not open AstrLink when resolving the API key fails', async () => {
  const user = userEvent.setup()
  const openSpy = vi.spyOn(window, 'open').mockImplementation(() => null)
  const { post } = await renderKeysPage()
  post.mockResolvedValue({
    data: { success: false, message: 'Verification required' },
  })

  try {
    await user.click(screen.getByRole('button', { name: 'Open menu' }))
    await user.click(screen.getByRole('menuitem', { name: 'AstrLink' }))

    await screen.findByText('Verification required')
    expect(openSpy).not.toHaveBeenCalled()
  } finally {
    openSpy.mockRestore()
  }
})

it('keeps mobile key information without quota displays', async () => {
  const matchMedia = window.matchMedia
  vi.spyOn(window, 'matchMedia').mockImplementation((query) => ({
    ...matchMedia(query),
    matches: query.includes('max-width'),
  }))
  i18n.addResourceBundle('zh', 'translation', zh.translation)
  await i18n.changeLanguage('zh')
  try {
    await renderKeysPage()
    expect(screen.queryByRole('table')).not.toBeInTheDocument()
    expect(screen.queryByText('额度 ($)')).not.toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: /剩余 80;/ })
    ).not.toBeInTheDocument()
    expect(screen.queryByText('80')).not.toBeInTheDocument()
    expect(screen.queryByText('120')).not.toBeInTheDocument()
    expect(
      screen.queryByText(zh.translation['Created'])
    ).not.toBeInTheDocument()
    await userEvent.click(
      screen.getByRole('button', {
        name: `${zh.translation['Details']}: production`,
      })
    )
    expect(screen.getByText(zh.translation['Created'])).toBeVisible()
    expect(screen.getByText(zh.translation['Last Used'])).toBeInTheDocument()
    expect(screen.getByText(zh.translation['Expires'])).toBeInTheDocument()
    expect(
      screen.getByText(zh.translation['Group'], { exact: true })
    ).toBeInTheDocument()
    expect(screen.getByText('default')).toBeInTheDocument()
    expect(screen.getByText('1x')).toBeInTheDocument()
    expect(screen.getByText(zh.translation['Models'])).toBeInTheDocument()
    expect(
      screen.getByText(zh.translation['IP Restriction'])
    ).toBeInTheDocument()
  } finally {
    await i18n.changeLanguage('en')
  }
})

it('hides unlimited mobile quota while keeping model and IP details accessible', async () => {
  const matchMedia = window.matchMedia
  vi.spyOn(window, 'matchMedia').mockImplementation((query) => ({
    ...matchMedia(query),
    matches: query.includes('max-width'),
  }))
  await renderKeysPage(1, {
    name: 'production-with-a-long-key-name',
    used_quota: 2245080000,
    unlimited_quota: true,
    model_limits_enabled: true,
    model_limits: 'model-alpha,model-beta-with-a-long-name',
    allow_ips: '192.0.2.1\n2001:db8::1',
  })
  expect(
    screen.queryByRole('button', { name: /Unlimited; Used amount/ })
  ).not.toBeInTheDocument()
  expect(screen.queryByText('4,490.16')).not.toBeInTheDocument()
  await userEvent.click(screen.getByRole('button', { name: /^Details:/ }))
  const details = await screen.findByRole('dialog')
  expect(within(details).getByText('model-alpha')).toBeVisible()
  expect(within(details).getByText('model-beta-with-a-long-name')).toBeVisible()
  expect(within(details).getByText('192.0.2.1')).toBeVisible()
  expect(within(details).getByText('2001:db8::1')).toBeVisible()
})

/** Expose only dialog selection so the test verifies the row action without fetching or showing a secret key. */
function RetailGroupRowFixture(props: { id?: number }) {
  const state = useApiKeys()
  return (
    <>
      <RetailKeyGroupCell
        apiKey={{
          ...key,
          id: props.id ?? key.id,
          service_mode: 'retail',
          group: '',
        }}
      />
      <output aria-label='dialog selection'>
        {state.open}:{state.currentRow?.id}
      </output>
    </>
  )
}

/** 列表显示本 Key 的调用分组和已保存映射，点击后编辑对应 Key 的策略。 */
it('displays the saved retail call group and opens its policy', async () => {
  vi.spyOn(api, 'get').mockImplementation(async (url) => ({
    data: {
      success: true,
      data: String(url).endsWith('/catalog')
        ? {
            enabled: true,
            version: 1,
            products: [{ id: 'normal', name: 'gpt-normal', models: [] }],
          }
        : {
            revision: 1,
            policy: {
              product_id: 'normal',
              model_mappings: [
                { source: 'client-old', target: 'current' },
                { source: 'client-other', target: 'current' },
              ],
            },
          },
    },
  }))
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <ApiKeysProvider>
          <RetailGroupRowFixture />
        </ApiKeysProvider>
      </QueryClientProvider>
    </I18nextProvider>
  )
  const group = await screen.findByRole('button', { name: /^gpt-normal/ })
  expect(group).toHaveTextContent('2 model mapping(s)')
  expect(within(group).getByText('2 model mapping(s)')).toHaveAttribute(
    'title',
    'client-old → current\nclient-other → current'
  )
  fireEvent.click(group)
  expect(screen.getByLabelText('dialog selection')).toHaveTextContent(
    'price-limits:7'
  )
  expect(screen.queryByText('Follow user group')).not.toBeInTheDocument()
})

/** 同一目录失败不能覆盖各密钥的已存分组；策略失败只重试对应行。 */
it('shares the catalog and isolates a failed policy read', async () => {
  let firstRead = true
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url.endsWith('/catalog')) throw new Error('offline')
    if (url.includes('/8/') && firstRead) {
      firstRead = false
      throw new Error('offline')
    }
    return {
      data: {
        success: true,
        data: {
          revision: 1,
          policy: { product_id: `group-${url.split('/')[4]}` },
        },
      },
    }
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  clients.push(client)
  render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <ApiKeysProvider>
          {[7, 8, 9].map((id) => (
            <RetailGroupRowFixture key={id} id={id} />
          ))}
        </ApiKeysProvider>
      </QueryClientProvider>
    </I18nextProvider>
  )
  await screen.findByRole('button', { name: 'group-7' })
  await screen.findByRole('button', { name: 'group-9' })
  fireEvent.click(await screen.findByRole('button', { name: /Retry/ }))
  await screen.findByRole('button', { name: 'group-8' })
  expect(
    get.mock.calls.filter(([url]) => url.endsWith('/catalog'))
  ).toHaveLength(1)
})

/** 重挂载时旧页面先取消目录请求；新页面即使同一时刻读同一路径也应成功。 */
it('does not inherit cancellation from the previous catalog reader', async () => {
  vi.mocked(api.get).mockRestore()
  const originalAdapter = api.defaults.adapter
  const catalog = { enabled: true, version: 1, products: [] }
  api.defaults.adapter = async (config) => ({
    config,
    status: 200,
    statusText: 'OK',
    headers: {},
    data: { success: true, data: catalog },
  })
  try {
    const previous = new AbortController()
    const first = getRetailCatalog(previous.signal)
    previous.abort()
    const next = getRetailCatalog(new AbortController().signal)
    const results = await Promise.allSettled([first, next])
    expect(results[0].status).toBe('rejected')
    expect(results[1]).toEqual({ status: 'fulfilled', value: catalog })
  } finally {
    api.defaults.adapter = originalAdapter
  }
})
