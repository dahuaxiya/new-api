import { createContext } from 'react'

// 普通站点不提供此上下文；空 Map 代表已核对但没有请求线路。
export const ChannelRouteGroups = createContext<
  ReadonlyMap<number, string[]> | null | undefined
>(undefined)

export const LinkedGroupNames = createContext<ReadonlyMap<
  string,
  string
> | null>(null)
