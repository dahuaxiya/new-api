import { queryOptions } from '@tanstack/react-query'

import { searchUsers } from '@/features/users/api'
import { requireServerSuccess } from '@/lib/server-error-message'

/** 两种账单都按昵称展示；成本页提交账号 ID，通用日志按历史登录名查询。
 * @param identity 当前管理员和登录会话，用于隔离查询缓存。
 * @param keyword 昵称或登录名片段，空串取首屏。
 * @return 按账号 ID 索引的候选及服务端总数，不能把第一页当成所有匹配。
 */
export function logUserOptions(identity: string, keyword: string) {
  return queryOptions({
    queryKey: ['usage-log-users', identity, keyword],
    queryFn: async () => {
      const { data } = requireServerSuccess(
        await searchUsers({ keyword, page_size: 20 })
      )
      const items = (data?.items ?? []).map((entry) => ({
        id: String(entry.id),
        name: entry.display_name?.trim() || entry.username,
        username: entry.username,
      }))
      const counts = new Map<string, number>()
      for (const account of items) {
        counts.set(account.name, (counts.get(account.name) ?? 0) + 1)
      }
      const accounts = new Map<
        string,
        { label: string; hint: string; username: string }
      >()
      for (const { name, username, id } of items) {
        // SSO 登录名是系统生成的；重名时补充编号，避免把昵称当成唯一标识。
        const hint =
          name !== username && !username.startsWith('sso_') ? username : ''
        accounts.set(id, {
          label: counts.get(name) === 1 ? name : `${name} #${id}`,
          hint,
          username,
        })
      }
      return { accounts, total: data?.total ?? items.length }
    },
    staleTime: 15000,
    gcTime: 0,
    retry: false,
  })
}
