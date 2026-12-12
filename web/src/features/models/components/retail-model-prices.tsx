import { Link } from '@tanstack/react-router'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { RetailModelCard } from '@/features/pricing/components/retail-model-card'
import { availableRetailTiers } from '@/features/pricing/lib/retail-tiers'

import type { GroupOffer, useModelPriceSource } from '../use-model-price-source'

/** 提供唯一的零售价表编辑入口，沿用原有预览、确认与版本冲突检查。 */
export function RetailPricingLink() {
  const { t } = useTranslation()
  return (
    <Button
      size='sm'
      variant='outline'
      render={<Link to='/groups' search={{ tab: 'rates' }} hash='pricing' />}
    >
      {t('Automatic pricing')}
    </Button>
  )
}

/** 显示广场默认上下文的基价，分组存在差异时不把任一分组当作全站价。
 * @param props 同一调用模型的公开报价；未公开不代表后台没有配置价格。
 * @return 模型行内摘要，保留服务端金额字符串的精度和币种。
 */
export function RetailPriceSummary(props: { rows?: GroupOffer[] }) {
  const { t } = useTranslation()
  const rows = props.rows
  if (!rows?.length) {
    return <span className='text-muted-foreground'>{t('No public quote')}</span>
  }
  const first = rows[0].model
  const base = first.base_price
  const tier = base?.tiers.find((item) => item.up_to === first.tiers[0]?.up_to)
  // 不能用分组售价反推官网价，也不能拿另一档的单价补缺。
  const tierCount = availableRetailTiers(first).length
  if (
    first.video ||
    !base ||
    !tier ||
    rows.some(
      ({ model }) =>
        model.tiers[0]?.up_to !== first.tiers[0]?.up_to ||
        availableRetailTiers(model).length !== tierCount ||
        model.base_price?.currency !== base.currency ||
        model.base_price?.official !== base.official ||
        model.base_price.tiers.length !== base.tiers.length ||
        model.base_price.tiers.some(
          (item, i) =>
            item.up_to !== base.tiers[i].up_to ||
            item.prices.input !== base.tiers[i].prices.input ||
            item.prices.output !== base.tiers[i].prices.output
        )
    )
  ) {
    return <span>{t('View group prices')}</span>
  }
  const symbol = base.currency === 'USD' ? '$' : '¥'
  return (
    <span className='flex min-w-0 flex-col gap-1 text-xs tabular-nums'>
      <span className='flex flex-wrap gap-x-4'>
        <span>
          {t('Input')}{' '}
          <strong>
            {symbol}
            {tier.prices.input}
          </strong>
        </span>
        <span>
          {t('Output')}{' '}
          <strong>
            {symbol}
            {tier.prices.output}
          </strong>
        </span>
      </span>
      <span className='text-muted-foreground whitespace-normal'>
        {base.official ? t('Official price') : t('Base Price')} ·{' '}
        {t('Per million tokens')}
        {tierCount > 1 && ` · ${t('{{count}} tiers', { count: tierCount })}`}
      </span>
    </span>
  )
}

/** 逐组复用广场卡片，保留各自的分时、上下文阶梯和视频计价单位。
 * @param props 当前已保存的具体模型名，不能使用未提交的元数据草稿。
 * @return 按广场顺序排列的报价，或明确的空态和错误提示。
 */
export function RetailPriceDetails(props: {
  modelName: string
  source: ReturnType<typeof useModelPriceSource>
  canEdit: boolean
}) {
  const { t } = useTranslation()
  const { catalog, offers, failed } = props.source
  if (failed) {
    return (
      <ErrorState
        title={t('Unable to load retail pricing')}
        onRetry={() => void props.source.retry()}
      />
    )
  }
  if (!offers) return <LoadingState inline message={t('Loading...')} />
  const rows = offers.get(props.modelName)
  return (
    <div className='min-h-0 flex-1 space-y-4 overflow-y-auto p-4'>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <div className='text-muted-foreground text-sm'>
          {t('Model catalog')} · {t('Price version')} {catalog.data?.version}
        </div>
        {props.canEdit && <RetailPricingLink />}
      </div>
      {!catalog.data?.enabled && (
        <p role='status'>{t('New priced requests are currently paused')}</p>
      )}
      {!rows?.length && <p role='status'>{t('No public quote')}</p>}
      <div className='grid gap-4 lg:grid-cols-2'>
        {rows?.map(({ group, name, model }) => (
          <section key={group} aria-label={name} className='min-w-0 space-y-2'>
            <h3 className='flex flex-wrap items-baseline gap-2 font-semibold break-all'>
              {name}
              {model.sale_factor && (
                <span className='text-muted-foreground text-xs font-normal'>
                  {t('Effective sale factor')} ×{model.sale_factor}
                </span>
              )}
            </h3>
            <RetailModelCard model={model} />
          </section>
        ))}
      </div>
    </div>
  )
}
