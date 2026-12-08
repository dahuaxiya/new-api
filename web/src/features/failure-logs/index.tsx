import { useQuery } from '@tanstack/react-query'
import { RefreshCw, Settings2 } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { StaticDataTable } from '@/components/data-table'
import { Dialog } from '@/components/dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { SectionPageLayout } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { useMediaQuery } from '@/hooks'
import { api } from '@/lib/api'
import { formatDateTimeStr } from '@/lib/format'

import { SampleDetail } from './sample-detail'
import { Settings, type Policy } from './settings'

type Entry = {
  id: string
  time: string
  request_id: string
  session: string
  key: number
  status: number
  failed: boolean
  path: string
}
const endpoint = '/api/log/capture'

/** Show the failure ring first. Only the explicitly selected sample loads its private body. */
export function FailureLogs() {
  const { t } = useTranslation()
  const narrow = useMediaQuery('(max-width: 639px)')
  const [group, setGroup] = useState('failures')
  const [filter, setFilter] = useState('')
  const [selected, select] = useState<Entry>()
  const [settings, showSettings] = useState(false)
  const config = useQuery({
    queryKey: ['relay-capture', 'policy'],
    queryFn: async () =>
      (await api.get<{ policy: Policy; skipped: number }>(endpoint)).data,
  })
  const list = useQuery({
    queryKey: ['relay-capture', group],
    gcTime: 0,
    queryFn: async () => (await api.get<Entry[]>(`${endpoint}/${group}`)).data,
  })
  const term = filter.trim().toLowerCase()
  const rows = (list.data ?? []).filter((r) =>
    [r.request_id, r.session, r.path, `#${r.key}`, String(r.status)].some((s) =>
      s.toLowerCase().includes(term)
    )
  )
  const enabled =
    group === 'failures'
      ? config.data?.policy.failures
      : Boolean(config.data?.policy.session)
  return (
    <SectionPageLayout
      className='luobo-workspace'
      stackActionsOnMobile
      description={t(
        'Each list keeps the latest 100 samples for up to seven days.'
      )}
    >
      <SectionPageLayout.Title>
        {t('Request and response logs')}
      </SectionPageLayout.Title>
      <SectionPageLayout.Actions>
        <Button
          variant='outline'
          size='sm'
          onClick={() => {
            void list.refetch()
            void config.refetch()
          }}
        >
          <RefreshCw />
          {t('Refresh')}
        </Button>
        <Button
          size='sm'
          disabled={!config.data}
          onClick={() => showSettings(true)}
        >
          <Settings2 />
          {t('Capture settings')}
        </Button>
      </SectionPageLayout.Actions>
      <SectionPageLayout.Content>
        <div className='space-y-4'>
          <div className='flex flex-wrap items-center justify-between gap-3'>
            <Tabs
              value={group}
              onValueChange={(value) => {
                setGroup(value)
                select(undefined)
                setFilter('')
              }}
            >
              <TabsList>
                <TabsTrigger value='failures'>
                  {t('Failed requests')}
                </TabsTrigger>
                <TabsTrigger value='sessions'>
                  {t('Session samples')}
                </TabsTrigger>
              </TabsList>
            </Tabs>
            {config.data && (
              <span className='text-muted-foreground text-sm'>
                {enabled ? t('Capture enabled') : t('Capture disabled')}
              </span>
            )}
          </div>
          <Input
            className='max-w-md'
            type='search'
            value={filter}
            onChange={(e) => setFilter(e.target.value)}
            aria-label={t('Filter by request, session, key or endpoint')}
            placeholder={t('Filter by request, session, key or endpoint')}
          />
          {config.isError && (
            <ErrorState
              title={t('Unable to load capture data')}
              onRetry={() => void config.refetch()}
            />
          )}
          {Boolean(config.data?.skipped) && (
            <p className='text-muted-foreground text-sm'>
              {t('Skipped samples')}: {config.data?.skipped}
            </p>
          )}
          {list.isLoading && <LoadingState />}
          {list.isError && (
            <ErrorState
              title={t('Unable to load capture data')}
              onRetry={() => void list.refetch()}
            />
          )}
          {list.isSuccess && narrow && rows.length > 0 && (
            <ul className='divide-y rounded-lg border'>
              {rows.map((r) => (
                <li
                  key={r.id}
                  className='grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-2 gap-y-1 px-3 py-2'
                >
                  <time
                    className='text-muted-foreground text-xs'
                    dateTime={r.time}
                  >
                    {formatDateTimeStr(new Date(r.time))}
                  </time>
                  <Badge variant={r.failed ? 'destructive' : 'outline'}>
                    {r.status} · {r.failed ? t('Failed') : t('Success')}
                  </Badge>
                  <div className='min-w-0'>
                    <p className='truncate font-mono text-xs'>
                      {r.request_id || '—'}
                    </p>
                    <p className='text-muted-foreground truncate text-xs'>
                      {r.path}
                    </p>
                  </div>
                  <Button variant='outline' size='sm' onClick={() => select(r)}>
                    {t('View details')}
                  </Button>
                </li>
              ))}
            </ul>
          )}
          {list.isSuccess && (!narrow || !rows.length) && (
            <StaticDataTable
              data={rows}
              getRowKey={(r) => r.id}
              emptyContent={
                <EmptyState
                  title={
                    term ? t('No matching records') : t('No captured requests')
                  }
                  description={
                    !enabled && !term
                      ? t(
                          'Enable capture and resend the request to see it here.'
                        )
                      : undefined
                  }
                />
              }
              columns={[
                {
                  id: 'time',
                  header: t('Time'),
                  cell: (r) => formatDateTimeStr(new Date(r.time)),
                },
                {
                  id: 'status',
                  header: t('Status'),
                  cell: (r) => (
                    <Badge variant={r.failed ? 'destructive' : 'outline'}>
                      {r.status} · {r.failed ? t('Failed') : t('Success')}
                    </Badge>
                  ),
                },
                {
                  id: 'request',
                  header: t('Request ID'),
                  cell: (r) => (
                    <div className='min-w-0'>
                      <div className='truncate font-mono text-xs'>
                        {r.request_id || '—'}
                      </div>
                      <div className='text-muted-foreground truncate text-xs'>
                        {r.path}
                      </div>
                    </div>
                  ),
                },
                {
                  id: 'key',
                  header: t('API key number'),
                  cell: (r) => `#${r.key}`,
                },
                {
                  id: 'session',
                  header: t('Session ID'),
                  cell: (r) => r.session || '—',
                },
                {
                  id: 'detail',
                  header: t('Details'),
                  cell: (r) => (
                    <Button
                      variant='outline'
                      size='sm'
                      onClick={() => select(r)}
                    >
                      {t('View details')}
                    </Button>
                  ),
                },
              ]}
            />
          )}
          {settings && config.data && (
            <Dialog
              open
              onOpenChange={showSettings}
              title={t('Capture settings')}
            >
              <Settings
                initial={config.data.policy}
                onSaved={() => {
                  showSettings(false)
                  void config.refetch()
                }}
              />
            </Dialog>
          )}
          {selected && (
            <Dialog
              open
              onOpenChange={(open) => {
                if (!open) select(undefined)
              }}
              title={t('Request details')}
              description={selected.request_id}
              contentClassName='sm:max-w-4xl'
            >
              {/* 手机列表省略的定位信息放回详情；只在用户点开后加载请求正文。 */}
              <dl className='mb-3 grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1 text-sm sm:hidden'>
                <dt>{t('API key number')}</dt>
                <dd>#{selected.key}</dd>
                <dt>{t('Session ID')}</dt>
                <dd className='break-all'>{selected.session || '—'}</dd>
                <dt>{t('Path')}</dt>
                <dd className='break-all'>{selected.path}</dd>
              </dl>
              <SampleDetail group={group} id={selected.id} />
            </Dialog>
          )}
        </div>
      </SectionPageLayout.Content>
    </SectionPageLayout>
  )
}
