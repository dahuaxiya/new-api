import { useMediaQuery } from './use-media-query'

// 用视口决定是否有空间，用主输入方式和屏幕短边排除缩窄窗口的电脑、分屏的平板。
const phoneViewport =
  '(pointer: coarse) and (hover: none) and (width < 600px), ' +
  '(pointer: coarse) and (hover: none) and (orientation: landscape) and (height < 600px) and (width < 1024px)'

/**
 * 只为手机顶栏选择布局，不用它改变正文的响应式断点。外接鼠标等情况以浏览器报告为准。
 * @return 主输入为触摸、屏幕短边小于 600 CSS 像素且窗口适合手机顶栏时为真。
 */
export function usePhoneHeader(): boolean {
  const fits = useMediaQuery(phoneViewport)
  if (!fits) return false
  const shortSide = Math.min(window.screen.width, window.screen.height)
  // 取不到有效屏幕尺寸时保留原导航，不根据窗口大小猜设备。
  return shortSide > 0 && shortSide < 600
}
