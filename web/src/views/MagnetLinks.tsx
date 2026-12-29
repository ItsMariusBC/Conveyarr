import { useState } from 'react'
import { handlerURL } from '../magnet'
import { Button } from '../ui'
import { Group } from './SettingsParts'

/** Offers this page to the browser for the magnet links. The browser never says
    what was answered, nor what is already set. */
export function MagnetLinks() {
  const [asked, setAsked] = useState(false)
  const able = 'registerProtocolHandler' in navigator
  let hint = 'Un clic sur un lien magnet ouvre la fenêtre d’ajout. Le réglage vaut pour ce navigateur.'
  if (!isSecureContext) hint = 'Pour les ouvrir ici d’un clic, passe par une adresse en HTTPS ou par localhost. Sinon, colle-les n’importe où dans Conveyarr.'
  else if (!able) hint = 'Ce navigateur ne sait pas les ouvrir ici d’un clic. Colle-les n’importe où dans Conveyarr.'
  else if (asked) hint = 'Accepte la demande de ton navigateur. S’il n’affiche rien, c’est déjà fait, ou bloqué dans ses réglages.'
  return (
    <Group title="Liens magnet">
      <div className="flex items-center justify-between gap-6 text-sm">
        <div className="min-w-0">
          <p className="font-medium">Ouvrir avec Conveyarr</p>
          <p role="status" className="mt-0.5 text-pretty text-muted">{hint}</p>
        </div>
        {able && (
          <Button aria-label="Activer les liens magnet" onClick={() => {
            navigator.registerProtocolHandler('magnet', handlerURL(location.href))
            setAsked(true)
          }}>
            Activer
          </Button>
        )}
      </div>
    </Group>
  )
}
