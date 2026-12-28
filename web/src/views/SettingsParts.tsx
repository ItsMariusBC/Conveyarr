import { CloudIcon, Download04Icon, GridViewIcon, Notification01Icon, Share01Icon, UserCircleIcon } from '@hugeicons/core-free-icons'
import { useId, type ComponentProps, type ReactNode } from 'react'
import { Bone, Button, cx, Note } from '../ui'

export const sections = [
  { id: 'debrideur', label: 'Débrideur', icon: CloudIcon, intro: 'Le service qui récupère les torrents avant leur envoi vers ton serveur.' },
  { id: 'applications', label: 'Applications', icon: GridViewIcon, intro: 'Conveyarr s’enregistre dans chaque application comme client de téléchargement.' },
  { id: 'telechargement', label: 'Téléchargement', icon: Download04Icon, intro: 'Les valeurs de départ conviennent à la plupart des serveurs.' },
  { id: 'partage', label: 'Partage', icon: Share01Icon, intro: 'Ce que deviennent les torrents sur ton débrideur. Tes fichiers sont importés sans attendre.' },
  { id: 'alertes', label: 'Alertes', icon: Notification01Icon, intro: 'Tu les retrouves dans Journal. Elles peuvent aussi partir vers ton téléphone.' },
  { id: 'compte', label: 'Compte', icon: UserCircleIcon, intro: 'Il protège l’accès à cette interface.' },
] as const
export type SectionId = (typeof sections)[number]['id']

/** A section of the page. It stays there while hidden, with what was typed in it. */
export function Section({ id, hidden, busy, children }: { id: SectionId; hidden?: boolean; busy?: boolean; children: ReactNode }) {
  const { label, intro } = sections.find((s) => s.id === id)!
  return (
    <div hidden={hidden} aria-busy={busy} className={cx('min-h-0 min-w-0 flex-1', busy ? 'overflow-hidden' : 'overflow-y-auto')}>
      <div className="@container max-w-3xl space-y-6 p-4 pb-10 md:p-6">
        <div>
          <h2 className="text-xl font-semibold max-md:sr-only">{label}</h2>
          <p className="text-sm text-pretty text-muted md:mt-1">{intro}</p>
        </div>
        {children}
      </div>
    </div>
  )
}

/** A section saved as a whole. */
export function SectionForm({ id, hidden, onSave, children, ...bar }: ComponentProps<typeof SaveBar> & { id: SectionId; hidden: boolean; onSave: () => void; children: ReactNode }) {
  return (
    <form
      hidden={hidden}
      className="flex min-w-0 flex-1 flex-col"
      onSubmit={(e) => {
        e.preventDefault()
        onSave()
      }}
    >
      <Section id={id}>{children}</Section>
      <SaveBar {...bar} />
    </form>
  )
}

/** Related settings, one per line, all of the same height unless a text needs more. */
export function Group({ title, children }: { title?: ReactNode; children: ReactNode }) {
  return (
    <section>
      {title && <h3 className="mb-2 text-sm font-semibold">{title}</h3>}
      <div className="divide-y divide-base-300 rounded-box border border-base-300 *:min-h-[71px] *:px-4 *:py-3.5">{children}</div>
    </section>
  )
}

/** One line: what it is on the left, the control on the right. `long` controls
    go under their label when the section is narrow. */
export function Setting({ label, hint, long, children }: { label: ReactNode; hint?: ReactNode; long?: boolean; children: (id: string, hintId?: string) => ReactNode }) {
  const id = useId()
  const hintId = hint ? id + 'h' : undefined
  return (
    <div className={cx('flex gap-x-6 gap-y-2', long ? '@max-xl:flex-col @xl:items-center' : 'items-center')}>
      <div className="min-w-0 flex-1">
        <label htmlFor={id} className="block text-sm font-medium">{label}</label>
        {hint && <div id={hintId} className="mt-0.5 text-sm text-pretty text-muted">{hint}</div>}
      </div>
      <div className={long ? '@xl:w-80' : 'shrink-0'}>{children(id, hintId)}</div>
    </div>
  )
}

type SwitchProps = Omit<ComponentProps<'input'>, 'onChange'> & { onChange: (checked: boolean) => void }

export const Switch = ({ onChange, ...rest }: SwitchProps) => (
  <input type="checkbox" onChange={(e) => onChange(e.target.checked)} className="toggle shrink-0 checked:border-neutral checked:bg-neutral checked:text-neutral-content" {...rest} />
)

export function Toggle({ label, hint, ...rest }: SwitchProps & { label: string; hint: string }) {
  return (
    <Setting label={label} hint={hint}>
      {(id, hintId) => <Switch id={id} aria-describedby={hintId} {...rest} />}
    </Setting>
  )
}

/** A choice between a few values, under its label on a phone. */
export function Choice({ label, hint, children }: { label: ReactNode; hint: ReactNode; children: ReactNode }) {
  return (
    <div className="flex flex-wrap items-center justify-between gap-x-6 gap-y-3">
      <div className="min-w-0 flex-1 basis-48">
        <div className="text-sm font-medium">{label}</div>
        <div role="status" className="mt-0.5 text-sm text-pretty text-muted">{hint}</div>
      </div>
      <div className="max-sm:w-full max-sm:overflow-x-auto">{children}</div>
    </div>
  )
}

const label = <Bone className="my-1 w-40 max-w-full" />
const hint = <Bone className="my-1 w-72 max-w-full" />

/** A setting that loads, with the size of its control. */
export const LineBones = ({ control, long }: { control: string; long?: boolean }) => (
  // Beside a control, most of the hints take two lines on a phone.
  <Setting label={label} hint={<>{hint}{!long && <Bone className="mt-2 mb-1 w-24 @xl:hidden" />}</>} long={long}>{() => <Bone className={cx('rounded-field', control)} />}</Setting>
)
export const ChoiceBones = ({ control }: { control: string }) => (
  <Choice label={label} hint={hint}><Bone className={cx('h-9! rounded-field max-sm:w-full', control)} /></Choice>
)

/** The bottom of a form, only there once something has changed. */
export function SaveBar({ changed, busy, conflict, error, onCancel }: { changed: boolean; busy: boolean; conflict?: boolean; error?: string; onCancel: () => void }) {
  if (!changed && !busy && !error) return null
  return (
    <div className="space-y-3 border-t border-base-300 bg-base-200 px-4 py-3 md:px-6">
      {conflict && <Note tone="bad">Un réglage que tu modifies a changé ailleurs. Si tu enregistres, ta saisie le remplacera.</Note>}
      {error && <Note tone="bad">{error}</Note>}
      {(changed || busy) && (
        <div className="flex max-w-180 items-center justify-end gap-2">
          <p role="status" className="mr-auto text-sm text-muted max-[24rem]:sr-only">Modifications non enregistrées</p>
          <Button disabled={busy} onClick={onCancel}>Annuler</Button>
          <Button type="submit" tone="strong" busy={busy}>Enregistrer</Button>
        </div>
      )}
    </div>
  )
}

export function TextSetting({ label, hint, ...rest }: ComponentProps<'input'> & { label: string; hint?: ReactNode }) {
  return (
    <Setting label={label} hint={hint} long>
      {(id, hintId) => <input id={id} aria-describedby={hintId} className="input w-full" {...rest} />}
    </Setting>
  )
}
