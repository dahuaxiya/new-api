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
import { GripVertical } from 'lucide-react'
import { useLayoutEffect, useRef, type PointerEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Button } from '@/components/ui/button'
import type { RetailPricingState } from '@/features/channels/retail-pricing-api'
import { getServerErrorMessage } from '@/lib/server-error-message'

import type { useSaveGroupOrder } from './use-save-group-order'

// 快速连续拖动时，上一轮归位动画可能还没结束。只结束排序动效，不影响行内控件。
const settling = new WeakMap<HTMLTableSectionElement, Animation>()

/** 一个 tbody 对应整个分组。多条线路共享一个手柄，不能按单行或渠道优先级计算落点。 */
export function GroupOrderHandle(props: {
  name: string
  index: number
  state: RetailPricingState
  disabled: boolean
  save: ReturnType<typeof useSaveGroupOrder>['mutate']
}) {
  const { t } = useTranslation()
  const cancel = useRef<(() => void) | null>(null)
  const label = t('Drag {{group}} to reorder', { group: props.name })
  // 目录按新顺序渲染时，在绘制前移除临时位移，避免先回原位再跳到新位置。
  useLayoutEffect(() => () => cancel.current?.(), [props.index])

  /** 仅提交一次完整排列，失败时保留服务端顺序。 */
  function move(target: number, onSettled?: () => void) {
    const ids = [...(props.state.display_product_ids ?? [])]
    if (target < 0 || target >= ids.length || target === props.index) return
    ids.splice(target, 0, ...ids.splice(props.index, 1))
    props.save(
      { version: props.state.version, ids },
      {
        onSettled,
        onError: (error) => toast.error(t(getServerErrorMessage(error))),
      }
    )
  }

  /** 只捕获手柄上的主指针，其他表格区域仍可正常滚动和选中文本。 */
  function start(event: PointerEvent<HTMLButtonElement>) {
    if (
      !event.isPrimary ||
      event.button !== 0 ||
      cancel.current ||
      props.disabled
    ) {
      return
    }
    const button: HTMLButtonElement = event.currentTarget
    const container = button.closest('table')
    if (!container || container.dataset.sorting) return
    const table = container
    const rows = [...table.tBodies]
    const source = rows[props.index]
    if (!source || !source.contains(button)) return
    for (const row of rows) settling.get(row)?.cancel()
    const { pointerId, clientY: origin } = event
    button.setPointerCapture(pointerId)
    table.dataset.sorting = 'true'
    // 变换后的行坐标会随动效改变。冻结原始行高和槽位，只跟踪表格随滚动发生的偏移。
    const tableTop = table.getBoundingClientRect().top
    const slots = rows.map((row) => row.getBoundingClientRect())
    const initial = slots[props.index]
    const minShift = slots[0].top - initial.top
    const maxShift = (slots.at(-1) ?? initial).bottom - initial.bottom
    const controller = new AbortController()
    const options = { signal: controller.signal }
    let y = origin
    let frame = 0
    let target = props.index
    let active = false
    // 表格有横向溢出容器，只有真正能纵向滚动的祖先才负责边缘滚动。
    let parent = table.parentElement
    while (
      parent &&
      !(
        parent.scrollHeight > parent.clientHeight &&
        /auto|scroll/.test(getComputedStyle(parent).overflowY)
      )
    ) {
      parent = parent.parentElement
    }
    const scroller = parent ?? document.documentElement

    /** 拖动行直接跟随指针；前缘越过相邻行中线后，整组线路让出一个源行高度。 */
    function locate() {
      const delta = y - origin + tableTop - table.getBoundingClientRect().top
      const shift = Math.max(minShift, Math.min(maxShift, delta))
      source.style.transform = `translateY(${shift}px)`
      // 分组可能跨多条线路，向上用顶边、向下用底边，抓住任意位置都不会突然换位。
      const edge = (shift < 0 ? initial.top : initial.bottom) + shift
      const slot = slots.findIndex((rect) => edge < rect.top + rect.height / 2)
      const gap = slot < 0 ? rows.length : slot
      const next = gap > props.index ? gap - 1 : gap
      if (target === next) return
      target = next
      rows.forEach((row, index) => {
        if (row === source) return
        let offset = 0
        if (index >= target && index < props.index) offset = initial.height
        if (index <= target && index > props.index) offset = -initial.height
        row.style.transform = offset ? `translateY(${offset}px)` : ''
      })
    }

    /** 长目录靠近边缘时持续滚动，即使指针静止也要更新落点。 */
    function scroll() {
      const bounds = parent?.getBoundingClientRect()
      const top = Math.max(0, bounds?.top ?? 0)
      const bottom = Math.min(
        window.innerHeight,
        bounds?.bottom ?? window.innerHeight
      )
      if (y < top + 40) scroller.scrollTop -= 10
      else if (y > bottom - 40) scroller.scrollTop += 10
      locate()
      frame = requestAnimationFrame(scroll)
    }

    /** 先移除监听再释放捕获，避免 lostpointercapture 再次取消已提交的手势。 */
    function stopTracking() {
      controller.abort()
      cancelAnimationFrame(frame)
      if (button.hasPointerCapture(pointerId)) {
        button.releasePointerCapture(pointerId)
      }
    }

    /** 目录刷新、取消或提交失败时恢复真实布局，旧请求不能清理下一次拖动。 */
    function clear() {
      if (cancel.current !== clear) return
      stopTracking()
      delete table.dataset.sorting
      delete source.dataset.dragging
      for (const row of rows) row.style.removeProperty('transform')
      cancel.current = null
    }

    /** 松手时先留在目标槽位，接口返回后由真实行序接管。独立的 translate 动画可跨越 DOM 重排。 */
    function drop() {
      stopTracking()
      const destination = slots[target]
      const offset =
        target < props.index
          ? destination.top - initial.top
          : destination.bottom - initial.bottom
      const from = rows.map((row) => row.getBoundingClientRect().top)
      table.dataset.sorting = 'settling'
      source.style.transform = `translateY(${offset}px)`
      if (target === props.index) clear()
      if (
        window.matchMedia?.('(prefers-reduced-motion: no-preference)').matches
      ) {
        const remaining = rows.map(
          (row, i) => from[i] - row.getBoundingClientRect().top
        )
        rows.forEach((row, i) => {
          if (Math.abs(remaining[i]) < 0.5 || !row.animate) return
          const animation = row.animate(
            [{ translate: `0 ${remaining[i]}px` }, { translate: '0 0' }],
            {
              duration: 160,
              easing: 'cubic-bezier(.2,.8,.2,1)',
            }
          )
          settling.set(row, animation)
        })
      }
      if (target !== props.index) move(target, clear)
    }
    cancel.current = clear
    button.addEventListener(
      'pointermove',
      (e) => {
        if (e.pointerId !== pointerId) return
        y = e.clientY
        if (!active && Math.abs(y - origin) >= 4) {
          active = true
          source.dataset.dragging = 'true'
          locate()
          frame = requestAnimationFrame(scroll)
        }
      },
      options
    )
    button.addEventListener(
      'pointerup',
      (e) => {
        if (e.pointerId !== pointerId) return
        y = e.clientY
        if (!active) return clear()
        locate()
        drop()
      },
      options
    )
    button.addEventListener('lostpointercapture', clear, options)
    button.addEventListener('pointercancel', clear, options)
    window.addEventListener('blur', clear, options)
    window.addEventListener(
      'keydown',
      (e) => {
        if (e.key === 'Escape') clear()
      },
      options
    )
  }

  return (
    <Button
      type='button'
      variant='ghost'
      size='icon-sm'
      className='gm-grip'
      title={label}
      aria-label={label}
      aria-keyshortcuts='ArrowUp ArrowDown'
      aria-disabled={props.disabled}
      onPointerDown={start}
      onKeyDown={(event) => {
        if (event.key !== 'ArrowUp' && event.key !== 'ArrowDown') return
        event.preventDefault()
        if (!cancel.current && !props.disabled && !event.repeat) {
          move(props.index + (event.key === 'ArrowUp' ? -1 : 1))
        }
      }}
    >
      <GripVertical aria-hidden />
    </Button>
  )
}
