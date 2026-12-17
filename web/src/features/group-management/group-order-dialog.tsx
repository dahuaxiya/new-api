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
import { ArrowDown, ArrowUp, ArrowUpDown } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from '@/components/ui/dialog'
import type { RetailPricingState } from '@/features/channels/retail-pricing-api'
import { configuredGroupIcon } from '@/features/pricing/lib/retail-model-brand'
import { getLobeIcon } from '@/lib/lobe-icon'
import { getServerErrorMessage } from '@/lib/server-error-message'

import { useSaveGroupOrder } from './use-save-group-order'

type Draft = { source: RetailPricingState; ids: string[]; reset: boolean }

/** 以打开时的完整目录编辑，搜索、分页和后台刷新都不能改变本次提交的版本和范围。 */
export function GroupOrderDialog({ state }: { state: RetailPricingState }) {
  const { t } = useTranslation()
  const { mutateAsync, isPending: pending } = useSaveGroupOrder()
  const [draft, setDraft] = useState<Draft>()
  const [error, setError] = useState('')
  const logos = new Map(
    draft?.source.book.products.map((p) => [
      p.id,
      configuredGroupIcon(p, draft.source.book),
    ])
  )
  const labels = new Map(draft?.source.book.products.map((p) => [p.id, p.name]))
  const changed =
    draft &&
    (draft.reset
      ? Boolean(draft.source.book.group_display_order?.length)
      : draft.ids.some((id, i) => id !== draft.source.display_product_ids?.[i]))

  /** 仅交换相邻行，键盘和触屏操作使用同一份草稿。 */
  function move(index: number, offset: number) {
    if (!draft) return
    const ids = [...draft.ids]
    const target = index + offset
    if (target < 0 || target >= ids.length) return
    ids.splice(target, 0, ...ids.splice(index, 1))
    setDraft({ ...draft, ids, reset: false })
  }

  /** 清空偏好才表示恢复默认。冲突时保留草稿，重新打开时读取最新版本。 */
  async function save() {
    if (!draft || pending || !changed) return
    setError('')
    try {
      await mutateAsync({
        version: draft.source.version,
        ids: draft.reset ? [] : draft.ids,
      })
      setDraft(undefined)
    } catch (e) {
      setError(t(getServerErrorMessage(e)))
    }
  }

  if (
    !draft &&
    (!state.default_product_ids || (state.display_product_ids?.length ?? 0) < 2)
  ) {
    return null
  }
  return (
    <Dialog
      open={!!draft}
      onOpenChange={(open) => {
        if (pending) return
        setError('')
        setDraft(
          open
            ? {
                source: state,
                ids: state.display_product_ids ?? [],
                reset: false,
              }
            : undefined
        )
      }}
    >
      <DialogTrigger
        render={<Button variant='outline' aria-label={t('Display order')} />}
      >
        <ArrowUpDown aria-hidden />
        <span className='hidden sm:inline'>{t('Display order')}</span>
      </DialogTrigger>
      <DialogContent className='flex max-h-[85dvh] flex-col'>
        <DialogHeader className='pr-6'>
          <DialogTitle>{t('Display order')}</DialogTitle>
          <DialogDescription>
            {t(
              'New groups follow the last group in their model family. Routing priority stays unchanged.'
            )}
          </DialogDescription>
        </DialogHeader>
        <ol className='min-h-0 divide-y overflow-y-auto rounded-lg border'>
          {draft?.ids.map((id, index) => (
            <li
              key={id}
              className='flex items-center gap-2 px-3 py-1.5 text-sm'
            >
              <span className='text-muted-foreground w-6 text-center tabular-nums'>
                {index + 1}
              </span>
              <span aria-hidden className='shrink-0'>
                {getLobeIcon(logos.get(id), 18)}
              </span>
              <span className='min-w-0 flex-1 [overflow-wrap:anywhere]'>
                {labels.get(id)}
              </span>
              <Button
                variant='ghost'
                size='icon-sm'
                aria-label={t('Move {{group}} up', { group: labels.get(id) })}
                disabled={pending || index === 0}
                onClick={() => move(index, -1)}
              >
                <ArrowUp />
              </Button>
              <Button
                variant='ghost'
                size='icon-sm'
                aria-label={t('Move {{group}} down', { group: labels.get(id) })}
                disabled={pending || index === draft.ids.length - 1}
                onClick={() => move(index, 1)}
              >
                <ArrowDown />
              </Button>
            </li>
          ))}
        </ol>
        {error && (
          <p role='alert' className='text-destructive text-sm'>
            {error}
          </p>
        )}
        <DialogFooter>
          <Button
            variant='ghost'
            className='sm:mr-auto'
            disabled={pending || !draft || draft.reset}
            onClick={() =>
              draft &&
              setDraft({
                ...draft,
                ids: draft.source.default_product_ids ?? [],
                reset: true,
              })
            }
          >
            {t('Restore defaults')}
          </Button>
          <Button
            variant='outline'
            disabled={pending}
            onClick={() => setDraft(undefined)}
          >
            {t('Cancel')}
          </Button>
          <Button disabled={pending || !changed} onClick={() => void save()}>
            {t('Save changes')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
