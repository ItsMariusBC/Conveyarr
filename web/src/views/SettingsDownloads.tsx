import { useState } from 'react'
import { api, inUse, message, names, type Settings } from '../api'
import { Button, Note, useToast } from '../ui'
import { Group, SectionTitle, Setting, TextSetting } from './SettingsParts'

type Values = Omit<Settings, 'ignoreExt'> & { ignoreExt: string }
export type Changes = Partial<Values>

export function Downloads({ settings, reload, changes, setChanges, hidden }: {
  settings: Settings
  reload: () => Promise<void>
  changes: Changes
  setChanges: (next: Changes | ((current: Changes) => Changes)) => void
  hidden: boolean
}) {
  const service = names(inUse(settings))
  const values: Values = { ...settings, ignoreExt: settings.ignoreExt.join(', ') }
  const [original, setOriginal] = useState(values)
  const s = { ...values, ...changes }
  const changed = Object.keys(changes) as (keyof Values)[]
  const conflict = changed.some((k) => values[k] !== original[k] && values[k] !== changes[k])
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const toast = useToast()
  const set = <K extends keyof Values>(k: K, v: Values[K]) => {
    if (!(k in changes)) setOriginal({ ...original, [k]: values[k] })
    const next = { ...changes, [k]: v }
    if (v === values[k]) delete next[k]
    setChanges(next)
    setError(undefined)
  }

  const save = async () => {
    setBusy(true)
    setError(undefined)
    try {
      const { ignoreExt, ...others } = changes
      const { applied } = await api<{ applied: boolean }>('PUT', '/settings', {
        ...others,
        ...(ignoreExt !== undefined && { ignoreExt: ignoreExt.split(/[\s,;]+/).map((x) => x.replace(/^\*?\./, '').toLowerCase()).filter(Boolean) }),
      })
      if (applied) toast('Réglages enregistrés')
      else setError('Réglages enregistrés. Les limites restent en attente sur aria2, Conveyarr réessaie automatiquement.')
      await reload()
      setChanges((current) => current === changes ? {} : current)
    } catch (e) {
      setError(message(e))
    } finally {
      setBusy(false)
    }
  }

  const amount = (k: 'maxConcurrent' | 'connections' | 'minSplitMB' | 'stallMinutes' | 'seedHours' | 'seedPrivateHours' | 'seedRatio' | 'limitKB', label: string, max: number | undefined, { unit, hint, min = 0, scale = 1, decimals = 0 }: { unit?: string; hint?: string; min?: number; scale?: number; decimals?: number } = {}) => (
    <Setting label={label} hint={hint}>
      {(id, hintId) => (
        <div className="input w-26 sm:w-32">
          <input
            id={id}
            aria-describedby={[unit && id + 'u', hintId].filter(Boolean).join(' ') || undefined}
            type="number"
            inputMode={scale === 1 && !decimals ? 'numeric' : 'decimal'}
            required
            min={min}
            max={max}
            step={10 ** -decimals / scale}
            value={Number.isNaN(s[k]) ? '' : s[k] / scale}
            onChange={(e) => set(k, Number((e.target.valueAsNumber * scale).toFixed(decimals)))}
            className="w-full min-w-0 [appearance:textfield] text-right tabular-nums [&::-webkit-inner-spin-button]:appearance-none"
          />
          {unit && <span id={id + 'u'} className="text-sm text-muted">{unit}</span>}
        </div>
      )}
    </Setting>
  )
  const toggle = (k: 'autoBlocklist' | 'cachedOnly' | 'removeRemote' | 'skipSamples', label: string, hint: string) => (
    <Setting label={label} hint={hint}>
      {(id, hintId) => <input id={id} type="checkbox" aria-describedby={hintId} checked={s[k]} onChange={(e) => set(k, e.target.checked)} className="toggle checked:border-neutral checked:bg-neutral checked:text-neutral-content" />}
    </Setting>
  )

  return (
    <form
      hidden={hidden}
      className="flex min-w-0 flex-1 flex-col"
      onSubmit={(e) => {
        e.preventDefault()
        save()
      }}
    >
      <div className="min-h-0 flex-1 overflow-y-auto">
        <div className="@container max-w-3xl space-y-6 p-4 pb-10 md:p-6">
          <SectionTitle title="Téléchargement" intro="Les valeurs par défaut conviennent à la plupart des serveurs." />
          <Group title="Vitesse">
            {amount('maxConcurrent', 'Fichiers en même temps', 20, { min: 1 })}
            {amount('connections', 'Connexions par fichier', 16, { min: 1, hint: 'aria2 découpe chaque fichier. 16 au maximum.' })}
            {amount('minSplitMB', 'Taille minimale d’un morceau', 1024, { min: 1, unit: 'Mio' })}
            {amount('limitKB', 'Limite de vitesse', undefined, { unit: 'Mo/s', hint: '0 pour ne pas limiter.', scale: 1000 })}
          </Group>
          <Group title="Torrents">
            {toggle('cachedOnly', 'N’accepter que les torrents déjà en cache', 'Les autres sont refusés dès l’ajout, sans mise en liste noire.')}
            {amount('stallMinutes', 'Abandonner un torrent sans progression après', 10080, { unit: 'min', hint: `Sur ${service}. 0 pour ne jamais abandonner.` })}
            {toggle('autoBlocklist', 'Signaler les échecs à Radarr ou Sonarr', 'Conveyarr demande une mise en liste noire. L’application décide si elle relance la recherche.')}
          </Group>
          <Group title="Fichiers">
            {toggle('skipSamples', 'Ignorer les extraits vidéo', 'Seulement si le torrent contient une autre vidéo qui n’est pas un extrait.')}
            <TextSetting label="Extensions à ne pas télécharger" hint="Séparées par des virgules." value={s.ignoreExt} onChange={(e) => set('ignoreExt', e.target.value)} />
          </Group>
          <Group title="Après l’import">
            {toggle('removeRemote', `Nettoyer ${service}`, 'Seuls les torrents ajoutés par Conveyarr sont retirés, à la fin de leur partage.')}
            {s.removeRemote && amount('seedHours', 'Partager les torrents pendant', 1440, { unit: 'h', hint: `Après leur téléchargement, ils restent sur ${service} jusque-là. Tes fichiers sont importés sans attendre.` })}
            {s.removeRemote && amount('seedPrivateHours', 'Au moins, pour les trackers privés', 1440, { unit: 'h', hint: 'La plus longue des deux durées s’applique.' })}
            {s.removeRemote && amount('seedRatio', 'Arrêter plus tôt si le ratio atteint', 1000, { decimals: 2, hint: '0 pour ne regarder que la durée. Le minimum des trackers privés reste respecté.' })}
          </Group>
        </div>
      </div>
      {(changed.length > 0 || busy || error) && (
        <div className="space-y-3 border-t border-base-300 bg-base-200 px-4 py-3 md:px-6">
          {conflict && <Note tone="bad">Un réglage que tu modifies a changé ailleurs. Si tu enregistres, ta saisie le remplacera.</Note>}
          {error && <Note tone="bad">{error}</Note>}
          {(changed.length > 0 || busy) && (
            <div className="flex max-w-180 items-center justify-end gap-2">
              <p role="status" className="mr-auto text-sm text-muted max-[24rem]:sr-only">Modifications non enregistrées</p>
              <Button disabled={busy} onClick={() => { setChanges({}); setError(undefined) }}>Annuler</Button>
              <Button type="submit" tone="strong" busy={busy}>Enregistrer</Button>
            </div>
          )}
        </div>
      )}
    </form>
  )
}
