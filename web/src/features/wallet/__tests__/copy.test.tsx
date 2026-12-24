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
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { createInstance } from 'i18next'
import { I18nextProvider, initReactI18next } from 'react-i18next'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { BillingHistoryDialog } from '@/features/wallet/components/dialogs/billing-history-dialog'
import en from '@/i18n/locales/en.json'
import fr from '@/i18n/locales/fr.json'
import ja from '@/i18n/locales/ja.json'
import ru from '@/i18n/locales/ru.json'
import viLocale from '@/i18n/locales/vi.json'
import zhTW from '@/i18n/locales/zh-TW.json'
import zh from '@/i18n/locales/zh.json'
import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { RechargeFormCard } from '../components/recharge-form-card'

const i18n = createInstance()
let client: QueryClient

beforeEach(async () => {
  client = new QueryClient()
  await i18n.use(initReactI18next).init({
    lng: 'zhCN',
    fallbackLng: 'en',
    nsSeparator: false,
    resources: { en, zhCN: zh, zhTW, fr, ja, ru, vi: viLocale },
    interpolation: { escapeValue: false },
  })
})

afterEach(() => {
  cleanup()
  client.clear()
  useAuthStore.getState().auth.reset()
  vi.restoreAllMocks()
})

/** 为每次查单提供真实的用户身份和独立缓存，重新打开弹窗时保留同一页面。 */
function renderHistory() {
  useAuthStore.getState().auth.setUser({ id: 42, username: 'buyer', role: 1 })
  return render(<BillingHistoryDialog open onOpenChange={vi.fn()} />, {
    wrapper: ({ children }) => (
      <QueryClientProvider client={client}>
        <I18nextProvider i18n={i18n}>{children}</I18nextProvider>
      </QueryClientProvider>
    ),
  })
}

/** 充值后首次打开及重新打开弹窗都要取最新记录；核销额度不能展示成实付金额。 */
it('refreshes on open and shows Vibe Pay wallet credits without a cash payment', async () => {
  const credit = {
    id: -1,
    status: 'success',
    amount: 0,
    money: 0,
    credit_quota: 25_000_000,
    trade_no: `VP${'a'.repeat(64)}`,
    payment_method: 'vibe_points',
    create_time: 1,
  }
  const get = vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { total: 0, items: [] } },
  })
  const page = renderHistory()
  await screen.findByText(zh.translation['No billing records found'])
  page.rerender(<BillingHistoryDialog open={false} onOpenChange={vi.fn()} />)
  get.mockResolvedValue({
    data: { success: true, data: { total: 1, items: [credit] } },
  })
  page.rerender(<BillingHistoryDialog open onOpenChange={vi.fn()} />)
  expect(await screen.findByText(credit.trade_no)).toBeVisible()
  expect(screen.getByText('Vibe Pay 积分包')).toBeVisible()
  expect(screen.getByText('本次到账')).toBeVisible()
  expect(screen.getByText('¥50.00')).toBeVisible()
  expect(screen.queryByText(zh.translation.Payment)).not.toBeInTheDocument()
  for (const language of ['zhTW', 'fr', 'ru', 'ja', 'vi', 'en', 'bad_locale']) {
    await act(() => i18n.changeLanguage(language))
    expect(screen.getByText(i18n.t('Vibe Pay points'))).toBeVisible()
    expect(screen.getByText('¥50.00')).toBeVisible()
  }
  expect(screen.getByText('Amount credited')).toBeVisible()
})

/** 收到钱包的入账通知时，已打开的弹窗也须刷新；刷新失败不能当作没有充值。 */
it('distinguishes a failed wallet refresh from empty history and retries the credit query', async () => {
  vi.spyOn(api, 'get')
    .mockResolvedValueOnce({
      data: { success: true, data: { total: 0, items: [] } },
    })
    .mockResolvedValueOnce({ data: { success: false } })
    .mockResolvedValue({
      data: {
        success: true,
        data: {
          total: 1,
          items: [
            {
              id: -2,
              status: 'success',
              trade_no: 'VP-fraction',
              payment_method: 'vibe_points',
              credit_quota: 25_000_001,
              create_time: 1,
            },
          ],
        },
      },
    })
  renderHistory()
  await screen.findByText(zh.translation['No billing records found'])
  await act(() =>
    client.invalidateQueries({ queryKey: ['retail-wallet-history', 42] })
  )
  const retry = await screen.findByRole('button', {
    name: zh.translation.Retry,
  })
  expect(
    screen.queryByText(zh.translation['No billing records found'])
  ).not.toBeInTheDocument()
  fireEvent.click(retry)
  expect(await screen.findByText('¥50.000002')).toBeVisible()
})

it('translates billing history statuses and updates them when the language changes', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        total: 3,
        items: ['success', 'pending', 'expired'].map((status, id) => ({
          id,
          status,
          amount: 10,
          money: 10,
          trade_no: `order-${id}`,
          payment_method: 'stripe',
          create_time: 1,
        })),
      },
    },
  })
  renderHistory()
  await screen.findByText('order-0')
  for (const label of ['成功', '待确认', '已过期']) {
    expect(screen.getByText(label)).toBeVisible()
  }
  await act(() => i18n.changeLanguage('en'))
  for (const label of ['Success', 'Pending', 'Expired']) {
    expect(screen.getByText(label)).toBeVisible()
  }
})

/** 折扣只改变实付金额。切换界面语言后，到账和预计余额仍使用同一人民币金额。 */
it('keeps server quotes separate from wallet credits across languages', async () => {
  const method = { type: 'alipay_official', name: 'Alipay' }
  render(
    <I18nextProvider i18n={i18n}>
      <RechargeFormCard
        topupInfo={{
          enable_online_topup: false,
          enable_alipay_official_topup: true,
          enable_stripe_topup: false,
          pay_methods: [method],
          min_topup: 1,
          stripe_min_topup: 1,
          amount_options: [5, 10, 20, 50],
          discount: { 20: 0.8 },
        }}
        presetAmounts={[{ value: 20, discount: 0.8 }]}
        selectedPreset={20}
        topupAmount={20}
        balance={28.4}
        method={method}
        onChooseMethod={vi.fn()}
        paymentAmount={16}
        calculating={false}
        paymentLoading={null}
        redemptionCode=''
        redeeming={false}
        onSelectPreset={vi.fn()}
        onTopupAmountChange={vi.fn()}
        onPaymentMethodSelect={vi.fn()}
        onRedemptionCodeChange={vi.fn()}
        onRedeem={vi.fn()}
      />
    </I18nextProvider>
  )
  expect(screen.getByText('本次到账').nextElementSibling).toHaveTextContent(
    '20.00'
  )
  expect(screen.getByText('充值后余额').nextElementSibling).toHaveTextContent(
    '48.40'
  )
  expect(screen.getByText('应付金额').nextElementSibling).toHaveTextContent(
    '16.00'
  )
  expect(screen.getByRole('button', { name: '支付宝付款' })).toBeEnabled()
  await act(() => i18n.changeLanguage('en'))
  expect(
    screen.getByText('Balance after top-up').nextElementSibling
  ).toHaveTextContent('48.40')
})
