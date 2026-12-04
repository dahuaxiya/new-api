import { useQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { api } from '@/lib/api'

const fields = [
  ['rejection', 'Rejection rule'],
  ['response', 'Response body'],
  ['request', 'Request body'],
  ['upstream_response', 'Last upstream response'],
  ['upstream_request', 'Last upstream request'],
] as const
type Sample = Partial<Record<(typeof fields)[number][0], string>> & {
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
/** Details are evicted as soon as the administrator closes the dialog. */
export function SampleDetail(props: { group: string; id: string }) {
  const { t } = useTranslation()
  const detail = useQuery({
    queryKey: ['relay-capture', props.group, props.id],
    gcTime: 0,
    retry: false,
    queryFn: async ({ signal }) =>
      (
        await api.get<Sample>(
          `/api/log/capture/${props.group}/${encodeURIComponent(props.id)}`,
          { signal }
        )
      ).data,
  })
  if (detail.isPending) return <LoadingState />
  if (detail.isError) {
    return (
      <ErrorState
        title={t('Unable to load capture data')}
        onRetry={() => void detail.refetch()}
      />
    )
  }
  return (
    <div className='space-y-5'>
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
