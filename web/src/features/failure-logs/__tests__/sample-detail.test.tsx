import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { SampleDetail } from '../sample-detail'

const url = '/api/log/capture/failures/sample.jsonl'

/** Use a fresh cache for each private sample. */
function openSample() {
  return render(
    <QueryClientProvider client={new QueryClient()}>
      <SampleDetail group='failures' id='sample.jsonl' />
    </QueryClientProvider>
  )
}

afterEach(() => {
  vi.useRealTimers()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

test('switching samples does not fetch the previously selected image again', async () => {
  const get = vi
    .spyOn(api, 'get')
    .mockResolvedValueOnce({
      data: { bytes: 99, images: [{ index: 1, bytes: 42 }] },
    })
    .mockImplementationOnce(() => new Promise(() => {}))
    .mockResolvedValueOnce({ data: { response: 'second', bytes: 10 } })
    .mockImplementation(() => new Promise(() => {}))
  const client = new QueryClient()
  const renderDetail = (id: string) => (
    <QueryClientProvider client={client}>
      <SampleDetail group='failures' id={id} />
    </QueryClientProvider>
  )
  const view = render(renderDetail('sample.jsonl'))
  fireEvent.click(await screen.findByRole('button', { name: /Image 1/ }))
  view.rerender(renderDetail('second.jsonl'))
  expect(await screen.findByText('second')).toBeVisible()
  expect(get.mock.calls.map(([path]) => path)).toEqual([
    `${url}/preview`,
    `${url}/images/1`,
    '/api/log/capture/failures/second.jsonl/preview',
  ])
})

test('opens only the preview and cancels the selected image when the dialog closes', async () => {
  const get = vi
    .spyOn(api, 'get')
    .mockResolvedValueOnce({
      data: {
        request: '[image 1]',
        response: 'upstream timeout',
        bytes: 57866404,
        images: [{ index: 1, bytes: 1024 }],
        truncated: true,
      },
    })
    .mockImplementation(() => new Promise(() => {}))
  const view = openSample()
  expect(await screen.findByText('upstream timeout')).toBeVisible()
  expect(screen.getByText('Preview truncated')).toBeVisible()
  expect(get).toHaveBeenCalledTimes(1)
  expect(get.mock.calls[0][0]).toBe(`${url}/preview`)
  fireEvent.click(screen.getByRole('button', { name: /Image 1/ }))
  expect(get.mock.calls[1][0]).toBe(`${url}/images/1`)
  const signal = get.mock.calls[1][1]?.signal
  view.unmount()
  expect(signal?.aborted).toBe(true)
})

test('retries a failed preview and downloads the original as a file without rendering it', async () => {
  const get = vi
    .spyOn(api, 'get')
    .mockRejectedValueOnce(new Error('offline'))
    .mockResolvedValueOnce({ data: { bytes: 128, response: 'failed' } })
    .mockResolvedValueOnce({ data: new Blob(['private data']) })
  const save = vi
    .spyOn(HTMLAnchorElement.prototype, 'click')
    .mockImplementation(() => {})
  vi.stubGlobal(
    'URL',
    Object.assign(class extends URL {}, {
      createObjectURL: () => 'blob:sample',
      revokeObjectURL: vi.fn(),
    })
  )
  openSample()
  fireEvent.click(await screen.findByRole('button', { name: 'Retry' }))
  await screen.findByText('failed')
  const download = await screen.findByRole('button', {
    name: /Download full JSON/,
  })
  vi.useFakeTimers()
  await act(async () => {
    fireEvent.click(download)
  })
  expect(get).toHaveBeenLastCalledWith(
    url,
    expect.objectContaining({ responseType: 'blob' })
  )
  expect(save).toHaveBeenCalledOnce()
  expect(URL.revokeObjectURL).not.toHaveBeenCalled()
  await vi.runOnlyPendingTimersAsync()
  expect(URL.revokeObjectURL).toHaveBeenCalledWith('blob:sample')
  expect(screen.queryByText('private data')).toBeNull()
})
