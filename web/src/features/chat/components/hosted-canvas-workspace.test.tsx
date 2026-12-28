import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  within,
} from '@testing-library/react'
import { afterEach, assert, beforeEach, describe, expect, it, vi } from 'vitest'

import { useAuthStore } from '@/stores/auth-store'
import { useUserPreviewStore } from '@/stores/user-preview-store'

import {
  HostedCanvasProvider,
  HostedCanvasSlot,
} from './hosted-canvas-workspace'

const src = 'https://canvas.example.test/canvas'
const post = vi.hoisted(() => vi.fn())
const get = vi.hoisted(() => vi.fn())
vi.mock('@/lib/api', () => ({ api: { post, get } }))
vi.mock('../hooks/use-chat-presets', () => ({
  useChatPresets: () => ({
    canvasOrigin: 'https://canvas.example.test',
    chatPresets: [{ id: '1', name: 'Canvas', type: 'web', url: src }],
  }),
}))

function signIn(id: number, sid: string) {
  useAuthStore.getState().auth.setBundle({
    access_token: 'fixture',
    token_type: 'Bearer',
    access_expires_at: 4102444800,
    user: { id, username: 'fixture', role: 1, display_name: 'fixture' },
    session: {
      sid,
      current: true,
      login_method: 'fixture',
      ip: '',
      user_agent: '',
      created_at: 1,
      last_active_at: 1,
      expires_at: 4102444800,
    },
  })
}
const view = (chat: boolean) => (
  <HostedCanvasProvider>
    {chat ? (
      <HostedCanvasSlot src={src} title='Chat preset: Canvas' />
    ) : (
      <main>usage</main>
    )}
  </HostedCanvasProvider>
)
describe('hosted canvas navigation', () => {
  beforeEach(() => {
    get.mockReset()
    vi.stubGlobal(
      'ResizeObserver',
      class {
        observe() {}
        disconnect() {}
      }
    )
    signIn(7, 'one')
    post.mockReset()
    post.mockResolvedValue({
      data: {
        success: true,
        data: {
          token: 'test-grant',
          origin: 'https://canvas.example.test',
          expires_at: 4102444800,
          user_id: 7,
        },
      },
    })
  })
  afterEach(() => {
    cleanup()
    useAuthStore.getState().auth.reset()
    useUserPreviewStore.setState({ token: null })
    vi.unstubAllGlobals()
  })
  it('stops a redirected canvas from loading the dashboard inside itself', () => {
    const outer = render(view(true))
    const frame = outer.container.querySelector('iframe')
    assert(frame)
    vi.stubGlobal('frameElement', frame)
    vi.stubGlobal('parent', {})

    const inner = render(view(false))
    expect(inner.queryByRole('main')).toBeNull()
    expect(inner.getByRole('button', { name: 'Retry' })).toBeVisible()
    inner.rerender(view(true))
    expect(inner.container.querySelector('iframe')).toBeNull()
    expect(post).not.toHaveBeenCalled()
  })
  it('offers a top-level chat link instead of another canvas when embedded', () => {
    vi.stubGlobal('parent', {})
    const mounted = render(view(false))
    expect(mounted.getByRole('main')).toBeVisible()
    mounted.rerender(view(true))
    expect(mounted.container.querySelector('iframe')).toBeNull()
    const link = mounted.getByRole('link', { name: 'Open in new tab' })
    expect(link).toHaveAttribute('target', '_blank')
    expect(link).toHaveAttribute('rel', 'noopener noreferrer')
    expect(post).not.toHaveBeenCalled()
  })
  it('keeps the same live iframe when returning from another page, and destroys it on account change', async () => {
    const mounted = render(view(false))
    expect(mounted.container.querySelector('iframe')).toBeNull()
    mounted.rerender(view(true))
    const frame = mounted.container.querySelector('iframe')
    assert(frame)
    const child = frame.contentWindow
    await act(async () => {
      window.dispatchEvent(
        new MessageEvent('message', {
          source: child,
          origin: 'https://canvas.example.test',
          data: {
            type: 'newapi.canvas.ready',
            nonce: '32465101-56de-4321-9274-863b0861204f',
          },
        })
      )
    })
    expect(post).toHaveBeenCalledTimes(1)
    mounted.rerender(view(false))
    expect(frame.isConnected).toBe(true)
    expect(frame.hidden).toBe(true)
    mounted.rerender(view(true))
    expect(mounted.container.querySelector('iframe')).toBe(frame)
    expect(frame.contentWindow).toBe(child)
    expect(frame.hidden).toBe(false)
    expect(post).toHaveBeenCalledTimes(1)
    mounted.rerender(view(false))
    act(() => signIn(19, 'two'))
    expect(frame.isConnected).toBe(false)
    expect(mounted.container.querySelector('iframe')).toBeNull()
  })
  it('discards the retained workbench on preview or sign-out', () => {
    const mounted = render(view(true))
    const first = mounted.container.querySelector('iframe')
    assert(first)
    mounted.rerender(view(false))
    act(() => useUserPreviewStore.setState({ token: 'preview' }))
    expect(first.isConnected).toBe(false)
    act(() => useUserPreviewStore.setState({ token: null }))
    expect(mounted.container.querySelector('iframe')).toBeNull()
    mounted.rerender(view(true))
    const second = mounted.container.querySelector('iframe')
    assert(second)
    expect(second).not.toBe(first)
    act(() => useAuthStore.getState().auth.reset())
    expect(second.isConnected).toBe(false)
  })
  it('switches groups only on confirmation and keeps the selected key bound during renewal', async () => {
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })
    const key = {
      id: 23,
      name: 'Video',
      group: 'Svip',
      status: 1,
      expired_time: -1,
      unlimited_quota: true,
    }
    get.mockResolvedValue({
      data: {
        success: true,
        data: {
          items: [key, { ...key, id: 77, status: 2, name: 'Disabled' }],
          total: 2,
        },
      },
    })
    const mounted = render(
      <QueryClientProvider client={client}>{view(true)}</QueryClientProvider>
    )
    const original = mounted.container.querySelector('iframe')
    fireEvent.click(screen.getByRole('button', { name: /Canvas API key/ }))
    const list = await screen.findByRole('combobox', { name: 'Canvas API key' })
    const option = await within(list).findByRole('option', {
      name: /Video.*Svip/,
    })
    expect(within(list).queryByRole('option', { name: /Disabled/ })).toBeNull()
    fireEvent.change(list, {
      target: { value: (option as HTMLOptionElement).value },
    })
    expect(mounted.container.querySelector('iframe')).toBe(original)
    fireEvent.click(screen.getByRole('button', { name: 'Confirm' }))
    const frame = mounted.container.querySelector('iframe')
    assert(frame)
    expect(frame).not.toBe(original)
    expect(frame.src).toBe(src)
    for (const nonce of [
      '32465101-56de-4321-9274-863b0861204f',
      '32465101-56de-4321-9274-863b08612050',
    ]) {
      await act(async () => {
        window.dispatchEvent(
          new MessageEvent('message', {
            source: frame.contentWindow,
            origin: 'https://canvas.example.test',
            data: { type: 'newapi.canvas.ready', nonce },
          })
        )
      })
      expect(post).toHaveBeenLastCalledWith(
        '/api/user/canvas/grant',
        { model_token_id: 23 },
        expect.anything()
      )
    }
    expect(post).toHaveBeenCalledTimes(2)
    expect(get).toHaveBeenCalledWith('/api/token/?p=1&size=100')
    const child = frame.contentWindow
    assert(child)
    const send = vi.spyOn(child, 'postMessage')
    post.mockRejectedValueOnce({
      response: {
        status: 403,
        data: { code: 'CANVAS_MODEL_TOKEN_UNAVAILABLE' },
      },
    })
    await act(async () => {
      window.dispatchEvent(
        new MessageEvent('message', {
          source: child,
          origin: 'https://canvas.example.test',
          data: {
            type: 'newapi.canvas.ready',
            nonce: '32465101-56de-4321-9274-863b08612051',
          },
        })
      )
    })
    expect(
      screen.getByText(/This API key is unavailable for the canvas/)
    ).toBeVisible()
    expect(send).not.toHaveBeenCalledWith(
      { type: 'newapi.canvas.logout' },
      expect.anything()
    )
    expect(screen.getByRole('button', { name: /Video.*Svip/ })).toBeVisible()
    expect(mounted.container.querySelector('iframe')).toBeNull()
    act(() => signIn(19, 'two'))
    expect(screen.queryByText(/Video.*Svip/)).toBeNull()
    client.clear()
  })
})
