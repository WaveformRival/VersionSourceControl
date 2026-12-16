// The questions about the certificate of a server (05 §3).
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { call } from '../api/agent'
import { errorText, toAgentError } from '../api/errors'
import { keys } from '../api/keys'
import type { CertInfo } from '../api/types'
import { groupFingerprint, isTrustWord, trustWord } from '../onboarding/flow'
import { Button } from './ui/button'
import { Dialog } from './ui/dialog'
import { Field } from './ui/field'

function Fingerprint({ label, value }: { label: string; value: string }) {
  return (
    <div>
      <div className="text-xs text-zinc-500">{label}</div>
      <code className="block text-base leading-7 font-semibold break-words select-text">
        {groupFingerprint(value)}
      </code>
    </div>
  )
}

/**
 * Asks whether to trust the certificate. With a pinned fingerprint it is the red
 * alarm, and trusting the new certificate needs the word to be typed.
 */
export function CertDialog({
  url,
  cert,
  onTrusted,
  onCancel,
}: {
  url: string
  cert: CertInfo
  onTrusted: () => void
  onCancel: () => void
}) {
  const { t, i18n } = useTranslation()
  const queryClient = useQueryClient()
  const [typed, setTyped] = useState('')
  const changed = Boolean(cert.pinned_fingerprint)
  const trust = useMutation({
    mutationFn: () =>
      call('auth.trust_certificate', { server_url: url, fingerprint: cert.fingerprint }),
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: keys.servers })
      void queryClient.invalidateQueries({ queryKey: keys.workspaces })
      onTrusted()
    },
  })

  return (
    <Dialog
      danger={changed}
      title={t(changed ? 'cert.changedTitle' : 'cert.untrustedTitle')}
      description={changed ? url : t('cert.untrustedText')}
      onClose={onCancel}
    >
      {cert.pinned_fingerprint ? (
        <>
          <Fingerprint label={t('cert.old')} value={cert.pinned_fingerprint} />
          <Fingerprint label={t('cert.new')} value={cert.fingerprint} />
        </>
      ) : (
        <Fingerprint label={t('cert.fingerprint')} value={cert.fingerprint} />
      )}
      <p className="text-sm text-zinc-500">
        {t('cert.validUntil', {
          date: new Date(cert.not_after).toLocaleDateString(i18n.language),
        })}
      </p>
      {changed && (
        <Field
          label={t('cert.typeWord', { word: trustWord })}
          value={typed}
          onChange={(e) => setTyped(e.target.value)}
        />
      )}
      {trust.error && <p className="text-red-600">{errorText(t, toAgentError(trust.error))}</p>}
      <div className="flex justify-end gap-2">
        <Button variant="outline" onClick={onCancel}>
          {t('common.cancel')}
        </Button>
        <Button
          disabled={trust.isPending || (changed && !isTrustWord(typed))}
          onClick={() => trust.mutate()}
        >
          {t(changed ? 'cert.trustNew' : 'cert.trust')}
        </Button>
      </div>
    </Dialog>
  )
}
