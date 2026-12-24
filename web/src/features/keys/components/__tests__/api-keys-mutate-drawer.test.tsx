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
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { assert, afterEach, describe, expect, test, vi } from 'vitest'

import { apiKeySchema, type ApiKey } from '../../types'

const { createInstance } = await import('i18next')
const { I18nextProvider, initReactI18next } = await import('react-i18next')
const { QueryClient, QueryClientProvider } =
  await import('@tanstack/react-query')
const { api } = await import('@/lib/api')
const { useAuthStore } = await import('@/stores/auth-store')
const { ApiKeysProvider } = await import('../api-keys-provider')
const { ApiKeysMutateDrawer } = await import('../api-keys-mutate-drawer')

const i18n = createInstance()
await i18n.use(initReactI18next).init({
  lng: 'en',
  resources: { en: { translation: {} } },
})

/** 使用实际语言包核对命名空间，避免 JSON 有文案但界面仍退回英文。 */
test('retail service labels load from the actual Chinese translation namespace', async () => {
  const locale = await import('@/i18n/locales/zh.json')
  const translated = createInstance()
  await translated.init({ lng: 'zh', resources: { zh: locale.default } })
  expect(translated.t('API service')).toBe('API 服务')
  expect(translated.t('Pay as you go API')).toBe('余额计费 API')
  expect(translated.t('Target model')).toBe('目标模型')
})

type ApiMethod = (url: string, data?: unknown) => Promise<{ data: unknown }>
type MockableApi = {
  get: ApiMethod
  post: ApiMethod
}
type RenderedDrawer = {
  queryClient: InstanceType<typeof QueryClient>
}

const apiClient = api as unknown as MockableApi
const originalGet = apiClient.get
const originalPost = apiClient.post
let renderedDrawer: RenderedDrawer | null = null

/** 模拟管理接口边界；托管场景提供两个可选账号，保留真实表单和提交转换。 */
function installApiFixtures(
  createdPayloads: Array<Record<string, unknown>>,
  hosted = false,
  siteMode: 'hosting' | 'retail' = 'hosting'
) {
  apiClient.get = async (url) => {
    switch (url) {
      case '/api/gpt-hosting/self':
        expect(siteMode).toBe('hosting')
        return {
          data: {
            success: true,
            data: {
              seats: hosted
                ? [
                    {
                      grant: { seat_id: 'gpt-seat' },
                      binding: {
                        platform: 'codex',
                        account_label: 'GPT owner',
                      },
                      valid: true,
                    },
                    {
                      grant: { seat_id: 'claude-seat' },
                      binding: {
                        platform: 'claude',
                        account_label: 'Claude owner',
                      },
                      valid: true,
                    },
                  ]
                : [],
            },
          },
        }
      case '/api/status':
        return { data: { data: { default_use_auto_group: true } } }
      case '/api/user/models':
        return { data: { success: true, data: [] } }
      case '/api/user/self/groups':
        return {
          data: {
            success: true,
            data: {
              auto: { desc: 'Automatic routing', ratio: 'auto' },
              default: { desc: 'Standard access', ratio: 1 },
              vip: { desc: 'Priority access', ratio: 2 },
            },
          },
        }
      case '/api/retail/catalog':
        return {
          data: {
            success: true,
            data: {
              enabled: true,
              version: 1,
              products: ['normal', 'pro'].map((id) => ({
                id,
                name: `gpt-${id}`,
                models: [
                  {
                    id: 'retail-model',
                    sale_factor: id === 'normal' ? '0.125' : '1',
                    tiers: [
                      {
                        up_to: 0,
                        prices: {
                          input: '1',
                          output: '2',
                          cache_read: '0',
                          cache_write: '0',
                          cache_write_1h: '0',
                        },
                      },
                    ],
                  },
                  {
                    id: 'next-model',
                    kind: 'text',
                    sale_factor: id === 'normal' ? '0.125' : '1',
                    tiers: [],
                  },
                  {
                    id: 'image-only',
                    kind: 'image',
                    sale_factor: id === 'normal' ? '0.125' : '1',
                    tiers: [],
                  },
                ],
              })),
            },
          },
        }
      case '/api/token/service-modes':
        return {
          data: {
            success: true,
            data: { retail: true, models: ['retail-model'] },
          },
        }
      case '/api/token/auto-groups':
        return {
          data: {
            success: true,
            data: { groups: ['vip', 'default'], max_count: 3 },
          },
        }
      default:
        throw new Error(`Unexpected GET ${url}`)
    }
  }
  apiClient.post = async (url, data) => {
    expect(url).toBe('/api/token/')
    expect(data && typeof data === 'object').toBeTruthy()
    createdPayloads.push(data as Record<string, unknown>)
    return { data: { success: true, data: {} } }
  }
}

/** 通过真实表单等待初始化完成，传入行数据时进入编辑模式。 */
async function renderCreateDrawer(): Promise<void> {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  const freshAt = Date.now() + 60_000
  queryClient.setQueryData(
    ['status'],
    { default_use_auto_group: true },
    { updatedAt: freshAt }
  )
  queryClient.setQueryData(
    ['user-models'],
    { success: true, data: [] },
    { updatedAt: freshAt }
  )
  queryClient.setQueryData(
    ['user-groups'],
    {
      success: true,
      data: {
        auto: { desc: 'Automatic routing', ratio: 'auto' },
        default: { desc: 'Standard access', ratio: 1 },
        vip: { desc: 'Priority access', ratio: 2 },
      },
    },
    { updatedAt: freshAt }
  )
  queryClient.setQueryData(
    ['token-auto-groups'],
    {
      success: true,
      data: { groups: ['vip', 'default'], max_count: 3 },
    },
    { updatedAt: freshAt }
  )
  renderedDrawer = { queryClient }

  render(
    <QueryClientProvider client={queryClient}>
      <I18nextProvider i18n={i18n}>
        <ApiKeysProvider>
          <ApiKeysMutateDrawer open onOpenChange={() => undefined} />
        </ApiKeysProvider>
      </I18nextProvider>
    </QueryClientProvider>
  )
  await waitFor(
    () => {
      const saveButton = findButton('Save changes', false)
      expect(saveButton).toBeEnabled()
    },
    { timeout: 1500 }
  )
}

async function renderDrawer(
  siteMode: 'hosting' | 'retail' = 'hosting',
  currentRow?: ApiKey
): Promise<void> {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  const freshAt = Date.now() + 60_000
  queryClient.setQueryData(
    ['status'],
    { default_use_auto_group: true, site_mode: siteMode },
    { updatedAt: freshAt }
  )
  queryClient.setQueryData(
    ['user-models'],
    { success: true, data: [] },
    { updatedAt: freshAt }
  )
  queryClient.setQueryData(
    ['user-groups'],
    {
      success: true,
      data: {
        auto: { desc: 'Automatic routing', ratio: 'auto' },
        default: { desc: 'Standard access', ratio: 1 },
        vip: { desc: 'Priority access', ratio: 2 },
      },
    },
    { updatedAt: freshAt }
  )
  queryClient.setQueryData(
    ['token-auto-groups'],
    {
      success: true,
      data: { groups: ['vip', 'default'], max_count: 3 },
    },
    { updatedAt: freshAt }
  )
  renderedDrawer = { queryClient }

  render(
    <QueryClientProvider client={queryClient}>
      <I18nextProvider i18n={i18n}>
        <ApiKeysProvider>
          <ApiKeysMutateDrawer
            open
            onOpenChange={() => undefined}
            currentRow={currentRow}
          />
        </ApiKeysProvider>
      </I18nextProvider>
    </QueryClientProvider>
  )
  await waitFor(
    () => {
      const saveButton = findButton('Save changes', false)
      expect(saveButton).toBeEnabled()
    },
    { timeout: 1500 }
  )
}

function findButton(text: string, required: true): HTMLButtonElement
function findButton(text: string, required: false): HTMLButtonElement | null
function findButton(text: string, required = true): HTMLButtonElement | null {
  const button = screen
    .queryAllByRole<HTMLButtonElement>('button')
    .find((candidate) => candidate.textContent?.includes(text))
  if (required && !button) {
    throw new Error(`Expected button containing "${text}"`)
  }
  return button ?? null
}

function getControlByLabel(
  labelText: 'Name' | 'Quantity' | 'Lifetime spending limit (CNY)'
): HTMLInputElement
function getControlByLabel(labelText: 'Group'): HTMLButtonElement
function getControlByLabel(labelText: 'Auto group order'): HTMLElement
function getControlByLabel(labelText: string): HTMLElement {
  const label = [...document.querySelectorAll<HTMLLabelElement>('label')].find(
    (candidate) => candidate.textContent?.trim() === labelText
  )
  if (!label) {
    throw new Error(`Expected label "${labelText}"`)
  }

  const control =
    label.control ??
    label
      .closest('[data-slot="form-item"]')
      ?.querySelector<HTMLElement>(
        '[data-slot="form-control"], input, textarea, button[role="combobox"], [role="group"]'
      )
  if (!control) {
    throw new Error(`Expected control for label "${labelText}"`)
  }
  return control
}

function changeInput(input: HTMLInputElement, value: string): void {
  fireEvent.input(input, { target: { value } })
}

function selectComboboxOption(
  trigger: HTMLButtonElement,
  optionDescription: string
): void {
  fireEvent.click(trigger)
  const option = [
    ...document.querySelectorAll<HTMLElement>('[data-slot="command-item"]'),
  ].find((candidate) => candidate.textContent?.includes(optionDescription))
  if (!option) {
    throw new Error(`Expected option containing "${optionDescription}"`)
  }
  fireEvent.click(option)
}

afterEach(() => {
  vi.restoreAllMocks()
  apiClient.get = originalGet
  apiClient.post = originalPost
  useAuthStore.getState().auth.reset()
  localStorage.clear()
  if (renderedDrawer) {
    renderedDrawer.queryClient.clear()
    renderedDrawer = null
  }
})

describe('API keys mutate drawer Auto group integration', () => {
  test('inherits the root Auto order and sends an empty override for every batch-created key', async () => {
    const createdPayloads: Array<Record<string, unknown>> = []
    installApiFixtures(createdPayloads)
    await renderDrawer()

    const groupTrigger = getControlByLabel('Group')
    expect(groupTrigger.textContent?.includes('auto')).toBe(true)
    expect(
      document.body.textContent?.includes(
        'Using the complete global Auto order (2 groups)'
      )
    ).toBe(true)
    expect(
      [
        ...document.querySelectorAll('[data-slot="global-auto-order-name"]'),
      ].map((item) => item.textContent)
    ).toEqual(['vip', 'default'])
    expect(findButton('Restore global Auto', true).disabled).toBe(true)

    changeInput(getControlByLabel('Name'), 'batch')
    changeInput(getControlByLabel('Quantity'), '2')
    fireEvent.click(findButton('Save changes', true))
    await waitFor(() => expect(createdPayloads).toHaveLength(2))

    expect(createdPayloads.length).toBe(2)
    expect(createdPayloads[0]?.name).toBe('batch')
    for (const payload of createdPayloads) {
      expect(payload.group).toBe('auto')
      expect(payload.auto_groups).toEqual([])
      expect(payload.cross_group_retry).toBe(true)
    }
  })

  test('preserves an unsaved custom order and mode after Auto to ordinary to Auto changes', async () => {
    const createdPayloads: Array<Record<string, unknown>> = []
    installApiFixtures(createdPayloads)
    await renderDrawer()

    const autoOrderControl = getControlByLabel('Auto group order')
    const addGroupTrigger = autoOrderControl.querySelector<HTMLButtonElement>(
      'button[role="combobox"]'
    )
    if (!addGroupTrigger) {
      throw new Error('Expected Auto group order combobox')
    }
    selectComboboxOption(addGroupTrigger, 'Priority access')

    expect(
      document.querySelector('button[aria-label="Remove vip"]')
    ).toBeTruthy()
    expect(document.body.textContent?.includes('1 / 3 groups selected')).toBe(
      true
    )
    expect(findButton('Restore global Auto', true).disabled).toBe(false)

    const groupTrigger = getControlByLabel('Group')
    selectComboboxOption(groupTrigger, 'Standard access')
    expect(document.querySelector('button[aria-label="Remove vip"]')).toBe(null)
    selectComboboxOption(groupTrigger, 'Automatic routing')

    expect(
      document.querySelector('button[aria-label="Remove vip"]')
    ).toBeTruthy()
    expect(document.body.textContent?.includes('1 / 3 groups selected')).toBe(
      true
    )
    expect(findButton('Restore global Auto', true).disabled).toBe(false)

    changeInput(getControlByLabel('Name'), 'custom')
    fireEvent.click(findButton('Save changes', true))
    await waitFor(() => expect(createdPayloads).toHaveLength(1))
    expect(createdPayloads[0]?.auto_groups).toEqual(['vip'])
  })
})

describe('API key expiry across editing sessions', () => {
  test.each(['close', 'save'] as const)(
    'keeps an uncached key non-expiring after %s of a key with an expiry',
    async (finish) => {
      installApiFixtures([])
      const first: ApiKey = {
        id: 1,
        name: 'expiring',
        key: '',
        status: 1,
        remain_quota: 0,
        used_quota: 0,
        unlimited_quota: true,
        expired_time: 2000000000,
        created_time: 1,
        accessed_time: 0,
        group: 'default',
        auto_groups: [],
        cross_group_retry: false,
        model_limits_enabled: false,
        model_limits: '',
        allow_ips: '',
        allow_user_quota_query: true,
      }
      const second = { ...first, id: 2, name: 'non-expiring', expired_time: -1 }
      let resolveDetail!: (value: { data: unknown }) => void
      const detail = new Promise<{ data: unknown }>((resolve) => {
        resolveDetail = resolve
      })
      const getFixture = apiClient.get
      const get = vi.spyOn(apiClient, 'get').mockImplementation((url) => {
        if (url === '/api/token/1') {
          return Promise.resolve({ data: { success: true, data: first } })
        }
        if (url === '/api/token/2') return detail
        return getFixture(url)
      })
      const put = vi
        .spyOn(api, 'put')
        .mockResolvedValue({ data: { success: true } })
      const queryClient = new QueryClient({
        defaultOptions: { queries: { retry: false } },
      })
      renderedDrawer = { queryClient }
      const close = vi.fn()
      const tree = (currentRow: ApiKey, open: boolean) => (
        <QueryClientProvider client={queryClient}>
          <I18nextProvider i18n={i18n}>
            <ApiKeysProvider>
              <ApiKeysMutateDrawer
                open={open}
                currentRow={currentRow}
                onOpenChange={close}
              />
            </ApiKeysProvider>
          </I18nextProvider>
        </QueryClientProvider>
      )
      const view = render(tree(first, true))
      await waitFor(() =>
        expect(findButton('Save changes', true)).toBeEnabled()
      )
      await waitFor(() => expect(screen.getByLabelText('Time')).toBeEnabled())

      if (finish === 'save') {
        fireEvent.click(findButton('Save changes', true))
        await waitFor(() => expect(put).toHaveBeenCalled())
        expect(put.mock.calls[0][1]).toMatchObject({
          id: 1,
          expired_time: 2000000000,
        })
      } else {
        fireEvent.click(screen.getAllByRole('button', { name: 'Close' })[0])
      }
      await waitFor(() => expect(close.mock.calls[0]?.[0]).toBe(false))
      view.rerender(tree(first, false))
      await waitFor(() =>
        expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
      )
      view.rerender(tree(second, true))
      await waitFor(() => expect(get).toHaveBeenCalledWith('/api/token/2'))
      expect(findButton('Save changes', true)).toBeDisabled()
      await act(async () =>
        resolveDetail({ data: { success: true, data: second } })
      )
      await waitFor(() =>
        expect(findButton('Save changes', true)).toBeEnabled()
      )
      expect(
        screen.getByRole('button', { name: 'Never expires' })
      ).toBeVisible()
      expect(screen.getByLabelText('Time')).toBeDisabled()
      fireEvent.click(findButton('Save changes', true))
      await waitFor(() =>
        expect(put).toHaveBeenLastCalledWith(
          '/api/token/',
          expect.objectContaining({ id: 2, expired_time: -1 })
        )
      )
    }
  )

  test.each(['Never', 'Clear'])(
    'submits a non-expiring key when its date is cleared with %s',
    async (action) => {
      const payloads: Array<Record<string, unknown>> = []
      installApiFixtures(payloads)
      await renderCreateDrawer()
      changeInput(getControlByLabel('Name'), 'no-expiry')
      fireEvent.click(screen.getByRole('button', { name: '1 Month' }))
      expect(screen.getByLabelText('Time')).toBeEnabled()
      fireEvent.click(screen.getByRole('button', { name: action }))
      expect(
        screen.getByRole('button', { name: 'Never expires' })
      ).toBeVisible()
      expect(screen.getByLabelText('Time')).toBeDisabled()
      fireEvent.click(findButton('Save changes', true))
      await waitFor(() => expect(payloads).toHaveLength(1))
      expect(payloads[0]?.expired_time).toBe(-1)
    }
  )
})

describe('API keys mutate drawer user quota query switch', () => {
  test('sends false for a new key after the switch, which starts on, is turned off', async () => {
    const createdPayloads: Array<Record<string, unknown>> = []
    installApiFixtures(createdPayloads)
    await renderDrawer()

    fireEvent.click(findButton('Advanced Settings', true))
    const quotaQuerySwitch = await screen.findByRole('switch', {
      name: 'Allow querying user quota',
    })
    expect(quotaQuerySwitch).toBeChecked()
    fireEvent.click(quotaQuerySwitch)
    expect(quotaQuerySwitch).not.toBeChecked()

    changeInput(getControlByLabel('Name'), 'no-user-quota')
    fireEvent.click(findButton('Save changes', true))
    await waitFor(() => expect(createdPayloads).toHaveLength(1))
    expect(createdPayloads[0]?.allow_user_quota_query).toBe(false)
  })
})

/** 多名额用户必须明确选择；选择 Claude 后只提交该账号，不开放跨组回退。 */
test('multiple hosted accounts require an explicit target and submit only the chosen account', async () => {
  const payloads: Array<Record<string, unknown>> = []
  useAuthStore
    .getState()
    .auth.setUser({ id: 88, username: 'seat-owner', role: 1 })
  installApiFixtures(payloads, true)
  await renderDrawer()
  const selector = await screen.findByLabelText('Hosted account for this key')
  expect(screen.queryByText('Auto group order')).not.toBeInTheDocument()
  changeInput(getControlByLabel('Name'), 'Claude client')
  fireEvent.click(findButton('Save changes', true))
  await screen.findByText('Select a hosted account', {
    selector: '[data-slot="form-message"]',
  })
  expect(payloads).toHaveLength(0)
  fireEvent.change(selector, { target: { value: 'claude-seat' } })
  fireEvent.click(findButton('Save changes', true))
  await waitFor(() => expect(payloads).toHaveLength(1))
  expect(payloads[0]).toMatchObject({
    hosting_seat_id: 'claude-seat',
    group: '',
    cross_group_retry: false,
  })
})

/** 中转用户只填写名称和调用分组，一次提交，不要求价格、预算或同意开关。 */
test('retail creation needs only a name and shared call group', async () => {
  const payloads: Array<Record<string, unknown>> = []
  installApiFixtures(payloads, true, 'retail')
  await renderDrawer('retail')
  expect(screen.queryByLabelText('Hosted account for this key')).toBeNull()
  expect(screen.queryByText('Quota Settings')).toBeNull()
  fireEvent.change(screen.getByLabelText('Name'), {
    target: { value: 'Wallet API' },
  })
  fireEvent.click(screen.getByRole('button', { name: 'Save changes' }))
  await screen.findByText('Select a call group', {
    selector: '[data-slot="form-message"]',
  })
  expect(payloads).toHaveLength(0)
  expect(
    screen.getByRole('option', { name: 'gpt-normal · ×0.125' })
  ).toHaveValue('normal')
  fireEvent.change(screen.getByLabelText('Call group'), {
    target: { value: 'normal' },
  })
  fireEvent.change(screen.getByLabelText('Quantity'), {
    target: { value: '2' },
  })
  expect(
    screen.queryByRole('button', { name: 'Next: price limits' })
  ).toBeNull()
  expect(screen.queryByLabelText('Maximum request charge (CNY)')).toBeNull()
  expect(screen.queryByLabelText('Daily budget (CNY, UTC)')).toBeNull()
  expect(
    screen.queryByText('Accept automatic price changes within these limits')
  ).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Save changes' }))
  await waitFor(() => expect(payloads).toHaveLength(2))
  for (const payload of payloads) {
    expect(payload).toMatchObject({
      service_mode: 'retail',
      retail_product_id: 'normal',
      group: '',
      auto_groups: [],
      cross_group_retry: false,
    })
    expect(payload.retail_policy).toBeUndefined()
    expect(payload.hosting_seat_id).toBeUndefined()
  }
})

/** 新建默认没有映射，换组清空未提交的规则，保存时按用户填写的原名提交。 */
test('creates the key and its custom model mapping together', async () => {
  const payloads: Array<Record<string, unknown>> = []
  installApiFixtures(payloads, false, 'retail')
  await renderDrawer('retail')
  changeInput(getControlByLabel('Name'), 'Codex')
  const group = await screen.findByLabelText('Call group')
  fireEvent.change(group, { target: { value: 'normal' } })
  expect(screen.queryByLabelText('Request Model')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Add Mapping' }))
  expect(screen.getByRole('button', { name: 'Save changes' })).toBeDisabled()
  fireEvent.change(group, { target: { value: 'pro' } })
  expect(screen.queryByLabelText('Request Model')).toBeNull()
  fireEvent.change(group, { target: { value: 'normal' } })
  fireEvent.click(screen.getByRole('button', { name: 'Add Mapping' }))
  fireEvent.change(screen.getByLabelText('Request Model'), {
    target: { value: 'old-client' },
  })
  fireEvent.change(screen.getByLabelText('Target model'), {
    target: { value: 'retail-model' },
  })
  fireEvent.click(screen.getByRole('button', { name: 'Save changes' }))
  await waitFor(() => expect(payloads).toHaveLength(1))
  expect(payloads[0]?.retail_policy).toEqual({
    product_id: 'normal',
    group_current: true,
    model_mappings: [{ source: 'old-client', target: 'retail-model' }],
  })
  expect(payloads[0]?.retail_product_id).toBeUndefined()
})

/** 配置编辑抽屉的 HTTP 边界，模拟已保存的策略、下架目标或查询失败。 */
async function openRetailEdit(target = 'retail-model') {
  installApiFixtures([], false, 'retail')
  const row = apiKeySchema.parse({
    id: 7,
    name: 'Codex',
    key: 'demo****1234',
    service_mode: 'retail',
    status: 1,
    remain_quota: 0,
    used_quota: 0,
    unlimited_quota: true,
    expired_time: -1,
    created_time: 0,
    accessed_time: 0,
    model_limits_enabled: false,
  })
  const fixtureGet = apiClient.get
  apiClient.get = async (url) => {
    if (url === '/api/token/7') return { data: { success: true, data: row } }
    if (url === '/api/retail/keys/7/pricing') {
      if (target === 'failure') return { data: { success: false } }
      return {
        data: {
          success: true,
          data: {
            revision: 4,
            policy: {
              group_current: true,
              product_id: 'normal',
              model_mappings: target ? [{ source: 'old-client', target }] : [],
            },
          },
        },
      }
    }
    return fixtureGet(url)
  }
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  await renderDrawer('retail', row)
  return put
}

/** 修改已有规则并新增别名，重复、同名和不完整的规则不能保存，后台刷新不能替换草稿版本。 */
test('saves key details and mappings together against the edited revision', async () => {
  const put = await openRetailEdit()
  const target = await screen.findByLabelText('Target model')
  expect(target).toHaveValue('retail-model')
  expect(screen.queryByRole('option', { name: 'image-only' })).toBeNull()
  changeInput(getControlByLabel('Name'), 'Renamed')
  fireEvent.change(target, { target: { value: 'next-model' } })
  fireEvent.click(screen.getByRole('button', { name: 'Add Mapping' }))
  const save = screen.getByRole('button', { name: 'Save changes' })
  expect(save).toBeDisabled()
  const second = screen.getAllByLabelText('Request Model')[1]
  const secondTarget = screen.getAllByLabelText('Target model')[1]
  assert.isDefined(second)
  assert.isDefined(secondTarget)
  fireEvent.change(second, { target: { value: 'old-client' } })
  fireEvent.change(secondTarget, { target: { value: 'retail-model' } })
  expect(screen.getByRole('alert')).toHaveTextContent(
    'Duplicate source model mappings are not allowed'
  )
  expect(save).toBeDisabled()
  fireEvent.change(second, { target: { value: 'retail-model' } })
  expect(save).toBeDisabled()
  fireEvent.change(second, { target: { value: 'other-client' } })
  renderedDrawer?.queryClient.setQueriesData(
    { queryKey: ['retail-key-pricing'] },
    { revision: 5, policy: { product_id: 'pro', group_current: true } }
  )
  expect(put).not.toHaveBeenCalled()
  fireEvent.click(save)
  await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
  expect(put).toHaveBeenCalledWith(
    '/api/token/',
    expect.objectContaining({
      id: 7,
      name: 'Renamed',
      retail_mapping_update: {
        expected_revision: 4,
        model_mappings: [
          { source: 'old-client', target: 'next-model' },
          { source: 'other-client', target: 'retail-model' },
        ],
      },
    })
  )
})

/** 已下架的目标保留原名，删除最后一条才发送空数组。 */
test('clears the final mapping only on explicit deletion', async () => {
  const put = await openRetailEdit('withdrawn')
  expect(await screen.findByLabelText('Target model')).toHaveValue('withdrawn')
  fireEvent.click(screen.getByRole('button', { name: 'Delete mapping' }))
  fireEvent.click(screen.getByRole('button', { name: 'Save changes' }))
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(
      '/api/token/',
      expect.objectContaining({
        retail_mapping_update: { expected_revision: 4, model_mappings: [] },
      })
    )
  )
})

/** 只改名称不重写策略，即便目录已下架目标或策略读取失败也一样。 */
test.each(['withdrawn', 'failure'])(
  'leaves the policy alone on a name-only edit (%s)',
  async (target) => {
    const put = await openRetailEdit(target)
    if (target === 'failure') {
      await screen.findByText('Unable to load retail pricing')
      expect(screen.queryByText('Add Mapping')).toBeNull()
    } else {
      await screen.findByLabelText('Target model')
    }
    changeInput(getControlByLabel('Name'), 'Name only')
    fireEvent.click(screen.getByRole('button', { name: 'Save changes' }))
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
    expect(put.mock.calls[0]?.[1]).not.toHaveProperty('retail_mapping_update')
  }
)

/** 空白策略可添加首条映射，提交冲突后保留输入并等待用户处理。 */
test('preserves a new mapping when saving fails', async () => {
  const put = await openRetailEdit('')
  put.mockResolvedValue({ data: { success: false, message: 'Conflict' } })
  fireEvent.click(await screen.findByRole('button', { name: 'Add Mapping' }))
  fireEvent.change(screen.getByLabelText('Request Model'), {
    target: { value: 'old-client' },
  })
  fireEvent.change(screen.getByLabelText('Target model'), {
    target: { value: 'next-model' },
  })
  fireEvent.click(screen.getByRole('button', { name: 'Save changes' }))
  await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
  expect(screen.getByLabelText('Target model')).toHaveValue('next-model')
  expect(screen.getByLabelText('Request Model')).toHaveValue('old-client')
})

/** A retail cap is stored in wallet units and is independent for each key. */
test('creates a retail key with a lifetime yuan limit', async () => {
  const payloads: Array<Record<string, unknown>> = []
  installApiFixtures(payloads, false, 'retail')
  await renderDrawer('retail')
  changeInput(getControlByLabel('Name'), 'capped')
  fireEvent.change(await screen.findByLabelText('Call group'), {
    target: { value: 'normal' },
  })
  fireEvent.click(screen.getByRole('switch', { name: 'Unlimited Quota' }))
  changeInput(getControlByLabel('Lifetime spending limit (CNY)'), '0.01')
  fireEvent.click(screen.getByRole('button', { name: 'Save changes' }))
  await waitFor(() => expect(payloads).toHaveLength(1))
  expect(payloads[0]).toMatchObject({
    unlimited_quota: false,
    retail_total_quota: 5000,
  })
})

/** 目录为空或读取失败时提供明确反馈，不回退到账户 default 分组创建。 */
test.each(['empty', 'failure'])(
  'retail creation fails closed when catalog is %s',
  async (scenario) => {
    const payloads: Array<Record<string, unknown>> = []
    installApiFixtures(payloads, false, 'retail')
    const fixtureGet = apiClient.get
    apiClient.get = async (url) => {
      if (url !== '/api/retail/catalog') return fixtureGet(url)
      if (scenario === 'failure') throw new Error('catalog unavailable')
      return {
        data: {
          success: true,
          data: { enabled: true, version: 1, products: [] },
        },
      }
    }
    await renderDrawer('retail')
    await screen.findByText(
      scenario === 'empty'
        ? 'No call groups are available. Contact the administrator.'
        : 'Unable to load retail pricing'
    )
    fireEvent.change(screen.getByLabelText('Name'), {
      target: { value: 'Wallet API' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Save changes' }))
    await screen.findByText('Select a call group', {
      selector: '[data-slot="form-message"]',
    })
    expect(payloads).toHaveLength(0)
  }
)
