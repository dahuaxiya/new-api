import { useQuery } from '@tanstack/react-query'
import { useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { toIntlLocale } from '@/i18n/languages'
import { api } from '@/lib/api'
import { formatNumber } from '@/lib/format'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import type { GroupOffer } from '../use-model-price-source'

type RouteDecision = {
  public: boolean
  account_group: string
  group_id: string
  group: string
  channel_id: number
  upstream: string
  allowed: boolean
  source:
    | 'catalog'
    | 'manual'
    | 'channel'
    | 'unlisted'
    | 'unmapped'
    | 'protocol'
    | 'inactive'
}
type Capabilities = {
  kinds: Record<string, string>
  metadata_ids: Record<string, number>
  image_models: string[]
  routes: Record<string, RouteDecision[]>
}

/** 列表汇总所有公开分组；缺少能力字段的旧目录不能被解释为禁用。 */
export function ChatImageSummary(props: { offers?: GroupOffer[] }) {
  const { t } = useTranslation()
  const states = props.offers?.map((row) => row.model.chat_image_input)
  if (!states?.length || states.some((state) => !state)) return null
  if (states.every((state) => state === 'supported')) {
    return <span>{t('Chat image input')}</span>
  }
  if (states.every((state) => state === 'unsupported')) {
    return <span>{t('Chat images blocked')}</span>
  }
  return <span>{t('Chat image input on some routes')}</span>
}

/** 展示已生效的线路判断和内置目录，独立于管理员尚未保存的下拉框选项。 */
export function ModelCapabilities(props: {
  name: string
  offer?: GroupOffer
  children: ReactNode
  locked: boolean
  onOpenModel?: (name: string, id: number) => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const identity = useAuthStore(
    (s) => `${s.auth.user?.id}:${s.auth.session?.sid}`
  )
  const [search, setSearch] = useState('')
  // 仅资料面板读取管理员数据；不要把上游映射放进广场共用的公开缓存。
  const query = useQuery({
    queryKey: ['retail-model-capabilities', identity],
    queryFn: async ({ signal }): Promise<Capabilities> =>
      requireServerSuccess(
        (await api.get('/api/models/capabilities', { signal })).data
      ).data,
    retry: false,
    refetchInterval: 60000,
  })
  if (
    query.isError ||
    (!query.isPending &&
      (!Array.isArray(query.data?.image_models) ||
        !query.data.routes ||
        !query.data.kinds ||
        !query.data.metadata_ids))
  ) {
    return (
      <div role='alert' className='text-muted-foreground text-sm'>
        {t('Unable to load model capabilities')}{' '}
        <Button
          size='sm'
          variant='link'
          type='button'
          onClick={() => void query.refetch()}
        >
          {t('Retry')}
        </Button>
      </div>
    )
  }
  if (query.isPending) {
    return (
      <p role='status' className='text-muted-foreground text-sm'>
        {t('Loading...')}
      </p>
    )
  }
  const catalog = query.data.image_models
  const term = search.trim().toLowerCase()
  const filtered = catalog.filter((name) => name.toLowerCase().includes(term))
  // 模型名可由管理员自定义，不能误读对象原型上的同名属性。
  const routes = Object.hasOwn(query.data.routes, props.name)
    ? query.data.routes[props.name]
    : []
  const sources = {
    manual: t('Manual'),
    catalog: t('Built-in list'),
    channel: t('Channel setting'),
    unlisted: t('Not in the list'),
    unmapped: t('No upstream mapping'),
    protocol: t('Incompatible channel protocol'),
    inactive: t('Not currently routable'),
  }
  const model = props.offer?.model
  const kind = Object.hasOwn(query.data.kinds, props.name)
    ? query.data.kinds[props.name]
    : model?.kind
  // 同一个精确型号既可能直接对外出售，也可能是多个别名的终点。合并正反向引用并只展示一次。
  const related = Object.entries(query.data.routes).flatMap(
    ([alias, entries]) =>
      entries
        .filter(
          (route) => alias === props.name || route.upstream === props.name
        )
        .map((route) => ({ ...route, alias }))
  )
  // 只有同名分组才追加 ID。预先索引，避免按账号组展开后每条线路再扫描整个列表。
  const groupIds = new Map<string, Set<string>>()
  for (const route of related) {
    const ids = groupIds.get(route.group) ?? new Set<string>()
    ids.add(route.group_id)
    groupIds.set(route.group, ids)
  }
  const isTarget = related.some((route) => route.upstream === props.name)
  const aliasOnly = routes.length > 0 && !isTarget
  const nonChat = kind === 'image' || kind === 'video'
  // 仅当其他 Chat 型号明确使用同名上游时，非文本型号才需要管理这条上游策略。
  const showChat = !nonChat || isTarget
  return (
    <div className='min-w-0 space-y-3 text-sm'>
      {model && (
        <dl className='flex flex-wrap gap-x-5 gap-y-2'>
          {model.official_model && (
            <div>
              <dt className='text-muted-foreground text-xs'>
                {t('Official model')}
              </dt>
              <dd className='break-all'>{model.official_model}</dd>
            </div>
          )}
          {!!model.max_input && (
            <div>
              <dt className='text-muted-foreground text-xs'>{t('Context')}</dt>
              <dd>{formatNumber(model.max_input, locale)}</dd>
            </div>
          )}
          {!!model.max_output && (
            <div>
              <dt className='text-muted-foreground text-xs'>
                {t('Max output')}
              </dt>
              <dd>{formatNumber(model.max_output, locale)}</dd>
            </div>
          )}
        </dl>
      )}
      {showChat && (
        <>
          {aliasOnly ? (
            <p className='font-medium'>
              {t('This is an alias. Edit the upstream model on each route.')}
            </p>
          ) : (
            props.children
          )}
          {props.name && (
            <div className='space-y-1.5'>
              <p className='font-medium'>{t('Chat image input by route')}</p>
              {!related.length && (
                <p className='text-muted-foreground'>
                  {t('No configured Chat routes')}
                </p>
              )}
              <ul className='max-h-56 divide-y overflow-y-auto'>
                {related.map((route) => (
                  <li
                    key={JSON.stringify([
                      route.group_id,
                      route.alias,
                      route.account_group,
                      route.channel_id,
                    ])}
                    className='flex flex-wrap items-center justify-between gap-x-3 gap-y-1 py-2'
                  >
                    <div className='min-w-0'>
                      <div className='break-all'>
                        {route.group}
                        {(groupIds.get(route.group)?.size ?? 0) > 1 &&
                          ` (${route.group_id})`}{' '}
                        · {t('Channel')} #{route.channel_id}
                      </div>
                      <div className='text-muted-foreground text-xs break-all'>
                        {route.public
                          ? t('All account groups')
                          : t('Account group: {{group}}', {
                              group: route.account_group,
                            })}
                      </div>
                      {route.alias !== props.name && (
                        <div className='break-all'>
                          {t('Referenced by {{model}}', { model: route.alias })}
                        </div>
                      )}
                      <div className='text-muted-foreground text-xs break-all'>
                        {t('Upstream model')}: {route.upstream || '—'}
                      </div>
                      {props.onOpenModel &&
                        route.upstream &&
                        route.upstream !== props.name && (
                          <Button
                            type='button'
                            variant='link'
                            size='sm'
                            className='h-auto px-0'
                            disabled={props.locked}
                            aria-label={t('Edit {{model}}', {
                              model: route.upstream,
                            })}
                            onClick={() => {
                              const ids = query.data.metadata_ids
                              props.onOpenModel?.(
                                route.upstream,
                                Object.hasOwn(ids, route.upstream)
                                  ? ids[route.upstream]
                                  : 0
                              )
                            }}
                          >
                            {t('Edit model')}
                          </Button>
                        )}
                    </div>
                    <div className='text-right'>
                      <div className='font-medium'>
                        {route.source !== 'inactive' &&
                          (route.allowed ? t('Allowed') : t('Disabled'))}
                      </div>
                      <div className='text-muted-foreground text-xs'>
                        {sources[route.source]}
                      </div>
                    </div>
                  </li>
                ))}
              </ul>
              {props.onOpenModel &&
                props.locked &&
                routes.some((route) => route.upstream !== props.name) && (
                  <p className='text-muted-foreground text-xs'>
                    {t('Save or discard changes before switching models.')}
                  </p>
                )}
            </div>
          )}
          <details className='border-t pt-2'>
            <summary className='cursor-pointer break-all'>
              {t('Built-in image input list')} (
              {formatNumber(catalog.length, locale)})
              {props.name && !aliasOnly && (
                <>
                  {' '}
                  · {props.name}:{' '}
                  {catalog.includes(props.name)
                    ? t('In the list')
                    : t('Not in the list')}
                </>
              )}
            </summary>
            <p className='text-muted-foreground my-2 text-xs'>
              {t(
                'Based on models.dev and verified aliases. Updated with site releases.'
              )}
            </p>
            <Input
              type='search'
              placeholder={t('Search models')}
              aria-label={t('Search models')}
              value={search}
              onChange={(event) => setSearch(event.target.value)}
              onKeyDown={(event) => {
                if (event.key === 'Enter') event.preventDefault()
              }}
            />
            <ul className='mt-2 max-h-48 overflow-auto font-mono text-xs'>
              {filtered.map((name) => (
                <li key={name} className='py-1 break-all'>
                  {name}
                </li>
              ))}
            </ul>
            {!filtered.length && <p role='status'>{t('No results found')}</p>}
          </details>
        </>
      )}
    </div>
  )
}
