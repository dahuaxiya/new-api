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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useRef, useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import {
  SideDrawerSection,
  sideDrawerContentClassName,
  sideDrawerFooterClassName,
  sideDrawerFormClassName,
  sideDrawerHeaderClassName,
  sideDrawerSwitchItemClassName,
} from '@/components/drawer-layout'
import { ErrorState } from '@/components/error-state'
import { JsonEditor } from '@/components/json-editor'
import { LoadingState } from '@/components/loading-state'
import { LobeIconField } from '@/components/lobe-icon-field'
import { TagInput } from '@/components/tag-input'
import { Alert, AlertDescription } from '@/components/ui/alert'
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
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import { Switch } from '@/components/ui/switch'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { Textarea } from '@/components/ui/textarea'
import { refreshRetailCatalogs } from '@/features/channels/retail-catalog-cache'
import { useCanEditModelPricing } from '@/features/model-pricing/api'
import { ModelPricingPanel } from '@/features/model-pricing/model-pricing-panel'
import {
  requireServerSuccess,
  createServerError,
  getServerErrorMessage,
} from '@/lib/server-error-message'

import { createModel, updateModel, getModel, getVendors } from '../../api'
import { getNameRuleOptions, ENDPOINT_TEMPLATES } from '../../constants'
import { modelsQueryKeys, vendorsQueryKeys } from '../../lib'
import {
  modelFormSchema,
  transformModelToFormDefaults,
  transformFormDataToModelPayload,
  type ModelFormValues,
} from '../../lib/model-form'
import type { Model } from '../../types'
import { useModelPriceSource } from '../../use-model-price-source'
import { ModelCapabilities } from '../model-capabilities'
import { ModelConnections } from '../model-connections'
import { RetailPriceDetails } from '../retail-model-prices'

/** 从资料和定价打开的抽屉共用同一价格来源，匹配规则必须先选具体模型。
 * @param props 当前模型、首次展示的标签页、切换型号和关闭回调。
 * @return 可编辑资料并查看当前有效报价的抽屉。
 */
export function ModelMutateDrawer(props: {
  open: boolean
  onOpenChange: (open: boolean) => void
  currentRow?: Model | null
  onOpenModel?: (model: Model) => void
  initialSection?: 'metadata' | 'pricing'
}) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const priceSource = useModelPriceSource()
  const canEdit = useCanEditModelPricing()
  const [createdModel, setCreatedModel] = useState<{
    source: Model | null | undefined
    model: Model
  } | null>(null)
  const currentRow =
    createdModel && createdModel.source === props.currentRow
      ? createdModel.model
      : props.currentRow
  const isEditing = Boolean(currentRow?.id)
  const hasModelName = Boolean(currentRow?.model_name)
  const [section, setSection] = useState<string>(
    props.initialSection ?? 'metadata'
  )
  const [pricingName, setPricingName] = useState('')
  const [pricingVisited, setPricingVisited] = useState(
    props.initialSection === 'pricing'
  )
  const [pricingDirty, setPricingDirty] = useState(false)
  // 关闭和切换定价型号共用一个确认框。取消时必须一起丢弃操作和目标，避免下次关闭执行旧切换。
  const [pendingAction, setPendingAction] = useState<
    { type: 'close' } | { type: 'switch'; name: string } | null
  >(null)
  const loadedKey = useRef('')
  const form = useForm({
    resolver: zodResolver(modelFormSchema),
    defaultValues: transformModelToFormDefaults({
      model_name: '',
      status: 1,
      sync_official: 1,
      name_rule: 0,
    } as Model),
  })
  const vendorsQuery = useQuery({
    queryKey: vendorsQueryKeys.list(),
    queryFn: async () =>
      requireServerSuccess(await getVendors({ page_size: 1000 })),
    enabled: props.open,
  })
  const vendors = vendorsQuery.data?.data?.items ?? []
  const selectedVendor = vendors.find(
    (vendor) => vendor.id === form.watch('vendor_id')
  )
  const modelQuery = useQuery({
    queryKey: modelsQueryKeys.detail(currentRow?.id ?? 0),
    queryFn: async () => {
      if (!currentRow?.id) throw new Error(t('Model ID is required'))
      const response = await getModel(currentRow.id)
      if (!response.success || !response.data) {
        throw createServerError(response, t('Failed to load model'))
      }
      return response.data
    },
    enabled: props.open && isEditing,
  })
  const savedModel = modelQuery.data ?? currentRow
  const pricedModel =
    savedModel?.name_rule === 0 ? savedModel.model_name : pricingName

  useEffect(() => {
    if (!props.open) return
    setSection(props.initialSection ?? 'metadata')
    setPricingVisited(props.initialSection === 'pricing')
    setPricingName('')
    setPricingDirty(false)
    setPendingAction(null)
  }, [
    props.open,
    props.initialSection,
    props.currentRow?.id,
    props.currentRow?.model_name,
  ])

  useEffect(() => {
    if (!props.open) {
      setCreatedModel(null)
      loadedKey.current = ''
      return
    }
    const key = currentRow?.id
      ? `metadata:${currentRow.id}`
      : `channel:${currentRow?.model_name ?? ''}`
    if (loadedKey.current === key || (isEditing && !modelQuery.data)) return
    form.reset(
      transformModelToFormDefaults(
        (isEditing
          ? modelQuery.data
          : {
              model_name: currentRow?.model_name ?? '',
              status: 1,
              sync_official: 1,
              name_rule: 0,
            }) as Model
      )
    )
    loadedKey.current = key
  }, [props.open, currentRow, isEditing, modelQuery.data, form])

  const save = useMutation({
    meta: { errorToast: false },
    onMutate: () => form.clearErrors('root.server'),
    mutationFn: async (values: ModelFormValues) => {
      if (pricingDirty && values.model_name !== currentRow?.model_name) {
        throw new Error(
          t('Save or discard pricing changes before renaming metadata.')
        )
      }
      const payload = transformFormDataToModelPayload(values)
      // 型号改名不能把旧型号的人工许可带到新名称；其余资料保存时不回写未变更的全局开关。
      if (
        priceSource.retail &&
        currentRow?.id &&
        values.model_name !== currentRow.model_name
      ) {
        payload.chat_image_mode = 'auto'
      } else if (
        currentRow?.id &&
        !form.getFieldState('chat_image_mode').isDirty
      ) {
        delete payload.chat_image_mode
      }
      const response = currentRow?.id
        ? await updateModel({ ...payload, id: currentRow.id })
        : await createModel(payload)
      if (!response.success) {
        throw createServerError(response, t('Operation failed'))
      }
      return response
    },
    onSuccess: async (response) => {
      form.reset(form.getValues())
      if (response.data?.id) {
        if (!currentRow?.id) {
          setCreatedModel({ source: props.currentRow, model: response.data })
        }
        queryClient.setQueryData(
          modelsQueryKeys.detail(response.data.id),
          response.data
        )
      }
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: modelsQueryKeys.all }),
        queryClient.invalidateQueries({ queryKey: ['pricing'] }),
        queryClient.invalidateQueries({ queryKey: vendorsQueryKeys.all }),
        priceSource.retail && refreshRetailCatalogs(queryClient),
      ])
      toast.success(t('Model metadata saved'))
      if (!pricingDirty) props.onOpenChange(false)
    },
    onError: (error) => {
      form.setError('root.server', {
        message: getServerErrorMessage(error, t('Operation failed')),
      })
    },
  })
  const isSubmitting = save.isPending
  const handleFillEndpointTemplate = (key: string) => {
    const template = ENDPOINT_TEMPLATES[key]
    if (template) {
      form.setValue('endpoints', JSON.stringify({ [key]: template }, null, 2), {
        shouldDirty: true,
      })
    }
  }
  const metadataDirty = form.formState.isDirty
  const exactModel = form.watch('name_rule') === 0
  const exactName = form.watch('model_name')
  const imageModes = [
    { value: 'auto', label: t('Automatic (model capabilities)') },
    { value: 'enabled', label: t('Allow image input') },
    { value: 'disabled', label: t('Block image input') },
  ] as const
  const close = (open: boolean) => {
    if (!open && isSubmitting) return
    if (!open && (metadataDirty || pricingDirty)) {
      setPendingAction({ type: 'close' })
      return
    }
    props.onOpenChange(open)
  }

  return (
    <>
      <Sheet open={props.open} onOpenChange={close}>
        <SheetContent
          className={sideDrawerContentClassName('sm:max-w-[1280px]')}
        >
          <SheetHeader className={sideDrawerHeaderClassName()}>
            <SheetTitle className='pr-6 break-all'>
              {hasModelName ? currentRow?.model_name : t('Create Model')}
            </SheetTitle>
            <SheetDescription>
              {t(
                'Manage metadata, pricing, and channel connections. Each section saves separately.'
              )}
            </SheetDescription>
          </SheetHeader>
          <Tabs
            value={section}
            onValueChange={(value) => {
              setSection(value)
              if (value === 'pricing') setPricingVisited(true)
            }}
            className='shrink-0 px-4'
          >
            <TabsList className='grid w-full grid-cols-3 group-data-horizontal/tabs:h-auto'>
              <TabsTrigger
                value='metadata'
                className='h-auto min-w-0 whitespace-normal'
              >
                {t('Model metadata')}
              </TabsTrigger>
              <TabsTrigger
                value='pricing'
                disabled={!hasModelName}
                className='h-auto min-w-0 whitespace-normal'
              >
                {t('Pricing')}
              </TabsTrigger>
              <TabsTrigger
                value='connections'
                disabled={!hasModelName}
                className='h-auto min-w-0 whitespace-normal'
              >
                {t('Channels and groups')}
              </TabsTrigger>
            </TabsList>
          </Tabs>
          {props.open && section === 'metadata' && (
            <>
              {modelQuery.isError ? (
                <ErrorState
                  description={modelQuery.error.message}
                  onRetry={() => void modelQuery.refetch()}
                />
              ) : null}
              {isEditing && modelQuery.isPending && <LoadingState />}
              {!modelQuery.isError && !(isEditing && modelQuery.isPending) && (
                <Form {...form}>
                  <form
                    id='model-form'
                    onSubmit={form.handleSubmit((values) =>
                      save.mutate(values)
                    )}
                    className={sideDrawerFormClassName()}
                  >
                    {/* Basic Information */}
                    <SideDrawerSection>
                      <h3 className='text-sm font-semibold'>
                        {t('Basic Information')}
                      </h3>

                      <FormField
                        control={form.control}
                        name='model_name'
                        render={({ field }) => (
                          <FormItem>
                            <FormLabel required>{t('Model Name')}</FormLabel>
                            <FormControl>
                              <Input
                                placeholder={t('gpt-4, claude-3-opus, etc.')}
                                {...field}
                                onChange={(event) => {
                                  // 名称决定能力作用对象；切换到别名或非 Chat 型号时不能提交先前隐藏的选择。
                                  field.onChange(event)
                                  if (priceSource.retail) {
                                    form.setValue(
                                      'chat_image_mode',
                                      event.target.value ===
                                        savedModel?.model_name
                                        ? (savedModel?.chat_image_mode ??
                                            'auto')
                                        : 'auto',
                                      { shouldDirty: true }
                                    )
                                  }
                                }}
                              />
                            </FormControl>
                            <FormDescription>
                              {t('The unique identifier for this model')}
                              {isEditing &&
                                form.watch('model_name') !==
                                  currentRow?.model_name && (
                                  <span className='text-warning mt-1 block'>
                                    {t(
                                      'Renaming metadata does not rename channel models or move pricing. Existing prices stay with the original model name.'
                                    )}
                                  </span>
                                )}
                            </FormDescription>
                            <FormMessage />
                          </FormItem>
                        )}
                      />

                      <FormField
                        control={form.control}
                        name='description'
                        render={({ field }) => (
                          <FormItem>
                            <FormLabel>{t('Description')}</FormLabel>
                            <FormControl>
                              <Textarea
                                placeholder={t('Describe this model...')}
                                rows={3}
                                {...field}
                              />
                            </FormControl>
                            <FormMessage />
                          </FormItem>
                        )}
                      />

                      <FormField
                        control={form.control}
                        name='icon'
                        render={({ field }) => (
                          <FormItem>
                            <FormLabel>{t('Icon')}</FormLabel>
                            <FormControl>
                              <LobeIconField
                                key={`${currentRow?.id ?? 'new'}-${props.open}`}
                                value={field.value ?? ''}
                                onChange={field.onChange}
                                allowInheritance
                                inheritedIcon={selectedVendor?.icon}
                                inheritedName={selectedVendor?.name}
                              />
                            </FormControl>
                            <FormMessage />
                          </FormItem>
                        )}
                      />

                      <FormField
                        control={form.control}
                        name='vendor_id'
                        render={({ field }) => (
                          <FormItem>
                            <FormLabel>{t('Vendor')}</FormLabel>
                            <FormControl>
                              <Combobox
                                options={vendors.map((vendor) => ({
                                  value: String(vendor.id),
                                  label: vendor.name,
                                }))}
                                onValueChange={(value) =>
                                  field.onChange(
                                    value ? Number.parseInt(value) : undefined
                                  )
                                }
                                value={field.value ? String(field.value) : null}
                                className='w-full'
                                placeholder={t('Select vendor')}
                              />
                            </FormControl>
                            <FormMessage />
                          </FormItem>
                        )}
                      />

                      <FormField
                        control={form.control}
                        name='tags'
                        render={({ field }) => (
                          <FormItem>
                            <FormLabel>{t('Tags')}</FormLabel>
                            <FormControl>
                              <TagInput
                                value={field.value || []}
                                onChange={field.onChange}
                                placeholder={t('Add tags...')}
                              />
                            </FormControl>
                            <FormDescription>
                              {t('Press Enter or comma to add tags')}
                            </FormDescription>
                            <FormMessage />
                          </FormItem>
                        )}
                      />
                    </SideDrawerSection>

                    {/* Matching Configuration */}
                    <SideDrawerSection>
                      <h3 className='text-sm font-semibold'>
                        {t('Matching Rules')}
                      </h3>

                      <FormField
                        control={form.control}
                        name='name_rule'
                        render={({ field }) => (
                          <FormItem>
                            <FormLabel>{t('Name Rule')}</FormLabel>
                            <FormControl>
                              <RadioGroup
                                onValueChange={(value) =>
                                  field.onChange(Number.parseInt(value))
                                }
                                value={String(field.value)}
                                className='grid grid-cols-2 gap-4'
                              >
                                {getNameRuleOptions(t).map((option) => (
                                  <div
                                    key={option.value}
                                    className='flex items-center space-x-2'
                                  >
                                    <RadioGroupItem
                                      value={String(option.value)}
                                      id={`rule-${option.value}`}
                                    />
                                    <Label
                                      htmlFor={`rule-${option.value}`}
                                      className='cursor-pointer font-normal'
                                    >
                                      {option.label}
                                    </Label>
                                  </div>
                                ))}
                              </RadioGroup>
                            </FormControl>
                            <FormDescription>
                              {t(
                                'Matching rules apply to metadata. Pricing is configured for each concrete model.'
                              )}
                            </FormDescription>
                            <FormMessage />
                          </FormItem>
                        )}
                      />
                    </SideDrawerSection>

                    {priceSource.retail && exactModel && (
                      <SideDrawerSection>
                        <ModelCapabilities
                          name={exactName}
                          offer={priceSource.offers?.get(exactName)?.[0]}
                          locked={metadataDirty || pricingDirty || isSubmitting}
                          onOpenModel={
                            props.onOpenModel &&
                            ((name, id) => {
                              // 只切换编辑目标。已有资料仍按 ID 重新读取，缺失时预填名称，绝不自动保存。
                              props.onOpenModel?.({
                                id,
                                model_name: name,
                                status: 1,
                                sync_official: 1,
                                name_rule: 0,
                                created_time: 0,
                                updated_time: 0,
                              })
                            })
                          }
                        >
                          <FormField
                            control={form.control}
                            name='chat_image_mode'
                            render={({ field }) => (
                              <FormItem>
                                <FormLabel>{t('Chat image input')}</FormLabel>
                                <Select
                                  items={imageModes}
                                  value={field.value}
                                  onValueChange={(value) => {
                                    if (value) field.onChange(value)
                                  }}
                                  disabled={
                                    isSubmitting ||
                                    (isEditing &&
                                      exactName !== currentRow?.model_name)
                                  }
                                >
                                  <FormControl>
                                    <SelectTrigger className='w-full sm:w-fit'>
                                      <SelectValue />
                                    </SelectTrigger>
                                  </FormControl>
                                  <SelectContent alignItemWithTrigger={false}>
                                    {imageModes.map((mode) => (
                                      <SelectItem
                                        key={mode.value}
                                        value={mode.value}
                                      >
                                        {mode.label}
                                      </SelectItem>
                                    ))}
                                  </SelectContent>
                                </Select>
                                <FormDescription>
                                  {isEditing &&
                                  exactName !== currentRow?.model_name
                                    ? t(
                                        'Renaming resets image input to automatic.'
                                      )
                                    : t(
                                        'Changes apply to this exact upstream model across all account groups.'
                                      )}
                                </FormDescription>
                                <FormMessage />
                              </FormItem>
                            )}
                          />
                        </ModelCapabilities>
                      </SideDrawerSection>
                    )}

                    {/* Endpoints Configuration */}
                    <SideDrawerSection>
                      <div className='flex items-center justify-between'>
                        <h3 className='text-sm font-semibold'>
                          {t('Endpoints')}
                        </h3>
                        <Combobox
                          options={Object.keys(ENDPOINT_TEMPLATES).map(
                            (key) => ({ value: key, label: key })
                          )}
                          onValueChange={(value: string | null) => {
                            if (value) handleFillEndpointTemplate(value)
                          }}
                          className='w-[200px]'
                          placeholder={t('Load template...')}
                          aria-label={t('Load template...')}
                        />
                      </div>

                      <FormField
                        control={form.control}
                        name='endpoints'
                        render={({ field }) => (
                          <FormItem>
                            <FormLabel>{t('Endpoint Configuration')}</FormLabel>
                            <FormControl>
                              <JsonEditor
                                value={field.value || ''}
                                onChange={field.onChange}
                                keyPlaceholder='endpoint_type'
                                valuePlaceholder='{"path": "/v1/...", "method": "POST"}'
                                keyLabel='Endpoint Type'
                                valueLabel='Configuration'
                                valueType='any'
                                emptyMessage={t(
                                  'No endpoints configured. Switch to JSON mode or add rows to define endpoints.'
                                )}
                              />
                            </FormControl>
                            <FormDescription>
                              {t(
                                'Define API endpoints for this model (JSON format)'
                              )}
                            </FormDescription>
                            <FormMessage />
                          </FormItem>
                        )}
                      />
                    </SideDrawerSection>

                    {/* Status & Sync */}
                    <SideDrawerSection>
                      <h3 className='text-sm font-semibold'>
                        {t('Status & Sync')}
                      </h3>

                      <FormField
                        control={form.control}
                        name='status'
                        render={({ field }) => (
                          <FormItem className={sideDrawerSwitchItemClassName()}>
                            <div className='flex flex-col gap-0.5'>
                              <FormLabel className='text-base'>
                                {priceSource.offers
                                  ? t('Native listing status')
                                  : t('Model square visibility')}
                              </FormLabel>
                              <FormDescription>
                                {t(
                                  'Allow listing when a channel is available and the user has group access. This does not change API access.'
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

                      <FormField
                        control={form.control}
                        name='sync_official'
                        render={({ field }) => (
                          <FormItem className={sideDrawerSwitchItemClassName()}>
                            <div className='flex flex-col gap-0.5'>
                              <FormLabel className='text-base'>
                                {t('Allow metadata sync')}
                              </FormLabel>
                              <FormDescription>
                                {t(
                                  'Allows selected fields to be overwritten after a sync preview. No automatic synchronization.'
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
                    </SideDrawerSection>
                  </form>
                </Form>
              )}
              <SheetFooter className={sideDrawerFooterClassName('flex-wrap')}>
                {form.formState.errors.root?.server?.message && (
                  <Alert
                    variant='destructive'
                    className='col-span-2 basis-full'
                  >
                    <AlertDescription className='break-words'>
                      {form.formState.errors.root.server.message}
                    </AlertDescription>
                  </Alert>
                )}
                <Button
                  variant='outline'
                  onClick={() => close(false)}
                  disabled={isSubmitting}
                >
                  {t('Close')}
                </Button>
                <Button
                  form='model-form'
                  type='submit'
                  disabled={
                    isSubmitting ||
                    modelQuery.isError ||
                    (isEditing && modelQuery.isPending)
                  }
                >
                  {isSubmitting ? t('Saving...') : t('Save metadata')}
                </Button>
              </SheetFooter>
            </>
          )}
          {props.open && pricingVisited && savedModel && (
            <div
              className={
                section === 'pricing'
                  ? 'flex min-h-0 flex-1 flex-col'
                  : 'hidden'
              }
            >
              {savedModel.name_rule !== 0 && (
                <div className='space-y-2 p-4'>
                  <p className='text-muted-foreground text-sm'>
                    {t(
                      'Select a concrete model to configure pricing. Metadata matching does not propagate prices.'
                    )}
                  </p>
                  <Combobox
                    value={pricingName}
                    onValueChange={(value) => {
                      if (pricingDirty) {
                        setPendingAction({ type: 'switch', name: value ?? '' })
                      } else {
                        setPricingName(value ?? '')
                      }
                    }}
                    options={(savedModel.matched_models ?? []).map((name) => ({
                      value: name,
                      label: name,
                    }))}
                    aria-label={t('Select model')}
                    className='w-full'
                    placeholder={t('Select model')}
                  />
                </div>
              )}
              {pricedModel && priceSource.legacy && (
                <ModelPricingPanel
                  onDirtyChange={setPricingDirty}
                  key={pricedModel}
                  modelName={pricedModel}
                />
              )}
              {pricedModel && !priceSource.legacy && (
                <RetailPriceDetails
                  key={pricedModel}
                  modelName={pricedModel}
                  source={priceSource}
                  canEdit={canEdit}
                />
              )}
            </div>
          )}
          {props.open && section === 'connections' && savedModel && (
            <ModelConnections model={savedModel} offers={priceSource.offers} />
          )}
        </SheetContent>
      </Sheet>
      <ConfirmDialog
        open={pendingAction !== null}
        onOpenChange={(open) => {
          if (!open) setPendingAction(null)
        }}
        title={t('Discard unsaved changes?')}
        desc={t('Your changes have not been saved.')}
        confirmText={t('Discard changes')}
        handleConfirm={() => {
          setPendingAction(null)
          if (pendingAction?.type === 'switch') {
            setPricingName(pendingAction.name)
            setPricingDirty(false)
          } else if (pendingAction?.type === 'close') {
            props.onOpenChange(false)
          }
        }}
      />
    </>
  )
}
