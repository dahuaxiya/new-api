import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { LiveModelTests } from '../live-model-tests'

const reply = { data: { choices: [{ message: { content: 'OK' } }] } }
const catalog = {
  enabled: true,
  version: 12,
  products: [
    {
      id: 'normal',
      name: 'Normal',
      probe_concurrency: 2,
      models: ['alpha', 'beta', 'gamma', 'delta'].map((id) => ({
        id,
        kind: 'text',
        max_output: 1024,
        tiers: [{ prices: { input: '1.2', output: '3.6' } }],
      })),
    },
    {
      id: 'alternate',
      name: 'Alternate',
      probe_concurrency: 1,
      models: [
        { id: 'alpha', max_output: 100, tiers: [] },
        { id: 'image-only', kind: 'image', max_output: 1, tiers: [] },
      ],
    },
  ],
}

/** 手动放行一次模拟调用，避免按时间猜测 worker 是否已经领取下一项。
 * @return 单次调用的 Promise 和显式结束入口。
 */
function pendingReply() {
  let resolve!: (response: typeof reply) => void
  const promise = new Promise<typeof reply>((complete) => {
    resolve = complete
  })
  return { promise, resolve }
}

/** 用独立的登录用户和目录缓存挂载真实组件，网络边界仅返回本地报价。
 * @return 供每个用例自行控制完成时机的付费调用替身。
 */
function showPanel() {
  useAuthStore.getState().auth.setUser({ id: 17, username: 'viewer', role: 1 })
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    const data =
      url === '/api/retail/studio'
        ? {
            token_id: 0,
            defaults: { max_request_cny: '2', daily_budget_cny: '15' },
          }
        : catalog
    return { data: { success: true, data } }
  })
  const post = vi.spyOn(api, 'post').mockResolvedValue(reply)
  render(
    <QueryClientProvider client={new QueryClient()}>
      <LiveModelTests />
    </QueryClientProvider>
  )
  fireEvent.click(screen.getByRole('button', { name: 'Choose models' }))
  return post
}

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  useAuthStore.setState(useAuthStore.getInitialState(), true)
})

/** 快速跨行要补齐中间项；往回拖仍保持起点的选择方向，松手后不再改变，也不发送探测。 */
it('paints skipped rows and clears a range starting on a checked model', async () => {
  const post = showPanel()
  const [alpha, beta, gamma, delta] = await screen.findAllByRole('checkbox')
  fireEvent.mouseDown(alpha, { button: 0, buttons: 1 })
  fireEvent.mouseEnter(gamma, { buttons: 1 })
  fireEvent.mouseEnter(beta, { buttons: 1 })
  fireEvent.mouseUp(window)
  fireEvent.mouseEnter(delta, { buttons: 1 })
  expect(alpha).toBeChecked()
  expect(beta).toBeChecked()
  expect(gamma).toBeChecked()
  expect(delta).not.toBeChecked()

  fireEvent.mouseDown(screen.getByText('gamma'), { button: 0, buttons: 1 })
  fireEvent.mouseEnter(beta, { buttons: 1 })
  fireEvent.mouseUp(window)
  expect(alpha).toBeChecked()
  expect(beta).not.toBeChecked()
  expect(gamma).not.toBeChecked()
  fireEvent.click(screen.getByRole('button', { name: /Test selected models/ }))
  const review = within(await screen.findByRole('alertdialog'))
  expect(review.getByText('alpha')).toBeVisible()
  expect(review.getByText(/up to 1 requests/)).toBeVisible()
  expect(post).not.toHaveBeenCalled()
})

/** 搜索只影响拖选范围，不改变整组计费数量；失焦终止拖动，单击不反选。 */
it('keeps hidden selections and ends a filtered drag on window blur', async () => {
  const post = showPanel()
  const [alpha, beta, gamma, delta] = await screen.findAllByRole('checkbox')
  fireEvent.mouseDown(alpha, { button: 0, buttons: 1 })
  fireEvent.mouseUp(alpha)
  fireEvent.click(alpha, { detail: 1 })
  expect(alpha).toBeChecked()
  fireEvent.mouseDown(gamma, { button: 2, buttons: 2 })
  expect(gamma).not.toBeChecked()
  fireEvent.mouseDown(beta, { button: 0, buttons: 1 })
  fireEvent.blur(window)
  fireEvent.mouseEnter(delta, { buttons: 1 })
  expect(delta).not.toBeChecked()
  fireEvent.click(beta)

  const search = screen.getByRole('searchbox')
  fireEvent.change(search, { target: { value: 'e' } })
  fireEvent.mouseDown(delta, { button: 0, buttons: 1 })
  fireEvent.mouseEnter(beta, { buttons: 1 })
  fireEvent.mouseUp(window)
  expect(
    screen.getByRole('button', { name: 'Test selected models (3)' })
  ).toBeEnabled()
  expect(
    screen.getByRole('button', { name: 'Test all 4 models' })
  ).toBeEnabled()
  fireEvent.change(search, { target: { value: '' } })
  expect(screen.getByRole('checkbox', { name: 'alpha' })).toBeChecked()
  expect(beta).toBeChecked()
  expect(screen.getByRole('checkbox', { name: 'gamma' })).not.toBeChecked()
  expect(delta).toBeChecked()
  expect(post).not.toHaveBeenCalled()
})

/** 选模型前展示余额支付，切组后按新清单确认数量和限额，取消确认不能发送请求。 */
it('clears selection on group change and charges only after confirmation', async () => {
  const post = showPanel()
  expect(screen.getByText('Pay with Balance')).toBeVisible()
  await screen.findByRole('combobox')
  fireEvent.click(screen.getByRole('checkbox', { name: 'alpha' }))
  fireEvent.change(screen.getByRole('combobox', { name: 'Call group' }), {
    target: { value: 'alternate' },
  })
  expect(screen.getByRole('checkbox', { name: 'alpha' })).not.toBeChecked()
  expect(screen.queryByText('image-only')).not.toBeInTheDocument()
  expect(screen.getByRole('button', { name: 'Test Model' })).toBeEnabled()
  expect(
    screen.getByRole('button', { name: /Test selected models/ })
  ).toBeDisabled()
  fireEvent.click(screen.getByRole('checkbox', { name: 'alpha' }))
  fireEvent.click(screen.getByRole('button', { name: /Test selected models/ }))
  const review = within(await screen.findByRole('alertdialog'))
  expect(review.getByText(/up to 1 requests/)).toBeVisible()
  expect(review.getByText(/Maximum request charge \(CNY\): 2/)).toBeVisible()
  fireEvent.click(review.getByRole('button', { name: 'Cancel' }))
  expect(post).not.toHaveBeenCalled()
  fireEvent.click(screen.getByRole('button', { name: /Test selected models/ }))
  fireEvent.click(
    await screen.findByRole('button', { name: 'Confirm and test' })
  )
  expect(await screen.findByText('Processed: 1 / 1')).toBeVisible()
  expect(post).toHaveBeenCalledExactlyOnceWith(
    '/api/retail/studio/probe',
    { model: 'alpha' },
    expect.objectContaining({
      headers: { 'X-Retail-Product': 'alternate' },
      singleUseAuthorization: true,
    })
  )
})

/** 单个慢请求不阻塞其他空位；停止时保留所有已发结果，不再派发队列末项。 */
it('fills available slots up to the group limit and stops unsent tests', async () => {
  const post = showPanel()
  const first = pendingReply()
  const second = pendingReply()
  const third = pendingReply()
  post
    .mockReturnValueOnce(first.promise)
    .mockReturnValueOnce(second.promise)
    .mockReturnValueOnce(third.promise)
  fireEvent.click(
    await screen.findByRole('button', { name: 'Test all 4 models' })
  )
  expect(screen.getAllByText('¥1.2 / ¥3.6')).toHaveLength(4)
  expect(post).not.toHaveBeenCalled()
  fireEvent.click(screen.getByRole('button', { name: 'Confirm and test' }))
  expect(await screen.findAllByText('Testing...')).toHaveLength(2)
  expect(post).toHaveBeenCalledTimes(2)
  expect(screen.getByRole('combobox')).toBeDisabled()
  const [alpha, beta] = screen.getAllByRole('checkbox')
  fireEvent.mouseDown(alpha, { button: 0, buttons: 1 })
  fireEvent.mouseEnter(beta, { buttons: 1 })
  fireEvent.mouseUp(window)
  expect(alpha).not.toBeChecked()
  expect(beta).not.toBeChecked()
  fireEvent.click(screen.getByRole('button', { name: 'Collapse' }))
  second.resolve(reply)
  await waitFor(() => expect(post).toHaveBeenCalledTimes(3))
  fireEvent.click(screen.getByRole('button', { name: 'Choose models' }))
  fireEvent.click(screen.getByRole('button', { name: 'Stop testing' }))
  first.resolve(reply)
  third.resolve(reply)
  expect(await screen.findByText('Cancelled')).toBeVisible()
  expect(screen.getAllByText(/^Success/)).toHaveLength(3)
  expect(post.mock.calls.map((call) => call[1])).toEqual([
    { model: 'alpha' },
    { model: 'beta' },
    { model: 'gamma' },
  ])
})

/** 不同标签页共用本组名额，只有本站拒绝会显示未探测；上游限流仍保留真实失败原因。 */
it('distinguishes a full local group from supplier throttling', async () => {
  const post = showPanel()
  post
    .mockRejectedValueOnce({
      response: {
        status: 429,
        headers: { 'x-retail-probe-skipped': 'busy' },
      },
    })
    .mockRejectedValueOnce({
      response: {
        status: 429,
        data: { error: { message: 'Supplier throttled' } },
      },
    })
  fireEvent.click(
    await screen.findByRole('button', { name: 'Test all 4 models' })
  )
  fireEvent.click(screen.getByRole('button', { name: 'Confirm and test' }))
  expect(await screen.findByText('Processed: 4 / 4')).toBeVisible()
  expect(
    screen.getByText('Not tested: group concurrency limit reached')
  ).toBeVisible()
  expect(screen.getByText(/Test failed.*Supplier throttled/)).toBeVisible()
  expect(post).toHaveBeenCalledTimes(4)
})

/** 本站余额拒绝、供应商错误和空回复不能混为一谈，也不能重放已发的请求。 */
it('distinguishes local holds from upstream failures and does not retry', async () => {
  const post = showPanel()
  post
    .mockRejectedValueOnce({
      response: {
        status: 402,
        headers: { 'x-retail-probe-skipped': 'budget' },
      },
    })
    .mockRejectedValueOnce({
      response: {
        status: 402,
        data: {
          error: { code: 'insufficient_quota', message: 'Supplier quota' },
        },
      },
    })
    .mockResolvedValueOnce({
      data: { choices: [{ message: { content: '  ' } }] },
    })
    .mockResolvedValueOnce({ data: { error: { message: 'Provider offline' } } })
  fireEvent.click(
    await screen.findByRole('button', { name: 'Test all 4 models' })
  )
  fireEvent.click(screen.getByRole('button', { name: 'Confirm and test' }))
  expect(await screen.findByText('Processed: 4 / 4')).toBeVisible()
  expect(
    screen.getByText('Not tested: insufficient balance or budget')
  ).toBeVisible()
  expect(screen.getByText(/Supplier quota/)).toBeVisible()
  expect(screen.getByText(/Empty reply/)).toBeVisible()
  expect(screen.getByText(/Provider offline/)).toBeVisible()
  expect(post).toHaveBeenCalledTimes(4)
})

/** 切号后旧批次即使返回成功，也不得继续使用新用户的余额。 */
it('discards pending items when the signed-in account changes', async () => {
  const post = showPanel()
  const pending = pendingReply()
  post.mockReturnValue(pending.promise)
  fireEvent.click(
    await screen.findByRole('button', { name: 'Test all 4 models' })
  )
  fireEvent.click(screen.getByRole('button', { name: 'Confirm and test' }))
  expect(post).toHaveBeenCalledTimes(2)
  await act(async () => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 18, username: 'second', role: 1 })
    pending.resolve(reply)
  })
  expect(post).toHaveBeenCalledTimes(2)
  expect(screen.queryByText(/^Success/)).not.toBeInTheDocument()
})
