import { useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { searchChannels } from '@/features/channels/api'
import { getApiKeys, searchApiKeys } from '@/features/keys/api'
import { getUserTokens } from '@/features/users/token-api'
import { useDebounce } from '@/hooks/use-debounce'
import { requireServerSuccess } from '@/lib/server-error-message'

import type { UsageLog } from '../data/schema'
import { logUserOptions } from '../lib/log-user-options'
import type { CommonLogFilters } from '../types'
import { LogsFilterCombobox } from './logs-filter-combobox'
import { LogsFilterField } from './logs-filter-toolbar'

type DirectoryField = 'username' | 'channel' | 'token'
export type LogDirectoryChoice = {
  value: string
  label: string
  hint?: string
  userId?: number
}

interface DirectoryProps {
  admin: boolean
  viewer?: number
  identity: string
  masked: boolean
  logs: Partial<UsageLog>[]
  filters: CommonLogFilters
  invalidChannel: boolean
  selected: Partial<Record<'username' | 'channel', LogDirectoryChoice>>
  onChange: (
    field: DirectoryField,
    value: string,
    choice?: LogDirectoryChoice
  ) => void
  onSearch: () => void
}

/** 目录只在对应输入框聚焦时加载，当前页的历史记录即使已下架也可选择。
 * @param props 当前视图已获准展示的日志、草稿与提交动作。
 * @return 管理员可选用户、渠道，个人视图只提供本人令牌名称。
 */
export function CommonLogDirectoryFilters(props: DirectoryProps) {
  const { t } = useTranslation()
  const { admin, filters, logs, masked, onChange, onSearch } = props
  const { identity, viewer, selected } = props
  const [focus, setFocus] = useState<DirectoryField>()
  // 路由回退、重置或表格点选会绕过输入框，不能继续展示上一条选择的昵称。
  const user =
    selected.username?.value === filters.username
      ? selected.username
      : undefined
  const channel =
    selected.channel?.value === filters.channel ? selected.channel : undefined
  const userId =
    user?.userId ??
    logs.find((log) => filters.username && log.username === filters.username)
      ?.user_id
  const typed = {
    username: user ? '' : filters.username,
    channel: channel ? '' : filters.channel,
    token: filters.token,
  }
  const input = (focus && typed[focus]?.trim()) || ''
  const keyword = useDebounce(input, 300)
  const ready = keyword === input && !!viewer && !masked
  const users = useQuery({
    ...logUserOptions(identity, keyword),
    enabled: admin && focus === 'username' && ready,
  })
  const channels = useQuery({
    queryKey: ['usage-log-channels', identity, keyword],
    enabled: admin && focus === 'channel' && ready,
    queryFn: async () => {
      const { data } = requireServerSuccess(
        await searchChannels({ keyword, page_size: 20 })
      )
      return (data?.items ?? []).map(({ id, name }) => ({
        value: String(id),
        label: name,
        hint: `#${id}`,
      }))
    },
    staleTime: 15000,
    gcTime: 0,
    retry: false,
  })
  const tokens = useQuery({
    queryKey: [
      'usage-log-token-names',
      identity,
      admin ? userId : viewer,
      keyword,
    ],
    // 未选用户时不能用管理员自己的令牌列表冒充全站目录。
    enabled: focus === 'token' && ready && (!admin || !!userId),
    queryFn: async ({ signal }) => {
      if (admin) {
        if (!userId) return []
        const data = await getUserTokens(userId, 1, keyword, '0', signal)
        return data.items.map((item) => item.name)
      }
      // 本人接口要求至少两个字符才能模糊匹配；短词在首屏本地过滤。
      const result =
        keyword.length >= 2 && !keyword.includes('%')
          ? await searchApiKeys({ keyword: `%${keyword}%`, size: 20 }, signal)
          : await getApiKeys({ size: 20 }, signal)
      return (requireServerSuccess(result).data?.items ?? []).map(
        (item) => item.name
      )
    },
    staleTime: 15000,
    gcTime: 0,
    retry: false,
  })

  const accounts = new Map<string, LogDirectoryChoice>()
  const routes = new Map<string, LogDirectoryChoice>()
  const names = new Set<string>()
  // 防抖期间不复用上一关键字的目录结果；本页候选仍可立即筛选。
  if (ready && focus === 'username') {
    users.data?.accounts.forEach(({ username, label, hint }, id) => {
      accounts.set(username, {
        value: username,
        label,
        hint,
        userId: Number(id),
      })
    })
  }
  if (ready && focus === 'channel') {
    channels.data?.forEach((entry) => routes.set(entry.value, entry))
  }
  for (const log of logs) {
    if (
      log.token_name &&
      (!admin || !filters.username || log.username === filters.username)
    ) {
      names.add(log.token_name)
    }
    if (!admin || masked) continue
    const login = log.username
    if (login && !accounts.has(login)) {
      accounts.set(login, {
        value: login,
        label: log.display_name || login,
        hint:
          log.display_name && log.display_name !== login ? login : undefined,
        userId: log.user_id,
      })
    }
    if (log.channel && !routes.has(String(log.channel))) {
      const value = String(log.channel)
      routes.set(value, {
        value,
        label: log.channel_name || value,
        hint: log.channel_name ? `#${value}` : '',
      })
    }
  }
  if (ready && focus === 'token') {
    tokens.data?.forEach((name) => {
      if (name) names.add(name)
    })
  }

  /** 名称用于回显，只有选中的登录名或渠道编号写入查询草稿。 */
  function directory(
    field: 'username' | 'channel',
    options: Map<string, LogDirectoryChoice>
  ) {
    const isUser = field === 'username'
    const selected = isUser ? user : channel
    const query = isUser ? users : channels
    const text = typed[field]?.trim().toLowerCase() || ''
    const matches = [...options.values()].filter((option) =>
      [option.value, option.label, option.hint].some((part) =>
        part?.toLowerCase().includes(text)
      )
    )
    let empty = isUser ? t('No users found') : t('No channels found')
    if (query.isError) {
      empty = isUser
        ? t('Failed to search users')
        : t('Failed to query channels')
    }
    return (
      <LogsFilterField>
        <div onFocus={() => setFocus(field)} onBlur={() => setFocus(undefined)}>
          <LogsFilterCombobox
            label={isUser ? t('Nickname or username') : t('Channel name or ID')}
            value={selected?.label ?? filters[field] ?? ''}
            masked={masked}
            options={matches.map((entry) => entry.value)}
            remoteSelection={selected?.value ?? null}
            renderOption={(key) => {
              const option = options.get(key)
              return (
                <span className='min-w-0 [overflow-wrap:anywhere]'>
                  {option?.label}
                  {option?.hint && (
                    <span className='text-muted-foreground ms-2 text-xs'>
                      {option.hint}
                    </span>
                  )}
                </span>
              )
            }}
            loading={query.isFetching || keyword !== input}
            emptyText={empty}
            onChange={(value) => onChange(field, value)}
            onSelect={(key) => onChange(field, key, options.get(key))}
            onSearch={onSearch}
          />
        </div>
        {!isUser && props.invalidChannel && (
          <p role='status' className='text-muted-foreground mt-1 text-xs'>
            {t('Choose a channel or enter its ID.')}
          </p>
        )}
      </LogsFilterField>
    )
  }

  return (
    <>
      {admin && directory('username', accounts)}
      <LogsFilterField>
        <div
          onFocus={() => setFocus('token')}
          onBlur={() => setFocus(undefined)}
        >
          <LogsFilterCombobox
            label={t('Token Name')}
            value={filters.token ?? ''}
            masked={masked}
            options={[...names]}
            loading={tokens.isFetching || keyword !== input}
            emptyText={t('No suggestions. You can still type a value.')}
            onChange={(value) => onChange('token', value)}
            onSearch={onSearch}
          />
        </div>
      </LogsFilterField>
      {admin && directory('channel', routes)}
    </>
  )
}
