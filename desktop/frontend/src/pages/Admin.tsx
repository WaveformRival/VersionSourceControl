import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { useAdminServers } from '../admin/hooks'
import { Repos } from '../components/admin/Repos'
import { Server } from '../components/admin/Server'
import { Users } from '../components/admin/Users'
import { inputClass } from '../components/ui/field'
import { cn } from '../lib/utils'

const sections = ['users', 'repos', 'server'] as const
type Section = (typeof sections)[number]

export function Admin() {
  const { t } = useTranslation()
  const servers = useAdminServers()
  const [chosen, setChosen] = useState('')
  const [wanted, setWanted] = useState<Section>('users')
  const server = servers.find((s) => s.url === chosen) ?? servers[0]
  if (!server) return <p className="p-6 text-zinc-500">{t('admin.nothing')}</p>
  // A maintainer administers only repositories.
  const shown: readonly Section[] = server.isAdmin ? sections : ['repos']
  const section = shown.includes(wanted) ? wanted : 'repos'
  return (
    <div className="flex h-full flex-col">
      <header className="flex items-center gap-4 border-b border-zinc-200 px-4 py-2 dark:border-zinc-800">
        <h1 className="font-semibold">{t('pages.admin')}</h1>
        {servers.length > 1 && (
          <select
            aria-label={t('admin.server')}
            className={cn(inputClass, 'w-auto')}
            value={server.url}
            onChange={(e) => setChosen(e.target.value)}
          >
            {servers.map((s) => (
              <option key={s.url} value={s.url}>
                {s.name}
              </option>
            ))}
          </select>
        )}
        <nav className="flex gap-1">
          {shown.map((s) => (
            <button
              key={s}
              className={cn(
                'border-b-2 border-transparent px-2 py-1 text-sm',
                s === section && 'border-sky-500 font-semibold',
              )}
              onClick={() => setWanted(s)}
            >
              {t(`admin.sections.${s}`)}
            </button>
          ))}
        </nav>
      </header>
      {/* The key: nothing of one server is carried over to another. */}
      <div key={server.url} className="flex min-h-0 flex-1 flex-col">
        {section === 'users' && <Users url={server.url} selfId={server.userId} />}
        {section === 'repos' && <Repos url={server.url} isAdmin={server.isAdmin} />}
        {section === 'server' && <Server url={server.url} />}
      </div>
    </div>
  )
}
