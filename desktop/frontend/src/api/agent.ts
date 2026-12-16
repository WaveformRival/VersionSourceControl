import { AgentService } from '../../bindings/avcs/desktop/services'
import { toAgentError } from './errors'

/** Calls a method of the agent (04 §12). Fails with AgentError. */
export async function call<T>(method: string, params: object = {}): Promise<T> {
  try {
    return JSON.parse(await AgentService.Call(method, JSON.stringify(params))) as T
  } catch (error) {
    throw toAgentError(error)
  }
}
