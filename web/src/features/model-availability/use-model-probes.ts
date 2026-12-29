import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { testGroupTextModel } from '@/features/channels/retail-pricing-api'
import { classifyModelTestError } from '@/features/group-management/model-test-result'
import { getServerErrorMessage } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

type ProbeResult = {
  status:
    | 'queued'
    | 'running'
    | 'success'
    | 'empty'
    | 'unavailable'
    | 'failed'
    | 'skipped'
    | 'busy'
    | 'cancelled'
  error?: string
  elapsed?: number
}

/** 只有本站确认未发出请求时才显示未探测，供应商的限流和余额错误仍是调用失败。
 * @param error 可能经过统一 HTTP 客户端封装的请求异常。
 * @return 本次调用的终态，网络异常和空回复都不能作为批量下架依据。
 */
function probeFailure(error: unknown): ProbeResult {
  const response = (
    error as { response?: { headers?: Record<string, string> } } | null
  )?.response
  const skipped = response?.headers?.['x-retail-probe-skipped']
  if (skipped === 'budget') return { status: 'skipped' }
  if (skipped === 'busy') return { status: 'busy' }
  return {
    status: classifyModelTestError(error),
    error: getServerErrorMessage(error),
  }
}

/** 共享付费探测队列。调用方按账号和分组挂载，换组后不能复用旧结果。
 * @param productId 当前用户有权访问的商品 ID。
 * @param concurrency 目录给出的单组并发；老版本缺字段时保留串行行为。
 * @return 本轮每项进度及操作；只有确认后的显式调用才会发起请求。
 */
export function useModelProbes(productId: string, concurrency = 1) {
  const { t } = useTranslation()
  const active = useRef<{ stopped: boolean } | null>(null)
  const [testing, setTesting] = useState(false)
  const [results, setResults] = useState(new Map<string, ProbeResult>())
  const status = {
    queued: t('Queued'),
    running: t('Testing...'),
    success: t('Success'),
    empty: t('Empty reply'),
    unavailable: t('Model unavailable'),
    failed: t('Test failed'),
    skipped: t('Not tested: insufficient balance or budget'),
    busy: t('Not tested: group concurrency limit reached'),
    cancelled: t('Cancelled'),
  }

  /** 停止尚未提交的项目。已发送请求可能已经扣费，必须让其正常结算。 */
  function stop() {
    if (active.current) active.current.stopped = true
  }
  useEffect(() => stop, [])

  /** 每个公开型号最多提交一次；只要有空位就取下一项，不等最慢的请求。
   * @param ids 付费确认框中已展示的同组模型名。
   * @return 在已发请求全部结束后完成，单个模型失败不重放或中断其他项。
   */
  async function run(ids: string[]): Promise<void> {
    // 同步占位，防止 React 刷新按钮状态前的连续点击重复扣费。
    if (active.current || !productId || !ids.length) return
    const batch = { stopped: false }
    active.current = batch
    const owner = useAuthStore.getState().auth
    const queue = [...new Set(ids)]
    const width =
      Number.isSafeInteger(concurrency) && concurrency > 0 ? concurrency : 1
    setTesting(true)
    setResults(new Map(queue.map((id) => [id, { status: 'queued' }])))
    let cursor = 0
    try {
      await Promise.all(
        Array.from({ length: Math.min(width, queue.length) }, async () => {
          while (cursor < queue.length && !batch.stopped) {
            // 不依赖组件重绘时机：登出或切号后绝不能借新账号继续执行旧确认。
            const current = useAuthStore.getState().auth
            if (
              current.user?.id !== owner.user?.id ||
              current.session?.sid !== owner.session?.sid
            ) {
              break
            }
            // 领取和游标前移之间没有 await，各个 worker 不会取到同一项。
            const id = queue[cursor++]
            setResults((last) => new Map(last).set(id, { status: 'running' }))
            const start = performance.now()
            let result: ProbeResult
            try {
              const ok = await testGroupTextModel(productId, id)
              result = { status: ok ? 'success' : 'empty' }
            } catch (error) {
              result = probeFailure(error)
            }
            // 被本站拦截时没有模型延迟，不显示本地拒绝耗时。
            if (result.status !== 'skipped' && result.status !== 'busy') {
              result.elapsed = Math.round(performance.now() - start)
            }
            setResults((last) => new Map(last).set(id, result))
          }
        })
      )
    } finally {
      // 停止后保留已返回的结果，未领取的项目不能沿用上一轮的故障状态。
      const pending = queue.slice(cursor)
      if (pending.length) {
        setResults((last) => {
          const next = new Map(last)
          for (const id of pending) next.set(id, { status: 'cancelled' })
          return next
        })
      }
      active.current = null
      setTesting(false)
    }
  }

  const completed = [...results.values()].filter(
    (result) => !['running', 'queued', 'cancelled'].includes(result.status)
  ).length
  return { results, testing, status, completed, run, stop }
}
