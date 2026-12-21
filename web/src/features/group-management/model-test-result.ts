import {
  getServerErrorSources,
  getServerErrorStatus,
} from '@/lib/server-error-message'

const unavailableCodes = new Set([
  'model_not_found',
  'model_not_exist',
  'model_not_supported',
  'unsupported_model',
])

/**
 * 只将模型不存在或不受支持的明确错误码纳入批量下架。
 * 超时、限流、鉴权、余额和未知错误都需要人工核对，不能证明模型失效；
 * 不按 HTTP 404 或错误文案猜测，避免把网关路径错误或翻译文本当成型号失效。
 * @param error 测试接口的原始异常或保留响应来源的业务异常。
 * @return 明确的型号不可用或需要人工复核的其他失败。
 */
export function classifyModelTestError(
  error: unknown
): 'unavailable' | 'failed' {
  const status = getServerErrorStatus(error)
  if (
    status !== undefined &&
    status !== 400 &&
    status !== 404 &&
    status !== 422
  ) {
    return 'failed'
  }
  return getServerErrorSources(error).some(
    (source) =>
      typeof source.code === 'string' &&
      unavailableCodes.has(source.code.toLowerCase())
  )
    ? 'unavailable'
    : 'failed'
}
