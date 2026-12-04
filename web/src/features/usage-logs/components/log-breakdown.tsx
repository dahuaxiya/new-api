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
import { ChevronDown, Info, ReceiptText } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import {
  Popover,
  PopoverContent,
  PopoverTitle,
  PopoverTrigger,
} from '@/components/ui/popover'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatLogMoney, formatUsageLogQuota } from '@/lib/format'

import type { UsageLog } from '../data/schema'
import { getTieredBillingSummary, isViolationFeeLog } from '../lib/format'
import {
  isRetailLog,
  logInputContext,
  recordedSettlement,
} from '../lib/log-billing'
import type { LogOtherData } from '../types'

/** 列表的两个入口共用浮层。鼠标悬停和触屏点击都能查看，展开时才生成明细。 */
export function LogBreakdown({
  log,
  other,
  kind,
}: {
  log: UsageLog
  other: LogOtherData | null
  kind: 'tokens' | 'cost'
}) {
  const { t } = useTranslation()
  const title = kind === 'cost' ? t('Cost breakdown') : t('Token Breakdown')
  const sale = kind === 'cost' && other?.retail_currency === 'CNY'
  return (
    <Popover>
      <PopoverTrigger
        openOnHover
        delay={180}
        closeDelay={150}
        type='button'
        aria-label={title}
        className='text-muted-foreground hover:text-primary hover:bg-accent inline-grid size-6 shrink-0 place-items-center rounded focus-visible:outline-2'
      >
        <Info size={14} aria-hidden />
      </PopoverTrigger>
      <PopoverContent
        collisionPadding={12}
        className='border-border bg-popover max-h-[70dvh] w-max max-w-[min(26rem,calc(100vw-1.5rem))] overflow-y-auto rounded-2xl p-0 shadow-md'
      >
        <PopoverTitle className='border-border flex items-center gap-2 border-b px-4 py-3 text-sm font-semibold'>
          {sale ? (
            <ReceiptText
              aria-hidden
              className='bg-primary/10 text-primary size-8 shrink-0 rounded-lg p-1.5'
            />
          ) : (
            <span aria-hidden className='bg-primary h-3.5 w-0.5 rounded-full' />
          )}
          <span className='min-w-0'>
            {title}
            {sale && (
              <small className='text-muted-foreground block truncate text-[11px] font-normal'>
                {log.model_name}
              </small>
            )}
          </span>
          {sale && (
            <small className='text-muted-foreground ms-auto text-[11px] font-normal'>
              CNY
            </small>
          )}
        </PopoverTitle>
        <BreakdownRows log={log} other={other} kind={kind} />
      </PopoverContent>
    </Popover>
  )
}

/** 费用以日志为准；只有旧日志的用量与单价可解释时才列出分项，不用当前售价补历史记录。 */
export function BreakdownRows({
  log,
  other,
  kind,
}: {
  log: UsageLog
  other: LogOtherData | null
  kind: 'tokens' | 'cost'
}) {
  const { t, i18n } = useTranslation()
  const number = (n: number) => formatNumber(n, toIntlLocale(i18n.language))
  const baseContext = logInputContext(log, other)
  const read = other?.cache_tokens ?? 0
  const split5 = other?.cache_creation_tokens_5m ?? 0,
    split1 = other?.cache_creation_tokens_1h ?? 0
  const write = other?.cache_creation_tokens ?? 0
  const write5 = split5 || split1 ? split5 : write
  const writes = Math.max(write, write5 + split1)
  // 分时写入只覆盖部分缓存时，Claude 的完整输入还包含未分档的写入量。
  const separateCache =
    other?.usage_semantic === 'anthropic' ||
    (!other?.usage_semantic && other?.claude === true)
  const context =
    separateCache && baseContext != null
      ? log.prompt_tokens + read + writes
      : baseContext
  const plain = context == null ? null : context - read - writes
  const labels = [
    t('Uncached input'),
    t('Output'),
    t('Cache Read'),
    t('Cache Write (5m)'),
    t('Cache Write (1h)'),
  ]
  const keys = [
    'input',
    'output',
    'cache_read',
    'cache_write',
    'cache_write_1h',
  ] as const
  const rows: Array<[string, string]> = []
  let note = ''
  const settled = recordedSettlement(other)
  const usd = (amount: number) => formatLogMoney(amount, '$')
  const validMoney = (v: unknown): v is string =>
    typeof v === 'string' && /^\d{1,18}(?:\.\d{1,18})?$/.test(v)
  const quota =
    other?.billing_source === 'subscription'
      ? (other.subscription_consumed ?? log.quota)
      : log.quota
  if (kind === 'tokens') {
    // OpenAI 输入包含缓存，Claude 输入不含缓存。同一条记录只用一种口径求总数。
    rows.push(
      [
        plain != null && plain >= 0 ? t('Uncached input') : t('Input Tokens'),
        number(plain != null && plain >= 0 ? plain : log.prompt_tokens),
      ],
      [t('Output Tokens'), number(log.completion_tokens)]
    )
    if (read > 0) rows.push([labels[2], number(read)])
    if (write5 > 0) {
      rows.push([
        split5 || split1 ? labels[3] : t('Cache Write'),
        number(write5),
      ])
    }
    if (split1 > 0) rows.push([labels[4], number(split1)])
    if (writes > write5 + split1) {
      rows.push([t('Other cache writes'), number(writes - write5 - split1)])
    }
    if (context != null) {
      rows.push([t('Total Tokens'), number(context + log.completion_tokens)])
    }
  } else if (other?.retail_billing_status === 'pending_review') {
    note = t('Settlement pending review')
  } else if (isRetailLog(other)) {
    const receipt = other?.retail_charge_breakdown
    const costs: Array<[string, string, string]> = []
    const rates: Array<[string, string]> = []
    const tiers = Array.isArray(other?.retail_sale_prices)
      ? other.retail_sale_prices
      : []
    const len = receipt?.context ?? context
    // 新收据来自已成功的文本结算，超过最后一档时结算沿用末档；旧日志不能推断该条件。
    const tier =
      len == null
        ? undefined
        : (tiers.find((x) => x && len <= x.up_to) ??
          (receipt ? tiers.at(-1) : undefined))
    const counts = receipt
      ? keys.map((k) => receipt[k])
      : [plain, log.completion_tokens, read, write5, split1]
    if (!receipt) {
      note = t(
        'Historical estimate from recorded usage; the recorded charge is authoritative.'
      )
    }
    if (
      other?.retail_currency === 'CNY' &&
      tier &&
      counts.every((n) => n != null && Number.isSafeInteger(n) && n >= 0)
    ) {
      keys.forEach((k, i) => {
        const n = counts[i],
          unit = tier.prices?.[k]
        if (n != null && n > 0 && validMoney(unit)) {
          const amount = `¥${decimalProduct(n, unit, 6)}`
          costs.push([labels[i], number(n), amount])
          if (i < 2) {
            rates.push([
              i === 0 ? t('Input price') : t('Output price'),
              receiptUnitPrice(unit),
            ])
          }
          rows.push([
            labels[i],
            `${number(n)} × ${receiptUnitPrice(unit)}/M → ${amount}`,
          ])
        }
      })
    }
    if (receipt) {
      if (validMoney(receipt.token_cny)) {
        rows.push([t('Token subtotal'), `¥${receipt.token_cny}`])
      }
      for (const [label, item] of [
        [t('Web Search'), receipt.search],
        [t('Image Generation'), receipt.image],
      ] as const) {
        if (item && validMoney(item.unit) && validMoney(item.amount)) {
          // 工具费用以收据为准，概览不再用基础价和倍率重算一次。
          costs.push([
            label,
            `${number(item.count)} ${t('times')}`,
            `¥${item.amount}`,
          ])
          if (item === receipt.search) {
            // 旧收据只有成交单价。不能把它当基础价再次乘倍率。
            const { base_unit, sale_factor } = receipt.search
            if (
              validMoney(base_unit) &&
              typeof sale_factor === 'string' &&
              /^\d+(?:\.\d+)?$/.test(sale_factor)
            ) {
              rows.push([
                t('Search base price × sale multiplier'),
                `${receiptUnitPrice(base_unit)} × ${trimFactorZeros(sale_factor)} → ${receiptUnitPrice(item.unit)}`,
              ])
            } else {
              rows.push([t('Search sale multiplier'), t('Not recorded')])
            }
          }
          rows.push([
            label,
            `${number(item.count)} × ${receiptUnitPrice(item.unit)} → ¥${item.amount}`,
          ])
        }
      }
    }
    if (!rows.length) note = t('Itemized charges were not recorded.')
    // 旧搜索收据保存的是同一报价的销售倍率；更早的记录不能从当前分组或采购价反推。
    const rawFactor = receipt?.sale_factor ?? receipt?.search?.sale_factor
    const factor = validMoney(rawFactor)
      ? trimFactorZeros(rawFactor)
      : undefined
    const hasFactor = validMoney(factor) && /[1-9]/.test(factor)
    // 只有已实扣的零售收据走简版；待核账、订阅和历史估算继续显示原来的状态说明。
    if (settled !== undefined && receipt && costs.length) {
      return (
        <RetailCostSummary
          usage={
            Number.isSafeInteger(receipt.context) &&
            receipt.context >= 0 &&
            Number.isSafeInteger(receipt.output) &&
            receipt.output >= 0
              ? [
                  number(receipt.context + receipt.output),
                  number(receipt.context),
                  number(receipt.output),
                ]
              : undefined
          }
          costs={costs}
          rates={rates}
          factor={hasFactor ? factor : undefined}
          settled={settled}
          original={
            validMoney(receipt.original_cny)
              ? `¥${receipt.original_cny}`
              : undefined
          }
          formulas={rows}
        />
      )
    }
    if (hasFactor) {
      rows.unshift([
        t('Group multiplier (included in unit prices)'),
        `${shortReceiptFactor(factor)}×`,
      ])
    } else {
      rows.unshift([t('Group Ratio'), t('Not recorded')])
    }
    if (validMoney(receipt?.original_cny)) {
      rows.push([t('Original cost'), `¥${receipt.original_cny}`])
    }
    if (settled !== undefined) rows.push([t('Settled amount (CNY)'), settled])
  } else if (other && !isViolationFeeLog(other)) {
    let subtotal = 0
    let allPriced = true
    const ratio =
      other.user_group_ratio != null && other.user_group_ratio !== -1
        ? other.user_group_ratio
        : other.group_ratio
    const base = other.model_ratio == null ? null : other.model_ratio * 2
    // 处理有明确历史单位的旧计费模式。动态表达式、多模态和附加费不能套用普通文本公式。
    if (other.billing_mode === 'tiered_expr') {
      allPriced = false
      const summary = getTieredBillingSummary(other)
      if (other.matched_tier) rows.push([t('Matched Tier'), other.matched_tier])
      for (const entry of summary?.priceEntries ?? []) {
        rows.push([
          t(entry.shortLabel),
          `${usd(Number(entry.price))}/${entry.unit ? t(entry.unit) : 'M'}`,
        ])
      }
      note = t('See billing details for the recorded pricing rule.')
    } else if (other.model_price != null && other.model_price > 0) {
      subtotal = other.model_price
      rows.push([t('Per-call'), `1 × ${usd(other.model_price)}`])
    } else if (
      base != null &&
      plain != null &&
      plain >= 0 &&
      !other.audio &&
      !other.ws &&
      !other.image &&
      !other.audio_input_seperate_price
    ) {
      const counts = [plain, log.completion_tokens, read, write5, split1]
      const factors = [
        1,
        other.completion_ratio,
        other.cache_ratio,
        split5 ? other.cache_creation_ratio_5m : other.cache_creation_ratio,
        other.cache_creation_ratio_1h,
      ]
      counts.forEach((n, i) => {
        const f = factors[i]
        if (n > 0 && (f == null || !Number.isFinite(f) || f < 0)) {
          allPriced = false
        }
        if (n > 0 && f != null && Number.isFinite(f) && f >= 0) {
          const price = base * f
          subtotal += (n * price) / 1e6
          rows.push([
            labels[i],
            `${number(n)} × ${usd(price)}/M → ${usd((price * n) / 1e6)}`,
          ])
        }
      })
    } else allPriced = false
    for (const tool of Array.isArray(other.tool_surcharges)
      ? other.tool_surcharges
      : []) {
      if (tool && Number.isFinite(tool.price) && tool.count > 0) {
        subtotal += (tool.count * tool.price) / 1000
        rows.push([
          tool.name,
          `${number(tool.count)} × ${usd(tool.price)}/1,000 → ${usd((tool.count * tool.price) / 1000)}`,
        ])
      }
    }
    // 未知价格、特殊模态或未按项保存的附加费不能参与完整小计。
    if (
      allPriced &&
      rows.length &&
      writes === write5 + split1 &&
      !other.image &&
      !other.ws &&
      !other.audio &&
      !other.audio_input_seperate_price &&
      !other.image_generation_call &&
      !(other.web_search && !other.tool_surcharges?.length) &&
      !(other.file_search && !other.tool_surcharges?.length) &&
      ratio != null &&
      Number.isFinite(ratio) &&
      ratio >= 0
    ) {
      rows.push([
        t('Subtotal × billing multiplier'),
        `${usd(subtotal)} × ${ratio} → ${usd(subtotal * ratio)}`,
      ])
    }
    if (!rows.length) note = t('Itemized charges were not recorded.')
    if (ratio != null) rows.push([t('Group Ratio'), `${ratio}×`])
  } else note = t('Itemized charges were not recorded.')
  if (
    kind === 'cost' &&
    other?.retail_billing_status !== 'pending_review' &&
    settled === undefined
  ) {
    rows.push([
      other?.billing_source === 'subscription'
        ? t('Subscription')
        : t('Total Cost'),
      formatUsageLogQuota(quota),
    ])
  }
  if (other?.billing_source === 'hosting' && kind === 'cost') {
    note = t('No balance deduction')
  }
  return (
    <div className='space-y-2 px-4 pt-3 pb-4 text-xs'>
      {note && <p className='text-muted-foreground'>{note}</p>}
      <dl className='space-y-2.5'>
        {rows.map(([label, value]) => (
          <div
            key={`${label}-${value}`}
            className='last:text-primary flex items-baseline justify-between gap-4 last:border-t last:pt-2 last:font-semibold'
          >
            <dt className='text-muted-foreground'>{label}</dt>
            <dd className='text-right font-medium [overflow-wrap:anywhere] tabular-nums'>
              {value}
            </dd>
          </div>
        ))}
      </dl>
      {kind === 'cost' && settled !== undefined && (
        <p className='text-muted-foreground mt-3 text-[11px]'>
          {t('Settlement amounts are shown exactly as recorded.')}
        </p>
      )}
    </div>
  )
}

/** 默认只列本笔费用、成交单价和实扣；展开才展示核算所需的计数与逐项算式。
 * @param props 从同一收据生成的分项、算式和实扣；缺失倍率不得按当前价格推算。
 * @return 与日志详情共用同一份金额数据的费用浮层内容。
 */
function RetailCostSummary(props: {
  usage?: [string, string, string]
  costs: Array<[string, string, string]>
  rates: Array<[string, string]>
  original?: string
  factor?: string
  settled: string
  formulas: Array<[string, string]>
}) {
  const { t } = useTranslation()
  return (
    <div className='w-[min(23rem,calc(100vw-2rem))] px-4 pt-3 text-xs tabular-nums'>
      {props.usage && (
        <div className='mb-3'>
          <span className='text-muted-foreground'>{t('Total Tokens')}</span>{' '}
          <strong className='ms-1 text-[22px] tracking-tight'>
            {props.usage[0]}
          </strong>
          <p className='text-muted-foreground text-[11px]'>
            {t('Input including cache')}: {props.usage[1]} · {t('Output')}:{' '}
            {props.usage[2]}
          </p>
        </div>
      )}
      <table className='w-full text-right text-[13px] [&_td]:px-1.5 [&_td]:py-1 [&_th]:px-1.5 [&_th]:py-1 [&_th]:font-medium'>
        <thead className='bg-muted text-muted-foreground text-[11px]'>
          <tr>
            <th className='text-left'>{t('Items')}</th>
            <th>{t('Usage')}</th>
            <th>{t('Discounted cost')}</th>
          </tr>
        </thead>
        <tbody>
          {props.costs.map(([label, count, amount]) => (
            <tr key={label}>
              <td className='text-left'>{label}</td>
              <td className='text-muted-foreground'>{count}</td>
              <td className='font-semibold break-all'>{amount}</td>
            </tr>
          ))}
        </tbody>
      </table>
      {props.rates.length > 0 && (
        <div className='bg-muted/65 mt-2 grid grid-cols-2 gap-x-3 rounded-lg px-2.5 py-2'>
          {props.rates.map(([label, value]) => (
            <div key={label} className='flex flex-wrap justify-between gap-x-1'>
              <span className='text-muted-foreground'>{label}</span>
              <b className='font-medium'>{value}</b>
            </div>
          ))}
          <small className='text-muted-foreground col-span-2'>
            {t('Discounted price per million tokens')}
          </small>
        </div>
      )}
      <dl className='mt-3 space-y-1 border-t border-dashed pt-2 text-[13px]'>
        <div className='flex justify-between gap-4'>
          <dt className='text-muted-foreground'>{t('Original cost')}</dt>
          <dd>{props.original ?? t('Not recorded')}</dd>
        </div>
        <div className='flex justify-between gap-4'>
          <dt className='text-muted-foreground'>{t('Multiplier')}</dt>
          <dd>
            {props.factor
              ? `${shortReceiptFactor(props.factor)}×`
              : t('Not recorded')}
          </dd>
        </div>
        <div className='flex justify-between gap-4 text-sm font-semibold'>
          <dt>{t('Actual charge')}</dt>
          <dd className='text-primary text-[22px] tracking-tight break-all'>
            {props.settled}
          </dd>
        </div>
      </dl>
      <Collapsible className='mt-2'>
        <CollapsibleTrigger className='text-muted-foreground hover:text-foreground group flex min-h-11 w-full items-center justify-between gap-1 border-t text-xs'>
          <span>{t('View calculation')}</span>
          <ChevronDown
            aria-hidden
            className='size-3 group-aria-expanded:rotate-180 motion-safe:transition-transform'
          />
        </CollapsibleTrigger>
        <CollapsibleContent>
          <dl className='mt-1 space-y-1.5 border-t py-2'>
            {props.factor && (
              <div className='flex justify-between gap-3'>
                <dt className='text-muted-foreground'>
                  {t('Group multiplier (included in unit prices)')}
                </dt>
                <dd>{props.factor}×</dd>
              </div>
            )}
            {props.formulas.map(([label, value]) => (
              <div key={label} className='flex justify-between gap-3'>
                <dt className='text-muted-foreground'>{label}</dt>
                <dd className='text-right [overflow-wrap:anywhere]'>{value}</dd>
              </div>
            ))}
          </dl>
        </CollapsibleContent>
      </Collapsible>
    </div>
  )
}

/** 历史收据的概览也只显示最多三位；完整算式仍须用原倍率才能复核原账。
 * @param raw 已校验的十进制倍率文本，不经过浮点转换。
 * @return 千分位四舍五入后的有效数字。
 */
function shortReceiptFactor(raw: string): string {
  const [whole, fraction = ''] = raw.split('.')
  if (fraction.length <= 3) return trimFactorZeros(raw)
  const mills =
    BigInt(whole + fraction.slice(0, 3)) + (fraction[3] >= '5' ? 1n : 0n)
  return trimFactorZeros(
    `${mills / 1000n}.${String(mills % 1000n).padStart(3, '0')}`
  )
}

/** 去除历史倍率的小数尾零；旧收据的算式仍显示实际参与计费的有效数字。
 * @param raw 已校验的非负十进制倍率。
 * @return 不补零、不改变历史价格的倍率文本。
 */
function trimFactorZeros(raw: string): string {
  return raw.includes('.') ? raw.replace(/0+$/, '').replace(/\.$/, '') : raw
}

/** 格式化已验证的收据单价：常规单价补足三位，更精细的单价保留有效位，使算式可复算。
 * @param unit 收据中非负的十进制单价，不接受科学计数法。
 * @return 带人民币符号的单价；不经过浮点转换或舍入。
 */
function receiptUnitPrice(unit: string): string {
  const [whole, fraction = ''] = unit.split('.')
  return `¥${whole}.${fraction.replace(/0+$/, '').padEnd(3, '0')}`
}

/** 十进制单价以字符串保存；移动小数点即可得到每百万 Token 的精确小计，避免浮点尾差。 */
function decimalProduct(count: number, unit: string, scale: number): string {
  const [whole, fraction = ''] = unit.split('.')
  const digits = (BigInt(count) * BigInt(whole + fraction))
    .toString()
    .padStart(fraction.length + scale + 1, '0')
  const cut = digits.length - fraction.length - scale
  return (
    `${digits.slice(0, cut)}.${digits.slice(cut)}`.replace(/\.?0+$/, '') || '0'
  )
}
