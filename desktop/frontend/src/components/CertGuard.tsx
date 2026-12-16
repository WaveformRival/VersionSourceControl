// CERT_CHANGED at any moment (05 §3): the agent reports the state of the
// server, and the fingerprints are read by a probe.
import { useQuery } from '@tanstack/react-query'
import { useState } from 'react'

import { call } from '../api/agent'
import { useServers } from '../api/hooks'
import { keys } from '../api/keys'
import type { AuthProbeResult } from '../api/types'
import { changedServer } from '../onboarding/flow'
import { useCertQuestion } from '../store/certQuestion'
import { CertDialog } from './CertDialog'

export function CertGuard() {
  const asking = useCertQuestion((s) => s.asking)
  const servers = useServers()
  // Put off until the next start of the application.
  const [dismissed, setDismissed] = useState<ReadonlySet<string>>(new Set())
  const server = changedServer(servers.data?.servers ?? [], dismissed)
  const probe = useQuery({
    queryKey: keys.certProbe(server?.url ?? ''),
    queryFn: () => call<AuthProbeResult>('auth.probe', { server_url: server?.url }),
    enabled: server !== undefined && !asking,
    gcTime: 0,
  })

  const cert = probe.data?.cert
  if (!server || asking || !cert?.pinned_fingerprint) return null
  return (
    <CertDialog
      key={server.url + cert.fingerprint}
      url={server.url}
      cert={cert}
      onTrusted={() => undefined}
      onCancel={() => setDismissed(new Set([...dismissed, server.url]))}
    />
  )
}
