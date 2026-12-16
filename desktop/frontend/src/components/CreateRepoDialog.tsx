// "Создать репозиторий" of the wizard, for administrators (05 §4).
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { type FormEvent, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { serverCall } from '../api/agent'
import { errorText, toAgentError } from '../api/errors'
import { keys } from '../api/keys'
import { Button } from './ui/button'
import { Dialog } from './ui/dialog'
import { Field } from './ui/field'

export function CreateRepoDialog({
  url,
  onCreated,
  onClose,
}: {
  url: string
  onCreated: (name: string) => void
  onClose: () => void
}) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const [name, setName] = useState('')
  const [description, setDescription] = useState('')
  const create = useMutation({
    mutationFn: () => serverCall(url, 'POST', '/api/v1/repos', { name: name.trim(), description }),
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: keys.repos(url) })
      onCreated(name.trim())
    },
  })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (name.trim() !== '') create.mutate()
  }
  return (
    <Dialog title={t('newRepo.title')} onClose={onClose}>
      <form className="space-y-3" onSubmit={submit}>
        <Field label={t('newRepo.name')} value={name} onChange={(e) => setName(e.target.value)} />
        <Field
          label={t('newRepo.description')}
          value={description}
          onChange={(e) => setDescription(e.target.value)}
        />
        {create.error && (
          <p role="alert" className="text-red-600">
            {errorText(t, toAgentError(create.error))}
          </p>
        )}
        <div className="flex justify-end gap-2">
          <Button type="button" variant="outline" onClick={onClose}>
            {t('common.cancel')}
          </Button>
          <Button type="submit" disabled={create.isPending || name.trim() === ''}>
            {t('newRepo.create')}
          </Button>
        </div>
      </form>
    </Dialog>
  )
}
