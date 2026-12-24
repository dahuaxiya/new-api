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
import { useQuery } from '@tanstack/react-query'
import i18next from 'i18next'
import { useState, useCallback } from 'react'
import { toast } from 'sonner'

import { useIsAdmin } from '@/hooks/use-admin'
import { useDebounce } from '@/hooks/use-debounce'
import { handleServerError } from '@/lib/handle-server-error'
import { createServerError } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import {
  getUserBillingHistory,
  getAllBillingHistory,
  completeOrder,
  isApiSuccess,
} from '../api'

// ============================================================================
// Billing History Hook
// ============================================================================

interface UseBillingHistoryOptions {
  /** 弹窗关闭时不读取历史，重新打开时按当前筛选刷新。 */
  open: boolean
  /** Set only for read-only orders of one managed account. */
  ownerId?: number
  /** Initial page number */
  initialPage?: number
  /** Initial page size */
  initialPageSize?: number
}

/**
 * 弹窗打开时读取当前页；管理指定用户的记录始终只读。
 * @param options 弹窗状态、可选的目标账户和初始分页参数。
 * @return 当前查询结果、加载状态及分页、搜索和订单操作。
 */
export function useBillingHistory(options: UseBillingHistoryOptions) {
  const { initialPage = 1, initialPageSize = 10, ownerId } = options
  const actor = useAuthStore((state) => state.auth.user?.id)
  const admin = useIsAdmin()
  // 即便是站长，从指定用户进入时也只能查该用户，不能切换为全站查单或补单。
  const isAdmin = admin && ownerId === undefined

  const [page, setPage] = useState(initialPage)
  const [pageSize, setPageSize] = useState(initialPageSize)
  const [keyword, setKeyword] = useState('')
  const debouncedKeyword = useDebounce(keyword)
  const [completing, setCompleting] = useState(false)

  // 与钱包共用到账通知前缀，按操作者、目标账户和筛选条件隔离结果，防止旧请求覆盖新页面。
  const { data, isFetching, isError, refetch } = useQuery({
    queryKey: [
      'retail-wallet-history',
      actor,
      'orders',
      ownerId ?? (isAdmin ? 'all' : 'self'),
      page,
      pageSize,
      debouncedKeyword,
    ],
    // 钱包页始终挂载弹窗；每次打开都重新查单，不能沿用进入钱包时的记录。
    enabled: !!actor && options.open && keyword === debouncedKeyword,
    staleTime: 0,
    gcTime: 0,
    retry: false,
    meta: { errorToast: false },
    queryFn: async () => {
      const response = isAdmin
        ? await getAllBillingHistory(page, pageSize, debouncedKeyword)
        : await getUserBillingHistory(page, pageSize, debouncedKeyword, ownerId)
      if (!isApiSuccess(response) || !response.data) {
        throw createServerError(
          response,
          i18next.t('Failed to load billing history')
        )
      }
      return response.data
    },
  })

  /**
   * 仅全站管理入口允许补单，补单结果与后续列表刷新结果独立。
   * @param tradeNo 当前待处理支付订单号，不接受积分流水。
   * @return 补单请求是否成功，刷新失败时只需重试查询。
   */
  const handleCompleteOrder = useCallback(
    async (tradeNo: string) => {
      if (!isAdmin) {
        toast.error(i18next.t('Admin access required'))
        return false
      }

      setCompleting(true)
      try {
        const response = await completeOrder({ trade_no: tradeNo })
        if (isApiSuccess(response)) {
          toast.success(i18next.t('Order completed successfully'))
          await refetch()
          return true
        } else {
          handleServerError(response, i18next.t('Failed to complete order'))
          return false
        }
      } catch (error) {
        handleServerError(error, i18next.t('Failed to complete order'))
        return false
      } finally {
        setCompleting(false)
      }
    },
    [isAdmin, refetch]
  )

  /**
   * Change page
   */
  const handlePageChange = useCallback((newPage: number) => {
    setPage(newPage)
  }, [])

  /**
   * Change page size
   */
  const handlePageSizeChange = useCallback((newPageSize: number) => {
    setPageSize(newPageSize)
    setPage(1) // Reset to first page when changing page size
  }, [])

  /** 从第一页查询新的订单号，输入稳定后才请求，避免用旧关键词加载新页。 */
  const handleSearch = useCallback((newKeyword: string) => {
    setKeyword(newKeyword)
    setPage(1)
  }, [])

  return {
    records: data?.items ?? [],
    total: data?.total ?? 0,
    page,
    pageSize,
    keyword,
    loading: isFetching || keyword !== debouncedKeyword,
    isError,
    completing,
    isAdmin,
    handlePageChange,
    handlePageSizeChange,
    handleSearch,
    handleCompleteOrder,
    refresh: refetch,
  }
}
