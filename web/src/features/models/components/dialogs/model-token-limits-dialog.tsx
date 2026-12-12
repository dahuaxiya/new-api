import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useId, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { getServerErrorMessage } from '@/lib/server-error-message'

import {
  retailTokenLimitsQueryKey,
  saveRetailTokenLimits,
  type RetailModelTokenLimits,
} from '../../retail-token-limits-api'

/** 编辑一个模型的零售 Token 上限，保留打开窗口时的版本以检测并发修改。
 * @param props 要编辑的模型、价表版本和关闭处理；模型切换时由调用方重新挂载。
 * @return 含现行限额、恢复默认方式和保存错误的对话框。
 */
export function ModelTokenLimitsDialog(props: {
  model: RetailModelTokenLimits
  version: number
  onClose: () => void
}) {
  const { t } = useTranslation()
  const fieldId = useId()
  const client = useQueryClient()
  // 后台刷新不能替换草稿的版本，否则旧字段会越过冲突检查。
  const [base] = useState(() => props)
  const [input, setInput] = useState(
    base.model.max_input ? String(base.model.max_input) : ''
  )
  const [output, setOutput] = useState(String(base.model.max_output))
  const inputValid =
    input === '' ||
    (/^[1-9]\d*$/.test(input) && Number(input) <= base.model.default_input)
  const outputValid = /^[1-9]\d*$/.test(output) && Number(output) <= 1000000
  const dirty =
    Number(input) !== base.model.max_input ||
    Number(output) !== base.model.max_output
  const stale = props.version !== base.version
  const mutation = useMutation({
    mutationFn: () =>
      saveRetailTokenLimits({
        model: base.model.id,
        expected_version: base.version,
        max_input: Number(input),
        max_output: Number(output),
      }),
    onSuccess: () => {
      toast.success(t('Saved successfully'))
      props.onClose()
      void client.invalidateQueries({ queryKey: retailTokenLimitsQueryKey })
      void client.invalidateQueries({ queryKey: ['retail-pricing'] })
      void client.invalidateQueries({ queryKey: ['retail-catalog'] })
      void client.invalidateQueries({ queryKey: ['public-retail-catalog'] })
      void client.invalidateQueries({ queryKey: ['studio'] })
    },
  })
  let error = mutation.error ? getServerErrorMessage(mutation.error) : ''
  if (stale) error = t('Retail pricing changed. Reload before saving.')
  return (
    <ConfirmDialog
      open
      onOpenChange={(open) => {
        if (!open && !mutation.isPending) props.onClose()
      }}
      title={t('Token limits')}
      desc={
        <>
          <span className='block font-medium break-all'>{base.model.id}</span>
          {t('Applies to this model in all retail call groups.')}
        </>
      }
      confirmText={t('Save')}
      disabled={stale || !dirty || !inputValid || !outputValid}
      isLoading={mutation.isPending}
      handleConfirm={() => mutation.mutate()}
    >
      <div className='space-y-2'>
        <Label htmlFor={`${fieldId}-input`}>{t('Max input tokens')}</Label>
        <Input
          id={`${fieldId}-input`}
          value={input}
          inputMode='numeric'
          aria-describedby={`${fieldId}-input-help`}
          aria-invalid={!inputValid}
          disabled={mutation.isPending}
          onChange={(event) => setInput(event.target.value)}
        />
        <p
          id={`${fieldId}-input-help`}
          className='text-muted-foreground text-sm'
        >
          {t('Up to {{limit}} tokens. Leave blank to use that default.', {
            limit: base.model.default_input.toLocaleString(),
          })}
        </p>
      </div>
      <div className='space-y-2'>
        <Label htmlFor={`${fieldId}-output`}>{t('Max output tokens')}</Label>
        <Input
          id={`${fieldId}-output`}
          value={output}
          inputMode='numeric'
          aria-describedby={`${fieldId}-output-help`}
          aria-invalid={!outputValid}
          disabled={mutation.isPending}
          onChange={(event) => setOutput(event.target.value)}
        />
        <p
          id={`${fieldId}-output-help`}
          className='text-muted-foreground text-sm'
        >
          {t(
            'Enter 1 to 1,000,000 tokens. Actual truncation depends on the upstream.'
          )}
        </p>
      </div>
      {error && (
        <p role='alert' className='text-destructive text-sm'>
          {error}
        </p>
      )}
    </ConfirmDialog>
  )
}
