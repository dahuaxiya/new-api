import type { Table } from '@tanstack/react-table'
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
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { DataTableBulkActions as Toolbar } from '@/components/data-table'
import { Button } from '@/components/ui/button'
import { BatchVerificationFrame } from '@/features/auth/components/batch-verification-frame'
import { retailOrigin } from '@/features/auth/lib/embedded-login'
import type { SecurityProof } from '@/features/auth/secure-verification/types'
import { handleServerError } from '@/lib/handle-server-error'
import { useAuthStore } from '@/stores/auth-store'

import { deleteSelectedUsers } from '../api'
import type { User } from '../types'
import { useUsers } from './users-provider'

/** 确认窗口固定这一页选中的名单，验证返回后仍提交完全相同的账号。 */
export function DataTableBulkActions({ table }: { table: Table<User> }) {
  const { t } = useTranslation()
  const { requestVerification, verificationActive, triggerRefresh } = useUsers()
  const [targets, setTargets] = useState<User[] | null>(null)
  const [busy, setBusy] = useState(false)
  const ids = useMemo(() => targets?.map((user) => user.id) ?? [], [targets])
  const method = useAuthStore((state) => state.auth.session?.login_method)
  const inline = method === 'site-sso' && location.origin === retailOrigin
  const selected = table.getFilteredSelectedRowModel().rows
  /** 用户取消或验证失败时保留名单，成功提交后才清除勾选。 */
  async function remove(verified?: SecurityProof) {
    if (!targets || busy) return
    setBusy(true)
    try {
      const proof =
        verified ??
        (await requestVerification({
          scope: 'admin.user.batch_delete',
          context: { user_ids: ids },
          title: t('Delete selected users'),
          description: t('Delete {{count}} selected accounts?', {
            count: ids.length,
          }),
        }))
      if (!proof) return
      const result = await deleteSelectedUsers(ids, proof.proof_token)
      if (!result.success) {
        handleServerError(result, t('Failed to delete users'))
        return
      }
      toast.success(t('Deleted {{count}} accounts', { count: result.data }))
      setTargets(null)
      table.resetRowSelection()
      triggerRefresh()
    } catch (error) {
      handleServerError(error, t('Failed to delete users'))
    } finally {
      setBusy(false)
    }
  }
  return (
    <>
      <Toolbar table={table} entityName={t('Users')}>
        <Button
          size='sm'
          variant='destructive'
          disabled={selected.length > 100}
          onClick={() => setTargets(selected.map((row) => row.original))}
        >
          {t('Delete selected users')}
        </Button>
      </Toolbar>
      <ConfirmDialog
        open={!!targets && !verificationActive}
        onOpenChange={(open) => {
          if (!open && !busy) setTargets(null)
        }}
        title={t('Delete {{count}} selected accounts?', {
          count: targets?.length ?? 0,
        })}
        desc={t(
          'Sign-in and API access will stop. Account records will be kept.'
        )}
        confirmText={t('Delete')}
        handleConfirm={() => {
          if (!inline) void remove()
        }}
        hideConfirm={inline}
        isLoading={busy}
        destructive
      >
        <ul className='max-h-56 overflow-y-auto rounded-md border p-3 text-sm'>
          {targets?.map((user) => (
            <li key={user.id}>
              {user.display_name?.trim() || t('No nickname')}
            </li>
          ))}
        </ul>
        {targets && inline && !busy && (
          <BatchVerificationFrame ids={ids} onVerified={remove} />
        )}
        {inline && busy && <p role='status'>{t('Loading...')}</p>}
      </ConfirmDialog>
    </>
  )
}
