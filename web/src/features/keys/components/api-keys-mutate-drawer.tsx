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
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { ChevronDown, KeyRound, Settings2, WalletCards } from 'lucide-react'
import { useEffect, useMemo, useState } from 'react'
import { useWatch, useForm, type SubmitErrorHandler } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { DateTimePicker } from '@/components/datetime-picker'
import {
  SideDrawerSection,
  SideDrawerSectionHeader,
  sideDrawerContentClassName,
  sideDrawerFooterClassName,
  sideDrawerFormClassName,
  sideDrawerHeaderClassName,
  sideDrawerSwitchItemClassName,
} from '@/components/drawer-layout'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { MultiSelect } from '@/components/multi-select'
import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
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
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import {
  Sheet,
  SheetClose,
  SheetContent,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'
import {
  retailMappingPolicy,
  getRetailCatalog,
  getRetailKeyPolicy,
  retailGroupLabel,
} from '@/features/channels/retail-pricing-api'
import { getHosting, type HostingSelf } from '@/features/gpt-hosting/api'
import { RelatedPolicyLink } from '@/features/system-settings/request-policies/related-policy-link'
import { useStatus } from '@/hooks/use-status'
import { getUserModels, getUserGroups } from '@/lib/api'
import { getCurrencyDisplay, getCurrencyLabel } from '@/lib/currency'
import { handleServerError } from '@/lib/handle-server-error'
import {
  requireServerSuccess,
  translateServerText,
} from '@/lib/server-error-message'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'

import {
  createApiKey,
  updateApiKey,
  getApiKey,
  getTokenAutoGroups,
  getTokenServiceModes,
} from '../api'
import { ERROR_MESSAGES, SUCCESS_MESSAGES } from '../constants'
import {
  getApiKeyFormSchema,
  type ApiKeyFormValues,
  getApiKeyFormDefaultValues,
  transformFormDataToPayload,
  transformApiKeyToFormDefaults,
} from '../lib'
import { retailMappingDraft } from '../lib/api-key-form'
import type { ApiKey } from '../types'
import {
  ApiKeyGroupCombobox,
  type ApiKeyGroupOption,
} from './api-key-group-combobox'
import { useApiKeys } from './api-keys-provider'
import { AutoGroupOrderEditor } from './auto-group-order-editor'
import { RetailModelMappings } from './retail-model-mappings'

type ApiKeyMutateDrawerProps = {
  open: boolean
  onOpenChange: (open: boolean) => void
  currentRow?: ApiKey
}

/** 新建时选择分组，编辑时只替换已绑定分组的映射，均与密钥资料一起保存。
 * @param props 抽屉开关和当前行；不传当前行时使用新建流程。
 * @return 共用的密钥表单，托管和旧限价密钥不提供映射编辑。
 */
export function ApiKeysMutateDrawer({
  open,
  onOpenChange,
  currentRow,
}: ApiKeyMutateDrawerProps) {
  const { t } = useTranslation()
  const isUpdate = !!currentRow
  const currentRowId = currentRow?.id
  const { triggerRefresh } = useApiKeys()
  const queryClient = useQueryClient()
  const { status, loading: statusLoading } = useStatus()
  const retailSite = status?.site_mode === 'retail'
  const [isSubmitting, setIsSubmitting] = useState(false)
  const [advancedOpen, setAdvancedOpen] = useState(false)
  const [initializedTarget, setInitializedTarget] = useState<string | null>(
    null
  )
  const defaultUseAutoGroup = status?.default_use_auto_group === true

  const viewer = useAuthStore((state) => state.auth.user?.id)
  const sid = useAuthStore((state) => state.auth.session?.sid)
  const identity = `${viewer}:${sid}`
  const [mappingBase, setMappingBase] =
    useState<Awaited<ReturnType<typeof getRetailKeyPolicy>>>()
  const pricing = useQuery({
    queryKey: ['retail-key-pricing', identity, currentRowId, 'policy'],
    queryFn: ({ signal }) => getRetailKeyPolicy(currentRowId ?? 0, signal),
    enabled: open && currentRow?.service_mode === 'retail',
    retry: false,
    meta: { errorToast: false },
  })
  const hosting = useQuery({
    queryKey: ['gpt-hosting', 'key-choices', viewer, sid],
    queryFn: ({ signal }) => getHosting<HostingSelf>('self', signal),
    enabled: open && !statusLoading && !retailSite,
    retry: false,
    meta: { errorToast: false },
  })
  const seats = hosting.data?.seats || []
  const modes = useQuery({
    queryKey: ['key-service-modes', viewer, sid],
    queryFn: async () => requireServerSuccess(await getTokenServiceModes()),
    enabled: open,
    retry: false,
  })

  // Fetch models
  const { data: modelsData } = useQuery({
    queryKey: ['user-models'],
    queryFn: async () => requireServerSuccess(await getUserModels()),
    enabled: open,
    staleTime: 0,
  })

  // Fetch groups
  const {
    data: groupsData,
    isFetched: groupsFetched,
    isFetching: groupsFetching,
  } = useQuery({
    queryKey: ['user-groups'],
    queryFn: async () => requireServerSuccess(await getUserGroups()),
    enabled: open,
    staleTime: 0,
  })

  const {
    data: apiKeyData,
    isFetched: apiKeyFetched,
    isFetching: apiKeyFetching,
  } = useQuery({
    queryKey: ['api-key', identity, currentRowId],
    queryFn: async () =>
      requireServerSuccess(await getApiKey(currentRowId ?? 0)),
    enabled: open && isUpdate && currentRowId !== undefined,
    staleTime: 0,
  })

  const {
    data: autoGroupsData,
    isFetched: autoGroupsFetched,
    isFetching: autoGroupsFetching,
  } = useQuery({
    queryKey: ['token-auto-groups'],
    queryFn: async () => requireServerSuccess(await getTokenAutoGroups()),
    enabled: open,
    staleTime: 0,
  })

  const hostedModels = modelsData?.data || []
  const groups = useMemo<ApiKeyGroupOption[]>(
    () =>
      Object.entries(groupsData?.data || {}).map(([key, info]) => ({
        value: key,
        label: key,
        desc: info.desc ? translateServerText(t, info.desc) : key,
        ratio: info.ratio,
      })),
    [groupsData, t]
  )
  const backendHasAuto = groups.some((g) => g.value === 'auto')
  const availableAutoGroupNames = useMemo(
    () => groups.filter((group) => group.value !== 'auto').map((g) => g.value),
    [groups]
  )
  const globalAutoGroups = useMemo(() => {
    const available = new Set(availableAutoGroupNames)
    return (autoGroupsData?.data?.groups || []).filter((group) =>
      available.has(group)
    )
  }, [autoGroupsData, availableAutoGroupNames])
  const globalAutoGroupOptions = useMemo(() => {
    const groupsByValue = new Map(groups.map((group) => [group.value, group]))
    return globalAutoGroups.flatMap((group) => {
      const option = groupsByValue.get(group)
      return option ? [option] : []
    })
  }, [globalAutoGroups, groups])
  const maxAutoGroups =
    Number.isInteger(autoGroupsData?.data?.max_count) &&
    Number(autoGroupsData?.data?.max_count) > 0
      ? Number(autoGroupsData?.data?.max_count)
      : 5
  const schema = useMemo(
    () => getApiKeyFormSchema(t, maxAutoGroups),
    [t, maxAutoGroups]
  )

  const form = useForm<ApiKeyFormValues>({
    resolver: zodResolver(schema),
    defaultValues: getApiKeyFormDefaultValues(defaultUseAutoGroup),
  })

  const formTarget = currentRow
    ? `update:${identity}:${currentRow.id}`
    : 'create'
  // 关闭或切换目标时立即丢弃上个目标的报价快照，不能沿用旧版本提交。
  if (
    initializedTarget !== null &&
    (!open || initializedTarget !== formTarget)
  ) {
    setInitializedTarget(null)
    setMappingBase(undefined)
  }
  // 同一把 Key 的后台刷新不应覆盖用户正在编辑的内容；换行或重新打开时丢弃草稿。
  useEffect(() => {
    if (!open) {
      form.reset(
        getApiKeyFormDefaultValues(defaultUseAutoGroup && backendHasAuto)
      )
      return
    }
    if (
      !groupsFetched ||
      groupsFetching ||
      !autoGroupsFetched ||
      autoGroupsFetching
    ) {
      return
    }
    if (isUpdate && (!apiKeyFetched || apiKeyFetching)) return
    if (!isUpdate && statusLoading) return

    if (initializedTarget === formTarget) return
    if (isUpdate && currentRow) {
      if (apiKeyData?.success && apiKeyData.data) {
        form.reset(
          transformApiKeyToFormDefaults(
            apiKeyData.data,
            availableAutoGroupNames,
            maxAutoGroups
          )
        )
      } else {
        return
      }
    } else {
      form.reset({
        ...getApiKeyFormDefaultValues(
          !retailSite && defaultUseAutoGroup && backendHasAuto
        ),
        service_mode: retailSite ? 'retail' : '',
      })
    }
    // reset 会通知 useWatch 订阅者，等订阅值生效再允许提交。切换抽屉时取消上一行的就绪通知。
    let active = true
    queueMicrotask(() => {
      if (active) setInitializedTarget(formTarget)
    })
    return () => {
      active = false
    }
  }, [
    open,
    isUpdate,
    currentRow,
    form,
    defaultUseAutoGroup,
    statusLoading,
    retailSite,
    backendHasAuto,
    groupsFetched,
    groupsFetching,
    autoGroupsFetched,
    autoGroupsFetching,
    apiKeyData,
    apiKeyFetched,
    apiKeyFetching,
    availableAutoGroupNames,
    maxAutoGroups,
    initializedTarget,
    formTarget,
  ])

  const isFormInitialized = initializedTarget === formTarget
  const selectedGroup = useWatch({ control: form.control, name: 'group' })
  const retailMode =
    useWatch({ control: form.control, name: 'service_mode' }) === 'retail'
  const saved = isUpdate ? (mappingBase ?? pricing.data) : undefined
  const selectedGroupId = useWatch({
    control: form.control,
    name: 'call_product_id',
  })
  const productId = isUpdate ? saved?.policy.product_id : selectedGroupId
  const catalog = useQuery({
    queryKey: ['retail-catalog', viewer, sid],
    queryFn: ({ signal }) => getRetailCatalog(signal),
    enabled: open && retailMode && (!isUpdate || !!saved?.policy.group_current),
    retry: false,
    meta: { errorToast: false },
  })
  const models = retailMode ? modes.data?.data?.models || [] : hostedModels
  const product = catalog.data?.products.find((item) => item.id === productId)
  const originalRules = saved?.policy.model_mappings ?? []
  const rules =
    useWatch({ control: form.control, name: 'model_mappings' }) ?? originalRules
  const draft = retailMappingDraft(product, rules, t)
  // 仅编辑名称、额度或把草稿改回原样时，不重写策略；已下架的目标也不应阻塞这些修改。
  const mappingsChanged =
    isUpdate &&
    (rules.length !== originalRules.length ||
      rules.some(
        (rule, index) =>
          rule.source !== originalRules[index]?.source ||
          rule.target !== originalRules[index]?.target
      ))
  const invalidMappings =
    retailMode &&
    ((!isUpdate && !draft.valid) ||
      (mappingsChanged &&
        (!mappingBase || !draft.valid || !product || catalog.isError)))
  const showMappings =
    !isUpdate || (isFormInitialized && saved?.policy.group_current)
  const showCatalogError = showMappings && catalog.isError
  const showPolicyError = isUpdate && !mappingBase && pricing.isError
  const showPricingLoader =
    (isUpdate && !mappingBase && pricing.isPending) ||
    (showMappings && catalog.isPending)

  // 只为新密钥选择默认组。目录可能已下架历史分组，编辑名称时不能顺带切组。
  useEffect(() => {
    if (!open || !isFormInitialized || isUpdate || groups.length === 0) return
    const currentGroup = selectedGroup
    if (currentGroup && !groups.some((g) => g.value === currentGroup)) {
      const fallback =
        groups.find((g) => g.value === 'default')?.value ??
        groups[0]?.value ??
        ''
      form.setValue('group', fallback)
      if (currentGroup === 'auto') {
        form.setValue('auto_groups', [])
        form.setValue('auto_groups_mode', 'inherit')
        form.setValue('cross_group_retry', false)
      }
    }
  }, [open, isFormInitialized, isUpdate, groups, form, selectedGroup])

  /** 只在用户修改映射时提交初次编辑的版本和完整规则，空列表明确删除全部映射。
   * @param data 通过表单校验的密钥资料；已有密钥不得通过编辑接口切组。
   */
  const onSubmit = async (data: ApiKeyFormValues) => {
    if (!isFormInitialized || isSubmitting || invalidMappings) return
    setIsSubmitting(true)
    try {
      if (
        data.service_mode !== 'retail' &&
        seats.length > 1 &&
        !data.hosting_seat_id
      ) {
        form.setError('hosting_seat_id', {
          message: t('Select a hosted account'),
        })
        return
      }
      if (
        !isUpdate &&
        data.service_mode === 'retail' &&
        (catalog.isError ||
          !catalog.data?.products.some(
            (product) => product.id === data.call_product_id
          ))
      ) {
        form.setError('call_product_id', { message: t('Select a call group') })
        return
      }
      const basePayload = transformFormDataToPayload(data)
      if (!isUpdate && data.service_mode === 'retail') {
        // 两种创建参数互斥，未添加映射的 Key 继续使用原来的分组字段。
        if (data.model_mappings?.length && data.call_product_id) {
          basePayload.retail_policy = retailMappingPolicy(
            data.call_product_id,
            data.model_mappings
          )
        } else {
          basePayload.retail_product_id = data.call_product_id
        }
      }
      if (data.service_mode !== 'retail' && seats.length) {
        basePayload.hosting_seat_id =
          data.hosting_seat_id || seats[0]?.grant?.seat_id
        basePayload.group = ''
        basePayload.auto_groups = []
        basePayload.cross_group_retry = false
      }

      if (isUpdate && currentRow) {
        if (
          retailMode &&
          mappingsChanged &&
          mappingBase &&
          data.model_mappings
        ) {
          basePayload.retail_mapping_update = {
            expected_revision: mappingBase.revision,
            model_mappings: data.model_mappings,
          }
        }
        const result = await updateApiKey({
          ...basePayload,
          id: currentRow.id,
        })
        if (result.success) {
          if (basePayload.retail_mapping_update) {
            // 列表摘要和分组弹窗分别缓存了同一策略，必须一起失效。
            void queryClient.invalidateQueries({
              queryKey: ['retail-key-pricing', identity, currentRow.id],
            })
          }
          toast.success(t(SUCCESS_MESSAGES.API_KEY_UPDATED))
          onOpenChange(false)
          triggerRefresh()
        } else {
          handleServerError(result, t(ERROR_MESSAGES.UPDATE_FAILED))
        }
      } else {
        // Create mode - handle batch creation
        const count = data.tokenCount || 1
        let successCount = 0

        for (let i = 0; i < count; i++) {
          try {
            const result = await createApiKey({
              ...basePayload,
              name:
                i === 0 && data.name
                  ? data.name
                  : `${data.name || 'default'}-${Math.random().toString(36).slice(2, 8)}`,
            })
            if (result.success) {
              successCount++
            } else {
              handleServerError(result, t(ERROR_MESSAGES.CREATE_FAILED))
              break
            }
          } catch (error) {
            // Close and refresh a partially successful batch below, even when
            // a later network request fails, so retry cannot duplicate confirmed keys.
            handleServerError(error, t(ERROR_MESSAGES.CREATE_FAILED))
            break
          }
        }

        if (successCount > 0) {
          toast.success(
            t('Successfully created {{count}} API Key(s)', {
              count: successCount,
            })
          )
          onOpenChange(false)
          triggerRefresh()
        }
      }
    } catch (error) {
      handleServerError(error, t(ERROR_MESSAGES.UNEXPECTED))
    } finally {
      setIsSubmitting(false)
    }
  }

  const onInvalid: SubmitErrorHandler<ApiKeyFormValues> = () => {
    toast.error(t('Please fix the highlighted fields before saving'))
  }

  const handleSetExpiry = (months: number, days: number, hours: number) => {
    if (months === 0 && days === 0 && hours === 0) {
      form.setValue('expired_time', null)
      return
    }

    const now = new Date()
    now.setMonth(now.getMonth() + months)
    now.setDate(now.getDate() + days)
    now.setHours(now.getHours() + hours)

    form.setValue('expired_time', now)
  }

  const { meta: currencyMeta } = getCurrencyDisplay()
  const currencyLabel = retailMode ? 'CNY' : getCurrencyLabel()
  const tokensOnly = !retailMode && currencyMeta.kind === 'tokens'
  const standardQuotaStep = tokensOnly ? 1 : 0.01
  const quotaLabel = retailMode
    ? t('Lifetime spending limit (CNY)')
    : t('Quota ({{currency}})', { currency: currencyLabel })
  const quotaPlaceholder = tokensOnly
    ? t('Enter quota in tokens')
    : t('Enter quota in {{currency}}', { currency: currencyLabel })
  const autoGroupsMode = useWatch({
    control: form.control,
    name: 'auto_groups_mode',
  })
  const unlimitedQuota = useWatch({
    control: form.control,
    name: 'unlimited_quota',
  })

  return (
    <Sheet
      open={open}
      onOpenChange={(v) => {
        if (isSubmitting) return
        onOpenChange(v)
        if (!v) {
          form.reset()
        }
      }}
    >
      <SheetContent
        className={sideDrawerContentClassName('max-w-none sm:!max-w-[620px]')}
      >
        <SheetHeader className={sideDrawerHeaderClassName()}>
          <SheetTitle>
            {isUpdate ? t('Update API Key') : t('Create API Key')}
          </SheetTitle>
          <SheetDescription>
            {isUpdate
              ? t('Update the API key by providing necessary info.')
              : t('Add a new API key by providing necessary info.')}
          </SheetDescription>
        </SheetHeader>
        <Form {...form}>
          <form
            id='api-key-form'
            onSubmit={(event) => form.handleSubmit(onSubmit, onInvalid)(event)}
            aria-busy={!isFormInitialized}
            inert={!isFormInitialized || isSubmitting ? true : undefined}
            className={sideDrawerFormClassName('gap-5')}
          >
            <SideDrawerSection>
              <SideDrawerSectionHeader
                title={t('Basic Information')}
                description={t('Set API key basic information')}
                icon={<KeyRound className='size-4' />}
                iconTone='info'
              />
              <FormField
                control={form.control}
                name='name'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Name')}</FormLabel>
                    <FormControl>
                      <Input {...field} placeholder={t('Enter a name')} />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />

              {!retailSite && (modes.data?.data?.retail || retailMode) && (
                <FormField
                  control={form.control}
                  name='service_mode'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('API service')}</FormLabel>
                      <FormControl>
                        <NativeSelect
                          value={field.value}
                          disabled={isUpdate}
                          onChange={field.onChange}
                        >
                          <NativeSelectOption value=''>
                            {t('Existing account service')}
                          </NativeSelectOption>
                          <NativeSelectOption value='retail'>
                            {t('Pay as you go API')}
                          </NativeSelectOption>
                          {field.value === 'hosting' && (
                            <NativeSelectOption value='hosting'>
                              {t('Hosted account')}
                            </NativeSelectOption>
                          )}
                        </NativeSelect>
                      </FormControl>
                      <FormDescription>
                        {retailMode
                          ? t(
                              'Uses platform supply and charges your wallet. Hosted accounts are not used.'
                            )
                          : t(
                              'Keeps your existing account routing and billing.'
                            )}
                      </FormDescription>
                      {isUpdate && (
                        <FormDescription>
                          {t('Create a new API key to change its service mode')}
                        </FormDescription>
                      )}
                      <FormMessage />
                    </FormItem>
                  )}
                />
              )}
              {retailSite && (
                <p className='text-muted-foreground text-sm'>
                  {t(
                    'API usage is charged to your wallet at the listed model prices.'
                  )}
                </p>
              )}
              {retailMode && !isUpdate && (
                <FormField
                  control={form.control}
                  name='call_product_id'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Call group')}</FormLabel>
                      <FormControl>
                        <NativeSelect
                          value={field.value || ''}
                          onChange={(event) => {
                            form.setValue('model_mappings', [])
                            field.onChange(event)
                          }}
                          disabled={!catalog.data || catalog.isError}
                        >
                          <NativeSelectOption value=''>
                            {t('Select a call group')}
                          </NativeSelectOption>
                          {catalog.data?.products.map((product) => (
                            <NativeSelectOption
                              key={product.id}
                              value={product.id}
                            >
                              {retailGroupLabel(product)}
                            </NativeSelectOption>
                          ))}
                        </NativeSelect>
                      </FormControl>
                      <FormDescription>
                        {t(
                          'Choose the model route for this key. Your account group stays unchanged.'
                        )}
                      </FormDescription>
                      <FormMessage />
                    </FormItem>
                  )}
                />
              )}
              {retailMode && isFormInitialized && (
                <>
                  {isUpdate && showMappings && product && (
                    <p className='text-muted-foreground text-sm'>
                      {t('Call group')}: {retailGroupLabel(product)}
                    </p>
                  )}
                  {(showPolicyError || showCatalogError) && (
                    <ErrorState
                      title={t('Unable to load retail pricing')}
                      onRetry={() => {
                        if (showPolicyError) void pricing.refetch()
                        if (showCatalogError) void catalog.refetch()
                      }}
                    />
                  )}
                  {showPricingLoader && (
                    <LoadingState inline message={t('Loading...')} />
                  )}
                  {showMappings && !showPolicyError && !showPricingLoader && (
                    <RetailModelMappings
                      draft={draft}
                      disabled={isSubmitting || catalog.isError}
                      onChange={(mappings) => {
                        // 首次动手时固定分组和版本，后台重新拉取不能让旧草稿覆盖其他窗口的修改。
                        if (isUpdate && !mappingBase) {
                          setMappingBase(pricing.data)
                        }
                        form.setValue('model_mappings', mappings, {
                          shouldDirty: true,
                        })
                      }}
                    />
                  )}
                  {showMappings && catalog.data?.products.length === 0 && (
                    <p role='status'>
                      {t(
                        'No call groups are available. Contact the administrator.'
                      )}
                    </p>
                  )}
                </>
              )}
              {!retailMode && !!seats.length && (
                <FormField
                  control={form.control}
                  name='hosting_seat_id'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Hosted account for this key')}</FormLabel>
                      <FormControl>
                        <NativeSelect
                          value={field.value || ''}
                          onChange={field.onChange}
                        >
                          <NativeSelectOption value=''>
                            {t('Select a hosted account')}
                          </NativeSelectOption>
                          {seats.map((seat, index) => (
                            <NativeSelectOption
                              key={seat.grant?.seat_id}
                              value={seat.grant?.seat_id}
                            >
                              {t('Seat {{number}}', { number: index + 1 })} ·{' '}
                              {seat.binding?.platform === 'claude'
                                ? 'Claude'
                                : 'GPT'}{' '}
                              ·{' '}
                              {seat.binding?.account_label ||
                                t('Not connected')}
                              {!seat.valid ? ` · ${t('Inactive')}` : ''}
                            </NativeSelectOption>
                          ))}
                        </NativeSelect>
                      </FormControl>
                      <FormDescription>
                        {t(
                          'This key uses only the selected account. Other accounts are never used as fallbacks.'
                        )}
                      </FormDescription>
                      <FormMessage />
                    </FormItem>
                  )}
                />
              )}
              {!retailMode && !seats.length && (
                <FormField
                  control={form.control}
                  name='group'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Group')}</FormLabel>
                      <FormControl>
                        <ApiKeyGroupCombobox
                          options={groups}
                          value={field.value}
                          onValueChange={(group) => {
                            field.onChange(group)
                            if (group === 'auto') {
                              form.setValue('cross_group_retry', true, {
                                shouldDirty: true,
                              })
                              return
                            }
                            form.setValue('cross_group_retry', false, {
                              shouldDirty: true,
                            })
                          }}
                          placeholder={t('Select a group')}
                        />
                      </FormControl>
                      <FormMessage />
                    </FormItem>
                  )}
                />
              )}

              {!retailMode && !seats.length && selectedGroup === 'auto' && (
                <FormField
                  control={form.control}
                  name='auto_groups'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Auto group order')}</FormLabel>
                      <FormDescription>
                        {t(
                          'Choose and order the groups this API key will try.'
                        )}
                      </FormDescription>
                      <FormControl>
                        <AutoGroupOrderEditor
                          value={field.value}
                          mode={autoGroupsMode}
                          options={groups}
                          globalOptions={globalAutoGroupOptions}
                          maxCount={maxAutoGroups}
                          onChange={(value) => {
                            form.setValue('auto_groups_mode', value.mode, {
                              shouldDirty: true,
                              shouldValidate: false,
                            })
                            form.setValue(
                              'auto_groups',
                              value.groups.slice(0, maxAutoGroups),
                              {
                                shouldDirty: true,
                                shouldValidate: true,
                              }
                            )
                          }}
                        />
                      </FormControl>
                      <FormMessage />
                    </FormItem>
                  )}
                />
              )}

              {!retailMode && !seats.length && selectedGroup === 'auto' && (
                <FormField
                  control={form.control}
                  name='cross_group_retry'
                  render={({ field }) => (
                    <FormItem className={sideDrawerSwitchItemClassName()}>
                      <div className='flex flex-col gap-0.5'>
                        <FormLabel className='text-sm'>
                          {t('Cross-group retry')}
                        </FormLabel>
                        <FormDescription className='line-clamp-2 text-xs sm:line-clamp-none'>
                          {t(
                            'When enabled, if channels in the current group fail, it will try channels in the next group in order.'
                          )}
                          <RelatedPolicyLink section='routing' />
                        </FormDescription>
                      </div>
                      <FormControl>
                        <Switch
                          checked={!!field.value}
                          onCheckedChange={field.onChange}
                        />
                      </FormControl>
                    </FormItem>
                  )}
                />
              )}

              <FormField
                control={form.control}
                name='expired_time'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Expiration Time')}</FormLabel>
                    <div className='grid gap-2 sm:grid-cols-[minmax(0,1fr)_auto] sm:items-center'>
                      <FormControl>
                        <DateTimePicker
                          value={field.value ?? undefined}
                          onChange={(date) => field.onChange(date ?? null)}
                          placeholder={t('Never expires')}
                          className='min-w-0 [&_input[type=time]]:w-24 sm:[&_input[type=time]]:w-32'
                        />
                      </FormControl>
                      <div className='grid grid-cols-4 gap-2 sm:flex'>
                        <Button
                          type='button'
                          variant='outline'
                          size='sm'
                          className='px-2 text-xs sm:px-3 sm:text-sm'
                          onClick={() => handleSetExpiry(0, 0, 0)}
                        >
                          {t('Never')}
                        </Button>
                        <Button
                          type='button'
                          variant='outline'
                          size='sm'
                          className='px-2 text-xs sm:px-3 sm:text-sm'
                          onClick={() => handleSetExpiry(1, 0, 0)}
                        >
                          {t('1 Month')}
                        </Button>
                        <Button
                          type='button'
                          variant='outline'
                          size='sm'
                          className='px-2 text-xs sm:px-3 sm:text-sm'
                          onClick={() => handleSetExpiry(0, 1, 0)}
                        >
                          {t('1 Day')}
                        </Button>
                        <Button
                          type='button'
                          variant='outline'
                          size='sm'
                          className='px-2 text-xs sm:px-3 sm:text-sm'
                          onClick={() => handleSetExpiry(0, 0, 1)}
                        >
                          {t('1 Hour')}
                        </Button>
                      </div>
                    </div>
                    <FormMessage />
                  </FormItem>
                )}
              />

              {!isUpdate && (
                <FormField
                  control={form.control}
                  name='tokenCount'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Quantity')}</FormLabel>
                      <FormControl>
                        <Input
                          {...field}
                          type='number'
                          min='1'
                          placeholder={t('Number of keys to create')}
                          onChange={(e) =>
                            field.onChange(
                              Number.parseInt(e.target.value, 10) || 1
                            )
                          }
                        />
                      </FormControl>
                      <FormDescription>
                        {t(
                          'Create multiple API keys at once (random suffix will be added to names)'
                        )}
                      </FormDescription>
                      <FormMessage />
                    </FormItem>
                  )}
                />
              )}
            </SideDrawerSection>

            <SideDrawerSection>
              <SideDrawerSectionHeader
                title={retailMode ? t('Spending limit') : t('Quota Settings')}
                description={
                  retailMode
                    ? t(
                        'Includes prior usage and pending reservations. Does not reset.'
                      )
                    : t('Set quota amount and limits')
                }
                icon={<WalletCards className='size-4' />}
                iconTone='success'
              />
              {!unlimitedQuota && (
                <FormField
                  control={form.control}
                  name='remain_quota_dollars'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{quotaLabel}</FormLabel>
                      <FormControl>
                        <Input
                          {...field}
                          type='number'
                          min={0}
                          step={retailMode ? 'any' : standardQuotaStep}
                          placeholder={quotaPlaceholder}
                          onChange={(e) =>
                            field.onChange(
                              e.target.value === ''
                                ? undefined
                                : Number(e.target.value)
                            )
                          }
                        />
                      </FormControl>
                      <FormDescription>
                        {tokensOnly
                          ? t('Enter the quota amount in tokens')
                          : t('Enter the quota amount in {{currency}}', {
                              currency: currencyLabel,
                            })}
                      </FormDescription>
                      <FormMessage />
                    </FormItem>
                  )}
                />
              )}

              <FormField
                control={form.control}
                name='unlimited_quota'
                render={({ field }) => (
                  <FormItem className={sideDrawerSwitchItemClassName()}>
                    <div className='flex flex-col gap-0.5'>
                      <FormLabel className='text-sm'>
                        {t('Unlimited Quota')}
                      </FormLabel>
                      <FormDescription className='text-xs'>
                        {t('Enable unlimited quota for this API key')}
                      </FormDescription>
                    </div>
                    <FormControl>
                      <Switch
                        checked={field.value}
                        onCheckedChange={field.onChange}
                      />
                    </FormControl>
                  </FormItem>
                )}
              />
            </SideDrawerSection>

            <Collapsible open={advancedOpen} onOpenChange={setAdvancedOpen}>
              <SideDrawerSection>
                <CollapsibleTrigger
                  render={
                    <button
                      type='button'
                      className='hover:bg-muted/40 flex w-full items-center gap-3 rounded-md py-1.5 text-left transition-colors'
                    />
                  }
                >
                  <SideDrawerSectionHeader
                    className='flex-1'
                    title={t('Advanced Settings')}
                    description={t('Set API key access restrictions')}
                    icon={<Settings2 className='size-4' />}
                  />
                  <ChevronDown
                    className={cn(
                      'text-muted-foreground size-4 shrink-0 transition-transform',
                      advancedOpen && 'rotate-180'
                    )}
                  />
                </CollapsibleTrigger>
                <CollapsibleContent>
                  <div className='flex flex-col gap-4 pt-2'>
                    <FormField
                      control={form.control}
                      name='model_limits'
                      render={({ field }) => (
                        <FormItem>
                          <FormLabel>{t('Model Limits')}</FormLabel>
                          <FormControl>
                            <MultiSelect
                              options={models.map((m) => ({
                                label: m,
                                value: m,
                              }))}
                              selected={field.value}
                              onChange={field.onChange}
                              placeholder={t(
                                'Select models (empty for allow all)'
                              )}
                            />
                          </FormControl>
                          <FormDescription>
                            {t('Limit which models can be used with this key')}
                          </FormDescription>
                          <FormMessage />
                        </FormItem>
                      )}
                    />

                    <FormField
                      control={form.control}
                      name='allow_ips'
                      render={({ field }) => (
                        <FormItem>
                          <FormLabel>
                            {t('IP Whitelist (supports CIDR)')}
                          </FormLabel>
                          <FormControl>
                            <Textarea
                              {...field}
                              className='min-h-20 resize-none'
                              placeholder={t(
                                'One IP per line (empty for no restriction)'
                              )}
                              rows={3}
                            />
                          </FormControl>
                          <FormDescription>
                            {t(
                              'Do not over-trust this feature. IP may be spoofed. Please use with nginx, CDN and other gateways.'
                            )}
                          </FormDescription>
                          <FormMessage />
                        </FormItem>
                      )}
                    />

                    <FormField
                      control={form.control}
                      name='allow_user_quota_query'
                      render={({ field }) => (
                        <FormItem className={sideDrawerSwitchItemClassName()}>
                          <div className='flex flex-col gap-0.5'>
                            <FormLabel className='text-sm'>
                              {t('Allow querying user quota')}
                            </FormLabel>
                            <FormDescription className='text-xs'>
                              {t(
                                "When enabled, this API key can be used to check your account's remaining and used quota."
                              )}
                            </FormDescription>
                          </div>
                          <FormControl>
                            <Switch
                              checked={field.value}
                              onCheckedChange={field.onChange}
                            />
                          </FormControl>
                        </FormItem>
                      )}
                    />
                  </div>
                </CollapsibleContent>
              </SideDrawerSection>
            </Collapsible>
          </form>
        </Form>
        <SheetFooter className={sideDrawerFooterClassName()}>
          <SheetClose
            render={<Button variant='outline' className='w-full sm:w-auto' />}
          >
            {t('Close')}
          </SheetClose>
          <Button
            type='button'
            onClick={form.handleSubmit(onSubmit, onInvalid)}
            disabled={!isFormInitialized || isSubmitting || invalidMappings}
            className='w-full sm:w-auto'
          >
            {isSubmitting ? t('Saving...') : t('Save changes')}
          </Button>
        </SheetFooter>
      </SheetContent>
    </Sheet>
  )
}
