import { useQuery } from '@tanstack/react-query'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { toIntlLocale } from '@/i18n/languages'
import { api } from '@/lib/api'
import { formatBytes } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'

const fields = [
  ['rejection', 'Rejection rule'],
  ['response', 'Response body'],
  ['request', 'Request body'],
  ['upstream_response', 'Last upstream response'],
  ['upstream_request', 'Last upstream request'],
] as const
type Sample = Partial<Record<(typeof fields)[number][0], string>> & {
  bytes: number
  truncated?: boolean
  images?: { index: number; bytes: number }[]
  upstream_status?: number
}

/** Preserve original scalar literals (including large token IDs) and SSE lines in the inspector. */
function formatBody(text: string) {
  if (!text.startsWith('{') && !text.startsWith('[')) return text
  // Avoid parsing and reserializing JSON numbers through JS doubles or expanding huge inputs on the UI thread.
  if (text.length > 256_000) return text
  let depth = 0
  return text.replaceAll(/"(?:\\.|[^"\\])*"|[:,{}[\]]/g, (token) => {
    if (token === '{' || token === '[') {
      depth++
      return `${token}\n${'  '.repeat(Math.min(depth, 40))}`
    }
    if (token === '}' || token === ']') {
      depth = Math.max(depth - 1, 0)
      return `\n${'  '.repeat(Math.min(depth, 40))}${token}`
    }
    if (token === ',') return `,\n${'  '.repeat(Math.min(depth, 40))}`
    return token === ':' ? ': ' : token
  })
}
/** Keep only the selected image alive. Closing the dialog cancels its request and releases the blob. */
function CaptureImage(props: { url: string; label: string }) {
  const { t } = useTranslation()
  const [broken, setBroken] = useState(false)
  const image = useQuery({
    queryKey: ['relay-capture-image', props.url],
    gcTime: 0,
    retry: false,
    staleTime: Infinity,
    queryFn: async ({ signal }) =>
      (
        await api.get<Blob>(props.url, {
          signal,
          disableDuplicate: true,
          responseType: 'blob',
        })
      ).data,
  })
  if (image.isError || broken) {
    return (
      <ErrorState
        title={t('Failed to load image')}
        onRetry={() => {
          setBroken(false)
          void image.refetch()
        }}
      />
    )
  }
  if (!image.data || image.isFetching) return <LoadingState size='sm' />
  return (
    <img
      ref={(node) => {
        if (!node) return
        // React 19 releases the URL when the selected image changes or the dialog closes.
        const href = URL.createObjectURL(image.data)
        node.src = href
        return () => URL.revokeObjectURL(href)
      }}
      className='max-h-96 max-w-full object-contain'
      alt={props.label}
      onError={() => setBroken(true)}
    />
  )
}

/** Save the stored JSON as a blob. Parsing it or inserting its Base64 into the DOM can block the browser. */
function DownloadSample(props: { url: string; bytes?: number }) {
  const { t, i18n } = useTranslation()
  const [active, setActive] = useState<AbortController>()
  useEffect(() => () => active?.abort(), [active])
  /** Avoid retaining a large private download in query or mutation caches. */
  async function download() {
    const controller = new AbortController()
    setActive(controller)
    try {
      const { data } = await api.get<Blob>(props.url, {
        signal: controller.signal,
        responseType: 'blob',
        disableDuplicate: true,
      })
      if (controller.signal.aborted) return
      const link = document.createElement('a')
      link.download = 'capture.json'
      const href = URL.createObjectURL(data)
      link.href = href
      try {
        link.click()
      } finally {
        // 浏览器异步接管下载，不能在 click 返回时立即销毁源文件。
        window.setTimeout(() => URL.revokeObjectURL(href), 1000)
      }
    } catch (error) {
      if (!controller.signal.aborted) {
        handleServerError(error, t('Unable to load capture data'))
      }
    } finally {
      setActive(undefined)
    }
  }
  return (
    <Button
      size='sm'
      variant='outline'
      disabled={!!active}
      onClick={() => void download()}
    >
      {active && <LoadingState inline size='sm' />}
      {t('Download full JSON')}{' '}
      {props.bytes &&
        formatBytes(
          props.bytes,
          toIntlLocale(i18n.resolvedLanguage || i18n.language)
        )}
    </Button>
  )
}

/** Only request bounded previews automatically. The full sample remains available even if preview parsing fails. */
export function SampleDetail(props: { group: string; id: string }) {
  // 切换样本时同时取消旧请求并清空选图，即使外层弹窗复用了同一组件。
  return <SamplePreview key={`${props.group}/${props.id}`} {...props} />
}

/** Scope both the selected image and any download to one retained record. */
function SamplePreview(props: { group: string; id: string }) {
  const { t, i18n } = useTranslation()
  const url = `/api/log/capture/${props.group}/${encodeURIComponent(props.id)}`
  const [selected, select] = useState<number>()
  const detail = useQuery({
    queryKey: ['relay-capture-preview', props.group, props.id],
    gcTime: 0,
    staleTime: Infinity,
    retry: false,
    queryFn: async ({ signal }) =>
      (
        await api.get<Sample>(`${url}/preview`, {
          signal,
          disableDuplicate: true,
        })
      ).data,
  })
  if (detail.isPending || (detail.isError && detail.isFetching)) {
    return <LoadingState />
  }
  if (detail.isError) {
    return (
      <ErrorState
        title={t('Unable to load capture data')}
        action={<DownloadSample url={url} />}
        onRetry={() => void detail.refetch()}
      />
    )
  }
  return (
    <div className='space-y-5'>
      <div className='flex flex-wrap items-center gap-2'>
        <DownloadSample url={url} bytes={detail.data.bytes} />
        {detail.data.truncated && (
          <span className='text-muted-foreground text-sm'>
            {t('Preview truncated')}
          </span>
        )}
      </div>
      {detail.data.images?.length ? (
        <div className='flex max-h-36 flex-wrap gap-2 overflow-auto'>
          {detail.data.images.map(({ index, bytes }) => (
            <Button
              key={index}
              size='sm'
              variant={selected === index ? 'default' : 'outline'}
              aria-pressed={selected === index}
              onClick={() => select(selected === index ? undefined : index)}
            >
              {t('Image')} {index} ·{' '}
              {formatBytes(
                bytes,
                toIntlLocale(i18n.resolvedLanguage || i18n.language)
              )}
            </Button>
          ))}
        </div>
      ) : null}
      {selected && (
        <CaptureImage
          key={`${url}/${selected}`}
          url={`${url}/images/${selected}`}
          label={`${t('Image')} ${selected}`}
        />
      )}
      {fields.map(
        ([key, label]) =>
          detail.data[key] && (
            <section key={key}>
              <h3 className='mb-2 text-sm font-semibold'>
                {t(label)}{' '}
                {(key === 'upstream_response' && detail.data.upstream_status) ||
                  ''}
              </h3>
              <pre className='bg-muted max-h-80 overflow-auto rounded-md border p-3 text-xs leading-relaxed break-all whitespace-pre-wrap'>
                {formatBody(detail.data[key])}
              </pre>
            </section>
          )
      )}
    </div>
  )
}
