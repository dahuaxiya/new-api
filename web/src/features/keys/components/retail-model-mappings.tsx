import { Plus, Trash2 } from 'lucide-react'
import { useId } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { ComboboxInput } from '@/components/ui/combobox-input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import type { RetailModelMapping } from '@/features/channels/retail-pricing-api'

import { maxMappings, type retailMappingDraft } from '../lib/api-key-form'

/** 编辑单把 Key 的精确映射。供货目录变化时保留原目标供用户核对，禁止自动替换为第一项。 */
export function RetailModelMappings(props: {
  draft: ReturnType<typeof retailMappingDraft>
  disabled: boolean
  onChange: (rules: RetailModelMapping[]) => void
}) {
  const { t } = useTranslation()
  const id = useId()
  const { rules, models, errors } = props.draft
  if (!models.length && !rules.length) return null
  const options = models.map((name) => ({ value: name, label: name }))

  /** 只替换本行编辑的字段，其他规则保留原顺序，提交时整体更新。 */
  function change(index: number, patch: Partial<RetailModelMapping>) {
    props.onChange(
      rules.map((rule, row) => (row === index ? { ...rule, ...patch } : rule))
    )
  }

  return (
    <section aria-labelledby={id} className='min-w-0 space-y-2'>
      <div className='flex items-center justify-between gap-2'>
        <h3 id={id} className='text-sm font-medium'>
          {t('Model Mapping')}
        </h3>
        <Button
          type='button'
          variant='outline'
          size='sm'
          disabled={
            props.disabled || !models.length || rules.length >= maxMappings
          }
          onClick={() => props.onChange([...rules, { source: '', target: '' }])}
        >
          <Plus aria-hidden='true' />
          {t('Add Mapping')}
        </Button>
      </div>
      <p className='text-muted-foreground text-xs leading-5'>
        {t(
          'Match the client model name exactly and bill the target model. Each request is mapped once.'
        )}
      </p>
      {rules.map((rule, index) => {
        const row = `${id}-${index}`
        const error = errors[index]
        return (
          <div key={row} className='space-y-1.5 rounded-lg border p-2'>
            <div className='grid grid-cols-[minmax(0,1fr)_auto] items-end gap-2 sm:grid-cols-[minmax(0,1fr)_minmax(0,1fr)_auto]'>
              <div className='min-w-0 space-y-1.5 max-sm:col-span-2'>
                <Label htmlFor={`${row}-source`}>{t('Request Model')}</Label>
                <ComboboxInput
                  id={`${row}-source`}
                  allowCustomValue
                  autoCapitalize='none'
                  spellCheck={false}
                  disabled={props.disabled}
                  options={options}
                  value={rule.source}
                  placeholder={t('Select or enter model name')}
                  emptyText={t('No matching items')}
                  aria-describedby={error ? `${row}-error` : undefined}
                  onValueChange={(source) => change(index, { source })}
                />
              </div>
              <div className='min-w-0 space-y-1.5'>
                <Label htmlFor={`${row}-target`}>{t('Target model')}</Label>
                <NativeSelect
                  id={`${row}-target`}
                  className='w-full min-w-0'
                  value={rule.target}
                  disabled={props.disabled}
                  aria-describedby={error ? `${row}-error` : undefined}
                  onChange={(event) =>
                    change(index, { target: event.target.value })
                  }
                >
                  <NativeSelectOption value='' disabled>
                    {t('Select a model')}
                  </NativeSelectOption>
                  {rule.target && !models.includes(rule.target) && (
                    <NativeSelectOption value={rule.target} disabled>
                      {rule.target}
                    </NativeSelectOption>
                  )}
                  {models.map((name) => (
                    <NativeSelectOption
                      key={name}
                      value={name}
                      disabled={name === rule.source}
                    >
                      {name}
                    </NativeSelectOption>
                  ))}
                </NativeSelect>
              </div>
              <Button
                type='button'
                size='icon-sm'
                variant='ghost'
                disabled={props.disabled}
                aria-label={t('Delete mapping')}
                onClick={() =>
                  props.onChange(rules.filter((_, item) => item !== index))
                }
              >
                <Trash2 aria-hidden='true' />
              </Button>
            </div>
            {error && (
              <p
                id={`${row}-error`}
                role='alert'
                className='text-destructive text-xs'
              >
                {error}
              </p>
            )}
          </div>
        )
      })}
    </section>
  )
}
