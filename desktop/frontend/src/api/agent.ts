import { AgentService } from '../../bindings/avcs/desktop/services'
import { toAgentError, toServerError } from './errors'
import type { ServerCallResult } from './types'

/** Calls a method of the agent (04 §12). Fails with AgentError. */
export async function call<T>(method: string, params: object = {}): Promise<T> {
  try {
    return JSON.parse(await AgentService.Call(method, JSON.stringify(params))) as T
  } catch (error) {
    throw toAgentError(error)
  }
}

/**
 * A request to the server API through the agent (server.call). The agent gives
 * back any status as a result, so an answer that is not a success fails here.
 */
export async function serverCall<T>(
  serverUrl: string,
  method: string,
  path: string,
  body?: object,
  query?: Record<string, string>,
): Promise<T> {
  const params = { server_url: serverUrl, method, path, body, query }
  const result = await call<ServerCallResult>('server.call', params)
  if (result.status >= 200 && result.status < 300) return result.body as T
  throw toServerError(result)
}
