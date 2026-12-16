// The connection to a server (05 §3). The wizard of the working copy (§4) follows it.
// It is also what the wizard opens for "+ Добавить сервер" and for a new login.
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { type FormEvent, useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { call } from '../api/agent'
import { errorText, toAgentError } from '../api/errors'
import { useServers } from '../api/hooks'
import { keys } from '../api/keys'
import type { AuthLoginResult, AuthProbeResult } from '../api/types'
import { CertDialog } from '../components/CertDialog'
import { Button } from '../components/ui/button'
import { Field } from '../components/ui/field'
import {
  minPasswordLength,
  passwordProblem,
  type Step,
  stepAfterLogin,
  stepAfterProbe,
} from '../onboarding/flow'
import { useCertQuestion } from '../store/certQuestion'

type Go = (step: Step) => void

function ErrorLine({ error }: { error: unknown }) {
  const { t } = useTranslation()
  if (!error) return null
  return (
    <p role="alert" className="text-red-600">
      {errorText(t, toAgentError(error))}
    </p>
  )
}

const submit = (action: () => void) => (e: FormEvent) => {
  e.preventDefault()
  action()
}

function AddressForm({
  address,
  setAddress,
  go,
}: {
  address: string
  setAddress: (value: string) => void
  go: Go
}) {
  const { t } = useTranslation()
  const probe = useMutation({
    mutationFn: (url: string) => call<AuthProbeResult>('auth.probe', { server_url: url }),
    onSuccess: (result, url) => go(stepAfterProbe(url, result)),
  })
  return (
    <form className="space-y-3" onSubmit={submit(() => probe.mutate(address.trim()))}>
      <Field
        label={t('onboarding.address')}
        placeholder={t('onboarding.addressHint')}
        value={address}
        onChange={(e) => setAddress(e.target.value)}
        autoFocus
      />
      <ErrorLine error={probe.error} />
      <Button type="submit" disabled={probe.isPending || address.trim() === ''}>
        {t('onboarding.next')}
      </Button>
    </form>
  )
}

function LoginForm({ url, serverId, go }: { url: string; serverId: string; go: Go }) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  // The agent keeps the login of a server after a logout.
  const known = useServers().data?.servers.find((s) => s.server_id === serverId)?.login
  const [typed, setTyped] = useState<string>()
  const login = typed ?? known ?? ''
  const [password, setPassword] = useState('')
  const signIn = useMutation({
    // The password is not kept in the cache of the mutations.
    gcTime: 0,
    mutationFn: () => call<AuthLoginResult>('auth.login', { server_url: url, login, password }),
    onSuccess: ({ user }) => {
      void queryClient.invalidateQueries({ queryKey: keys.servers })
      void queryClient.invalidateQueries({ queryKey: keys.workspaces })
      go(stepAfterLogin({ url, serverId }, user, password))
    },
  })
  return (
    <form className="space-y-3" onSubmit={submit(() => signIn.mutate())}>
      <p className="text-zinc-500">{url}</p>
      <Field
        label={t('onboarding.login')}
        value={login}
        onChange={(e) => setTyped(e.target.value)}
        autoFocus
      />
      <Field
        label={t('onboarding.password')}
        type="password"
        value={password}
        onChange={(e) => setPassword(e.target.value)}
      />
      <ErrorLine error={signIn.error} />
      <div className="flex gap-2">
        <Button type="submit" disabled={signIn.isPending || !login || !password}>
          {t('onboarding.signIn')}
        </Button>
        <Button type="button" variant="outline" onClick={() => go({ name: 'address' })}>
          {t('onboarding.back')}
        </Button>
      </div>
    </form>
  )
}

/** Mandatory: there is no way to go on without a new password. */
function PasswordForm({
  url,
  serverId,
  oldPassword,
  go,
}: {
  url: string
  serverId: string
  oldPassword: string
  go: Go
}) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const [password, setPassword] = useState('')
  const [repeat, setRepeat] = useState('')
  const problem = passwordProblem(password, repeat)
  const change = useMutation({
    gcTime: 0,
    mutationFn: () =>
      call('auth.change_password', {
        server_url: url,
        old_password: oldPassword,
        new_password: password,
      }),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: keys.servers })
      go({ name: 'done', serverId })
    },
  })
  return (
    <form className="space-y-3" onSubmit={submit(() => !problem && change.mutate())}>
      <p className="font-medium">{t('onboarding.changeTitle')}</p>
      <Field
        label={t('onboarding.newPassword')}
        type="password"
        value={password}
        onChange={(e) => setPassword(e.target.value)}
        autoFocus
      />
      <Field
        label={t('onboarding.repeatPassword')}
        type="password"
        value={repeat}
        onChange={(e) => setRepeat(e.target.value)}
      />
      {password !== '' && problem && (
        <p className="text-sm text-zinc-500">
          {t(`onboarding.${problem}`, { min: minPasswordLength })}
        </p>
      )}
      <ErrorLine error={change.error} />
      <Button type="submit" disabled={change.isPending || problem !== null}>
        {t('onboarding.change')}
      </Button>
    </form>
  )
}

export function Onboarding({
  initialAddress,
  onDone,
}: {
  initialAddress: string
  onDone: (serverId: string) => void
}) {
  const { t } = useTranslation()
  const [step, setStep] = useState<Step>({ name: 'address' })
  const [address, setAddress] = useState(initialAddress)
  const go: Go = (next) => (next.name === 'done' ? onDone(next.serverId) : setStep(next))
  const setAsking = useCertQuestion((s) => s.set)
  const asking = step.name === 'trust' || step.name === 'changed'
  useEffect(() => {
    setAsking(asking)
    return () => setAsking(false)
  }, [asking, setAsking])

  return (
    <div className="h-full overflow-y-auto">
      <div className="mx-auto max-w-sm space-y-4 p-6">
        <h1 className="text-xl font-semibold">{t('onboarding.title')}</h1>
        {(step.name === 'address' || step.name === 'trust' || step.name === 'changed') && (
          <AddressForm address={address} setAddress={setAddress} go={go} />
        )}
        {(step.name === 'trust' || step.name === 'changed') && (
          <CertDialog
            url={step.url}
            cert={step.cert}
            onTrusted={() => setStep({ name: 'login', url: step.url, serverId: step.serverId })}
            onCancel={() => setStep({ name: 'address' })}
          />
        )}
        {step.name === 'login' && <LoginForm url={step.url} serverId={step.serverId} go={go} />}
        {step.name === 'password' && (
          <PasswordForm
            url={step.url}
            serverId={step.serverId}
            oldPassword={step.oldPassword}
            go={go}
          />
        )}
      </div>
    </div>
  )
}
