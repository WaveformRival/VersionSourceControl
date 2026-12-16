import type { TFunction } from 'i18next'

import type { AgentErrorBody } from './types'

/** An error of a call of the agent (05 §1.2). */
export class AgentError extends Error {
  code: string
  details: Record<string, unknown>

  constructor(body: AgentErrorBody) {
    super(body.message)
    this.name = 'AgentError'
    this.code = body.code
    this.details = body.details
  }
}

/** AgentService passes an error of the agent as the JSON text of the error. */
export function toAgentError(error: unknown): AgentError {
  if (error instanceof AgentError) return error
  const text = error instanceof Error ? error.message : String(error)
  try {
    const body = JSON.parse(text) as Partial<AgentErrorBody>
    if (typeof body.code === 'string') {
      return new AgentError({
        code: body.code,
        message: body.message ?? body.code,
        details: body.details ?? {},
      })
    }
  } catch {
    // not JSON: a failure of the bridge itself
  }
  return new AgentError({ code: 'INTERNAL', message: text, details: {} })
}

/** The error of an answer of server.call that is not a success (03 §2). */
export function toServerError({ status, body }: { status: number; body: unknown }): AgentError {
  const error = (body as { error?: Partial<AgentErrorBody> } | null)?.error
  return new AgentError({
    code: error?.code ?? 'INTERNAL',
    message: error?.message ?? `HTTP ${status}`,
    details: error?.details ?? {},
  })
}

/** The text of an error for the user: by its code, else the message of the agent. */
export function errorText(t: TFunction, error: AgentError): string {
  const retry = error.details.retry_after_sec
  if (error.code === 'RATE_LIMITED' && typeof retry === 'number') {
    return t('errorDetails.rateLimited', { minutes: Math.max(1, Math.ceil(retry / 60)) })
  }
  return t(`errors.${error.code}`, { ...error.details, defaultValue: error.message })
}
