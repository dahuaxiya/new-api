import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { toIntlLocale } from '@/i18n/languages'
import { api } from '@/lib/api'

const endpoint = '/api/user/wallet/vibe-points'
const unavailable = 'Vibe Pay points are temporarily unavailable'
type Exchange = {
  intent: string
  points: number
  status: 'pending' | 'credited' | 'failed'
}
type ExchangeResult = Exchange | { status: 'missing' }
type Offer = {
  sku_id: string
  display_name: string
  price: string
  quota_amount: number
}
type Wallet = {
  enabled: boolean
  remaining?: number
  quota_per_point: number
  quota_per_unit: number
  product_name?: string
  options?: Offer[]
  pending?: Exchange
  unavailable?: boolean
}
type Purchase = {
  purchase_url: string
  purchase_qr_code: string
  expire_time: string
}

/** 仅在服务端确认请求已处理后返回业务数据；HTTP 200 也可能包含业务错误。 */
function result<T>(response: { data: { success: boolean; data: T } }): T {
  if (!response.data.success) throw new Error(unavailable)
  return response.data.data
}

/** 请求超时或页面刷新仍复用原号；只保存随机号，不把余额或支付链接存进浏览器。 */
function intent(key: string) {
  const id = sessionStorage.getItem(key) || crypto.randomUUID()
  sessionStorage.setItem(key, id)
  return id
}

/** 积分购买与站内兑换分别确认。支付跳回只查余额，核销必须由用户按当前报价发起。 */
export function VibePoints({
  buyer,
  onCredit,
}: {
  buyer: number
  onCredit: () => Promise<void>
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const cache = useQueryClient()
  const wallet = useQuery({
    queryKey: ['vibe-points', buyer],
    gcTime: 0,
    retry: false,
    queryFn: async ({ signal }): Promise<Wallet> =>
      result(await api.get(endpoint, { signal })),
  })
  const redeemKey = `vibe:${buyer}:redeem`
  const [requested, setRequested] = useState(() =>
    sessionStorage.getItem(redeemKey)
  )
  const [quantity, setQuantity] = useState('1')
  const [link, setLink] = useState<Purchase | null>(null)
  const [notice, setNotice] = useState('')
  const [busy, setBusy] = useState(false)
  const locked = useRef(false)
  const w = wallet.data
  if (!w || (!w.enabled && !w.pending && !requested)) return null
  const points = Number(quantity)
  const valid =
    /^\d+$/.test(quantity) &&
    points > 0 &&
    points <= Math.min(w.remaining ?? 0, 99999999)
  const recovering = w.pending?.intent ?? requested
  const base = `vibe:${buyer}:`
  /** 互斥入口防止双击；网络失败保留意图，由用户主动重试。服务端另有数据库幂等保护。 */
  async function act(run: () => Promise<void>) {
    if (locked.current) return
    locked.current = true
    setBusy(true)
    setNotice('')
    try {
      await run()
    } catch {
      setNotice(unavailable)
    } finally {
      locked.current = false
      setBusy(false)
    }
  }
  /** 显式选择档位才生成链接。未取得响应时保留原号，取得链接后下次独立购买可使用新号。 */
  async function buy(sku: string) {
    const key = base + 'buy:' + sku
    const purchase = result<Purchase>(
      await api.post(endpoint + '/purchase', {
        sku_id: sku,
        intent: intent(key),
      })
    )
    setLink(purchase)
    sessionStorage.removeItem(key)
  }
  /** 未决订单只传原号查单；结算后刷新站内余额及对应账本，不以返回收银台作为付款凭证。 */
  async function redeem(w: Wallet) {
    const id = recovering ?? intent(redeemKey)
    setRequested(id)
    const row = result<ExchangeResult>(
      await api.post(
        endpoint + '/redeem',
        recovering
          ? { intent: id }
          : { intent: id, points, rate: w.quota_per_point }
      )
    )
    if (row.status !== 'pending') {
      sessionStorage.removeItem(redeemKey)
      setRequested(null)
    }
    setNotice(
      {
        credited: 'Points exchanged for API credit',
        failed: 'Point exchange failed',
        missing: 'No point exchange was found',
        pending: 'Point exchange pending',
      }[row.status]
    )
    if (row.status === 'credited') {
      await onCredit()
      await cache.invalidateQueries({
        queryKey: ['retail-wallet-history', buyer],
      })
    }
    await wallet.refetch()
  }
  return (
    <section
      className='mb-4 grid gap-3 rounded-lg border p-4'
      aria-label={t('Vibe Pay points')}
    >
      <h2 className='font-semibold'>
        {w.product_name || t('Vibe Pay points')}
      </h2>
      {w.enabled && (
        <p>
          {t('API credit per point')}: ¥
          {(w.quota_per_point / w.quota_per_unit).toLocaleString(locale, {
            maximumFractionDigits: 8,
          })}
        </p>
      )}
      <p>
        {t('Available points')}: {w.remaining ?? '—'}{' '}
        <Button
          disabled={busy || wallet.isFetching}
          variant='outline'
          onClick={() => void wallet.refetch()}
        >
          {t('Refresh')}
        </Button>
      </p>
      {w.unavailable && <p role='status'>{t(unavailable)}</p>}
      {w.enabled && !link && (
        <div className='flex flex-wrap gap-2'>
          {w.options?.map((s) => (
            <Button
              key={s.sku_id}
              disabled={busy}
              variant='outline'
              onClick={() => void act(() => buy(s.sku_id))}
            >
              {s.display_name} · {s.quota_amount} {t('Points')} · ¥{s.price}
            </Button>
          ))}
        </div>
      )}
      {link && (
        <div className='grid justify-items-start gap-2'>
          {/* 支付宝已生成订单二维码；再对图片地址编码，用户扫码只会打开图片。 */}
          <img
            src={link.purchase_qr_code}
            width={192}
            height={192}
            alt={t('Open Alipay')}
            referrerPolicy='no-referrer'
          />
          <a className='underline' href={link.purchase_url}>
            {t('Open Alipay')}
          </a>
          <p>
            {t('Expires at')} {link.expire_time} (UTC+8)
          </p>
          <Button
            variant='outline'
            onClick={() => {
              setLink(null)
              void wallet.refetch()
            }}
          >
            {t('Back')}
          </Button>
        </div>
      )}
      {recovering ? (
        <p>
          {t('Point exchange pending')}
          {w.pending && ` · ${w.pending.points} ${t('Points')}`}
        </p>
      ) : (
        <label>
          {t('Points to exchange')}
          <Input
            type='number'
            min={1}
            max={w.remaining ?? 0}
            value={quantity}
            onChange={(e) => setQuantity(e.target.value)}
          />
        </label>
      )}
      {!recovering && valid && (
        <p>
          {t('API credit')}: ¥
          {((points * w.quota_per_point) / w.quota_per_unit).toLocaleString(
            locale,
            { maximumFractionDigits: 8 }
          )}{' '}
          · {t('Point exchange is final')}
        </p>
      )}
      <Button
        disabled={busy || (!recovering && (!valid || !w.enabled))}
        onClick={() => void act(() => redeem(w))}
      >
        {t(recovering ? 'Check exchange result' : 'Exchange for API credit')}
      </Button>
      {notice && <p role='status'>{t(notice)}</p>}
    </section>
  )
}
