import { X } from 'lucide-react'
import { useEffect, useRef, useState, type Ref } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'

import { referenceType, type VideoImages } from './studio-image'

const imageBudget = 5 * 1024 * 1024

/** 只读取用户选择的本地图片；采用真实文件格式，避免浏览器错误的 MIME 名称传给上游。 */
async function inlineRaster(file: File): Promise<string> {
  if (file.size > imageBudget) throw new Error('Image limit')
  const type = await referenceType(file)
  if (!type) throw new Error('Unsupported image')
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.addEventListener('load', () => resolve(String(reader.result)), {
      once: true,
    })
    reader.addEventListener(
      'error',
      () => reject(new Error('Unable to read image')),
      { once: true }
    )
    reader.readAsDataURL(file.slice(0, file.size, type))
  })
}

/** 在当前草稿中分别管理首帧和有序参考图。切换草稿后忽略之前尚未完成的文件读取。 */
export function StudioVideoImages(props: {
  value: VideoImages
  advanced: boolean
  duration: number
  onChange: (images: VideoImages) => void
  onBlocked: (blocked: boolean) => void
  frameInput: Ref<HTMLInputElement>
  refsInput: Ref<HTMLInputElement>
}) {
  const { t } = useTranslation()
  const ticket = useRef(0)
  const [error, setError] = useState(false)
  const [reading, setReading] = useState(false)
  useEffect(
    () => () => {
      ticket.current++
    },
    []
  )
  /** 先验证整批数量和字节数，再原子替换草稿；选图失败时不能误发无图视频。 */
  async function choose(
    files: File[],
    kind: 'first' | 'reference' | 'last' | 'keyframe'
  ) {
    if (!files.length) return
    const current = ++ticket.current
    setReading(true)
    setError(false)
    props.onBlocked(true)
    try {
      const retained = [
        ...props.value.references,
        ...(kind !== 'last' && props.value.lastFrame
          ? [props.value.lastFrame]
          : []),
        ...(props.value.keyframes ?? []).map((item) => item.image),
        ...(kind !== 'first' && props.value.firstFrame
          ? [props.value.firstFrame]
          : []),
      ]
      // base64 的尾部填充不属于原始文件，按解码后的大小与服务端使用同一总量上限。
      const bytes = retained.reduce((sum, uri) => {
        const data = uri.slice(uri.indexOf(',') + 1)
        return (
          sum + (data.length * 3) / 4 - (data.match(/=*$/)?.[0].length ?? 0)
        )
      }, 0)
      if (
        (kind === 'reference' &&
          props.value.references.length + files.length > 7) ||
        bytes + files.reduce((sum, f) => sum + f.size, 0) > imageBudget
      ) {
        throw new Error('Image limit')
      }
      const urls = await Promise.all(files.map(inlineRaster))
      if (current !== ticket.current) return
      if (kind === 'first') {
        props.onChange({ ...props.value, firstFrame: urls[0] })
      }
      if (kind === 'last') {
        props.onChange({ ...props.value, lastFrame: urls[0] })
      }
      if (kind === 'reference') {
        props.onChange({
          ...props.value,
          references: [...props.value.references, ...urls],
        })
      }
      if (kind === 'keyframe') {
        // 每个关键帧占据不同的三分之一秒位置，避免新增后立即触发上游冲突。
        const occupied = new Set(
          (props.value.keyframes ?? []).map((item) =>
            Math.round(item.timestamp * 3)
          )
        )
        let slot = 1
        while (occupied.has(slot)) slot++
        if (slot / 3 >= props.duration) {
          throw new Error('No available keyframe position')
        }
        props.onChange({
          ...props.value,
          keyframes: [
            ...(props.value.keyframes ?? []),
            { image: urls[0], timestamp: slot / 3 },
          ],
        })
      }
      props.onBlocked(false)
    } catch {
      if (current === ticket.current) setError(true)
    } finally {
      if (current === ticket.current) setReading(false)
    }
  }
  return (
    <>
      {[true, false].map((frame) => (
        <input
          key={String(frame)}
          type='file'
          className='hidden'
          accept='image/png,image/jpeg,image/webp'
          multiple={!frame}
          disabled={reading}
          ref={frame ? props.frameInput : props.refsInput}
          aria-label={frame ? t('First frame') : t('Reference images')}
          onChange={(event) => {
            const files = [...(event.currentTarget.files ?? [])]
            event.currentTarget.value = ''
            void choose(files, frame ? 'first' : 'reference')
          }}
        />
      ))}
      {props.advanced && (
        <div className='flex flex-wrap items-center gap-3 text-sm'>
          <label>
            {t('Last frame')}{' '}
            <input
              type='file'
              accept='image/png,image/jpeg,image/webp'
              disabled={reading}
              onChange={(event) => {
                const files = [...(event.currentTarget.files ?? [])]
                event.currentTarget.value = ''
                void choose(files, 'last')
              }}
            />
          </label>
          {props.value.lastFrame && (
            <Button
              type='button'
              variant='ghost'
              size='sm'
              disabled={reading}
              onClick={() =>
                props.onChange({ ...props.value, lastFrame: undefined })
              }
            >
              {t('Remove last frame')}
            </Button>
          )}
          <label>
            {t('Keyframe')}{' '}
            <input
              type='file'
              accept='image/png,image/jpeg,image/webp'
              disabled={reading || (props.value.keyframes?.length ?? 0) >= 4}
              onChange={(event) => {
                const files = [...(event.currentTarget.files ?? [])]
                event.currentTarget.value = ''
                void choose(files, 'keyframe')
              }}
            />
          </label>
          {(props.value.keyframes ?? []).map((frame, index) => (
            <div
              key={Math.round(frame.timestamp * 3)}
              className='flex items-center gap-1'
            >
              <label>
                {t('Keyframe')} {index + 1} ({t('seconds')})
                <NativeSelect
                  disabled={reading}
                  value={Math.round(frame.timestamp * 3)}
                  onChange={(event) =>
                    props.onChange({
                      ...props.value,
                      keyframes: props.value.keyframes?.map((item, i) =>
                        i === index
                          ? {
                              ...item,
                              timestamp: Number(event.target.value) / 3,
                            }
                          : item
                      ),
                    })
                  }
                >
                  {Array.from(
                    {
                      length: Math.max(
                        0,
                        Math.min(15, props.duration || 1) * 3 - 1
                      ),
                    },
                    (_, i) => i + 1
                  ).map((slot) => (
                    <NativeSelectOption
                      key={slot}
                      value={slot}
                      disabled={props.value.keyframes?.some(
                        (item, i) =>
                          i !== index && Math.round(item.timestamp * 3) === slot
                      )}
                    >
                      {Number((slot / 3).toFixed(2))}
                    </NativeSelectOption>
                  ))}
                </NativeSelect>
              </label>
              <Button
                type='button'
                variant='ghost'
                size='sm'
                disabled={reading}
                onClick={() =>
                  props.onChange({
                    ...props.value,
                    keyframes: props.value.keyframes?.filter(
                      (_, i) => i !== index
                    ),
                  })
                }
              >
                {t('Remove')}
              </Button>
            </div>
          ))}
          {[0, 1, 2].map((index) => (
            <label key={index}>
              {t('Voice')} {index + 1}{' '}
              <NativeSelect
                value={props.value.voices?.[index] ?? ''}
                disabled={
                  reading ||
                  props.value.silent ||
                  (index > 0 && !props.value.voices?.[index - 1])
                }
                onChange={(event) => {
                  const voices = [...(props.value.voices ?? [])].slice(0, index)
                  if (event.target.value) voices.push(event.target.value)
                  props.onChange({ ...props.value, voices })
                }}
              >
                <NativeSelectOption value=''>{t('Default')}</NativeSelectOption>
                {['eve', 'ara', 'rex', 'sal', 'leo'].map((voice) => (
                  <NativeSelectOption key={voice} value={voice}>
                    {voice}
                  </NativeSelectOption>
                ))}
              </NativeSelect>
            </label>
          ))}
          <label>
            <Checkbox
              disabled={reading}
              checked={Boolean(props.value.silent)}
              onCheckedChange={(checked) =>
                props.onChange({
                  ...props.value,
                  silent: checked,
                  voices: checked ? [] : props.value.voices,
                })
              }
            />{' '}
            {t('Silent')}
          </label>
        </div>
      )}
      <div className='flex flex-wrap items-center gap-2 empty:hidden'>
        {[
          ...(props.value.firstFrame
            ? [{ url: props.value.firstFrame, index: -1 }]
            : []),
          ...props.value.references.map((url, index) => ({ url, index })),
        ].map(({ url, index }) => (
          <div
            key={index}
            className='bg-muted flex items-center gap-1 rounded p-1 text-xs'
          >
            <img className='size-9 rounded object-contain' src={url} alt='' />
            {index < 0
              ? t('First frame')
              : `${t('Reference image')} ${index + 1}`}
            <Button
              type='button'
              variant='ghost'
              size='icon-sm'
              disabled={reading}
              aria-label={
                index < 0
                  ? t('Remove first frame')
                  : `${t('Remove reference image')} ${index + 1}`
              }
              onClick={() =>
                props.onChange(
                  index < 0
                    ? { ...props.value, firstFrame: undefined }
                    : {
                        ...props.value,
                        references: props.value.references.filter(
                          (_, i) => i !== index
                        ),
                      }
                )
              }
            >
              <X />
            </Button>
          </div>
        ))}
        {reading && (
          <span role='status'>{t('Preparing reference image…')}</span>
        )}
        {error && (
          <div role='alert' className='text-destructive text-xs'>
            {t(
              'Choose up to 7 reference images. PNG, JPEG or WebP, 5 MiB total including the first frame.'
            )}
            <Button
              type='button'
              variant='ghost'
              size='icon-sm'
              aria-label={t('Close')}
              onClick={() => {
                setError(false)
                props.onBlocked(false)
              }}
            >
              <X />
            </Button>
          </div>
        )}
      </div>
    </>
  )
}
