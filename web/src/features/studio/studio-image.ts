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
import { useEffect, useState } from 'react'

import { api } from '@/lib/api'
import { getFreshAuthHeaders } from '@/lib/auth-session'

const mediaPath =
  /^\/api\/retail\/studio\/media\/[a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12}\/(?:(?:reference|result)(?:-(?:0|[1-9]\d*))?|chat-(?:0|[1-9]\d*)|video)$/

/** Only request same-origin media links with the server's fixed UUID and role shape. */
export function isStudioMedia(value?: File | string): value is string {
  return typeof value === 'string' && mediaPath.test(value)
}

/** 通过账号鉴权读取图片或视频，凭据不会出现在媒体 URL 中。
 * @param path 同源私有媒体地址。
 * @param signal 调用方取消读取时使用的信号。
 * @param preview 为 true 时请求缩略图，下载和引用仍须读取原图。
 * @return 服务端返回的媒体内容。
 */
export async function readStudioMedia(
  path: string,
  signal: AbortSignal,
  preview = false
): Promise<Blob> {
  if (!isStudioMedia(path)) throw new Error('Invalid studio image path')
  // Share the existing refresh operation before a burst of media requests.
  try {
    await getFreshAuthHeaders()
  } catch {
    // Preserve the normal request and its existing 401 recovery when refresh is unavailable.
  }
  if (signal.aborted) throw new DOMException('Aborted', 'AbortError')
  const { data } = await api.get<Blob>(path, {
    params: preview ? { preview: '1' } : undefined,
    responseType: 'blob',
    // 视频要等整个文件下载后才能播放，传输挂起时回到可重试状态，不重发生成请求。
    ...(path.endsWith('/video') ? { timeout: 120_000 } : {}),
    signal,
    disableDuplicate: true,
  })
  return data
}

/** 按需读取媒体并管理对象 URL，兼容历史内联图片。
 * @param source 本地文件、私有媒体地址或历史内联图片。
 * @param enabled 图片进入视口后才启用读取，默认立即读取。
 * @param preview 为 true 时展示私有图片的缩略图。
 * @return 图片地址、格式和读取失败后的重试操作。
 */
export function useStudioImage(
  source?: File | string,
  enabled = true,
  preview = false
) {
  const [attempt, setAttempt] = useState(0)
  const [failure, setFailure] = useState<{
    source: File | string
    attempt: number
  }>()
  /** 仅重试读取原有私有文件，调用方不会因此重新创建付费任务。 */
  function retry(): void {
    setAttempt((value) => value + 1)
  }
  const failed = failure?.source === source && failure?.attempt === attempt
  const [loaded, setLoaded] = useState<{
    source: File | string
    url: string
    format: string
  }>()
  useEffect(() => {
    if (
      !enabled ||
      !source ||
      (typeof source === 'string' && !isStudioMedia(source))
    ) {
      return
    }
    const abort = new AbortController()
    let url: string | undefined
    const media =
      typeof source === 'string'
        ? readStudioMedia(source, abort.signal, preview)
        : Promise.resolve(source)
    void media
      .then((file) => {
        if (abort.signal.aborted) return
        const format = file.type.split('/')[1] || 'png'
        url = URL.createObjectURL(file)
        setLoaded({ source, url, format })
      })
      .catch(() => {
        if (!abort.signal.aborted) setFailure({ source, attempt })
      })
    return () => {
      abort.abort()
      if (url) URL.revokeObjectURL(url)
    }
  }, [source, attempt, enabled, preview])
  if (
    typeof source === 'string' &&
    /^data:image\/(png|jpeg|webp);base64,/.test(source)
  ) {
    return {
      url: source,
      format: source.slice('data:image/'.length, source.indexOf(';')),
      failed: false,
      retry,
    }
  }
  return loaded && loaded.source === source
    ? { ...loaded, failed: false, retry }
    : { url: undefined, format: undefined, failed, retry }
}

const sourceBytes = 50 * 1024 * 1024

/** Read the raster signature so Android and clipboard MIME labels cannot override the file format. */
export async function referenceType(file: File) {
  if (!file.size || file.size > sourceBytes) return undefined
  const header = new Uint8Array(await file.slice(0, 12).arrayBuffer())
  const signature = String.fromCharCode(...header)
  if (signature.startsWith('\x89PNG\r\n\x1a\n')) return 'image/png'
  if (signature.startsWith('\xff\xd8\xff')) return 'image/jpeg'
  if (signature.startsWith('RIFF') && signature.slice(8) === 'WEBP') {
    return 'image/webp'
  }
  return undefined
}

export type VideoImages = {
  firstFrame?: string
  references: string[]
  lastFrame?: string
  keyframes?: { image: string; timestamp: number }[]
  voices?: string[]
  silent?: boolean
}
export const emptyVideoImages: VideoImages = { references: [] }
