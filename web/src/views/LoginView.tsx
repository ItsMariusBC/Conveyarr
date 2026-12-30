import { useState } from 'react'
import { api, message } from '../api'
import { Logo } from '../Logo'
import { magnetIn } from '../magnet'
import { leave, takeProblem } from '../oidc'
import { Button, Note, TextField } from '../ui'

export function LoginView({ setup, oidc, onDone }: { setup: boolean; oidc: string; onDone: () => void }) {
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [error, setError] = useState(takeProblem)
  const [busy, setBusy] = useState<'password' | 'oidc'>()

  const submit = async () => {
    setBusy('password')
    setError(undefined)
    try {
      await api('POST', setup ? '/setup' : '/login', { username, password })
      onDone()
    } catch (e) {
      setError(message(e))
    } finally {
      setBusy(undefined)
    }
  }
  const visit = async () => {
    setBusy('oidc')
    setError(undefined)
    try {
      await leave('POST', '/oidc/login', {})
    } catch (e) {
      setError(message(e))
      setBusy(undefined)
    }
  }

  return (
    <main className="grid min-h-dvh place-items-center bg-base-200 p-4">
      <div className="w-full max-w-sm rounded-box border border-base-300 bg-base-100 p-6">
        <Logo />
        <h1 className="mt-6 text-2xl font-semibold tracking-tight">{setup ? 'Crée ton compte' : 'Connexion'}</h1>
        {setup && <p className="mt-2 text-pretty text-muted">Il protège l’accès à cette interface. Tes applications recevront leurs propres identifiants.</p>}
        {!setup && magnetIn(location.hash) && <p className="mt-2 text-pretty text-muted">Ton lien magnet s’ouvrira juste après.</p>}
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
            hint={setup ? '8 caractères au minimum.' : undefined}
            value={password}
            onChange={(e) => setPassword(e.target.value)}
          />
          {error && <Note tone="bad">{error}</Note>}
          <Button type="submit" tone="strong" busy={busy === 'password'} disabled={!!busy} className="w-full">
            {setup ? 'Créer le compte' : 'Se connecter'}
          </Button>
          {oidc && (
            <Button busy={busy === 'oidc'} disabled={!!busy} onClick={visit} className="h-auto min-h-10 w-full py-2">
              <span className="min-w-0 wrap-anywhere">Continuer avec {oidc}</span>
            </Button>
          )}
        </form>
      </div>
    </main>
  )
}
