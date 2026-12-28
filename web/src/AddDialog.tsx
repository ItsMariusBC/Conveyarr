import { FileUp } from 'lucide-react'
import { useState } from 'react'
import { api, message, type State } from './api'
import { count } from './format'
import { Button, control, Dialog, Field, Note, useToast } from './ui'

export interface Prefill {
  links?: string
  files?: File[]
}

/** Categories, with the application that watches each of them. */
export function CategorySelect({ state, value, onChange, id }: { state: State; value: string; onChange: (v: string) => void; id?: string }) {
  const importers = state.apps.filter((a) => a.kind !== 'prowlarr')
  const others = state.categories.filter((c) => !importers.some((a) => a.category === c))
  return (
    <select id={id} aria-label={id ? undefined : 'Destination'} value={value} onChange={(e) => onChange(e.target.value)} className={control}>
      {importers.map((a) => (
        <option key={a.id} value={a.category}>
          {a.name}
        </option>
      ))}
      {others.map((c) => (
        <option key={c} value={c}>
          Dossier « {c} »
        </option>
      ))}
      <option value="">Aucune, garder les fichiers</option>
    </select>
  )
}

export const defaultCategory = (state: State, kind = 'radarr') =>
  (state.apps.find((a) => a.kind === kind) ?? state.apps.find((a) => a.kind !== 'prowlarr'))?.category ?? ''

export function AddDialog({ prefill, state, onClose, refresh }: { prefill: Prefill; state: State; onClose: () => void; refresh: () => void }) {
  const [links, setLinks] = useState(prefill.links ?? '')
  const [files, setFiles] = useState(prefill.files ?? [])
  const [category, setCategory] = useState(() => defaultCategory(state))
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const toast = useToast()

  const submit = async () => {
    setBusy(true)
    setError(undefined)
    const form = new FormData()
    form.set('urls', links)
    form.set('category', category)
    for (const f of files) form.append('torrents', f)
    try {
      const r = await api<{ added: number; error?: string }>('POST', '/add', form)
      toast(count(r.added, 'torrent ajouté', 'torrents ajoutés'))
      refresh()
      if (r.error) {
        setError(`Les autres ont été ajoutés, mais un torrent a été refusé : ${r.error}`)
        setBusy(false)
      } else onClose()
    } catch (e) {
      setError(message(e))
      setBusy(false)
    }
  }

  return (
    <Dialog title="Ajouter un torrent" onClose={onClose}>
      <form
        className="space-y-4"
        onSubmit={(e) => {
          e.preventDefault()
          submit()
        }}
      >
        {!state.hasKey && <Note tone="bad">Enregistre d'abord ta clé Debrid-Link dans les réglages.</Note>}
        <Field label="Magnets ou liens" hint="Un par ligne. Tu peux aussi coller un magnet ou déposer un .torrent n'importe où dans Conveyarr.">
          {(id, hint) => (
            <textarea id={id} aria-describedby={hint} rows={4} autoFocus value={links} onChange={(e) => setLinks(e.target.value)} placeholder="magnet:?xt=urn:btih:…" className={control + ' py-2 [overflow-wrap:anywhere]'} />
          )}
        </Field>
        <div>
          <label className="inline-flex min-h-10 cursor-pointer items-center gap-2 rounded-md border border-line px-4 font-medium transition-colors focus-within:outline-2 focus-within:outline-offset-2 focus-within:outline-move hover:bg-raised">
            <FileUp size={18} aria-hidden="true" />
            Choisir des fichiers .torrent
            <input type="file" multiple accept=".torrent,application/x-bittorrent" className="sr-only" onChange={(e) => setFiles([...(e.target.files ?? [])])} />
          </label>
          {files.length > 0 && (
            <ul className="mt-2 space-y-0.5 text-sm text-muted">
              {files.map((f) => (
                <li key={f.name} className="[overflow-wrap:anywhere]">
                  {f.name}
                </li>
              ))}
            </ul>
          )}
        </div>
        <Field label="Envoyer vers">{(id) => <CategorySelect id={id} state={state} value={category} onChange={setCategory} />}</Field>
        {error && <Note tone="bad">{error}</Note>}
        <div className="flex justify-end gap-2 pt-1">
          <Button onClick={onClose}>Annuler</Button>
          <Button type="submit" tone="strong" busy={busy} disabled={!links.trim() && !files.length}>
            {busy ? 'Ajout…' : 'Ajouter'}
          </Button>
        </div>
      </form>
    </Dialog>
  )
}
