// "+ Добавить": the wizard of a working copy, with the connection to a server
// before it when there is no server to ask.
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { useServers } from '../api/hooks'
import { isUsable } from '../wizard/flow'
import { Onboarding } from './Onboarding'
import { Wizard } from './Wizard'

export function AddWorkspace() {
  const { t } = useTranslation()
  const servers = useServers()
  // undefined: by the servers there are; null: the wizard; else the address to connect to.
  const [connect, setConnect] = useState<string | null>()
  const [chosen, setChosen] = useState<string>()

  if (!servers.data) return <p className="p-6 text-zinc-500">{t('common.loading')}</p>
  const usable = servers.data.servers.filter(isUsable)
  const address = connect === undefined && usable.length === 0 ? '' : connect

  if (typeof address === 'string') {
    return (
      <Onboarding
        initialAddress={address}
        onDone={(serverId) => {
          setChosen(serverId)
          setConnect(null)
        }}
      />
    )
  }
  const server = usable.find((s) => s.server_id === chosen) ?? usable[0]
  // Right after a login the list of the servers is still being read.
  if (!server) return <p className="p-6 text-zinc-500">{t('common.loading')}</p>
  return (
    <Wizard
      key={server.url}
      server={server}
      servers={servers.data.servers}
      onServer={(s) => (isUsable(s) ? setChosen(s.server_id) : setConnect(s.url))}
      onAddServer={() => setConnect('')}
    />
  )
}
