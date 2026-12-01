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
import { Download } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'

import { isStudioMedia, useStudioImage } from './studio-image'

/** 使用账号鉴权读取视频，再用可撤销的本地 URL 播放和下载，链接中不包含访问凭据。
 * @param props 私有媒体路径、下载文件标识和播放器的可访问名称。
 * @return 带播放控件和原始 MP4 下载的结果，读取期间显示加载状态。
 */
export function StudioResultVideo(props: {
  id: string
  video: string
  label: string
  onExtend?: (
    source: string,
    duration: number,
    width: number,
    height: number
  ) => void
  onEdit?: (
    source: string,
    duration: number,
    width: number,
    height: number
  ) => void
}) {
  const { t } = useTranslation()
  const [metadata, setMetadata] = useState<{
    duration: number
    width: number
    height: number
  }>()
  const valid = isStudioMedia(props.video) && props.video.endsWith('/video')
  const { url, failed, retry } = useStudioImage(props.video, valid)
  // 历史记录可能没有可读取的视频地址；没有发起请求就不能显示“加载中”。
  if (!valid) {
    return (
      <p role='alert'>
        {t('Video')} · {t('Unavailable')}
      </p>
    )
  }
  if (failed) {
    return (
      <div className='space-y-3'>
        <p role='alert'>
          {t('Could not load the video. Retry to download the existing file.')}
        </p>
        <Button variant='outline' size='sm' onClick={retry}>
          {t('Retry')}
        </Button>
      </div>
    )
  }
  if (!url) return <p role='status'>{t('Loading...')}</p>
  // 项目现有媒体组件只支持图片，原生 video 提供键盘操作、音量和全屏控件。
  return (
    <div className='space-y-3'>
      <video
        src={url}
        controls
        onLoadedMetadata={(event) => {
          const video = event.currentTarget
          setMetadata({
            duration: video.duration,
            width: video.videoWidth,
            height: video.videoHeight,
          })
        }}
        preload='metadata'
        aria-label={props.label}
        className='max-h-[58dvh] max-w-full rounded-xl'
      />
      {props.onEdit && metadata && (
        <>
          <Button
            variant='outline'
            size='sm'
            disabled={
              !Number.isFinite(metadata.duration) || metadata.duration > 8.7
            }
            onClick={() =>
              props.onEdit?.(
                props.video,
                metadata.duration,
                metadata.width,
                metadata.height
              )
            }
          >
            {t('Edit video')}
          </Button>
          {metadata.duration > 8.7 && (
            <p className='text-muted-foreground text-sm'>
              {t('Video editing supports videos up to 8.7 seconds.')}
            </p>
          )}
        </>
      )}
      {props.onExtend && metadata && (
        <Button
          variant='outline'
          size='sm'
          disabled={
            !Number.isFinite(metadata.duration) ||
            metadata.duration < 2 ||
            metadata.duration > 15
          }
          onClick={() =>
            props.onExtend?.(
              props.video,
              metadata.duration,
              metadata.width,
              metadata.height
            )
          }
        >
          {t('Extend video')}
        </Button>
      )}
      <Button
        variant='outline'
        size='sm'
        nativeButton={false}
        render={<a href={url} download={`luobocode-${props.id}.mp4`} />}
      >
        <Download aria-hidden='true' />
        {t('Download')}
      </Button>
    </div>
  )
}
