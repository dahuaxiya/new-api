import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from '@/components/ui/dialog'
import { toIntlLocale } from '@/i18n/languages'
import { api } from '@/lib/api'
import { observeRetailProgress } from '@/lib/retail-umami'

const endpoint = '/api/user/wallet/vibe-points'
const unavailable = 'Top-up is temporarily unavailable'
type Offer = {
  sku_id: string
  price: string
  quota_amount: number
}
type Wallet = {
  enabled: boolean
  remaining?: number
  quota_per_point: number
  quota_per_unit: number
  options?: Offer[]
  pending?: { intent: string }
  unavailable?: boolean
}
type Credit = { sequence: number; quota: number; watching: boolean }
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

/**
 * 展示充值金额、付款入口和实际入账。关闭页面只停止展示，后台会继续处理。
 * @param props.buyer 当前购买账号，未登录时不查询付款状态。
 * @param props.onCredit 服务端确认余额入账后的刷新操作，历史流水也会触发刷新。
 * @return 支付表单使用的档位、付款操作和反馈内容。
 */
export function useVibePayment({
  buyer,
  onCredit,
}: {
  buyer: number | undefined
  onCredit: () => Promise<void>
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const cache = useQueryClient()
  const wallet = useQuery({
    queryKey: ['vibe-points', buyer],
    enabled: !!buyer,
    gcTime: 0,
    retry: false,
    queryFn: async ({ signal }): Promise<Wallet> =>
      result(await api.post(endpoint, {}, { signal })),
  })
  const [link, setLink] = useState<Purchase | null>(null)
  const [notice, setNotice] = useState('')
  const [busy, setBusy] = useState(false)
  const locked = useRef(false)
  const w = wallet.data
  // 只轮询本地流水；付款回跳或用户继续使用 API 均不能作为到账信号。
  const credit = useQuery<Credit>({
    queryKey: ['vibe-credit', buyer],
    enabled: !!w && (w.enabled || !!w.pending),
    gcTime: 0,
    refetchInterval: (q) =>
      link || q.state.data?.watching || w?.pending ? 10000 : false,
    queryFn: async ({ signal }): Promise<Credit> =>
      result(await api.get(`${endpoint}/credit`, { signal })),
  })
  const seen = useRef<number | undefined>(undefined)
  useEffect(() => {
    const seq = credit.data?.sequence
    if (seq === undefined || seq === seen.current) return
    seen.current = seq
    // 首次查询也可能返回历史入账；统计按服务端流水递增判断，不能按下单或付款回跳判断。
    observeRetailProgress('vibe', buyer, seq)
    if (seq > 0) {
      void onCredit()
      void cache.invalidateQueries({
        queryKey: ['retail-wallet-history', buyer],
      })
    }
  }, [credit.data?.sequence, buyer, cache, onCredit])
  useEffect(() => {
    if (!link) return
    // 支付宝的链接失效时间使用北京时间；到时撤下二维码，已支付的款项仍由后台跟进。
    const expires = Date.parse(`${link.expire_time.replace(' ', 'T')}+08:00`)
    if (!Number.isFinite(expires)) return
    const timer = window.setTimeout(
      () => setLink(null),
      Math.min(2147483647, Math.max(0, expires - Date.now()))
    )
    return () => window.clearTimeout(timer)
  }, [link])
  const [selectedSKU, setSelectedSKU] = useState<string>()
  // 按按钮展示的到账面额排序；复制数组，避免改动查询缓存中的商品目录。
  const options = w?.enabled
    ? [...(w.options ?? [])].sort((a, b) => a.quota_amount - b.quota_amount)
    : []
  const offer =
    options.find((s) => s.sku_id === selectedSKU) ??
    options.find(
      (s) =>
        s.quota_amount * (w?.quota_per_point ?? 0) ===
        20 * (w?.quota_per_unit ?? 1)
    ) ??
    options[0]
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
      // 商品可能在确认前调价。刷新档位供用户重新核对，保留原意图用于重试。
      void wallet.refetch()
    } finally {
      locked.current = false
      setBusy(false)
    }
  }
  /** 点击付款才为选中的档位生成链接。未取得响应时保留原号，取得链接后下次独立购买可使用新号。 */
  async function buy() {
    if (!offer || !w || w.unavailable || link || !buyer) return
    const sku = offer.sku_id
    const key = `${base}buy:${sku}`
    const purchase = result<Purchase>(
      await api.post(`${endpoint}/purchase`, {
        sku_id: sku,
        intent: intent(key),
        price: offer.price,
        points: offer.quota_amount,
        rate: w.quota_per_point,
      })
    )
    setLink(purchase)
    sessionStorage.removeItem(key)
  }
  const rate = w?.quota_per_unit ? w.quota_per_point / w.quota_per_unit : 0
  return {
    options,
    offer,
    rate,
    setSelectedSKU,
    loading: wallet.isLoading,
    unavailable: wallet.isError || !w?.enabled || w.unavailable || !offer,
    busy,
    pay: () => act(buy),
    feedback: (
      <>
        {!!credit.data?.quota && !!w?.quota_per_unit && (
          <p role='status'>
            {t('Last top-up credited')} · ¥
            {(credit.data.quota / w.quota_per_unit).toLocaleString(locale, {
              maximumFractionDigits: 8,
            })}
          </p>
        )}
        {notice && <p role='alert'>{t(notice)}</p>}
        {link && (
          <Dialog
            open
            onOpenChange={(open) => {
              if (!open) setLink(null)
            }}
          >
            <DialogContent className='sm:max-w-sm'>
              <DialogTitle>{t('Pay with Alipay')}</DialogTitle>
              <DialogDescription>
                {t('Your balance is credited automatically after payment.')}
              </DialogDescription>
              {/* 上游返回的是码图本身；手机直接打开同一笔购买链接。 */}
              <img
                className='mx-auto'
                src={link.purchase_qr_code}
                width={192}
                height={192}
                alt={t('Open Alipay')}
                referrerPolicy='no-referrer'
              />
              <a className='text-center underline' href={link.purchase_url}>
                {t('Open Alipay')}
              </a>
              <p className='text-center text-xs'>
                {t('Expires at')} {link.expire_time} (UTC+8)
              </p>
            </DialogContent>
          </Dialog>
        )}
      </>
    ),
  }
}
