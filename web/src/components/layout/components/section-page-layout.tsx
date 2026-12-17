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
  Children,
  isValidElement,
  useState,
  type ReactElement,
  type ReactNode,
} from 'react'
import { useTranslation } from 'react-i18next'

import { Main } from './main'
import { PageFooterProvider } from './page-footer'

type SlotProps = { children?: ReactNode }

function SectionPageLayoutTitle(_props: SlotProps) {
  return null
}
SectionPageLayoutTitle.displayName = 'SectionPageLayout.Title'

function SectionPageLayoutActions(_props: SlotProps) {
  return null
}
SectionPageLayoutActions.displayName = 'SectionPageLayout.Actions'

function SectionPageLayoutContent(_props: SlotProps) {
  return null
}
SectionPageLayoutContent.displayName = 'SectionPageLayout.Content'

function SectionPageLayoutBreadcrumb(_props: SlotProps) {
  return null
}
SectionPageLayoutBreadcrumb.displayName = 'SectionPageLayout.Breadcrumb'

export type SectionPageLayoutProps = {
  children: ReactNode
  fixedContent?: boolean
  stackActionsOnMobile?: boolean
  /** 由导航标识当前页面时，保留读屏标题，不再重复显示同名标题。 */
  titleNavigation?: ReactNode
  /** 页面级视觉范围，避免覆盖其他控制台页面。 */
  className?: string
  /** 标题下的说明，与标题分开以保持语义和窄屏换行。 */
  description?: ReactNode
}

/**
 * 为标题或页签导航和操作预留独立空间。导航与语义标题平级，避免把交互控件放进标题。
 * @param props 标题、操作、正文插槽及可选的页面级说明。
 * @return 带滚动正文和独立分页区域的页面。
 */
export function SectionPageLayout(props: SectionPageLayoutProps) {
  const { t } = useTranslation()
  const [footerContainer, setFooterContainer] = useState<HTMLDivElement | null>(
    null
  )

  let title: ReactNode = null
  let actions: ReactNode = null
  let content: ReactNode = null
  let breadcrumb: ReactNode = null

  Children.forEach(props.children, (node) => {
    if (!isValidElement(node)) return
    const child = node as ReactElement<SlotProps>
    if (child.type === SectionPageLayoutTitle) title = child.props.children
    else if (child.type === SectionPageLayoutActions) {
      actions = child.props.children
    } else if (child.type === SectionPageLayoutContent) {
      content = child.props.children
    } else if (child.type === SectionPageLayoutBreadcrumb) {
      breadcrumb = child.props.children
    }
  })

  const titleClass = props.stackActionsOnMobile
    ? 'min-w-0 flex-1 max-sm:basis-full'
    : 'min-w-0 flex-1 max-sm:basis-32'

  return (
    <PageFooterProvider container={footerContainer}>
      <Main className={props.className}>
        <div
          className={
            props.titleNavigation
              ? 'shrink-0 px-3 pt-3 pb-1.5 sm:px-4'
              : 'shrink-0 px-3 pt-3 pb-2.5 sm:px-4 sm:pt-5 sm:pb-3'
          }
        >
          {breadcrumb != null && (
            <div className='mb-2 sm:mb-3'>{breadcrumb}</div>
          )}
          <div className='flex flex-wrap items-center justify-between gap-x-3 gap-y-2 sm:gap-x-4'>
            <div
              className={
                props.titleNavigation ? 'min-w-0 flex-auto' : titleClass
              }
            >
              <h2
                className={
                  props.titleNavigation
                    ? 'sr-only'
                    : 'text-base font-bold tracking-tight break-words sm:truncate sm:text-lg'
                }
              >
                {title}
              </h2>
              {props.titleNavigation}
              {props.description && (
                <>
                  <details className='text-muted-foreground mt-1 text-xs sm:hidden'>
                    <summary className='w-fit cursor-pointer py-1'>
                      {t('Details')}
                    </summary>
                    <div className='pb-1 text-sm leading-relaxed'>
                      {props.description}
                    </div>
                  </details>
                  <div className='text-muted-foreground mt-2 hidden text-sm leading-relaxed sm:block'>
                    {props.description}
                  </div>
                </>
              )}
            </div>
            {actions != null && (
              <div className='flex max-w-full min-w-0 flex-wrap items-center gap-2 sm:shrink-0 sm:justify-end sm:gap-x-4'>
                {actions}
              </div>
            )}
          </div>
        </div>

        <div
          className={
            props.fixedContent
              ? 'min-h-0 flex-1 overflow-hidden px-3 pt-1 pb-3 sm:px-4 sm:pt-1.5 sm:pb-4'
              : 'min-h-0 flex-1 overflow-auto px-3 pt-1 pb-3 sm:px-4 sm:pt-1.5 sm:pb-4'
          }
        >
          {content}
        </div>

        <div
          ref={setFooterContainer}
          className='bg-background shrink-0 border-t px-3 py-2.5 empty:hidden sm:px-4 sm:py-3'
        />
      </Main>
    </PageFooterProvider>
  )
}

SectionPageLayout.Title = SectionPageLayoutTitle
SectionPageLayout.Actions = SectionPageLayoutActions
SectionPageLayout.Content = SectionPageLayoutContent
SectionPageLayout.Breadcrumb = SectionPageLayoutBreadcrumb
