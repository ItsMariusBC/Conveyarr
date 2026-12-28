import { useState } from 'react'
import { api, message, type AlertTo, type Settings } from '../api'
import { Segment } from '../Segment'
import { Button, useToast } from '../ui'
import { Group, SaveBar, SectionTitle, TextSetting, Toggle } from './SettingsParts'

export const places: Record<Exclude<AlertTo, ''>, string> = { discord: 'Discord', ntfy: 'ntfy', webhook: 'un webhook' }

const help: Record<Exclude<AlertTo, ''>, { label: string; hint: string; example: string }> = {
  discord: { label: 'Adresse du webhook Discord', hint: 'Dans les paramètres du salon, ouvre Intégrations, puis Webhooks, et copie l’URL.', example: 'https://discord.com/api/webhooks/…' },
  ntfy: { label: 'Adresse du sujet ntfy', hint: 'Sur ntfy.sh, toute personne qui connaît le nom du sujet peut lire tes alertes. Choisis un nom difficile à deviner.', example: 'https://ntfy.sh/mon-sujet' },
  webhook: { label: 'Adresse du webhook', hint: 'Conveyarr y envoie du JSON en POST, avec les champs title, message, kind, text, names et at.', example: 'https://exemple.fr/webhook' },
}

type Values = Pick<Settings, 'alertShared' | 'alertExpiry' | 'alertFull' | 'alertTo'>

export function Alerts({ settings, reload, hidden }: { settings: Settings; reload: () => Promise<void>; hidden: boolean }) {
  const [changes, setChanges] = useState<Partial<Values>>({})
  const [address, setAddress] = useState('')
  const [busy, setBusy] = useState<'save' | 'test'>()
  const [error, setError] = useState<string>()
  const toast = useToast()
  const s = { ...settings, ...changes }
  const saved = settings.hasAlertURL && s.alertTo === settings.alertTo
  const set = <K extends keyof Values>(k: K, v: Values[K]) => {
    const next = { ...changes, [k]: v }
    if (v === settings[k]) delete next[k]
    setChanges(next)
    setError(undefined)
  }
  const reset = () => {
    setChanges({})
    setAddress('')
    setError(undefined)
  }

  const run = async (what: 'save' | 'test') => {
    setBusy(what)
    setError(undefined)
    const alertURL = s.alertTo && address.trim() || undefined
    try {
      if (what === 'test') {
        await api('POST', '/alerts/test', { alertTo: s.alertTo, alertURL })
        toast('Essai envoyé')
      } else {
        await api('PUT', '/settings', { ...changes, alertURL })
        toast('Alertes enregistrées')
        await reload()
        reset()
      }
    } catch (e) {
      setError(message(e))
    } finally {
      setBusy(undefined)
    }
  }

  return (
    <form
      hidden={hidden}
      className="flex min-w-0 flex-1 flex-col"
      onSubmit={(e) => {
        e.preventDefault()
        run('save')
      }}
    >
      <div className="min-h-0 flex-1 overflow-y-auto">
        <div className="@container max-w-3xl space-y-6 p-4 pb-10 md:p-6">
          <SectionTitle title="Alertes" intro="Tu les retrouves dans Journal. Elles peuvent aussi partir vers ton téléphone." />
          <Group title="Me prévenir pour">
            <Toggle label="Un partage terminé" hint="À sa fin prévue, ou plus tôt s’il laisse sa place à un transfert." checked={s.alertShared} onChange={(v) => set('alertShared', v)} />
            <Toggle label="Un torrent bientôt expiré" hint="Trois jours avant que TorBox le supprime." checked={s.alertExpiry} onChange={(v) => set('alertExpiry', v)} />
            <Toggle label="Un compte presque plein" hint="À 90 % d’un quota Debrid-Link, ou quand un transfert attend une place." checked={s.alertFull} onChange={(v) => set('alertFull', v)} />
          </Group>
          <Group title="Envoyer aussi vers">
            <div className="max-sm:overflow-x-auto">
              <Segment
                label="Envoyer aussi vers"
                value={s.alertTo}
                onChange={(to) => {
                  set('alertTo', to)
                  setAddress('')
                }}
                items={[{ value: '', label: 'Nulle part' }, { value: 'discord', label: 'Discord' }, { value: 'ntfy', label: 'ntfy' }, { value: 'webhook', label: 'Webhook' }]}
              />
            </div>
            {s.alertTo && (
              <TextSetting
                key={s.alertTo}
                label={help[s.alertTo].label}
                hint={<>{saved && 'Une adresse est enregistrée, saisis-en une autre pour la remplacer. '}{help[s.alertTo].hint}</>}
                type="url"
                inputMode="url"
                autoComplete="off"
                spellCheck={false}
                required={!saved}
                placeholder={saved ? 'Adresse enregistrée' : help[s.alertTo].example}
                value={address}
                onChange={(e) => {
                  setAddress(e.target.value)
                  setError(undefined)
                }}
              />
            )}
            {s.alertTo && (
              <div className="flex flex-wrap items-center justify-between gap-x-6 gap-y-3">
                <p className="min-w-0 flex-1 basis-60 text-sm text-pretty text-muted">Conveyarr garde cette adresse secrète et ne l’affiche plus.</p>
                <Button busy={busy === 'test'} disabled={!!busy || !saved && !address.trim()} onClick={() => run('test')}>Envoyer un essai</Button>
              </div>
            )}
          </Group>
        </div>
      </div>
      <SaveBar changed={Object.keys(changes).length > 0 || !!address} busy={busy === 'save'} error={error} onCancel={reset} />
    </form>
  )
}
