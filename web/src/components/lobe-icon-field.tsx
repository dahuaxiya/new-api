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
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Combobox } from '@/components/ui/combobox'
import { getLobeIcon, getLobeIconNames } from '@/lib/lobe-icon'

/** 模型和分组共用本地图库，只有模型编辑器支持自由输入高级图标键。 */
function useLobeIconOptions(colorLabel?: string) {
  return useMemo(
    () =>
      getLobeIconNames().map((name) => ({
        value: name,
        // 展示名称可以本地化，提交和按原键搜索仍使用图库里的稳定标识。
        label:
          colorLabel && name.endsWith('.Color')
            ? `${name.slice(0, -6)} · ${colorLabel}`
            : name,
        icon: getLobeIcon(name, 18),
      })),
    [colorLabel]
  )
}

/** 自动模式始终提交空串，避免把当前推断出的厂商固化到分组配置中。 */
export function GroupLogoField(props: {
  value: string
  detected?: string
  disabled: boolean
  onChange: (value: string) => void
}) {
  const { t } = useTranslation()
  const options = useLobeIconOptions(t('Full color'))
  const detected = props.detected?.replace(/\.Color$/, '')
  return (
    <div className='gm-field'>
      <label htmlFor='group-logo'>{t('Group logo')}</label>
      <Combobox
        id='group-logo'
        options={[
          {
            value: '',
            label: detected
              ? `${t('Detect automatically')} · ${detected}`
              : t('Detect automatically'),
            icon: getLobeIcon(props.detected, 18),
          },
          ...options,
        ]}
        value={props.value}
        showSelectedIcon
        disabled={props.disabled}
        searchPlaceholder={t('Search...')}
        emptyText={t('No matching icons')}
        onValueChange={(value) => props.onChange(value ?? '')}
        popupClassName='gm-logo-popup min-w-0'
      />
    </div>
  )
}

/** 模型图标支持继承上游供应商配置或使用高级图标键。 */
export function LobeIconField(props: {
  id?: string
  value: string
  onChange: (value: string) => void
  allowInheritance?: boolean
  inheritedIcon?: string
  inheritedName?: string
}) {
  const { t } = useTranslation()
  const [custom, setCustom] = useState(false)
  const usesCustom = !props.allowInheritance || Boolean(props.value) || custom
  const options = useLobeIconOptions()
  const effectiveIcon = props.value || props.inheritedIcon
  return (
    <div className='space-y-3'>
      {props.allowInheritance && (
        <div className='flex flex-wrap gap-2'>
          <Button
            type='button'
            size='sm'
            variant={!usesCustom ? 'secondary' : 'outline'}
            aria-pressed={!usesCustom}
            onClick={() => {
              setCustom(false)
              props.onChange('')
            }}
          >
            {t('Inherit vendor icon')}
          </Button>
          <Button
            type='button'
            size='sm'
            variant={usesCustom ? 'secondary' : 'outline'}
            aria-pressed={usesCustom}
            onClick={() => setCustom(true)}
          >
            {t('Custom model icon')}
          </Button>
        </div>
      )}
      {usesCustom && (
        <div className='flex min-w-0 items-center gap-2'>
          <Combobox
            id={props.id}
            options={options}
            value={props.value}
            onValueChange={(value) => props.onChange(value ?? '')}
            allowCustomValue
            searchPlaceholder={t('Search icons or enter an icon key')}
            emptyText={t('No matching icons')}
            className='min-w-0 flex-1'
          />
          {props.value && (
            <Button
              type='button'
              variant='ghost'
              size='sm'
              onClick={() => props.onChange('')}
            >
              {t('Clear')}
            </Button>
          )}
        </div>
      )}
      <div className='bg-muted/40 flex items-center gap-3 rounded-lg border p-3'>
        <span className='flex size-9 shrink-0 items-center justify-center'>
          {getLobeIcon(effectiveIcon, 28)}
        </span>
        <div className='min-w-0 text-xs'>
          <p className='font-medium'>{t('Effective icon')}</p>
          <p className='text-muted-foreground break-all'>
            {effectiveIcon || t('Default placeholder')}
          </p>
          {props.allowInheritance && !props.value && (
            <p className='text-muted-foreground'>
              {t('Inherited from {{vendor}}', {
                vendor: props.inheritedName || t('No vendor'),
              })}
            </p>
          )}
        </div>
      </div>
      {usesCustom && (
        <p className='text-muted-foreground text-xs'>
          {t('Select a suggested icon or keep an existing advanced icon key.')}
        </p>
      )}
    </div>
  )
}
