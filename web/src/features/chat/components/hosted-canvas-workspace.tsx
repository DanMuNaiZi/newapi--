import { useQuery } from '@tanstack/react-query'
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

import { ConfirmDialog } from '@/components/confirm-dialog'
import { ErrorState } from '@/components/error-state'
import { Button, buttonVariants } from '@/components/ui/button'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { getApiKeys } from '@/features/keys/api'
import { API_KEY_STATUS } from '@/features/keys/constants'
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

type CanvasKey = { id: number; name: string; group: string }

function CanvasKeyDialog(props: {
  userId: number
  current?: CanvasKey
  onClose: () => void
  onSelect: (key?: CanvasKey) => void
}) {
  const { t } = useTranslation()
  const [id, setId] = useState(props.current?.id ?? 0)
  const keys = useQuery({
    queryKey: ['canvas-api-keys', props.userId],
    gcTime: 0,
    queryFn: async ({ signal }) => {
      const available: CanvasKey[] = []
      for (let p = 1; ; p++) {
        signal.throwIfAborted()
        const { data } = requireServerSuccess(
          await getApiKeys({ p, size: 100 })
        )
        if (!data?.items.length) break
        for (const key of data.items) {
          if (
            key.status !== API_KEY_STATUS.ENABLED ||
            (key.expired_time !== -1 && key.expired_time < Date.now() / 1000) ||
            (!key.unlimited_quota && key.remain_quota <= 0)
          ) {
            continue
          }
          available.push({ id: key.id, name: key.name, group: key.group ?? '' })
        }
        if (p * 100 >= data.total) break
      }
      return available
    },
    meta: { errorToast: false },
  })
  const selected = keys.data?.find((key) => key.id === id)
  return (
    <ConfirmDialog
      open
      onOpenChange={(open) => {
        if (!open) props.onClose()
      }}
      title={t('Canvas API key')}
      desc={t(
        'Switching keys reloads the canvas. Save your work first, then run one-click setup again to list models for the selected key.'
      )}
      confirmText={t('Confirm')}
      disabled={id === (props.current?.id ?? 0) || (id !== 0 && !selected)}
      handleConfirm={() => props.onSelect(selected)}
    >
      <NativeSelect
        className='w-full min-w-0'
        aria-label={t('Canvas API key')}
        value={id}
        onChange={(event) => setId(Number(event.target.value))}
      >
        <NativeSelectOption value={0}>
          {t('Automatic selection')}
        </NativeSelectOption>
        {id !== 0 && !selected && (
          <NativeSelectOption value={id} disabled>
            {keys.isPending ? t('Loading...') : t('Unavailable')}
          </NativeSelectOption>
        )}
        {keys.data?.map((key) => (
          <NativeSelectOption key={key.id} value={key.id}>
            {key.name} · {key.group || t('User group')} · #{key.id}
          </NativeSelectOption>
        ))}
      </NativeSelect>
      {keys.isPending && <p role='status'>{t('Loading...')}</p>}
      {keys.isError && (
        <div role='alert'>
          {t('Failed to load API keys')}
          <Button size='sm' variant='link' onClick={() => void keys.refetch()}>
            {t('Retry')}
          </Button>
        </div>
      )}
    </ConfirmDialog>
  )
}

// The iframe belongs to the signed-in app. Chat routes only supply its position.
function HostedCanvasFrame({ workspace }: { workspace: Workspace }) {
  const { t } = useTranslation()
  const container = useRef<HTMLDivElement>(null)
  const ref = useRef<HTMLIFrameElement>(null)
  const [selected, setSelected] = useState<CanvasKey>()
  const [choosing, setChoosing] = useState(false)
  const [unavailable, setUnavailable] = useState(false)
  const tokenId = selected?.id
  const { anchor, src, title, userId, sid } = workspace
  const { chatPresets, canvasOrigin } = useChatPresets()
  const enabled = chatPresets.some(
    (p) => hostedCanvasUrl(p.url, canvasOrigin, location.origin) === src
  )
  useLayoutEffect(() => {
    const child = ref.current?.contentWindow
    if (!enabled || !child || unavailable) return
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
        }>(
          '/api/user/canvas/grant',
          tokenId ? { model_token_id: tokenId } : {},
          { signal, skipErrorHandler: true }
        )
        return requireServerSuccess(response.data).data
      },
      () => setUnavailable(true)
    )
  }, [enabled, src, userId, sid, tokenId, unavailable])
  useLayoutEffect(() => {
    const element = container.current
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
    <div
      ref={container}
      hidden={!anchor}
      className='bg-background fixed z-[1] flex flex-col [&[hidden]]:hidden'
    >
      <div className='flex shrink-0 justify-end border-b px-2 py-1'>
        <Button
          variant='ghost'
          size='sm'
          className='max-w-full'
          onClick={() => setChoosing(true)}
        >
          <span className='truncate'>
            {t('Canvas API key')}:{' '}
            {selected
              ? `${selected.name} · ${selected.group || t('User group')} · #${selected.id}`
              : t('Automatic selection')}
          </span>
        </Button>
      </div>
      {choosing && anchor && (
        <CanvasKeyDialog
          userId={userId}
          current={selected}
          onClose={() => setChoosing(false)}
          onSelect={(key) => {
            setChoosing(false)
            setUnavailable(false)
            setSelected(key)
          }}
        />
      )}
      {unavailable ? (
        <ErrorState
          title={t(
            'This API key is unavailable for the canvas. Choose another key.'
          )}
          onRetry={() => setUnavailable(false)}
        />
      ) : (
        <iframe
          key={tokenId ?? 'auto'}
          ref={ref}
          data-hosted-canvas
          src={src}
          title={title}
          hidden={!anchor}
          tabIndex={anchor ? 0 : -1}
          className='min-h-0 w-full flex-1 border-0'
          allow='camera; microphone'
          referrerPolicy='no-referrer'
          sandbox={getIframeSandbox(
            src,
            location.origin,
            'allow-scripts allow-same-origin allow-forms allow-popups allow-downloads'
          )}
        />
      )}
    </div>
  )
}
