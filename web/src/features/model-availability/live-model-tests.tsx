import { useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { Activity } from 'lucide-react'
import { useId, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import {
  getRetailCatalog,
  getRetailKeyPolicy,
  type RetailCatalog,
} from '@/features/channels/retail-pricing-api'
import { getStudio } from '@/features/studio/api'
import { useModelDragSelection } from '@/hooks/use-model-drag-selection'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'

import { useModelProbes } from './use-model-probes'

type Product = RetailCatalog['products'][number]
type Budget = { max_request_cny: string; daily_budget_cny: string }

/** 公开页只提供登录入口。登录后按会话隔离目录和测试结果，不使用历史监控数据推断调用权限。
 * @return 用户主动展开后才加载的自费测试面板。
 */
export function LiveModelTests() {
  const { t } = useTranslation()
  const identity = useAuthStore(({ auth }) =>
    auth.user ? `${auth.user.id}:${auth.session?.sid}` : null
  )
  // 首次展开才加载个人目录。收起只隐藏面板，避免误停已经确认的批次或丢失付费结果。
  const [open, setOpen] = useState<boolean>()
  const panel = useId()
  return (
    <section className='bg-card mb-4 rounded-xl border px-4 py-3 sm:px-5'>
      <div className='flex flex-wrap items-center justify-between gap-3'>
        <div className='flex flex-wrap items-center gap-2'>
          <h2 className='flex items-center gap-2 text-lg font-semibold'>
            <Activity aria-hidden='true' className='size-4' />
            {t('Live model tests')}
          </h2>
          <Badge
            variant='secondary'
            title={t('Each test uses your balance at the current group price.')}
          >
            {t('Pay with Balance')}
          </Badge>
        </div>
        {identity ? (
          <Button
            size='sm'
            variant='outline'
            aria-expanded={!!open}
            aria-controls={panel}
            onClick={() => setOpen(!open)}
          >
            {open ? t('Collapse') : t('Choose models')}
          </Button>
        ) : (
          <Button
            size='sm'
            render={
              <Link
                to='/sign-in'
                search={{ redirect: '/model-availability' }}
              />
            }
          >
            {t('Sign in')}
          </Button>
        )}
      </div>
      <div id={panel} hidden={!open}>
        {identity && open !== undefined && (
          <ProbeCatalog key={identity} identity={identity} />
        )}
      </div>
    </section>
  )
}

/** 仅显示登录账号可报价的文本模型。目录换版或切组后重新选择，防止确认清单与执行目标不符。
 * @param props 当前会话的查询缓存标识。
 * @return 独立于公共状态接口的目录加载、失败或选组界面。
 */
function ProbeCatalog(props: { identity: string }) {
  const { t } = useTranslation()
  const [selected, setSelected] = useState('')
  const query = useQuery({
    queryKey: ['retail-catalog', 'probe', props.identity],
    queryFn: async ({ signal }) => {
      // 读取保护额度不会创建工作台身份。已设置的限额优先，不能用站点默认值替代用户选择。
      const [catalog, studio] = await Promise.all([
        getRetailCatalog(signal),
        getStudio(signal),
      ])
      const saved = studio.token_id
        ? await getRetailKeyPolicy(studio.token_id, signal)
        : null
      // 旧账号可能有工作台身份但没有策略，此时首次调用仍按站点默认值初始化。
      return {
        ...catalog,
        budget: saved?.revision ? saved.policy : studio.defaults,
      }
    },
    refetchOnWindowFocus: false,
    retry: false,
  })
  if (query.isPending) return <LoadingState inline message={t('Loading...')} />
  if (query.isError) {
    return (
      <ErrorState
        title={t('Unable to load retail pricing')}
        onRetry={() => void query.refetch()}
      />
    )
  }
  if (!query.data.enabled) {
    return <p role='status'>{t('New priced requests are currently paused')}</p>
  }
  const groups = query.data.products
    .map((product) => ({
      ...product,
      models: product.models.filter(
        (model) =>
          (!model.kind || model.kind === 'text') && model.max_output > 0
      ),
    }))
    .filter((product) => product.models.length > 0)
  const current = groups.find((product) => product.id === selected) ?? groups[0]
  if (!current) return <p role='status'>{t('No models available')}</p>
  return (
    <ProbeSelection
      key={`${query.data.version}:${current.id}`}
      product={current}
      budget={query.data.budget}
      groups={groups}
      onGroup={setSelected}
    />
  )
}

/** 拖选只改变当前分组的待确认清单，不发送请求。搜索只过滤列表，“全部”始终指整个分组。
 * @param props 同版报价、当前组及切组回调，运行期间不能切换目标。
 * @return 带价格确认、逐项延迟和停止排队操作的模型清单。
 */
function ProbeSelection(props: {
  product: Product
  budget: Budget
  groups: Product[]
  onGroup: (id: string) => void
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const group = props.product
  const limit = group.probe_concurrency ?? 1
  const { results, testing, status, completed, run, stop } = useModelProbes(
    group.id,
    limit
  )
  const [search, setSearch] = useState('')
  const [selected, setSelected] = useState<string[]>([])
  const [review, setReview] = useState<Product['models']>()
  const rows = group.models.filter((model) =>
    model.id.toLowerCase().includes(search.trim().toLowerCase())
  )
  const busy = testing || !!review
  const checkedModels = new Set(selected)
  const dragRow = useModelDragSelection({
    names: rows.map((model) => model.id),
    selected: checkedModels,
    disabled: busy,
    scope: search,
    onChange: setSelected,
  })
  return (
    <div className='mt-4 space-y-3 border-t pt-3'>
      <div className='flex flex-wrap items-center gap-2'>
        <NativeSelect
          className='max-w-full sm:max-w-64'
          aria-label={t('Call group')}
          value={group.id}
          disabled={busy}
          onChange={(event) => props.onGroup(event.target.value)}
        >
          {props.groups.map((item) => (
            <NativeSelectOption key={item.id} value={item.id}>
              {item.name}
            </NativeSelectOption>
          ))}
        </NativeSelect>
        <Input
          type='search'
          className='min-w-32 flex-1'
          aria-label={t('Search models')}
          placeholder={t('Search models')}
          value={search}
          onChange={(event) => setSearch(event.target.value)}
        />
        <span className='text-muted-foreground text-xs'>
          {t('Active concurrency: {{limit}}', {
            limit: formatNumber(limit, locale),
          })}
        </span>
      </div>
      <ul className='max-h-[40dvh] divide-y overflow-auto rounded-lg border text-sm'>
        {!rows.length && <li className='p-3'>{t('No matching models')}</li>}
        {rows.map(({ id }, index) => {
          const result = results.get(id)
          const checked = checkedModels.has(id)
          return (
            <li
              key={id}
              {...dragRow(index)}
              className={cn(
                'flex flex-wrap items-center justify-between gap-2 px-3 py-2',
                !busy && 'hover:bg-muted/50 cursor-pointer select-none',
                checked && 'bg-primary/5'
              )}
            >
              <label className='cursor-inherit flex min-w-0 items-center gap-2 wrap-anywhere'>
                <Checkbox
                  checked={checked}
                  disabled={busy}
                  onCheckedChange={(checked) =>
                    setSelected((last) =>
                      checked
                        ? [...last, id]
                        : last.filter((name) => name !== id)
                    )
                  }
                />
                {id}
              </label>
              {result && (
                <span
                  className={cn(
                    'text-muted-foreground text-xs wrap-anywhere tabular-nums',
                    result.status === 'success' && 'text-success',
                    ['failed', 'unavailable'].includes(result.status) &&
                      'text-destructive'
                  )}
                >
                  {status[result.status]}
                  {result.elapsed !== undefined &&
                    ` · ${formatNumber(result.elapsed, locale)} ms`}
                  {result.error && ` · ${result.error}`}
                </span>
              )}
            </li>
          )
        })}
      </ul>
      <div className='flex flex-wrap items-center gap-2'>
        {testing ? (
          <Button variant='outline' size='sm' onClick={stop}>
            {t('Stop testing')}
          </Button>
        ) : (
          <>
            <Button
              size='sm'
              disabled={!selected.length || busy}
              onClick={() =>
                setReview(
                  group.models.filter(({ id }) => checkedModels.has(id))
                )
              }
            >
              {t('Test selected models')} (
              {formatNumber(selected.length, locale)})
            </Button>
            <Button
              size='sm'
              variant='outline'
              disabled={busy}
              onClick={() => setReview(group.models)}
            >
              {group.models.length === 1
                ? t('Test Model')
                : t('Test all {{count}} models', {
                    count: group.models.length,
                  })}
            </Button>
          </>
        )}
        {results.size > 0 && (
          <span role='status' className='text-muted-foreground text-xs'>
            {t('Processed: {{done}} / {{total}}', {
              done: formatNumber(completed, locale),
              total: formatNumber(results.size, locale),
            })}
          </span>
        )}
      </div>
      {review && (
        <ConfirmDialog
          open
          title={`${t('Live model tests')} · ${group.name}`}
          onOpenChange={(next) => {
            if (!next) setReview(undefined)
          }}
          confirmText={t('Confirm and test')}
          handleConfirm={() => {
            setReview(undefined)
            setSearch('')
            void run(review.map(({ id }) => id))
          }}
          desc={
            <>
              {t(
                'Studio will send up to {{total}} requests, billed to your current account. No automatic retries.',
                {
                  total: formatNumber(review.length, locale),
                }
              )}
              <p className='mt-2 font-medium'>
                {t('Maximum request charge (CNY)')}:{' '}
                {props.budget.max_request_cny} · {t('Daily budget (CNY, UTC)')}:{' '}
                {props.budget.daily_budget_cny}
              </p>
              <p className='mt-2'>
                {t(
                  'First tier: input / output per million tokens. Up to 512 output tokens per test. Actual charges depend on usage.'
                )}
              </p>
              <ul className='mt-2 max-h-[40dvh] divide-y overflow-auto'>
                {review.map((model) => {
                  // 分时收费展示当前时段，而不是另一时段的单价；实际扣费仍由发送时的报价决定。
                  const periods = model.periods
                  const prices = periods
                    ? periods[periods.is_peak ? 'peak' : 'off_peak']
                    : model.tiers[0]?.prices
                  return (
                    <li
                      key={model.id}
                      className='flex flex-wrap justify-between gap-1 py-1 wrap-anywhere'
                    >
                      {model.id}
                      {prices && (
                        <span className='tabular-nums'>
                          ¥{prices.input} / ¥{prices.output}
                        </span>
                      )}
                    </li>
                  )
                })}
              </ul>
            </>
          }
        />
      )}
    </div>
  )
}
