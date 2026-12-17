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
import { Search, X } from 'lucide-react'
import { useMemo, useRef, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import {
  Combobox,
  ComboboxContent,
  ComboboxInput,
  ComboboxItem,
  ComboboxList,
} from '@/components/ui/combobox'
import { InputGroupAddon, InputGroupButton } from '@/components/ui/input-group'
import { cn } from '@/lib/utils'

interface LogsFilterComboboxProps {
  label: string
  value: string
  options: readonly string[]
  /** 服务端已过滤的选项用独立键标识；null 表示还在输入，未传时沿用本地文本匹配。 */
  remoteSelection?: string | null
  renderOption?: (name: string) => ReactNode
  emptyText: string
  loading?: boolean
  masked?: boolean
  onChange: (value: string) => void
  onSelect?: (value: string) => void
  maxLength?: number
  onSearch: (value: string) => void
}

/**
 * 普通日志选项只更新草稿；传入 onSelect 的页面可以在选中或清空后直接提交。
 * @param props value 是可编辑草稿，候选匹配不修改实际提交的值和大小写。
 * @return 与桌面和手机抽屉共用的筛选输入框。
 */
export function LogsFilterCombobox(props: LogsFilterComboboxProps) {
  const { t } = useTranslation()
  const anchor = useRef<HTMLDivElement>(null)
  const input = useRef<HTMLInputElement>(null)
  const [open, setOpen] = useState(false)
  const [edited, setEdited] = useState(false)
  // 远程候选的键不一定包含搜索词，不能再按键过滤或用键替代可读名称。
  const remote = props.remoteSelection !== undefined
  const query = edited && !remote ? props.value.trim().toLowerCase() : ''
  const matches = useMemo(() => {
    if (!query) return props.options
    // 输入时把精确匹配和前缀匹配放在前面，仍允许按模型名中间片段查找。
    const prefix: string[] = []
    const contains: string[] = []
    const terms = query.split(/\s+/)
    let exact: string | undefined
    for (const name of props.options) {
      const normalized = name.toLowerCase()
      if (name === props.value.trim()) {
        exact = name
      } else if (normalized.startsWith(query)) {
        prefix.push(name)
      } else if (terms.every((term) => normalized.includes(term))) {
        contains.push(name)
      }
    }
    return exact ? [exact, ...prefix, ...contains] : [...prefix, ...contains]
  }, [props.options, props.value, query])
  const clearLabel = `${t('Clear search')}: ${props.label}`
  const masking = props.masked && '[-webkit-text-security:disc]'

  return (
    <Combobox<string>
      modal={false}
      items={props.options}
      filteredItems={matches}
      value={remote ? props.remoteSelection : props.value || null}
      inputValue={props.value}
      open={open && matches.length > 0}
      onOpenChange={(nextOpen) => {
        setOpen(nextOpen)
        if (!nextOpen) setEdited(false)
      }}
      onInputValueChange={(value, event) => {
        if (event.reason !== 'input-change') return
        props.onChange(value)
        setEdited(true)
        setOpen(true)
      }}
      onValueChange={(value) => {
        if (value != null) (props.onSelect ?? props.onChange)(value)
      }}
    >
      <div ref={anchor}>
        <ComboboxInput
          ref={input}
          aria-label={props.label}
          triggerAriaLabel={props.label}
          showTrigger={!props.value}
          autoComplete='off'
          maxLength={props.maxLength}
          autoCapitalize='none'
          spellCheck={false}
          enterKeyHint='search'
          placeholder={props.label}
          className={cn('w-full max-sm:h-10', masking)}
          onBlur={() => {
            // 没有弹层时，焦点离开也应收起输入提示。
            if (!matches.length) {
              setOpen(false)
              setEdited(false)
            }
          }}
          onKeyDown={(event) => {
            if (
              event.key !== 'Enter' ||
              event.nativeEvent.isComposing ||
              event.keyCode === 229
            ) {
              return
            }
            // 方向键选中的候选交由组合框确认；普通回车提交输入，省去先确认自定义值的一次操作。
            if (event.currentTarget.getAttribute('aria-activedescendant')) {
              return
            }
            event.preventDefault()
            setOpen(false)
            setEdited(false)
            props.onSearch(props.value.trim())
          }}
        >
          <InputGroupAddon align='inline-start' aria-hidden='true'>
            <Search className='size-3.5' />
          </InputGroupAddon>
          {props.value && (
            <InputGroupAddon align='inline-end' className='order-0 pr-0'>
              <InputGroupButton
                size='icon-xs'
                className='max-sm:size-8'
                title={clearLabel}
                aria-label={clearLabel}
                onClick={() => {
                  const clear = props.onSelect ?? props.onChange
                  clear('')
                  setEdited(false)
                  setOpen(false)
                  input.current?.focus()
                }}
              >
                <X aria-hidden='true' />
              </InputGroupButton>
            </InputGroupAddon>
          )}
        </ComboboxInput>
      </div>
      {/* 无候选时不打开列表弹层，避免其焦点管理遮住抽屉的搜索和重置按钮。 */}
      {open && matches.length === 0 && (
        <p role='status' className='text-muted-foreground mt-1 px-1 text-xs'>
          {props.loading ? t('Loading...') : props.emptyText}
        </p>
      )}
      <ComboboxContent
        anchor={anchor}
        className={cn(
          'w-[max(var(--anchor-width),20rem)] max-w-[calc(100dvw-2rem)]',
          masking
        )}
      >
        <ComboboxList className='max-h-[min(17rem,var(--available-height))]'>
          {(name: string) => (
            <ComboboxItem
              key={name}
              value={name}
              aria-label={
                props.renderOption && !props.masked && !remote
                  ? name
                  : undefined
              }
              className='min-h-8 cursor-pointer max-sm:min-h-10'
            >
              {!props.masked && props.renderOption ? (
                props.renderOption(name)
              ) : (
                <span className='min-w-0 [overflow-wrap:anywhere]'>{name}</span>
              )}
            </ComboboxItem>
          )}
        </ComboboxList>
      </ComboboxContent>
    </Combobox>
  )
}
