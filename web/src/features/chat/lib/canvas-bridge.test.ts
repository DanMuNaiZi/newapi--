import { assert, describe, expect, it, vi } from 'vitest'

import { connectCanvasFrame, hostedCanvasUrl } from './canvas-bridge'

const origin = 'https://canvas.example.org'
const actor = { userId: 7, sid: 'login-a' }
const nonce = '5f2b17fe-6b72-43df-bbf9-c74b5696d50a'
const request = { type: 'newapi.canvas.ready', nonce }
const grant = {
  origin,
  token: 'workspace-only',
  user_id: 7,
  expires_at: 4102444800,
}

describe('account canvas frame', () => {
  it('opens only the configured external canvas without URL credentials', () => {
    expect(
      hostedCanvasUrl(
        `${origin}/canvas?apiKey={key}#secret`,
        origin,
        location.origin
      )
    ).toBe(`${origin}/canvas`)
    expect(
      hostedCanvasUrl(`${origin}.evil.test/canvas`, origin, location.origin)
    ).toBeNull()
    expect(hostedCanvasUrl(`${origin}/canvas`, origin, origin)).toBeNull()
  })

  it('grants only to this iframe and the server-verified audience', async () => {
    const frame = document.createElement('iframe')
    document.body.append(frame)
    const child = frame.contentWindow
    assert(child, 'Mounted iframe must have a content window')
    const send = vi.spyOn(child, 'postMessage')
    const issue = vi.fn().mockResolvedValue(grant)
    const stop = connectCanvasFrame(child, origin, actor, () => actor, issue)
    const ready = (source: Window, from: string) =>
      window.dispatchEvent(
        new MessageEvent('message', { data: request, source, origin: from })
      )
    ready(window, origin)
    ready(child, 'https://untrusted.example')
    expect(issue).not.toHaveBeenCalled()
    issue.mockRejectedValueOnce({
      response: { status: 429, headers: { 'retry-after': '2' } },
    })
    ready(child, origin)
    await vi.waitFor(() =>
      expect(send).toHaveBeenCalledWith(
        { type: 'newapi.canvas.busy', nonce, retryAfter: 2 },
        origin
      )
    )
    expect(send).not.toHaveBeenCalledWith(
      { type: 'newapi.canvas.logout' },
      origin
    )
    ready(child, origin)
    await vi.waitFor(() =>
      expect(send).toHaveBeenCalledWith(
        {
          type: 'newapi.canvas.grant',
          nonce,
          token: grant.token,
          userId: 7,
          expiresAt: grant.expires_at,
        },
        origin
      )
    )
    issue.mockResolvedValue({ ...grant, origin: 'https://other.example' })
    ready(child, origin)
    await vi.waitFor(() =>
      expect(send).toHaveBeenCalledWith(
        { type: 'newapi.canvas.logout' },
        origin
      )
    )
    stop()
    frame.remove()
  })

  it('discards a late grant after the browser account or session changes', async () => {
    const frame = document.createElement('iframe')
    document.body.append(frame)
    const child = frame.contentWindow
    assert(child, 'Mounted iframe must have a content window')
    const send = vi.spyOn(child, 'postMessage')
    let current = actor
    let finish!: (value: typeof grant) => void
    const result = new Promise<typeof grant>((resolve) => {
      finish = resolve
    })
    const stop = connectCanvasFrame(
      child,
      origin,
      actor,
      () => current,
      () => result
    )
    window.dispatchEvent(
      new MessageEvent('message', { data: request, source: child, origin })
    )
    current = { userId: 8, sid: 'login-b' }
    finish(grant)
    await result
    await Promise.resolve()
    expect(
      send.mock.calls.some(
        ([message]) => message.type === 'newapi.canvas.grant'
      )
    ).toBe(false)
    stop()
    frame.remove()
  })
})
