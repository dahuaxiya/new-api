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
import { useNavigate } from '@tanstack/react-router'
import { Fingerprint, Layers2 } from 'lucide-react'
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { cn } from '@/lib/utils'

import { isRetailLog } from '../lib/log-billing'
import type { LogOtherData } from '../types'
import { RetailLogGroup, recordedGroupFactor } from './retail-log-group'

/**
 * 点击日志中记录的值时只替换对应条件，保留用户选择的其他条件。
 * @param props field 和 value 对应列表接口的真实筛选字段，children 可显示昵称或缩略文本。
 * @return 可用键盘操作的快捷筛选按钮。
 */
export function LogFilterValue(props: {
  field: 'username' | 'group' | 'sessionId'
  value: string
  createdAt: number
  label: string
  children?: ReactNode
  className?: string
  onSelect?: () => void
}) {
  const navigate = useNavigate({ from: '/usage-logs/$section' })
  return (
    <Button
      type='button'
      size='xs'
      variant='ghost'
      title={props.label}
      aria-label={props.label}
      className={cn(
        'h-auto min-w-0 max-w-full shrink justify-start self-start text-left',
        props.field === 'username' &&
          'text-foreground hover:text-primary decoration-primary/40 rounded-sm px-0.5 font-semibold underline decoration-dotted underline-offset-4 hover:bg-transparent hover:decoration-solid',
        props.className
      )}
      onClick={(event) => {
        event.stopPropagation()
        void navigate({
          search: (previous) => {
            // 单笔定位与按字段浏览冲突；没有显式日期时保留原始日志所在日，防止跳回今天。
            const useLogDay =
              (previous.requestId || previous.upstreamRequestId) &&
              previous.startTime == null &&
              previous.endTime == null
            const day = new Date(props.createdAt * 1000)
            return {
              ...previous,
              [props.field]: props.value,
              page: 1,
              requestId: undefined,
              upstreamRequestId: undefined,
              ...(useLogDay
                ? {
                    startTime: day.setHours(0, 0, 0, 0),
                    endTime: day.setHours(23, 59, 59, 999),
                  }
                : {}),
            }
          },
        })
        props.onSelect?.()
      }}
    >
      {props.field === 'username' ? (
        <span className='truncate'>{props.children ?? props.value}</span>
      ) : (
        (props.children ?? props.value)
      )}
    </Button>
  )
}

/**
 * 在列表和详情展示可精确定位的分组或会话值；脱敏时不生成带原值的按钮。
 * @param props value 必须来自日志主字段，历史备注里的分组仅能作为静态文本单独展示。
 * @return 筛选入口、脱敏占位或空值。
 */
export function LogMetadataFilter(props: {
  field: 'group' | 'sessionId'
  other?: LogOtherData | null
  value?: string
  createdAt: number
  visible: boolean
  inlineLabel?: boolean
  onSelect?: () => void
}) {
  const { t } = useTranslation()
  if (!props.value) return null
  if (!props.visible) return <span>••••</span>
  const fieldLabel = props.field === 'group' ? t('Group') : t('Session ID')
  const Icon = props.field === 'group' ? Layers2 : Fingerprint
  return (
    <LogFilterValue
      {...props}
      value={props.value}
      label={`${t('Filter')}: ${fieldLabel}: ${props.value}`}
      className={cn(
        'text-muted-foreground hover:text-primary hover:bg-primary/10 gap-1.5 px-1.5 py-0.5 text-xs',
        props.inlineLabel
          ? 'bg-muted/60 w-fit max-sm:min-h-8'
          : 'h-auto items-baseline whitespace-normal'
      )}
    >
      {props.field === 'group' && isRetailLog(props.other ?? null) ? (
        <RetailLogGroup
          name={props.value}
          factor={recordedGroupFactor(props.other ?? null)}
        />
      ) : (
        <>
          <Icon aria-hidden='true' className='size-3 self-center' />
          <span
            className={cn(
              props.inlineLabel ? 'truncate' : 'break-all',
              props.field === 'sessionId' && 'font-mono'
            )}
          >
            {props.value}
          </span>
        </>
      )}
    </LogFilterValue>
  )
}
