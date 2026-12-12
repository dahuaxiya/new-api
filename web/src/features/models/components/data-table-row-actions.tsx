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
import { useQueryClient } from '@tanstack/react-query'
import type { Row } from '@tanstack/react-table'
import { Eye, EyeOff, Trash2 } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { DataTableRowActionMenu } from '@/components/data-table/core/row-action-menu'
import { Button } from '@/components/ui/button'
import {
  DropdownMenuItem,
  DropdownMenuShortcut,
} from '@/components/ui/dropdown-menu'
import { useCanEditModelPricing } from '@/features/model-pricing/api'

import { handleToggleModelStatus, isModelEnabled } from '../lib'
import type { RetailModelTokenLimits } from '../retail-token-limits-api'
import type { Model } from '../types'
import { ModelDeleteDialog } from './dialogs/model-delete-dialog'
import { ModelTokenLimitsDialog } from './dialogs/model-token-limits-dialog'
import { useModels } from './models-provider'

interface DataTableRowActionsProps {
  row: Row<Model>
  tokenLimits?: { model: RetailModelTokenLimits; version: number }
}

/** 展示模型操作；零售文本模型即使没有展示资料也可以配置限额。
 * @param props 表格行以及在零售价表中匹配到的限额和版本。
 * @return 对应模型可执行的操作和当前打开的对话框。
 */
export function DataTableRowActions({
  row,
  tokenLimits,
}: DataTableRowActionsProps) {
  const { t } = useTranslation()
  const canPrice = useCanEditModelPricing()
  const model = row.original
  const { setOpen, setCurrentRow } = useModels()
  const queryClient = useQueryClient()
  const [deleteConfirmOpen, setDeleteConfirmOpen] = useState(false)
  const [tokenLimitsOpen, setTokenLimitsOpen] = useState(false)

  const isEnabled = isModelEnabled(model)

  const handleEdit = () => {
    setCurrentRow(model)
    setOpen('update-model')
  }

  const handleToggleStatus = () => {
    handleToggleModelStatus(model.id, model.status, queryClient)
  }

  const toggleLabel = isEnabled
    ? t('Hide from model square')
    : t('Show in model square')

  return (
    <div className='-ml-1.5 flex min-w-0 items-center gap-1 [&>button]:min-w-0 [&>button]:shrink'>
      <Button
        variant='ghost'
        size='sm'
        onClick={handleEdit}
        title={model.id > 0 ? t('Edit') : t('Add metadata')}
      >
        <span className='truncate'>
          {model.id > 0 ? t('Edit') : t('Add metadata')}
        </span>
      </Button>

      {canPrice && (
        <Button
          variant='ghost'
          size='sm'
          onClick={() => {
            setCurrentRow(model)
            setOpen('price-model')
          }}
        >
          <span className='truncate'>{t('Pricing')}</span>
        </Button>
      )}

      {tokenLimits && (
        <Button
          variant='ghost'
          size='sm'
          onClick={() => setTokenLimitsOpen(true)}
        >
          <span className='truncate'>{t('Token limits')}</span>
        </Button>
      )}

      {model.id > 0 && (
        <DataTableRowActionMenu ariaLabel={t('Open menu')}>
          <DropdownMenuItem onClick={handleToggleStatus}>
            {toggleLabel}
            <DropdownMenuShortcut>
              {isEnabled ? <EyeOff size={16} /> : <Eye size={16} />}
            </DropdownMenuShortcut>
          </DropdownMenuItem>
          <DropdownMenuItem
            onSelect={(e) => {
              e.preventDefault()
              setDeleteConfirmOpen(true)
            }}
            className='text-destructive focus:text-destructive'
          >
            {t('Delete')}
            <DropdownMenuShortcut>
              <Trash2 size={16} />
            </DropdownMenuShortcut>
          </DropdownMenuItem>
        </DataTableRowActionMenu>
      )}

      {deleteConfirmOpen && (
        <ModelDeleteDialog
          models={[model]}
          onClose={() => setDeleteConfirmOpen(false)}
        />
      )}
      {tokenLimits && tokenLimitsOpen && (
        <ModelTokenLimitsDialog
          key={tokenLimits.model.id}
          model={tokenLimits.model}
          version={tokenLimits.version}
          onClose={() => setTokenLimitsOpen(false)}
        />
      )}
    </div>
  )
}
