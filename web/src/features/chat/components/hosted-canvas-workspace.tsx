import {
  createContext,
  useCallback,
  useContext,
  useLayoutEffect,
  useRef,
  useState,
  type ReactNode,
} from 'react'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { buttonVariants } from '@/components/ui/button'
import { api } from '@/lib/api'
import { getIframeSandbox } from '@/lib/iframe-sandbox'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'
import { useUserPreviewStore } from '@/stores/user-preview-store'

import { useChatPresets } from '../hooks/use-chat-presets'
import {
  connectCanvasFrame,
  hostedCanvasUrl,
  type CanvasGrant,
} from '../lib/canvas-bridge'

type Workspace = {
  src: string
  title: string
  userId: number
  sid: string
  anchor: HTMLDivElement | null
}
type Attach = (
  anchor: HTMLDivElement,
  src: string,
  title: string,
  userId: number,
  sid: string
) => () => void
const CanvasSlotContext = createContext<Attach | null>(null)

export function HostedCanvasSlot({
  src,
  title,
}: {
  src: string
  title: string
}) {
  const { t } = useTranslation()
  const attach = useContext(CanvasSlotContext)
  const ref = useRef<HTMLDivElement>(null)
  const userId = useAuthStore((s) => s.auth.user?.id)
  const sid = useAuthStore((s) => s.auth.session?.sid)
  const preview = useUserPreviewStore((s) => Boolean(s.token))
  useLayoutEffect(() => {
    if (ref.current && attach && userId && sid && !preview) {
      return attach(ref.current, src, title, userId, sid)
    }
  }, [attach, src, title, userId, sid, preview])
  if (window.parent !== window) {
    return (
      <div className='flex h-full items-center justify-center'>
        <a
          className={buttonVariants({ variant: 'outline' })}
          href={location.origin + location.pathname}
          target='_blank'
          rel='noopener noreferrer'
        >
          {t('Open in new tab')}
        </a>
      </div>
    )
  }
  return <div ref={ref} className='h-full min-h-0 w-full flex-1' />
}

export function HostedCanvasProvider({ children }: { children: ReactNode }) {
  const { t } = useTranslation()
  const [workspace, setWorkspace] = useState<Workspace | null>(null)
  const userId = useAuthStore((s) => s.auth.user?.id)
  const sid = useAuthStore((s) => s.auth.session?.sid)
  const preview = useUserPreviewStore((s) => Boolean(s.token))
  const attach = useCallback<Attach>((anchor, src, title, userId, sid) => {
    setWorkspace({ anchor, src, title, userId, sid })
    return () =>
      setWorkspace((previous) =>
        previous?.anchor === anchor ? { ...previous, anchor: null } : previous
      )
  }, [])
  const owned =
    workspace &&
    workspace.userId === userId &&
    workspace.sid === sid &&
    !preview
  useLayoutEffect(() => {
    if (workspace && !owned) setWorkspace(null)
  }, [owned, workspace])
  // A redirect back to our origin exposes the original iframe element. Stop
  // before the nested router starts another dashboard session.
  const frame = window.frameElement
  if (frame?.hasAttribute('data-hosted-canvas')) {
    const src = frame.getAttribute('src')
    return (
      <ErrorState
        title={t('Unable to open chat')}
        onRetry={src ? () => location.replace(src) : undefined}
      />
    )
  }
  return (
    <CanvasSlotContext.Provider value={attach}>
      {children}
      {owned && (
        <HostedCanvasFrame
          key={JSON.stringify([userId, sid, workspace.src])}
          workspace={workspace}
        />
      )}
    </CanvasSlotContext.Provider>
  )
}

// The iframe belongs to the signed-in app. Chat routes only supply its position.
function HostedCanvasFrame({ workspace }: { workspace: Workspace }) {
  const ref = useRef<HTMLIFrameElement>(null)
  const { anchor, src, title, userId, sid } = workspace
  const { chatPresets, canvasOrigin } = useChatPresets()
  const enabled = chatPresets.some(
    (p) => hostedCanvasUrl(p.url, canvasOrigin, location.origin) === src
  )
  useLayoutEffect(() => {
    const child = ref.current?.contentWindow
    if (!enabled || !child) return
    const current = () => {
      const { user, session } = useAuthStore.getState().auth
      return user && session && !useUserPreviewStore.getState().token
        ? { userId: user.id, sid: session.sid }
        : null
    }
    return connectCanvasFrame(
      child,
      new URL(src).origin,
      { userId, sid },
      current,
      async (signal) => {
        const response = await api.post<{
          success: boolean
          data: CanvasGrant
        }>('/api/user/canvas/grant', {}, { signal, skipErrorHandler: true })
        return requireServerSuccess(response.data).data
      }
    )
  }, [enabled, src, userId, sid])
  useLayoutEffect(() => {
    const element = ref.current
    if (!element || !anchor || !enabled) return
    const bounds =
      anchor.closest<HTMLElement>('[data-slot="sidebar-inset"]') ?? anchor
    const position = () => {
      const rect = bounds.getBoundingClientRect()
      Object.assign(element.style, {
        top: `${rect.top}px`,
        left: `${rect.left}px`,
        width: `${rect.width}px`,
        height: `${rect.height}px`,
      })
    }
    position()
    const observer = new ResizeObserver(position)
    observer.observe(bounds)
    window.addEventListener('resize', position)
    window.addEventListener('scroll', position, true)
    bounds.addEventListener('transitionend', position)
    return () => {
      observer.disconnect()
      window.removeEventListener('resize', position)
      window.removeEventListener('scroll', position, true)
      bounds.removeEventListener('transitionend', position)
    }
  }, [anchor, enabled])
  if (!enabled) return null
  return (
    <iframe
      ref={ref}
      data-hosted-canvas
      src={src}
      title={title}
      hidden={!anchor}
      tabIndex={anchor ? 0 : -1}
      className='fixed z-[1] border-0'
      allow='camera; microphone'
      referrerPolicy='no-referrer'
      sandbox={getIframeSandbox(
        src,
        location.origin,
        'allow-scripts allow-same-origin allow-forms allow-popups allow-downloads'
      )}
    />
  )
}
