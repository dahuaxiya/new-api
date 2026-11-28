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
  Download,
  ImageIcon,
  LoaderCircle,
  MessageSquare,
  Video,
} from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import {
  Conversation,
  ConversationContent,
  ConversationScrollButton,
} from '@/components/ai-elements/conversation'
import { Response } from '@/components/ai-elements/response'
import { CopyButton } from '@/components/copy-button'
import { Button } from '@/components/ui/button'

import { SelectionQuote } from './studio-annotations'
import { isStudioMedia, readStudioMedia, useStudioImage } from './studio-image'
import type { StudioEntry } from './use-studio-run'

/** Reuse conversation scroll behavior so streaming never pulls a reader away from older messages. */
export function StudioResults(props: {
  entries: StudioEntry[]
  sentReference?: File | string
  busy: boolean
  onQuoteText: (text: string) => void
  onQuoteImage?: (source: File | string) => void
  mode: 'text' | 'image' | 'video'
}) {
  const { t } = useTranslation()
  const transcript = useRef<HTMLDivElement>(null)
  return (
    <div ref={transcript} className='flex min-h-0 flex-1 flex-col'>
      <Conversation
        className='min-w-0'
        initial='instant'
        resize='instant'
        aria-label={t('Results')}
      >
        <ConversationContent className='mx-auto flex min-h-full w-full max-w-[52rem] min-w-0 flex-col gap-7 px-4 py-4 md:gap-10 md:px-8 md:py-8'>
          {props.entries.length === 0 && (
            <div className='m-auto grid justify-items-center gap-3 px-2 py-4 text-center'>
              <div className='bg-background text-foreground/75 grid size-11 place-items-center rounded-2xl border shadow-xs md:size-14'>
                {props.mode === 'video' && (
                  <Video className='size-5' aria-hidden='true' />
                )}
                {props.mode === 'image' && (
                  <ImageIcon className='size-5' aria-hidden='true' />
                )}
                {props.mode === 'text' && (
                  <MessageSquare className='size-5' aria-hidden='true' />
                )}
              </div>
              <h2 className='text-foreground/90 text-base font-medium tracking-tight md:text-2xl'>
                {t(
                  {
                    text: 'What would you like to work on?',
                    image: 'Describe the image you want',
                    video: 'Describe the video you want',
                  }[props.mode]
                )}
              </h2>
            </div>
          )}
          {props.entries.map((item, index) => (
            <article
              key={item.id}
              className='min-w-0 space-y-3 wrap-anywhere md:space-y-4'
            >
              <StudioUserMessage
                prompt={item.prompt}
                onQuoteImage={props.onQuoteImage}
                reference={
                  item.reference ??
                  (index === props.entries.length - 1
                    ? props.sentReference
                    : undefined)
                }
              />
              <div className='bg-background min-w-0 space-y-3 rounded-2xl rounded-es-md border px-3.5 py-3 shadow-xs md:px-5 md:py-4'>
                <p className='text-muted-foreground text-xs font-medium wrap-anywhere'>
                  {item.model}
                </p>
                {item.reasoning && (
                  <details className='bg-muted/65 text-muted-foreground rounded-lg px-3 py-2 text-sm'>
                    <summary className='cursor-pointer'>
                      {t('Reasoning')}
                    </summary>
                    <p className='mt-3 whitespace-pre-wrap'>{item.reasoning}</p>
                  </details>
                )}
                {item.content && (
                  <div data-studio-quotable>
                    <Response
                      className='max-w-full min-w-0 overflow-x-auto text-[0.9375rem] leading-relaxed'
                      final={item.complete || Boolean(item.error)}
                    >
                      {item.content}
                    </Response>
                  </div>
                )}
                {item.image && (
                  <StudioResultImage item={item} onQuote={props.onQuoteImage} />
                )}
                {item.video && <StudioResultVideo item={item} />}
                {props.busy &&
                  index === props.entries.length - 1 &&
                  !item.content &&
                  !item.image &&
                  !item.video && (
                    <p
                      role='status'
                      className='text-muted-foreground flex items-center gap-2 text-sm'
                    >
                      <LoaderCircle
                        className='size-3.5 motion-safe:animate-spin'
                        aria-hidden='true'
                      />
                      {t(
                        {
                          text: 'Responding...',
                          image: 'Generating image…',
                          video: 'Generating video…',
                        }[props.mode]
                      )}
                    </p>
                  )}
                {item.error && (
                  <p role='alert' className='text-destructive text-sm'>
                    {t(item.error)}
                  </p>
                )}
                {item.complete && item.content && (
                  <CopyButton
                    value={item.content}
                    aria-label={t('Copy response')}
                    size='sm'
                  />
                )}
              </div>
            </article>
          ))}
        </ConversationContent>
        <SelectionQuote scope={transcript} onQuote={props.onQuoteText} />
        <ConversationScrollButton
          className='size-11 rounded-full shadow-sm'
          aria-label={t('Scroll to bottom')}
        />
      </Conversation>
    </div>
  )
}

/** 在图片接近会话视口时启动读取，保留占位避免滚动位置跳动。
 * @param source 引用图片变化时重新观察对应占位元素。
 * @return 占位元素引用和是否已接近视口。
 */
function useMediaVisibility(source?: File | string) {
  const ref = useRef<HTMLDivElement>(null)
  const [visible, setVisible] = useState(false)
  useEffect(() => {
    const element = ref.current
    if (!element) return
    if (typeof IntersectionObserver === 'undefined') {
      setVisible(true)
      return
    }
    const observer = new IntersectionObserver(
      (entries) => {
        if (entries.some((entry) => entry.isIntersecting)) {
          setVisible(true)
          observer.disconnect()
        }
      },
      { rootMargin: '600px' }
    )
    observer.observe(element)
    return () => observer.disconnect()
  }, [source])
  return { ref, visible }
}

/** 同一条用户消息显示提示词和参考图，兼容本地预览与已保存的私有图片。 */
function StudioUserMessage(props: {
  onQuoteImage?: (source: File | string) => void
  prompt: string
  reference?: File | string
}) {
  const { t } = useTranslation()
  const { ref, visible } = useMediaVisibility(props.reference)
  const { url, failed, retry } = useStudioImage(props.reference, visible, true)
  const source = props.reference
  const quote = props.onQuoteImage
  return (
    <div className='bg-primary/8 ms-auto w-fit max-w-[92%] space-y-2 rounded-2xl rounded-ee-md px-3.5 py-2.5 text-[0.9375rem] leading-relaxed md:max-w-[80%] md:px-4'>
      {source && (
        <div
          ref={ref}
          className={url ? '' : 'bg-muted/45 h-32 w-40 rounded-lg'}
        >
          {url ? (
            <img
              src={url}
              alt={t('Reference image')}
              className='max-h-56 max-w-full rounded-lg object-contain'
              decoding='async'
            />
          ) : failed ? (
            <Button variant='ghost' size='sm' onClick={retry}>
              {t('Retry')}
            </Button>
          ) : null}
        </div>
      )}
      {source && quote && (
        <Button size='sm' variant='ghost' onClick={() => quote(source)}>
          {t('Quote image')}
        </Button>
      )}
      <p data-studio-quotable className='whitespace-pre-wrap'>
        {props.prompt}
      </p>
    </div>
  )
}

/** Render either a private file-backed result or an older inline result with its original format. */
function StudioResultImage(props: {
  item: StudioEntry
  onQuote?: (source: string) => void
}) {
  const { t } = useTranslation()
  const source = props.item.image
  const { ref, visible } = useMediaVisibility(source)
  const { url, format, failed, retry } = useStudioImage(source, visible, true)
  const [downloading, setDownloading] = useState(false)
  const [downloadFailed, setDownloadFailed] = useState(false)

  /** 下载保留原始图片，缩略图仅用于会话展示。 */
  async function downloadOriginal() {
    if (!source || !url) return
    setDownloading(true)
    setDownloadFailed(false)
    let objectUrl: string | undefined
    try {
      const blob = isStudioMedia(source)
        ? await readStudioMedia(source, new AbortController().signal)
        : undefined
      objectUrl = blob ? URL.createObjectURL(blob) : undefined
      const link = document.createElement('a')
      link.href = objectUrl || url
      link.download = `luobocode-${props.item.id}.${blob?.type.split('/')[1] || format || 'png'}`
      link.click()
    } catch {
      setDownloadFailed(true)
    } finally {
      if (objectUrl) {
        const urlToRevoke = objectUrl
        setTimeout(() => URL.revokeObjectURL(urlToRevoke), 1000)
      }
      setDownloading(false)
    }
  }

  return (
    <div ref={ref} className='space-y-3'>
      {url ? (
        <img
          src={url}
          alt={props.item.prompt}
          className='bg-muted/45 max-h-[58dvh] max-w-full rounded-xl object-contain'
          decoding='async'
        />
      ) : (
        <div className='bg-muted/45 grid h-64 w-full place-items-center rounded-xl'>
          {failed ? (
            <Button variant='ghost' onClick={retry}>
              {t('Retry')}
            </Button>
          ) : visible ? (
            <span role='status'>{t('Loading...')}</span>
          ) : null}
        </div>
      )}
      {props.onQuote && source && (
        <Button
          variant='outline'
          size='sm'
          onClick={() => props.onQuote?.(source)}
        >
          {t('Quote image')}
        </Button>
      )}
      {url && (
        <Button
          variant='outline'
          size='sm'
          onClick={downloadOriginal}
          disabled={downloading}
        >
          <Download aria-hidden='true' />
          {t('Download')}
        </Button>
      )}
      {downloadFailed && <p role='alert'>{t('Request failed')}</p>}
    </div>
  )
}

/** 使用账号鉴权读取视频，再用可撤销的本地 URL 播放和下载，链接中不包含访问凭据。
 * @param props 已由服务器验证并存储的私有视频记录。
 * @return 带播放控件和原始 MP4 下载的结果，读取期间显示加载状态。
 */
function StudioResultVideo(props: { item: StudioEntry }) {
  const { t } = useTranslation()
  const { url, failed, retry } = useStudioImage(props.item.video)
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
        preload='metadata'
        aria-label={props.item.prompt}
        className='max-h-[58dvh] max-w-full rounded-xl'
      />
      <Button
        variant='outline'
        size='sm'
        render={<a href={url} download={`luobocode-${props.item.id}.mp4`} />}
      >
        <Download aria-hidden='true' />
        {t('Download')}
      </Button>
    </div>
  )
}
