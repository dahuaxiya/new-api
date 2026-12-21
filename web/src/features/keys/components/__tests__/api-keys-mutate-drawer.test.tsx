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
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, test } from 'vitest'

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

async function renderCreateDrawer(
  siteMode: 'hosting' | 'retail' = 'hosting'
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
    await renderCreateDrawer()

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
    await renderCreateDrawer()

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

describe('API keys mutate drawer user quota query switch', () => {
  test('sends false for a new key after the switch, which starts on, is turned off', async () => {
    const createdPayloads: Array<Record<string, unknown>> = []
    installApiFixtures(createdPayloads)
    await renderCreateDrawer()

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
  await renderCreateDrawer()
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
  await renderCreateDrawer('retail')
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
  await renderCreateDrawer('retail')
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

/** A retail cap is stored in wallet units and is independent for each key. */
test('creates a retail key with a lifetime yuan limit', async () => {
  const payloads: Array<Record<string, unknown>> = []
  installApiFixtures(payloads, false, 'retail')
  await renderCreateDrawer('retail')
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
    await renderCreateDrawer('retail')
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
