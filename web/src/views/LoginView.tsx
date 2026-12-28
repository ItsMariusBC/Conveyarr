import { useState } from 'react'
import { api, message } from '../api'
import { Logo } from '../App'
import { Button, Note, TextField } from '../ui'

export function LoginView({ setup, onDone }: { setup: boolean; onDone: () => void }) {
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [error, setError] = useState<string>()
  const [busy, setBusy] = useState(false)

  const submit = async () => {
    setBusy(true)
    setError(undefined)
    try {
      await api('POST', setup ? '/setup' : '/login', { username, password })
      onDone()
    } catch (e) {
      setError(message(e))
    } finally {
      setBusy(false)
    }
  }

  return (
    <main className="mx-auto flex min-h-dvh max-w-sm flex-col justify-center px-4 py-10">
      <Logo />
      <h1 className="mt-8 text-2xl font-semibold tracking-tight">{setup ? 'Crée ton compte' : 'Connexion'}</h1>
      {setup && <p className="mt-2 text-pretty text-muted">Il protège l'accès à cette interface. Radarr, Sonarr et Prowlarr recevront leurs propres identifiants.</p>}
      <form
        className="mt-6 space-y-4"
        onSubmit={(e) => {
          e.preventDefault()
          submit()
        }}
      >
        <TextField label="Identifiant" autoComplete="username" autoCapitalize="none" autoFocus required value={username} onChange={(e) => setUsername(e.target.value)} />
        <TextField
          label="Mot de passe"
          type="password"
          autoComplete={setup ? 'new-password' : 'current-password'}
          minLength={setup ? 8 : undefined}
          required
          hint={setup ? '8 caractères au minimum, 72 octets UTF-8 au maximum.' : undefined}
          value={password}
          onChange={(e) => setPassword(e.target.value)}
        />
        {error && <Note tone="bad">{error}</Note>}
        <Button type="submit" tone="strong" busy={busy} className="w-full">
          {setup ? 'Créer le compte' : 'Se connecter'}
        </Button>
      </form>
    </main>
  )
}
