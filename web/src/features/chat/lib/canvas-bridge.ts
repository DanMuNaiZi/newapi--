type CanvasActor = { userId: number; sid: string }
export type CanvasGrant = {
  origin: string
  token: string
  user_id: number
  expires_at: number
}

// Only a preset on the administrator's separate, dedicated canvas origin can
// request a grant. Never carry old preset URL keys into the hosted workbench.
export function hostedCanvasUrl(
  template: string,
  configured: unknown,
  host: string
) {
  if (typeof configured !== 'string' || !configured || configured === host) {
    return null
  }
  try {
    const url = new URL(template)
    if (url.origin !== configured || url.username || url.password) return null
    if (
      url.protocol !== 'https:' &&
      !(
        url.protocol === 'http:' &&
        ['localhost', '127.0.0.1', '[::1]'].includes(url.hostname)
      )
    ) {
      return null
    }
    if (
      url.pathname !== '/canvas' &&
      !/^\/canvas\/[\w-]+\/?$/.test(url.pathname)
    ) {
      return null
    }
    return url.origin + url.pathname
  } catch {
    return null
  }
}

export function connectCanvasFrame(
  child: Window,
  origin: string,
  actor: CanvasActor,
  currentActor: () => CanvasActor | null,
  issue: (signal: AbortSignal) => Promise<CanvasGrant>,
  onKeyUnavailable?: () => void
) {
  const controller = new AbortController()
  let pending: Promise<CanvasGrant> | undefined
  const sameSession = () => {
    const current = currentActor()
    return current?.userId === actor.userId && current.sid === actor.sid
  }
  const closeFrame = () =>
    child.postMessage({ type: 'newapi.canvas.logout' }, origin)
  const onReady = async (event: MessageEvent) => {
    if (
      event.source !== child ||
      event.origin !== origin ||
      event.data?.type !== 'newapi.canvas.ready'
    ) {
      return
    }
    const nonce = event.data.nonce
    if (
      typeof nonce !== 'string' ||
      !/^[a-f\d]{8}(-[a-f\d]{4}){3}-[a-f\d]{12}$/i.test(nonce)
    ) {
      return
    }
    if (!sameSession()) {
      closeFrame()
      return
    }
    try {
      pending ??= issue(controller.signal).finally(() => {
        pending = undefined
      })
      const grant = await pending
      if (controller.signal.aborted) return
      if (
        !sameSession() ||
        grant.origin !== origin ||
        grant.user_id !== actor.userId ||
        !Number.isSafeInteger(grant.expires_at) ||
        grant.expires_at <= Date.now() / 1000 ||
        typeof grant.token !== 'string' ||
        !grant.token
      ) {
        closeFrame()
        return
      }
      child.postMessage(
        {
          type: 'newapi.canvas.grant',
          nonce,
          token: grant.token,
          userId: grant.user_id,
          expiresAt: grant.expires_at,
        },
        origin
      )
    } catch (error) {
      if (controller.signal.aborted) return
      const response = (
        error as {
          response?: {
            status?: number
            headers?: Record<string, unknown>
            data?: { code?: string }
          }
        } | null
      )?.response
      // Losing a single model key must not log out other canvas sessions.
      if (
        sameSession() &&
        response?.status === 403 &&
        response.data?.code === 'CANVAS_MODEL_TOKEN_UNAVAILABLE' &&
        onKeyUnavailable
      ) {
        onKeyUnavailable()
        return
      }
      if (
        !sameSession() ||
        response?.status === 401 ||
        response?.status === 403
      ) {
        closeFrame()
      } else {
        child.postMessage(
          {
            type: 'newapi.canvas.busy',
            nonce,
            retryAfter: Number(response?.headers?.['retry-after']) || undefined,
          },
          origin
        )
      }
    }
  }
  window.addEventListener('message', onReady)
  return () => {
    controller.abort()
    window.removeEventListener('message', onReady)
    if (!sameSession()) closeFrame()
  }
}
