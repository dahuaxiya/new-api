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
import {
  act,
  cleanup,
  fireEvent,
  render,
  renderHook,
  screen,
  waitFor,
} from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import * as authSession from '@/lib/auth-session'

import { useStudioImage } from '../studio-image'
import { StudioResultVideo } from '../studio-result-video'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

/** 私有媒体下载失败后允许重试，成功后清除错误并释放对象 URL。 */
it('exposes failed video retrieval and retries without submitting another generation', async () => {
  vi.spyOn(authSession, 'getFreshAuthHeaders').mockResolvedValue({})
  const get = vi
    .spyOn(api, 'get')
    .mockRejectedValueOnce(new Error('offline'))
    .mockResolvedValueOnce({ data: new Blob(['video'], { type: 'video/mp4' }) })
  vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:retried-video')
  const revoke = vi.spyOn(URL, 'revokeObjectURL')
  const path =
    '/api/retail/studio/media/11111111-1111-4111-8111-111111111111/video'
  const hook = renderHook(() => useStudioImage(path))
  await waitFor(() => expect(hook.result.current.failed).toBe(true))
  act(() => hook.result.current.retry())
  await waitFor(() =>
    expect(hook.result.current.url).toBe('blob:retried-video')
  )
  expect(hook.result.current.failed).toBe(false)
  expect(get).toHaveBeenCalledTimes(2)
  hook.unmount()
  expect(revoke).toHaveBeenCalledWith('blob:retried-video')
})

/** 无效的历史地址不能让视频停在加载中，也不能对该地址发请求。 */
it('rejects an unreadable saved video without loading it', () => {
  const get = vi.spyOn(api, 'get')
  render(<StudioResultVideo id='1' video='legacy' label='source' />)
  expect(screen.getByRole('alert')).toBeVisible()
  expect(screen.queryByRole('status')).toBeNull()
  expect(get).not.toHaveBeenCalled()
})

/** 离屏图片不发请求，进入视口后请求缩略图。 */
it('loads private previews only after they become visible', async () => {
  vi.spyOn(authSession, 'getFreshAuthHeaders').mockResolvedValue({})
  const get = vi.spyOn(api, 'get').mockResolvedValue({
    data: new Blob(['image'], { type: 'image/png' }),
  })
  vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:preview')
  vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
  const path =
    '/api/retail/studio/media/11111111-1111-4111-8111-111111111111/result'
  const hook = renderHook(
    ({ visible }) => useStudioImage(path, visible, true),
    {
      initialProps: { visible: false },
    }
  )
  expect(get).not.toHaveBeenCalled()
  hook.rerender({ visible: true })
  await waitFor(() => expect(hook.result.current.url).toBe('blob:preview'))
  expect(get).toHaveBeenCalledWith(
    path,
    expect.objectContaining({ params: { preview: '1' } })
  )
})

/** 已生成视频在读取时长后可选为编辑素材，超长时应提示并禁用操作。 */
it.each([
  { duration: 8.5, enabled: true },
  { duration: 10, enabled: false },
])(
  'offers editing according to the source duration $duration',
  async ({ duration, enabled }) => {
    vi.spyOn(authSession, 'getFreshAuthHeaders').mockResolvedValue({})
    vi.spyOn(api, 'get').mockResolvedValue({
      data: new Blob(['video'], { type: 'video/mp4' }),
    })
    vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:video')
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    const onEdit = vi.fn()
    const path =
      '/api/retail/studio/media/11111111-1111-4111-8111-111111111111/video'
    render(
      <StudioResultVideo id='1' video={path} label='source' onEdit={onEdit} />
    )
    const video = await screen.findByLabelText('source')
    Object.defineProperties(video, {
      duration: { configurable: true, value: duration },
      videoWidth: { configurable: true, value: 640 },
      videoHeight: { configurable: true, value: 360 },
    })
    fireEvent.loadedMetadata(video)
    const button = screen.getByRole('button', { name: 'Edit video' })
    expect(button).toHaveProperty('disabled', !enabled)
    if (enabled) {
      fireEvent.click(button)
      expect(onEdit).toHaveBeenCalledWith(path, duration, 640, 360)
    } else {
      expect(
        screen.getByText('Video editing supports videos up to 8.7 seconds.')
      ).toBeTruthy()
      expect(onEdit).not.toHaveBeenCalled()
    }
  }
)
