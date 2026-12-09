import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { RechargeFormCard } from '../components/recharge-form-card'
import { useVibePayment } from '../components/vibe-points'

/** 使用真实充值表单验证选档、明细和下单共享同一 SKU。 */
function WalletForm({
  buyer,
  onCredit,
}: {
  buyer: number
  onCredit: () => Promise<void>
}) {
  const vibe = useVibePayment({ buyer, onCredit })
  const method = { type: 'vibe_points', name: 'Alipay' }
  return (
    <RechargeFormCard
      topupInfo={{
        pay_methods: [method],
        enable_online_topup: false,
        enable_stripe_topup: false,
        min_topup: 1,
        stripe_min_topup: 1,
        amount_options: [],
        discount: {},
      }}
      vibe={vibe}
      paymentFeedback={vibe.feedback}
      balance={88.9}
      method={method}
      presetAmounts={[]}
      selectedPreset={null}
      topupAmount={0}
      paymentAmount={0}
      calculating={false}
      paymentLoading={null}
      redemptionCode=''
      redeeming={false}
      onChooseMethod={vi.fn()}
      onSelectPreset={vi.fn()}
      onTopupAmountChange={vi.fn()}
      onPaymentMethodSelect={vi.fn()}
      onRedemptionCodeChange={vi.fn()}
      onRedeem={vi.fn()}
    />
  )
}

/** 电脑展示支付宝生成的原码，手机链接另行唤起收银台，避免扫码只能打开一张图片。 */
it('shows the provider QR image and keeps the mobile checkout link separate', async () => {
  const qr = 'https://mobilecodec.alipay.com/show.htm?code=test'
  const url = 'alipays://platformapi/startapp?appId=test'
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { sequence: 0, quota: 0 } },
  })
  const post = vi.spyOn(api, 'post').mockResolvedValueOnce({
    data: {
      success: true,
      data: {
        enabled: true,
        remaining: 0,
        quota_per_unit: 100,
        quota_per_point: 100,
        options: [
          { sku_id: 's50', quota_amount: 50, price: '50.00' },
          { sku_id: 's100', quota_amount: 100, price: '100.00' },
          {
            sku_id: 's1',
            display_name: 'Pack',
            quota_amount: 10,
            price: '8.50',
          },
        ],
      },
    },
  })
  post.mockResolvedValue({
    data: {
      success: true,
      data: {
        purchase_url: url,
        purchase_qr_code: qr,
        expire_time: '04:01:15',
      },
    },
  })
  const page = render(
    <QueryClientProvider client={new QueryClient()}>
      <WalletForm buyer={43} onCredit={vi.fn()} />
    </QueryClientProvider>
  )
  try {
    const presets = await screen.findAllByRole('button', { name: /^¥/ })
    expect(presets.map((button) => button.textContent?.trim())).toEqual([
      '¥ 10',
      '¥ 50',
      '¥ 100',
    ])
    await userEvent.click(presets[0])
    expect(post).toHaveBeenCalledTimes(1)
    expect(screen.getByText('Amount Due').nextElementSibling).toHaveTextContent(
      '8.50'
    )
    await userEvent.click(
      screen.getByRole('button', { name: 'Pay with Alipay' })
    )
    expect(post).toHaveBeenLastCalledWith(
      '/api/user/wallet/vibe-points/purchase',
      {
        sku_id: 's1',
        price: '8.50',
        points: 10,
        rate: 100,
        intent: expect.any(String),
      }
    )
    expect(screen.queryByRole('spinbutton')).toBeNull()
    expect(
      screen.queryByRole('button', { name: 'Exchange for API credit' })
    ).toBeNull()
    expect(await screen.findByRole('img')).toHaveAttribute('src', qr)
    expect(screen.getByRole('link', { name: 'Open Alipay' })).toHaveAttribute(
      'href',
      url
    )
  } finally {
    page.unmount()
    sessionStorage.clear()
    vi.restoreAllMocks()
  }
})

/** 页面只读实际入账流水；即使打开多个标签页也不需要浏览器发起核销。 */
it('shows the latest receipt and refreshes the wallet without sending a redeem request', async () => {
  const onCredit = vi.fn().mockResolvedValue(undefined)
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      data: {
        enabled: true,
        quota_per_point: 100,
        quota_per_unit: 100,
        remaining: 0,
        options: [],
      },
    },
  })
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { sequence: 32, quota: 2000 } },
  })
  const page = render(
    <QueryClientProvider client={new QueryClient()}>
      <WalletForm buyer={42} onCredit={onCredit} />
    </QueryClientProvider>
  )
  try {
    expect(await screen.findByText(/Last top-up credited.*¥20/)).toBeVisible()
    expect(onCredit).toHaveBeenCalledTimes(1)
    expect(
      post.mock.calls.every(([path]) => path === '/api/user/wallet/vibe-points')
    ).toBe(true)
    expect(
      screen.queryByRole('button', { name: 'Exchange for API credit' })
    ).toBeNull()
  } finally {
    page.unmount()
    vi.restoreAllMocks()
  }
})
