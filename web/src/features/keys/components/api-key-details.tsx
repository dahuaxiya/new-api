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
import { ChevronDown } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Popover,
  PopoverContent,
  PopoverTitle,
  PopoverTrigger,
} from '@/components/ui/popover'
import { toIntlLocale } from '@/i18n/languages'

import { API_KEY_STATUSES } from '../constants'
import type { ApiKey } from '../types'
import { ApiKeyUsedAmount } from './api-key-quota-cell'
import { ApiKeyTimestampCell } from './api-key-timestamp-cell'

/** 同一密钥的附加信息按需展开。列表已有足够的数据，打开详情无需读取完整密钥。
 * @param props 当前密钥及列表统一使用的时钟。
 * @return 支持键盘、触摸和减少动态效果的详情按钮与浮层。
 */
export function ApiKeyDetails({
  apiKey,
  now,
  nameTrigger = false,
}: {
  apiKey: ApiKey
  now: number
  nameTrigger?: boolean
}) {
  const { t, i18n } = useTranslation()
  const shared = {
    now,
    format: 'absolute' as const,
    locale: toIntlLocale(i18n.resolvedLanguage || i18n.language),
    justNowLabel: t('Just now'),
  }
  const models = apiKey.model_limits_enabled
    ? (apiKey.model_limits || '')
        .split(',')
        .map((m) => m.trim())
        .filter(Boolean)
    : []
  const ips = (apiKey.allow_ips || '').split(/\s+/).filter(Boolean)
  return (
    <Popover>
      <PopoverTrigger
        render={
          <Button
            variant='ghost'
            size='sm'
            aria-label={
              nameTrigger ? `${t('Details')}: ${apiKey.name}` : undefined
            }
            className={
              nameTrigger
                ? 'group max-w-full min-w-0 justify-start gap-1 px-0 font-medium'
                : 'group text-muted-foreground hover:text-foreground -ms-2 h-8 gap-1 px-2 text-xs font-normal'
            }
          />
        }
      >
        {nameTrigger ? (
          <span className='truncate'>{apiKey.name}</span>
        ) : (
          t('Details')
        )}
        <ChevronDown
          aria-hidden
          className='size-3 transition-transform duration-150 group-aria-expanded:rotate-180 motion-reduce:transition-none'
        />
      </PopoverTrigger>
      <PopoverContent
        align='start'
        className='max-h-[min(70dvh,30rem)] w-80 max-w-[calc(100vw-2rem)] gap-3 overflow-y-auto rounded-xl p-4 motion-reduce:animate-none'
      >
        <PopoverTitle className='break-all'>{apiKey.name}</PopoverTitle>
        <dl className='[&>dt]:text-muted-foreground grid grid-cols-[auto_minmax(0,1fr)] items-baseline gap-x-4 gap-y-2.5 border-t pt-3 text-xs [&>dd]:text-end'>
          {apiKey.service_mode === 'retail' && (
            <>
              <dt>{t('Billing')}</dt>
              <dd>{t('Pay as you go API')}</dd>
            </>
          )}
          <dt>{t('Total usage')}</dt>
          <dd>
            <ApiKeyUsedAmount apiKey={apiKey} exact />
          </dd>
          {apiKey.service_mode === 'retail' && (
            <>
              <dt>{t('Spending limit')}</dt>
              <dd>
                {apiKey.unlimited_quota ? (
                  t('Unlimited')
                ) : (
                  <ApiKeyUsedAmount
                    apiKey={apiKey}
                    amount={apiKey.used_quota + apiKey.remain_quota}
                    exact
                  />
                )}
              </dd>
              {!apiKey.unlimited_quota && (
                <>
                  <dt>{t('Remaining')}</dt>
                  <dd>
                    <ApiKeyUsedAmount
                      apiKey={apiKey}
                      amount={apiKey.remain_quota}
                      exact
                    />
                  </dd>
                </>
              )}
            </>
          )}
          {nameTrigger && (
            <>
              <dt>{t('Status')}</dt>
              <dd>{t(API_KEY_STATUSES[apiKey.status]?.label ?? 'Unknown')}</dd>
              <dt>{t('Last Used')}</dt>
              <dd>
                <ApiKeyTimestampCell
                  {...shared}
                  timestamp={apiKey.accessed_time}
                />
              </dd>
            </>
          )}
          <dt>{t('Created')}</dt>
          <dd>
            <ApiKeyTimestampCell {...shared} timestamp={apiKey.created_time} />
          </dd>
          <dt>{t('Expires')}</dt>
          <dd>
            {apiKey.expired_time === -1 ? (
              t('Never')
            ) : (
              <ApiKeyTimestampCell
                {...shared}
                timestamp={apiKey.expired_time}
              />
            )}
          </dd>
          <dt>{t('Models')}</dt>
          <dd className='break-all'>
            {models.length
              ? [...new Set(models)].map((value) => (
                  <div key={value}>{value}</div>
                ))
              : t('Unlimited')}
          </dd>
          <dt>{t('IP Restriction')}</dt>
          <dd className='font-mono break-all'>
            {ips.length
              ? [...new Set(ips)].map((value) => <div key={value}>{value}</div>)
              : t('No restriction')}
          </dd>
        </dl>
      </PopoverContent>
    </Popover>
  )
}
