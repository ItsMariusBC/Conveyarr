# Développer Conveyarr

## Essayer sur ton ordinateur

Il te faut Go 1.27, Node 24 (les versions utilisées en CI) et aria2. Sur macOS :

```bash
brew install go node aria2
```

```bash
./run.sh
```

Le lanceur vise http://localhost:8585. Si tu limites l’écoute à une autre
adresse, ouvre-la toi-même. `./run.sh --demo` lance l’interface avec un
faux débrideur et des fichiers vides, pour essayer sans compte : des magnets à
coller s'affichent dans le terminal. La démo utilise son propre aria2 et garde
ses réglages et ses téléchargements dans `demo/`, même si tu as défini d'autres
chemins dans ton environnement.

## Tests et publication

```bash
go test ./...
```

Les tests lancent un vrai `aria2c` et une imitation des cinq débrideurs
(`internal/fakedebrid`). Pour l'interface, lance Conveyarr puis, dans `web` :

```bash
npm run dev
```

`npm test` vérifie ce qui se teste sans navigateur, comme la lecture d'un lien magnet.

GitHub vérifie chaque pull request et chaque commit de `main`
([`ci.yml`](../.github/workflows/ci.yml)) : style, secrets, failles, licences, tests
du serveur, puis essai de l’image Docker sur Intel et sur ARM. Les scripts de
`.github/scripts` se lancent aussi à la main, par exemple :

```bash
.github/scripts/server.sh lint
```

Pour publier une version, pose un tag comme `v1.2.3` ou `v1.2.3-rc.1` sur `main` :

```bash
git tag v1.2.3 && git push origin v1.2.3
```

La même CI se lance, puis publie sur `ghcr.io` l’image qu’elle vient d’essayer et
crée la version sur GitHub. `latest`, `1` et `1.2` suivent la version stable la plus
haute de leur série, les préversions ne gardent que leur tag complet. Une version
publiée n’est jamais remplacée. En cas d’échec, relance les tâches dans
**Actions → CI**.

Le dépôt et l’image sont publics. Après l’envoi, la CI vérifie que l’image se
télécharge sans compte. Sinon, elle s’arrête en te le signalant : rends le paquet
public dans ses réglages, puis relance la tâche.

| Dossier | Contenu |
| --- | --- |
| `internal/engine` | File d'attente, suivi, reprise, nettoyage, statistiques |
| `internal/debrid` | Ce que le moteur attend d'un débrideur |
| `internal/debridlink` | Client de l'API Debrid-Link v2 |
| `internal/torbox` | Client de l'API TorBox v1, torrents et Usenet |
| `internal/alldebrid` | Client de l'API AllDebrid v4 et v4.1 |
| `internal/realdebrid` | Client de l'API Real-Debrid 1.0 |
| `internal/premiumize` | Client des transferts Premiumize |
| `internal/fakedebrid` | Faux débrideurs pour les tests et la démo |
| `internal/aria2` | Lancement et pilotage d'aria2 |
| `internal/arr` | Radarr, Sonarr, Lidarr, Readarr, Whisparr et Prowlarr |
| `internal/server` | API qBittorrent et SABnzbd émulées, API de l'interface |
| `web` | Interface en React et TypeScript |
