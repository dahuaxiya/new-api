import { useEffect, useRef, type MouseEvent } from 'react'

/** 为模型行提供鼠标连续勾选，键盘和辅助技术仍使用原控件的单项选择逻辑。
 * @param options 按当前可见顺序传入模型名，选中集合包含隐藏项；切换查询或来源时应改变 scope。
 * @return 按可见行索引取得事件处理器，仅绑定到单个复选控件或只含该控件的行。
 */
export function useModelDragSelection(options: {
  names: string[]
  selected: ReadonlySet<string>
  disabled: boolean
  scope: string | object
  onChange: (names: string[]) => void
}) {
  const gesture = useRef<{
    checked: boolean
    last: number
    values: Set<string>
  } | null>(null)

  useEffect(() => {
    // 鼠标可能在列表外松开。窗口失焦、列表换源或进入只读状态时也要丢弃旧索引。
    const stop = () => {
      gesture.current = null
    }
    window.addEventListener('mouseup', stop)
    window.addEventListener('blur', stop)
    return () => {
      stop()
      window.removeEventListener('mouseup', stop)
      window.removeEventListener('blur', stop)
    }
  }, [options.scope, options.disabled])

  /** 对经过的可见区间应用起点的目标状态，快速划过不漏行，折返也不反选。
   * @param index 本次鼠标到达的可见行，不使用完整目录的下标。
   */
  function paint(index: number) {
    const drag = gesture.current
    if (!drag || options.disabled) return
    for (const name of options.names.slice(
      Math.min(index, drag.last),
      Math.max(index, drag.last) + 1
    )) {
      if (drag.checked) drag.values.add(name)
      else drag.values.delete(name)
    }
    drag.last = index
    options.onChange([...drag.values])
  }

  return (index: number) => ({
    onMouseDown(event: MouseEvent<HTMLElement>) {
      if (event.button !== 0 || options.disabled) return
      // 阻止浏览器选择文本后，仍需把焦点交给实际的复选控件，让空格键可以接着操作。
      event.preventDefault()
      const row = event.currentTarget
      const control = row.querySelector<HTMLElement>('[role="checkbox"]') ?? row
      control.focus({ preventScroll: true })
      gesture.current = {
        checked: !options.selected.has(options.names[index]),
        last: index,
        values: new Set(options.selected),
      }
      paint(index)
    },
    onMouseEnter(event: MouseEvent<HTMLElement>) {
      if (event.buttons === 1) paint(index)
    },
    onClickCapture(event: MouseEvent<HTMLElement>) {
      // 鼠标按下时已更新。拦住松手后的 click 和 label 的默认转发，避免再次翻转复选框。
      if (event.detail === 0 || options.disabled) return
      event.preventDefault()
      event.stopPropagation()
    },
  })
}
