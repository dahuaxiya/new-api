import { useQuery, useQueryClient } from '@tanstack/react-query'
import { KeyRound, RefreshCw, Route, Search, X } from 'lucide-react'
import { useState, type FormEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogFooter,
} from '@/components/ui/dialog'
import {
  InputGroup,
  InputGroupAddon,
  InputGroupButton,
  InputGroupInput,
} from '@/components/ui/input-group'
import { Tabs, TabsList, TabsTrigger, TabsContent } from '@/components/ui/tabs'
import { RetailSupplies } from '@/features/channels/components/retail-supplies'
import { channelsQueryKeys } from '@/features/channels/lib/channel-actions'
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
import { refreshRetailCatalogs } from '@/features/channels/retail-catalog-cache'
import type { RetailBindingChannel } from '@/features/channels/retail-pricing-api'
import type {
  GroupReview,
  ReviewHandler,
} from '@/features/group-management/quote-coverage'
import { api } from '@/lib/api'
import {
  requireServerSuccess,
  getServerErrorMessage,
} from '@/lib/server-error-message'

import { credentialUses, credentialCoverage, type Inventory } from './coverage'
import { AddLibraryKey, KeyLibrary } from './library'
import { RouteDirectory } from './route-directory'
import { inventoryOptions } from './route-inventory'

type Action = 'enable' | 'disable'
type Draft = { action: Action; row: RetailBindingChannel; inventory: Inventory }
const titles = {
  enable: 'Enable',
  disable: 'Disable',
}

/** 弹窗使用打开时的版本，后台刷新不能悄悄更换待确认的影响范围。离开弹窗即清空密钥。 */
function CredentialDialog({
  draft,
  close,
  saved,
}: {
  draft: Draft
  close: () => void
  saved: () => Promise<void>
}) {
  const { t } = useTranslation()
  const { action, row, inventory } = draft
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const uses = credentialUses(inventory, row.id)
  /** 提交单项动作。网络失败不重试携带密钥的请求，也不把 Axios 错误或密钥存进共享缓存。 */
  async function submit(e: FormEvent) {
    e.preventDefault()
    if (busy) return
    setBusy(true)
    setError('')
    try {
      const payload = {
        version: inventory.version,
        stamp: inventory.stamp,
        site_id: row.site_id,
        id: row.id,
        action,
      }
      const result = await api.put('/api/retail/admin/credentials', payload, {
        singleUseAuthorization: true,
        skipErrorHandler: true,
      })
      requireServerSuccess(result.data)
    } catch (err) {
      setBusy(false)
      if (
        (err as { response?: { status: number } })?.response?.status === 409
      ) {
        close()
        toast.error(t('Retail pricing changed. Reload before saving.'))
        await saved()
        return
      }
      setError(t(getServerErrorMessage(err)))
      return
    }
    close()
    await saved()
  }
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !busy) close()
      }}
    >
      <DialogContent className='max-h-[90dvh] overflow-y-auto wrap-anywhere'>
        <DialogHeader>
          <DialogTitle>
            {t(titles[action])} · {row.name}
          </DialogTitle>
        </DialogHeader>
        <form className='space-y-4' onSubmit={submit}>
          <section className='space-y-2'>
            <h3 className='font-medium'>{t('Referenced call groups')}</h3>
            {!uses.products.length && !uses.bindings.length && (
              <p>{t('None')}</p>
            )}
            {uses.products.map((p) => {
              const { candidates, missing, unknown } = credentialCoverage(
                p,
                row.id,
                inventory.channels ?? [],
                inventory.targets
              )
              return (
                <div key={p.id} className='rounded-md border p-2 text-sm'>
                  <strong>
                    {p.name}
                    {p.withdrawn && ` · ${t('Withdrawn')}`}
                  </strong>
                  {p.rate_source_channel_id === row.id && (
                    <div>{t('Selling multiplier source')}</div>
                  )}
                  {(p.routes ?? []).some((r) => r.channel_id === row.id) && (
                    <>
                      <div>{t('Supply route')}</div>
                      <div>
                        {t('Configured alternatives')}:{' '}
                        {candidates.join(' · ') || t('None')}
                      </div>
                      {!!unknown.length && (
                        <div>
                          {t('Backup status unknown')} · {unknown.join(', ')}
                        </div>
                      )}
                      {missing.length > 0 && (
                        <div>
                          {t('Models without an alternative')}:{' '}
                          {missing.join(', ')}
                        </div>
                      )}
                    </>
                  )}
                </div>
              )
            })}
            {uses.bindings.map((b) => (
              <p key={b.local_group}>
                {b.local_group} · {t('Supply binding')}
              </p>
            ))}
            {uses.products.length > 0 && (
              <p className='text-muted-foreground text-sm'>
                {t(
                  'Coverage reflects configuration only. Upstream availability may vary.'
                )}
              </p>
            )}
          </section>
          {error && <p role='alert'>{error}</p>}
          <DialogFooter>
            <Button
              type='button'
              variant='outline'
              disabled={busy}
              onClick={close}
            >
              {t('Cancel')}
            </Button>
            <Button type='submit' disabled={busy}>
              {t(titles[action])}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

/** 库存和线路分开显示，外部定位暂时覆盖本地筛选，清除后恢复原来搜索。 */
export function InventoryPanel({
  identity,
  review,
  onReview,
  clearReview,
}: {
  identity: string
  review?: GroupReview
  onReview?: ReviewHandler
  clearReview?: () => void
}) {
  const { t } = useTranslation()
  const cache = useQueryClient()
  const [keySearch, setKeySearch] = useState('')
  const [routesOpen, setRoutesOpen] = useState(false)
  const [channel, setChannel] = useState<number>()
  const [draft, setDraft] = useState<Draft>()
  const showRoutes = routesOpen || !!review
  const query = useQuery({ ...inventoryOptions(identity), enabled: showRoutes })
  /** 切换或取消外部定位后仍停在用户当前选择的视图，避免整页重挂。 */
  function selectView(routes: boolean, id?: number) {
    clearReview?.()
    setRoutesOpen(routes)
    setChannel(id)
  }
  /** 各入口共享服务端状态；保存后使本会话下其他表单的读取缓存失效。 */
  async function refresh() {
    void refreshRetailCatalogs(cache)
    void cache.invalidateQueries({ queryKey: channelsQueryKeys.all })
    await Promise.all(
      [
        'retail-supplies',
        'upstream-keys',
        'retail-key-library',
        'retail-pricing',
        'retail-group-bindings',
      ].map((k) => cache.invalidateQueries({ queryKey: [k, identity] }))
    )
  }
  return (
    <section className='gm-inventory space-y-4' aria-label={t('Upstream Keys')}>
      <Tabs
        value={showRoutes ? 'supply' : 'keys'}
        onValueChange={(value) => selectView(value === 'supply')}
        className='gap-4'
      >
        <header className='gm-key-toolbar'>
          <TabsList aria-label={t('Upstream Keys')} className='me-auto'>
            <TabsTrigger value='keys'>
              <KeyRound aria-hidden />
              {t('Inventory Key')}
            </TabsTrigger>
            <TabsTrigger value='supply'>
              <Route aria-hidden />
              {t('Supply routes')}
            </TabsTrigger>
          </TabsList>
          {!showRoutes && (
            <InputGroup className='gm-key-search'>
              <InputGroupAddon>
                <Search aria-hidden />
              </InputGroupAddon>
              <InputGroupInput
                aria-label={t('Find a group or Key')}
                placeholder={t('Find a group or Key')}
                value={keySearch}
                onChange={(event) => setKeySearch(event.target.value)}
              />
              {keySearch && (
                <InputGroupAddon align='inline-end'>
                  <InputGroupButton
                    size='icon-xs'
                    aria-label={t('Clear search')}
                    onClick={() => setKeySearch('')}
                  >
                    <X aria-hidden />
                  </InputGroupButton>
                </InputGroupAddon>
              )}
            </InputGroup>
          )}
          <div className='flex flex-wrap items-center gap-1'>
            <RetailSupplies onGroupsChanged={refresh} />
            {!showRoutes && <AddLibraryKey identity={identity} />}
            <Button
              variant='outline'
              size='icon'
              disabled={query.isFetching}
              aria-label={t('Refresh')}
              title={t('Refresh')}
              onClick={() => void refresh()}
            >
              <RefreshCw aria-hidden />
            </Button>
          </div>
        </header>
        <TabsContent value='keys'>
          <KeyLibrary
            identity={identity}
            search={keySearch}
            onRoute={(id) => selectView(true, id)}
          />
        </TabsContent>
        <TabsContent
          value='supply'
          keepMounted
          className='min-w-0 data-hidden:hidden'
        >
          <RouteDirectory
            query={query}
            channel={review ? undefined : channel}
            review={review}
            onReview={onReview}
            clearFocus={() => selectView(true)}
            onChange={(row) => {
              if (query.data && !query.isFetching && !query.isError) {
                setDraft({
                  row,
                  action: row.status === 1 ? 'disable' : 'enable',
                  inventory: query.data,
                })
              }
            }}
          />
        </TabsContent>
      </Tabs>
      {draft && (
        <CredentialDialog
          draft={draft}
          close={() => setDraft(undefined)}
          saved={refresh}
        />
      )}
    </section>
  )
}
