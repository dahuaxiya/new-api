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
import { zodResolver } from '@hookform/resolvers/zod'
import { useQuery } from '@tanstack/react-query'
import { Pencil } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { useWatch, useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import {
  SideDrawerSection,
  sideDrawerContentClassName,
  sideDrawerFooterClassName,
  sideDrawerHeaderClassName,
} from '@/components/drawer-layout'
import { PasswordInput } from '@/components/password-input'
import { PasswordStrength } from '@/components/password-strength'
import { PermissionMatrix } from '@/components/permission-matrix'
import { Button } from '@/components/ui/button'
import { Combobox } from '@/components/ui/combobox'
import {
  Form,
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import {
  Sheet,
  SheetClose,
  SheetContent,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import { Textarea } from '@/components/ui/textarea'
import { useStatus } from '@/hooks/use-status'
import {
  ADMIN_PERMISSION_ACTIONS,
  ADMIN_PERMISSION_RESOURCES,
  EMPTY_PERMISSION_CATALOG,
  hasPermission,
  normalizeAdminPermissions,
  type AdminPermissionMatrix,
} from '@/lib/admin-permissions'
import { getCurrencyDisplay, getCurrencyLabel } from '@/lib/currency'
import { formatQuota, parseQuotaFromDollars } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { accountPasswordSchema } from '@/lib/password-policy'
import { ROLE } from '@/lib/roles'
import { AuthOperationError } from '@/lib/secure-verification'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import {
  createUser,
  updateUser,
  getUser,
  getGroups,
  getPermissionCatalog,
} from '../api'
import { BINDING_FIELDS, ERROR_MESSAGES, SUCCESS_MESSAGES } from '../constants'
import {
  userFormSchema,
  type UserFormValues,
  USER_FORM_DEFAULT_VALUES,
  transformFormDataToPayload,
  transformUserToFormDefaults,
} from '../lib'
import type { User } from '../types'
import { HostingUserActivity } from './hosting-user-activity'
import { HostingUserPanel } from './hosting-user-panel'
import { UserQuotaDialog } from './user-quota-dialog'
import { useUsers } from './users-provider'

type UsersMutateDrawerProps = {
  open: boolean
  onOpenChange: (open: boolean) => void
  currentRow?: User
}

/** 按站点呈现用户资料和余额；仅托管站挂载账号管理，保留各操作的验证和保存边界。 */
export function UsersMutateDrawer({
  open,
  onOpenChange,
  currentRow,
}: UsersMutateDrawerProps) {
  const { t } = useTranslation()
  const { status } = useStatus()
  const retail = status?.site_mode === 'retail'
  const isUpdate = !!currentRow
  const { triggerRefresh, requestVerification, setCurrentRow, setOpen } =
    useUsers()
  const currentUser = useAuthStore((s) => s.auth.user)
  const [isSubmitting, setIsSubmitting] = useState(false)
  const [quotaDialogOpen, setQuotaDialogOpen] = useState(false)
  // Matrix as loaded from the server; an unchanged matrix is not resubmitted so
  // routine edits of an administrator do not require step-up verification.
  const loadedPermissions = useRef<AdminPermissionMatrix | undefined>(undefined)

  // Fetch groups
  const { data: groupsData } = useQuery({
    queryKey: ['groups'],
    queryFn: async () => requireServerSuccess(await getGroups()),
    staleTime: 5 * 60 * 1000,
  })

  const groups = groupsData?.data || []

  // Permission catalog is owned by the backend; fetched once and reused.
  const { data: permissionCatalog = EMPTY_PERMISSION_CATALOG } = useQuery({
    queryKey: ['admin-permission-catalog'],
    queryFn: async () => requireServerSuccess(await getPermissionCatalog()),
    staleTime: 5 * 60 * 1000,
  })

  const form = useForm<UserFormValues>({
    resolver: zodResolver(userFormSchema),
    defaultValues: USER_FORM_DEFAULT_VALUES,
  })

  // 以操作者和目标 ID 隔离详情，防止快速切换时较晚返回的邮箱显示在另一人的抽屉。
  // 关闭后释放详情；编辑期间不因窗口重新聚焦而覆盖未保存的内容。
  const targetId = open ? currentRow?.id : undefined
  const {
    data: bindings,
    error: detailError,
    refetch: loadDetail,
  } = useQuery({
    queryKey: ['user-drawer-detail', currentUser?.id, targetId],
    enabled: targetId !== undefined,
    gcTime: 0,
    retry: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    queryFn: async () => {
      if (targetId === undefined) throw new Error(t('Failed to load'))
      const result = requireServerSuccess(await getUser(targetId))
      if (result.data?.id !== targetId) {
        throw new Error(t('Failed to load'))
      }
      return result.data
    },
  })

  useEffect(() => {
    if (!open) return
    loadedPermissions.current = bindings?.admin_permissions
    form.reset(
      bindings
        ? transformUserToFormDefaults(bindings)
        : USER_FORM_DEFAULT_VALUES
    )
  }, [open, bindings, form])

  // 身份源邮箱仅用于展示，不写入表单或本站可解绑的 email 字段。
  const issuerEmail = bindings?.issuer_email
  let email = t('Loading...')
  if (detailError || issuerEmail === null) {
    email = t('Unavailable')
  } else if (issuerEmail !== undefined) {
    email = issuerEmail || t('Not bound')
  } else if (bindings) {
    email = bindings.email || '-'
  }

  const { meta: currencyMeta } = getCurrencyDisplay()
  const currencyLabel = getCurrencyLabel()
  const tokensOnly = currencyMeta.kind === 'tokens'

  const currentQuotaRaw =
    useWatch({ control: form.control, name: 'quota_dollars' }) || 0
  const selectedRole = useWatch({ control: form.control, name: 'role' })
  const canEditAdminPermissions = currentUser?.role === ROLE.SUPER_ADMIN
  const targetIsAdmin = (selectedRole ?? currentRow?.role ?? 0) >= ROLE.ADMIN

  const onSubmit = async (data: UserFormValues) => {
    if (!isUpdate || data.password) {
      if (!accountPasswordSchema.safeParse(data.password ?? '').success) {
        form.setError('password', {
          type: 'manual',
          message: t('Password must contain between 8 and 128 characters.'),
        })
        return
      }
    }

    setIsSubmitting(true)
    try {
      const payload = transformFormDataToPayload(
        data,
        currentRow?.id,
        permissionCatalog
      )
      if (
        isUpdate &&
        payload.admin_permissions &&
        JSON.stringify(payload.admin_permissions) ===
          JSON.stringify(
            normalizeAdminPermissions(
              loadedPermissions.current,
              permissionCatalog
            )
          )
      ) {
        delete payload.admin_permissions
      }
      // Resetting a password, rewriting admin permissions, or creating an
      // administrator changes who can sign in or what they may do.
      let proofToken: string | undefined
      if (isUpdate && currentRow) {
        if (payload.password || payload.admin_permissions) {
          const proof = await requestVerification({
            scope: 'admin.user.update',
            context: { user_id: currentRow.id },
            title: t('Verify to update user credentials'),
            description: t(
              'Confirm your identity before changing the account {{username}}.',
              { username: currentRow.display_name?.trim() || t('No nickname') }
            ),
          })
          if (!proof) return
          proofToken = proof.proof_token
        }
      } else if ((payload.role ?? 0) >= ROLE.ADMIN) {
        const proof = await requestVerification({
          scope: 'admin.user.create',
          context: { role: payload.role ?? ROLE.ADMIN },
          title: t('Verify to create administrator'),
          description: t(
            'Confirm your identity before creating an administrator account.'
          ),
        })
        if (!proof) return
        proofToken = proof.proof_token
      }
      const result = isUpdate
        ? await updateUser(
            payload as typeof payload & { id: number },
            proofToken
          )
        : await createUser(payload, proofToken)

      if (result.success) {
        toast.success(
          isUpdate
            ? t(SUCCESS_MESSAGES.USER_UPDATED)
            : t(SUCCESS_MESSAGES.USER_CREATED)
        )
        onOpenChange(false)
        triggerRefresh()
        // 新建成功后继续在同一用户抽屉设置期限；关闭抽屉不会赠送或假定已开通名额。
        if (!isUpdate && result.data?.id) {
          const created = await getUser(result.data.id)
          if (created.success && created.data) {
            setCurrentRow(created.data)
            setOpen('update')
          }
        }
      } else {
        handleServerError(result, t(ERROR_MESSAGES.CREATE_FAILED))
      }
    } catch (error) {
      handleServerError(
        AuthOperationError.from(error),
        t(ERROR_MESSAGES.UNEXPECTED)
      )
    } finally {
      setIsSubmitting(false)
    }
  }

  /** 余额变更后同步更新抽屉和列表。 */
  const refreshUserData = async () => {
    await loadDetail()
    triggerRefresh()
  }

  return (
    <>
      <Sheet
        open={open}
        onOpenChange={(v) => {
          onOpenChange(v)
          if (!v) {
            form.reset()
          }
        }}
      >
        <SheetContent
          className={sideDrawerContentClassName(
            retail
              ? 'sm:max-w-[600px]'
              : 'users-workspace-drawer sm:max-w-[600px]'
          )}
        >
          <SheetHeader className={sideDrawerHeaderClassName()}>
            <SheetTitle className='text-xl font-semibold'>
              {isUpdate
                ? currentRow.display_name?.trim() || t('No nickname')
                : `${t('Create')} ${t('User')}`}
            </SheetTitle>
            <SheetDescription>
              {isUpdate
                ? t(
                    retail
                      ? 'Manage API users, balances and access keys.'
                      : 'View accounts, renew hosting and manage quotas in one place.'
                  )
                : t('Add a new user by providing necessary info.')}
            </SheetDescription>
          </SheetHeader>
          <div className='min-h-0 flex-1 overflow-y-auto'>
            {!retail && isUpdate && currentRow && (
              <>
                <HostingUserPanel key={currentRow.id} user={currentRow} />
                <HostingUserActivity user={currentRow} />
              </>
            )}
            {retail &&
              currentRow &&
              currentUser &&
              (currentUser.role === ROLE.SUPER_ADMIN ||
                currentUser.role > currentRow.role ||
                currentRow.id === currentUser.id) && (
                <div className='px-6 pt-4'>
                  <Button variant='outline' onClick={() => setOpen('wallet')}>
                    {t('Wallet details')}
                  </Button>
                </div>
              )}
            <Form {...form}>
              <form
                id='user-form'
                onSubmit={(event) => form.handleSubmit(onSubmit)(event)}
                className='space-y-6 p-6'
              >
                {/* Basic Information */}
                <SideDrawerSection>
                  <h3 className='text-sm font-medium'>
                    {t('Basic Information')}
                  </h3>

                  <FormField
                    control={form.control}
                    name='username'
                    render={({ field }) => (
                      <FormItem>
                        <FormLabel>{t('Username')}</FormLabel>
                        <FormControl>
                          <Input
                            {...field}
                            placeholder={t('Enter username')}
                            disabled={isUpdate}
                          />
                        </FormControl>
                        <FormMessage />
                      </FormItem>
                    )}
                  />

                  {!isUpdate && (
                    <FormField
                      control={form.control}
                      name='role'
                      render={({ field }) => (
                        <FormItem>
                          <FormLabel>{t('Role')}</FormLabel>
                          <Select
                            items={[
                              { value: '1', label: t('Common User') },
                              { value: '10', label: t('Admin') },
                            ]}
                            onValueChange={(value) =>
                              value !== null &&
                              field.onChange(Number.parseInt(value))
                            }
                            value={String(field.value)}
                          >
                            <FormControl>
                              <SelectTrigger>
                                <SelectValue placeholder={t('Select a role')} />
                              </SelectTrigger>
                            </FormControl>
                            <SelectContent alignItemWithTrigger={false}>
                              <SelectGroup>
                                <SelectItem value='1'>
                                  {t('Common User')}
                                </SelectItem>
                                <SelectItem value='10'>{t('Admin')}</SelectItem>
                              </SelectGroup>
                            </SelectContent>
                          </Select>
                          <FormDescription>
                            {t("Set the user's role (cannot be Root)")}
                          </FormDescription>
                          <FormMessage />
                        </FormItem>
                      )}
                    />
                  )}

                  <FormField
                    control={form.control}
                    name='display_name'
                    render={({ field }) => (
                      <FormItem>
                        <FormLabel>{t('Display Name')}</FormLabel>
                        <FormControl>
                          <Input
                            {...field}
                            placeholder={t('Enter display name')}
                          />
                        </FormControl>
                        <FormDescription>
                          {t('Leave empty to use username')}
                        </FormDescription>
                        <FormMessage />
                      </FormItem>
                    )}
                  />

                  <FormField
                    control={form.control}
                    name='password'
                    render={({ field }) => (
                      <FormItem>
                        <FormLabel>{t('Password')}</FormLabel>
                        <FormControl
                          describedBy={
                            !isUpdate || field.value
                              ? 'user-password-strength'
                              : undefined
                          }
                        >
                          <PasswordInput
                            {...field}
                            value={field.value ?? ''}
                            autoComplete='new-password'
                            placeholder={
                              isUpdate
                                ? t('Leave empty to keep unchanged')
                                : t('Enter password (8–128 characters)')
                            }
                          />
                        </FormControl>
                        <PasswordStrength
                          id='user-password-strength'
                          value={field.value ?? ''}
                          quietWhenEmpty={isUpdate}
                        />
                        <FormMessage />
                      </FormItem>
                    )}
                  />
                </SideDrawerSection>

                {/* Group & Quota Settings (Update only) */}
                {isUpdate && (
                  <SideDrawerSection>
                    <h3 className='text-sm font-medium'>
                      {t('Site balance and portal settings')}
                    </h3>

                    <FormField
                      control={form.control}
                      name='group'
                      render={({ field }) => (
                        <FormItem>
                          <FormLabel>{t('Group')}</FormLabel>
                          <FormControl>
                            <Combobox
                              options={groups.map((group) => ({
                                value: group,
                                label: group,
                              }))}
                              onValueChange={field.onChange}
                              value={field.value}
                              className='w-full'
                              placeholder={t('Select a group')}
                            />
                          </FormControl>
                          <FormMessage />
                        </FormItem>
                      )}
                    />

                    <FormField
                      control={form.control}
                      name='quota_dollars'
                      render={({ field }) => (
                        <FormItem>
                          <FormLabel>
                            {t('Remaining Quota ({{currency}})', {
                              currency: currencyLabel,
                            })}
                          </FormLabel>
                          <div className='flex gap-2'>
                            <FormControl>
                              <Input
                                value={
                                  tokensOnly
                                    ? String(field.value || 0)
                                    : (field.value || 0).toFixed(6)
                                }
                                readOnly
                                className='flex-1'
                              />
                            </FormControl>
                            <Button
                              type='button'
                              variant='outline'
                              onClick={() => setQuotaDialogOpen(true)}
                            >
                              <Pencil className='mr-1 h-4 w-4' />
                              {t('Adjust site balance')}
                            </Button>
                          </div>
                          <FormDescription>
                            {formatQuota(
                              parseQuotaFromDollars(field.value || 0)
                            )}
                          </FormDescription>
                          <FormMessage />
                        </FormItem>
                      )}
                    />

                    <FormField
                      control={form.control}
                      name='remark'
                      render={({ field }) => (
                        <FormItem>
                          <FormLabel>{t('Remark')}</FormLabel>
                          <FormControl>
                            <Textarea
                              {...field}
                              placeholder={t(
                                'Admin notes (only visible to admins)'
                              )}
                              rows={3}
                            />
                          </FormControl>
                          <FormMessage />
                        </FormItem>
                      )}
                    />
                  </SideDrawerSection>
                )}

                {canEditAdminPermissions &&
                  targetIsAdmin &&
                  permissionCatalog.resources.length > 0 && (
                    <SideDrawerSection>
                      <h3 className='text-sm font-medium'>
                        {t('Admin Permissions')}
                      </h3>
                      <p className='text-muted-foreground text-xs'>
                        {t(
                          'Default administrator permissions can be overridden for this user.'
                        )}
                      </p>
                      <FormField
                        control={form.control}
                        name='admin_permissions'
                        render={({ field }) => {
                          const selected = normalizeAdminPermissions(
                            field.value,
                            permissionCatalog
                          )
                          return (
                            <FormItem>
                              <PermissionMatrix
                                resources={permissionCatalog.resources}
                                value={selected}
                                onChange={field.onChange}
                              />
                              <FormMessage />
                            </FormItem>
                          )
                        }}
                      />
                      {currentUser && (
                        <p className='text-muted-foreground text-xs'>
                          {hasPermission(
                            currentUser,
                            ADMIN_PERMISSION_RESOURCES.CHANNEL,
                            ADMIN_PERMISSION_ACTIONS.SENSITIVE_WRITE
                          )
                            ? t(
                                'Your account can edit sensitive channel settings.'
                              )
                            : t(
                                'Your account cannot edit sensitive channel settings.'
                              )}
                        </p>
                      )}
                    </SideDrawerSection>
                  )}

                {/* Binding Information (Read-only) */}
                {isUpdate && (
                  <SideDrawerSection>
                    <h3 className='text-sm font-medium'>
                      {t('Binding Information')}
                    </h3>
                    <p className='text-muted-foreground text-xs'>
                      {t(
                        'Third-party account bindings (read-only, managed by user in Security & Access)'
                      )}
                    </p>

                    <div className='flex flex-col gap-3'>
                      {BINDING_FIELDS.map(({ key, label }) => (
                        <div key={key}>
                          <Label
                            htmlFor={`binding-${key}`}
                            className='text-muted-foreground text-xs'
                          >
                            {t(label)}
                            {key === 'email' &&
                              issuerEmail !== undefined &&
                              ` · ${t('Unified account')}`}
                          </Label>
                          <Input
                            id={`binding-${key}`}
                            value={
                              key === 'email' ? email : bindings?.[key] || '-'
                            }
                            disabled
                            className='mt-1'
                          />
                        </div>
                      ))}
                    </div>
                  </SideDrawerSection>
                )}
              </form>
            </Form>
          </div>
          <SheetFooter className={sideDrawerFooterClassName()}>
            <SheetClose render={<Button variant='outline' />}>
              {t('Close')}
            </SheetClose>
            <Button
              form='user-form'
              type='submit'
              disabled={isSubmitting || (isUpdate && !bindings)}
            >
              {isSubmitting ? t('Saving...') : t('Save profile changes')}
            </Button>
          </SheetFooter>
        </SheetContent>
      </Sheet>

      {/* Adjust Quota Dialog */}
      {currentRow && (
        <UserQuotaDialog
          open={quotaDialogOpen}
          onOpenChange={setQuotaDialogOpen}
          userId={currentRow.id}
          currentQuota={parseQuotaFromDollars(currentQuotaRaw || 0)}
          onSuccess={refreshUserData}
        />
      )}
    </>
  )
}
