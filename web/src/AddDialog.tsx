import { Cancel01Icon, FileAddIcon } from '@hugeicons/core-free-icons'
import { useEffect, useState } from 'react'
import { api, debrids, message, type AddResult, type AppKind, type State } from './api'
import { canStream, Playback } from './Playback'
import { count } from './format'
import { LinkHints, useLinks } from './HostLinks'
import { linksIn } from './links'
import { PlanFields, planOf, settingsPlan } from './PlanFields'
import { Button, Dialog, Field, Icon, IconButton, Note, TextField, useToast } from './ui'

export interface Prefill {
  links?: string
  files?: File[]
  /** Opens on the options, to share without downloading. */
  share?: boolean
}

export function useTorrentDrop(accept: ((files: File[]) => void) | undefined, reject: (error: string) => void, usenet = false) {
  useEffect(() => {
    if (!accept) return
    const onDrag = (e: DragEvent) => {
      if (e.dataTransfer?.types.includes('Files')) e.preventDefault()
    }
    const onDrop = (e: DragEvent) => {
      const files = [...(e.dataTransfer?.files ?? [])]
      if (!files.length) return
      e.preventDefault()
      const valid = files.filter((f) => /\.torrent$/i.test(f.name) || usenet && /\.nzb$/i.test(f.name))
      if (valid.length) accept(valid)
      else reject(usenet ? 'Dépose des fichiers .torrent ou .nzb.' : 'Seuls les fichiers .torrent peuvent être ajoutés.')
    }
    window.addEventListener('dragover', onDrag)
    window.addEventListener('drop', onDrop)
    return () => {
      window.removeEventListener('dragover', onDrag)
      window.removeEventListener('drop', onDrop)
    }
  }, [accept, reject, usenet])
}

interface Destination {
  category: string
  name: string
  id?: string
  streaming?: boolean
  plex?: boolean
  kind?: AppKind
}

function destinations(state: State, kind?: AppKind): Destination[] {
  const importers = state.apps.filter((a) => a.kind !== 'prowlarr')
  const others = (state.categories ?? []).filter((c) => !importers.some((a) => a.category === c))
  return [
    ...importers.filter((a) => !kind || a.kind === kind),
    ...others.map((category) => ({ category, name: `Dossier « ${category} »` })),
    { category: '', name: 'Aucune, garder les fichiers' },
  ]
}

function defaultChoice(options: Destination[]) {
  return options.find((d) => d.kind === 'radarr') ?? options.find((d) => d.id) ?? options.at(-1)!
}

export function useDestination(state: State, kind?: AppKind) {
  const options = destinations(state, kind)
  const [choice, setChoice] = useState(() => defaultChoice(options))
  const matches = (d: Destination) => d.category === choice.category && d.id === choice.id
  const [format, setPlex] = useState<boolean>()
  const [override, setStreaming] = useState<boolean>()
  const onChange = (next: Destination) => {
    setChoice(next)
    setStreaming(undefined)
    setPlex(undefined)
  }
  const reset = (next?: AppKind) => onChange(defaultChoice(destinations(state, next)))
  const value = options.find(matches)
  const streaming = canStream(value?.kind) ? override ?? !!value?.streaming : undefined
  return { options, value, onChange, reset, streaming, setStreaming, plex: format ?? !!value?.plex, setPlex }
}

export function CategorySelect({ options, value, onChange, id }: { options: Destination[]; value?: Destination; onChange: (v: Destination) => void; id?: string }) {
  return (
    <select id={id} aria-label={id ? undefined : 'Destination'} value={value ? options.indexOf(value) : -1} onChange={(e) => onChange(options[Number(e.target.value)])} className="select w-full">
      {!value && <option disabled value={-1}>Destination indisponible</option>}
      {options.map((d, i) => (
        <option key={d.category} value={i}>
          {d.name}{d.id && options.some((o) => o !== d && o.name === d.name) && ` · ${d.category}`}
        </option>
      ))}
    </select>
  )
}

export function AddDialog({ prefill, state, onClose, refresh }: { prefill: Prefill; state: State; onClose: () => void; refresh: () => void }) {
  const [links, setLinks] = useState(prefill.links ?? '')
  const [files, setFiles] = useState(prefill.files ?? [])
  const destination = useDestination(state)
  const [plan, setPlan] = useState(settingsPlan)
  const [provider, setProvider] = useState('')
  const sharing = state.debrids.filter((d) => !d.noSharing)
  const [shareOnly, setShare] = useState(!!prefill.share && sharing.length > 0)
  const [password, setPassword] = useState('')
  const lines = linksIn(links)
  const hasNZB = lines.some((line) => line.kind === 'nzb') || files.some((f) => /\.nzb$/i.test(f.name))
  const { hints, web, accepted, rejected, checking } = useLinks(lines, hasNZB ? '' : provider)
  const torrentsOnly = !web && !hasNZB
  const share = shareOnly && torrentsOnly
  const streaming = !share && torrentsOnly ? destination.streaming : undefined
  const services = share ? sharing : state.debrids
  const canPlan = torrentsOnly && services.length > 0 && !services.some((d) => d.noSharing && (!provider || d.id === provider))
  const [choose, setChoose] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const [report, setReport] = useState<{ summary: string; errors: string[] }>()
  const toast = useToast()

  const append = (more: File[]) => {
    if (busy) return setError("Attends la fin de l'ajout avant de déposer d'autres fichiers.")
    setError(undefined)
    setReport(undefined)
    setFiles((list) => [...list, ...more])
  }
  useTorrentDrop(append, setError, state.usenet)

  const submit = async () => {
    if (!share && !destination.value) return
    setBusy(true)
    setError(undefined)
    setReport(undefined)
    const form = new FormData()
    form.set('urls', accepted.map((l) => l.text).join('\n'))
    if (password && accepted.some((line) => line.kind === 'web')) form.set('password', password)
    if (share) form.set('mode', 'share')
    else form.set('category', destination.value!.category)
    if (streaming !== undefined) {
      form.set('streaming', String(streaming))
      if (streaming && destination.plex) form.set('plex', 'true')
    }
    if (canPlan && plan.choice) form.set('plan', JSON.stringify(planOf(plan)))
    if (!hasNZB && provider) form.set('provider', provider)
    if (choose && !share && !web) form.set('choose', '1')
    for (const f of files) form.append('torrents', f)
    try {
      const { results } = await api<{ results: AddResult[] }>('POST', '/add', form)
      if (results.length !== accepted.length + files.length) throw new Error('Bilan incomplet. Vérifie les transferts.')
      // Restore the original order, including links that stayed in the dialog.
      for (const [i, error] of rejected) results.splice(i, 0, { status: 'rejected', error })
      const added = results.filter((r) => r.status === 'added').length
      const queued = results.filter((r) => r.status === 'queued').length
      const duplicates = results.filter((r) => r.status === 'duplicate').length
      const summary = [
        added && (!torrentsOnly ? count(added, 'transfert ajouté', 'transferts ajoutés') : count(added, 'torrent ajouté', 'torrents ajoutés')),
        queued && count(queued, 'en file', 'en file'),
        duplicates && count(duplicates, 'déjà présent', 'déjà présents'),
      ].filter(Boolean).join(' · ')
      refresh()
      const errors: string[] = []
      let fileNumber = 0
      results.forEach((r, i) => {
        if (r.status !== 'rejected') return
        const item = i < lines.length ? `Lien ${errors.length + 1}` : `Fichier ${++fileNumber}`
        errors.push(`${item} : ${r.error}`)
      })
      if (!errors.length) {
        toast(summary)
        return onClose()
      }
      setLinks(lines.filter((_, i) => results[i].status === 'rejected').map((l) => l.text).join('\n'))
      setFiles(files.filter((_, i) => results[lines.length + i].status === 'rejected'))
      setReport({ summary, errors })
      setBusy(false)
    } catch (e) {
      setError(message(e))
      setBusy(false)
    }
  }

  return (
    <Dialog title="Ajouter un transfert" onClose={onClose}>
      <form
        className="space-y-4"
        onSubmit={(e) => {
          e.preventDefault()
          submit()
        }}
      >
        {!state.debrids.length && <Note tone="bad">Connecte d'abord ton débrideur dans les réglages.</Note>}
        <fieldset disabled={busy} className="min-w-0 space-y-4">
          <Field label="Magnets ou liens d’hébergeurs" hint={state.usenet ? 'Un par ligne. Tu peux aussi déposer un .torrent ou un .nzb partout dans Conveyarr.' : "Un par ligne. Tu peux aussi déposer un .torrent partout dans Conveyarr."}>
            {(id, hint) => (
              <textarea id={id} aria-describedby={hint} rows={4} autoFocus spellCheck={false} autoComplete="off" value={links} onChange={(e) => { setLinks(e.target.value); setReport(undefined) }} placeholder="magnet:?xt=… ou https://…" className="textarea w-full wrap-anywhere" />
            )}
          </Field>
          {!report && <LinkHints hints={hints} />}
          {web && <TextField label="Mot de passe des liens (facultatif)" type="password" autoComplete="new-password" value={password} onChange={(e) => { setPassword(e.target.value); setReport(undefined) }} />}
          <div>
            <label className="btn focus-within:outline-2 focus-within:outline-offset-2 focus-within:outline-primary">
              <Icon icon={FileAddIcon} />
              Choisir des fichiers{!state.usenet && ' .torrent'}
              <input type="file" multiple accept={state.usenet ? '.torrent,application/x-bittorrent,.nzb,application/x-nzb' : '.torrent,application/x-bittorrent'} className="sr-only" onChange={(e) => {
                append([...(e.target.files ?? [])])
                e.target.value = ''
              }} />
            </label>
            {files.length > 0 && (
              <ul className="mt-2 space-y-0.5 text-sm text-muted">
                {files.map((f, i) => (
                  <li key={i} className="flex items-center justify-between gap-2 wrap-anywhere">
                    {f.name}
                    <IconButton label={`Retirer ${f.name}`} icon={Cancel01Icon} className="btn-sm" onClick={() => { setFiles(files.filter((_, n) => n !== i)); setReport(undefined) }} />
                  </li>
                ))}
              </ul>
            )}
          </div>
          {!share && <Field label="Envoyer vers">{(id) => <CategorySelect id={id} {...destination} />}</Field>}
          {streaming !== undefined && <Playback streaming={streaming} onChange={destination.setStreaming} plex={destination.plex} setPlex={destination.setPlex} webdav={state.webdav} />}
          {(!web || !hasNZB && services.length > 1) && <details open={prefill.share} className="rounded-field border border-base-300">
            <summary className="cursor-pointer px-4 py-2.5 text-sm font-medium">Options</summary>
            <div className="space-y-4 px-4 pt-1 pb-4">
              {torrentsOnly && sharing.length > 0 && <Check checked={share} onChange={(v) => {
                setShare(v)
                if (v && !sharing.some((d) => d.id === provider)) setProvider('')
                if (plan.choice === 'none') setPlan(settingsPlan)
              }} label="Partager seulement" hint="Le torrent va sur ton débrideur, rien n’arrive sur ton serveur." />}
              {!share && !web && <Check checked={choose} onChange={setChoose} label="Choisir les fichiers" hint="Le transfert attend ton choix dans son détail." />}
              {!hasNZB && state.debrids.length > 1 && (
                <Field label="Débrideur">
                  {(id) => (
                    <select id={id} value={provider} onChange={(e) => { setProvider(e.target.value); setReport(undefined) }} className="select w-full">
                      <option value="">Le moins chargé</option>
                      {services.map((d) => <option key={d.id} value={d.id}>{debrids[d.id].name}</option>)}
                    </select>
                  )}
                </Field>
              )}
              {canPlan && <PlanFields kind={share ? 'shared' : 'new'} value={plan} onChange={setPlan} />}
            </div>
          </details>}
        </fieldset>
        {busy && <Note>L’ajout continue si tu fermes cette fenêtre.</Note>}
        {!share && !destination.value && <Note tone="bad">Destination indisponible. Choisis une autre destination.</Note>}
        {report?.summary && <p role="status">{report.summary}</p>}
        {report && (
          <Note tone="bad">
            <p>À corriger</p>
            <ul>{report.errors.map((line, i) => <li key={i}>{line}</li>)}</ul>
          </Note>
        )}
        {error && <Note tone="bad">{error}</Note>}
        <div className="modal-action">
          <Button onClick={onClose}>{busy ? 'Fermer' : 'Annuler'}</Button>
          <Button type="submit" tone="strong" busy={busy} disabled={!share && !destination.value || checking || (!files.length && !accepted.length)}>
            {busy ? 'Ajout…' : 'Ajouter'}
          </Button>
        </div>
      </form>
    </Dialog>
  )
}

function Check({ checked, onChange, label, hint }: { checked: boolean; onChange: (v: boolean) => void; label: string; hint: string }) {
  return (
    <label className="flex cursor-pointer items-start gap-3 text-sm">
      <input type="checkbox" className="checkbox checkbox-sm checkbox-neutral" checked={checked} onChange={(e) => onChange(e.target.checked)} />
      <span>
        <span className="block font-medium">{label}</span>
        <span className="text-muted">{hint}</span>
      </span>
    </label>
  )
}
