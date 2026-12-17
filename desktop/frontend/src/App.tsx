import { useQueryClient } from '@tanstack/react-query'
import { Events } from '@wailsio/runtime'
import { useCallback, useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast, Toaster } from 'sonner'

import { AgentService, SystemService } from '../bindings/avcs/desktop/services'
import { createEventHandler } from './api/events'
import { CertGuard } from './components/CertGuard'
import { OperationsPanel } from './components/OperationsPanel'
import { Sidebar } from './components/Sidebar'
import { Button } from './components/ui/button'
import { AddWorkspace } from './pages/AddWorkspace'
import { Admin } from './pages/Admin'
import { Settings } from './pages/Settings'
import { Unreal } from './pages/Unreal'
import { Workspace } from './pages/Workspace'
import { useRouter } from './router'
import { useOps } from './store/ops'
import { startUI, useUI } from './store/ui'

function useAgentEvents() {
  const queryClient = useQueryClient()
  useEffect(() => {
    const handler = createEventHandler({
      queryClient,
      ops: useOps.getState(),
      notify: (n) => toast(n.title, { description: n.text }),
    })
    const offEvent = Events.On('agent:event', (e) => handler.event(e.data.event, e.data.data))
    const offReconnected = Events.On('agent:reconnected', () => handler.reconnected())
    // A clicked notification of Windows (05 §10).
    const offOpen = Events.On('desktop:open-workspace', (e) =>
      useRouter.getState().go({ page: 'workspace', id: e.data.workspace_id, tab: 'changes' }),
    )
    return () => {
      offOpen()
      offEvent()
      offReconnected()
    }
  }, [queryClient])
}

function Page() {
  const route = useRouter((s) => s.route)
  if (route.page === 'workspace')
    return <Workspace id={route.id} tab={route.tab} path={route.path} />
  if (route.page === 'onboarding') return <AddWorkspace />
  if (route.page === 'admin') return <Admin />
  if (route.page === 'settings') return <Settings />
  return <Unreal />
}

function Shell() {
  useAgentEvents()
  const theme = useUI((s) => s.settings.theme)
  return (
    <div className="flex h-full">
      <Sidebar />
      <main className="min-w-0 flex-1">
        <Page />
      </main>
      <OperationsPanel />
      <CertGuard />
      <Toaster richColors theme={theme as 'system' | 'light' | 'dark'} position="top-right" />
    </div>
  )
}

/** The window: the screen of the start of the agent, then the application. */
export function App() {
  const { t } = useTranslation()
  const [state, setState] = useState<'connecting' | 'ready' | 'failed'>('connecting')

  const connect = useCallback(() => {
    AgentService.Connect().then(
      () => setState('ready'),
      () => setState('failed'),
    )
  }, [])
  useEffect(connect, [connect])
  useEffect(startUI, [])

  if (state === 'ready') return <Shell />
  return (
    <div className="flex h-full flex-col items-center justify-center gap-4">
      <p>{t(state === 'failed' ? 'start.failed' : 'start.connecting')}</p>
      {state === 'failed' && (
        <div className="flex gap-2">
          <Button
            onClick={() => {
              setState('connecting')
              connect()
            }}
          >
            {t('start.retry')}
          </Button>
          <Button variant="outline" onClick={() => void SystemService.OpenLog()}>
            {t('start.log')}
          </Button>
        </div>
      )}
    </div>
  )
}
