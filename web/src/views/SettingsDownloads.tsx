import { useId, useState } from 'react'
import { api, inUse, message, names, type Provider, type Settings } from '../api'
import { useToast } from '../ui'
import { WebDAV } from './WebDAV'
import { Group, SectionForm, Setting, TextSetting, Toggle } from './SettingsParts'

type Values = Omit<Settings, 'ignoreExt' | 'allowExt'> & { ignoreExt: string; allowExt: string }
export type Changes = Partial<Values>

interface Props {
  settings: Settings
  reload: () => Promise<void>
  changes: Changes
  setChanges: (next: Changes | ((current: Changes) => Changes)) => void
  hidden: boolean
}

/** The values of a section, saved together. */
function useValues({ settings, reload, changes, setChanges }: Props) {
  const values: Values = { ...settings, streamURL: settings.streamURL || settings.publicURL, ignoreExt: settings.ignoreExt.join(', '), allowExt: settings.allowExt.join(', ') }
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
      const { ignoreExt, allowExt, ...others } = changes
      const { applied } = await api<{ applied: boolean }>('PUT', '/settings', {
        ...others,
        ignoreExt: ignoreExt?.split(/[\s,;]+/),
        allowExt: allowExt?.split(/[\s,;]+/),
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
  const cancel = () => {
    setChanges({})
    setError(undefined)
  }

  const amount = (k: 'minVideoMB' | 'maxConcurrent' | 'connections' | 'minSplitMB' | 'stallMinutes' | 'blockedMinutes' | 'seedHours' | 'seedPrivateHours' | 'seedRatio' | 'limitKB', label: string, max: number | undefined, { unit, hint, min = 0, scale = 1, decimals = 0 }: { unit?: string; hint?: string; min?: number; scale?: number; decimals?: number } = {}) => (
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
  const toggle = (k: 'autoFetch' | 'autoBlocklist' | 'cachedOnly' | 'removeRemote' | 'skipSamples' | 'makeRoom', label: string, hint: string) => (
    <Toggle label={label} hint={hint} checked={s[k]} onChange={(checked) => set(k, checked)} />
  )
  return { s, set, amount, toggle, form: { onSave: save, onCancel: cancel, changed: changed.length > 0, busy, conflict, error } }
}

export function Downloads(props: Props & { categories: string[] }) {
  const list = useId()
  const { s, set, amount, toggle, form } = useValues(props)
  return (
    <SectionForm id="telechargement" hidden={props.hidden} {...form}>
      <Group title="Vitesse">
        {amount('maxConcurrent', 'Fichiers en même temps', 20, { min: 1, hint: '4 au départ, 20 au maximum.' })}
        {amount('connections', 'Connexions par fichier', 16, { min: 1, hint: 'aria2 découpe chaque fichier. 8 au départ, 16 au maximum.' })}
        {amount('minSplitMB', 'Taille minimale d’un morceau', 1024, { min: 1, unit: 'Mio', hint: '4 Mio au départ.' })}
        {amount('limitKB', 'Limite de vitesse', undefined, { unit: 'Mo/s', hint: '0 pour ne pas limiter.', scale: 1000 })}
      </Group>
      <Group title="Torrents">
        {toggle('cachedOnly', 'N’accepter que les torrents déjà en cache', 'Les autres sont refusés dès l’ajout, sans mise en liste noire.')}
        {amount('stallMinutes', 'Abandonner un torrent sans progression après', 10080, { unit: 'min', hint: `Sur ${names(inUse(props.settings))}. 0 pour ne jamais abandonner.` })}
        {toggle('autoBlocklist', 'Signaler les échecs à l’application', 'L’application peut mettre le torrent en liste noire et relancer une recherche.')}
        {amount('blockedMinutes', 'Refuser un import bloqué après', 10080, { unit: 'min', hint: 'Supprime les fichiers et relance la recherche dans Radarr ou Sonarr. 0 pour ne jamais refuser automatiquement.' })}
      </Group>
      <Group title="Streaming">
        <TextSetting label="Adresse de Conveyarr pour Jellyfin et Emby" type="url" hint="Utilise une adresse accessible depuis ton lecteur. Ce changement ne modifie pas les fichiers .strm déjà importés." value={s.streamURL} placeholder={s.publicURL} onChange={(e) => set('streamURL', e.target.value)} />
        {!props.hidden && <WebDAV settings={props.settings} reload={props.reload} />}
      </Group>
      <Group title="Ajouts sur le compte">
        {toggle('autoFetch', 'Télécharger les nouveaux torrents du compte', `Uniquement ceux que tu ajoutes directement sur ${names(inUse(props.settings))} après l’activation. Les torrents retirés ici ne reviennent pas.`)}
        {s.autoFetch && (
          <TextSetting label="Catégorie de destination" hint="Choisis une catégorie ou saisis un nouveau nom. Laisse vide pour le dossier principal." list={list} value={s.fetchCategory} onChange={(e) => set('fetchCategory', e.target.value)} />
        )}
      </Group>
      <datalist id={list}>{props.categories.map((name) => <option key={name} value={name} />)}</datalist>
      <Group title="Fichiers">
        {toggle('skipSamples', 'Ignorer les extraits vidéo', 'Seulement si le torrent contient une autre vidéo qui n’est pas un extrait.')}
        {amount('minVideoMB', 'Taille minimale par vidéo', undefined, { unit: 'Mio', hint: '0 pour tout garder. Les sous-titres ne sont pas concernés.' })}
        <TextSetting label="Extensions autorisées" hint="Sépare-les par des virgules. Laisse vide pour tout autoriser." placeholder="mkv, mp4, srt" value={s.allowExt} onChange={(e) => set('allowExt', e.target.value)} />
        <TextSetting label="Extensions à ne pas télécharger" hint={s.arrs.some((a) => a.kind === 'readarr') ? 'Cette liste passe avant les extensions autorisées. Avec la liste par défaut, Readarr garde aussi les fichiers txt, html et htm.' : 'Cette liste passe avant les extensions autorisées.'} value={s.ignoreExt} onChange={(e) => set('ignoreExt', e.target.value)} />
      </Group>
    </SectionForm>
  )
}

export function Seeding(props: Props & { unmanaged: Provider[] }) {
  const { unmanaged } = props
  const canShare = unmanaged.length < inUse(props.settings).length
  const hint = unmanaged.length ? `Sur ${names(unmanaged)}, le partage n’est pas réglable. Les transferts ajoutés par Conveyarr sont retirés dès l’import.`
    : `De ${names(inUse(props.settings))}. Seuls ceux que Conveyarr a ajoutés sont concernés.`
  const { s, amount, toggle, form } = useValues(props)
  return (
    <SectionForm id="partage" hidden={props.hidden} {...form}>
      <Group title="Fin du partage">
        {toggle('removeRemote', canShare ? 'Retirer les torrents à la fin de leur partage' : 'Retirer les torrents après l’import', hint)}
        {s.removeRemote && canShare && amount('seedHours', 'Durée du partage', 1440, { unit: 'h', hint: 'Après le téléchargement par le débrideur. 0 pour les retirer dès l’import.' })}
        {s.removeRemote && canShare && amount('seedRatio', 'Arrêter plus tôt si le ratio atteint', 1000, { decimals: 2, hint: '0 pour ne regarder que la durée.' })}
      </Group>
      {s.removeRemote && canShare && (
        <Group title="Cas particuliers">
          {amount('seedPrivateHours', 'Durée minimale pour les trackers privés', 1440, { unit: 'h', hint: 'Elle passe avant le ratio. La plus longue des deux durées compte.' })}
          {toggle('makeRoom', 'Faire de la place quand un compte est plein', 'Arrête le partage au meilleur ratio, sans écourter un minimum ni une fin choisie.')}
        </Group>
      )}
    </SectionForm>
  )
}
