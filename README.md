# Conveyarr

Conveyarr remplace qBittorrent pour Radarr, Sonarr et Prowlarr. Les torrents
passent par ton compte [Debrid-Link](https://debrid-link.com), puis
[aria2](https://aria2.github.io) rapatrie les fichiers sur ton serveur avec
plusieurs connexions, et Radarr ou Sonarr les importe.

```
Radarr / Sonarr / Prowlarr ──▸ Conveyarr ──▸ Debrid-Link ──▸ aria2 ──▸ import
```

- **Rien à régler dans Radarr et Sonarr** : Conveyarr se déclare lui-même comme
  client de téléchargement, et vérifie que le dossier est bien partagé.
- **Rapide** : un torrent déjà en cache démarre aussitôt. Pour une saison,
  chaque épisode est rapatrié dès qu'il est prêt, sans attendre les autres.
- **Se répare tout seul** : un torrent refusé ou sans source passe en liste
  noire, et Radarr ou Sonarr cherche une autre version.
- **Prudent** : Conveyarr ne supprime jamais de ta seedbox un torrent qu'il n'a
  pas ajouté. Un téléchargement coupé reprend où il en était.

## Essayer sur ton ordinateur

Il faut Go, Node et aria2. Sur macOS :

```bash
brew install go node aria2
```

```bash
./run.sh
```

L'interface s'ouvre sur http://localhost:8585. `./run.sh --demo` la lance avec un
faux Debrid-Link et des fichiers vides, pour essayer sans compte : des magnets à
coller s'affichent dans le terminal.

## Installer avec Docker

L'image est publiée sur `ghcr.io/itsmariusbc/conveyarr`, pour les processeurs
Intel, AMD et ARM en 64 bits. [`docker-compose.yml`](docker-compose.yml) contient
un exemple complet.

```bash
docker compose up -d
```

Pour mettre à jour :

```bash
docker compose pull
```

```bash
docker compose up -d
```

Pour sauvegarder ou restaurer, arrête Conveyarr et garde ensemble `/config`
(réglages et file) et `/data/downloads`, y compris `.incomplete` et les
[fichiers de reprise d’aria2](https://aria2.github.io/manual/en/html/aria2c.html#control-file).
Au redémarrage, si des fichiers en attente d’import manquent ou ont changé,
vérifie le volume et la médiathèque avant de relancer le transfert. Une copie
sur un autre volume peut changer l’identité des fichiers.

Ouvre ensuite http://adresse-du-serveur:8585 :

1. Crée ton compte.
2. Dans les réglages, colle ta
   [clé API Debrid-Link](https://debrid-link.com/webapp/apikey).
3. Ajoute Radarr, Sonarr et, si tu veux chercher depuis Conveyarr, Prowlarr.
   Clique sur « Connecter » pour chacun.

### Le point important : le dossier partagé

Conveyarr, Radarr et Sonarr doivent voir les fichiers **au même chemin**. Le plus
simple est de monter le même dossier `/data` dans les trois, avec les
téléchargements et la médiathèque à l'intérieur :

```
/data
├── downloads   ← Conveyarr
├── movies      ← Radarr
└── tv          ← Sonarr
```

L'import est alors un simple déplacement, donc instantané. Donne aussi le même
`PUID` et le même `PGID` à tous les conteneurs.

## Variables d'environnement

| Variable | Par défaut (Docker) | Rôle |
| --- | --- | --- |
| `PUID`, `PGID`, `UMASK` | `1000`, `1000`, `002` | Propriétaire et droits des fichiers |
| `TZ` | | Fuseau horaire |
| `CONVEYARR_PORT` | `8585` | Port de l'interface |
| `CONVEYARR_BIND` | toutes | Adresse d'écoute |
| `CONVEYARR_CONFIG` | `/config` | Réglages et état |
| `CONVEYARR_DOWNLOADS` | `/data/downloads` | Téléchargements |
| `DEBRIDLINK_API_KEY` | | Clé utilisée si aucune n'est enregistrée |
| `ARIA2_RPC_URL`, `ARIA2_RPC_SECRET` | | Utiliser un aria2 existant au lieu de celui fourni. Il doit voir le même dossier, au même chemin. Conveyarr lui impose ses limites de vitesse et de téléchargements simultanés |
| `CONVEYARR_RESET_LOGIN` | | Mettre `1` pour recréer un compte après un mot de passe perdu, puis retirer |
| `CONVEYARR_DEBUG` | | Mettre `1` pour un journal détaillé |

## Bon à savoir

- **Retirer sans les fichiers** conserve aussi les épisodes terminés d’une saison
  en cours dans `.incomplete`. Le journal indique le dossier. Même si tu demandes
  l’effacement, Conveyarr garde les fichiers qu’il ne peut pas identifier.
- **Reprise** — Rajouter un torrent en échec relance le transfert avec ses fichiers.
  Les dossiers sans transfert connu sont conservés et signalés dans le journal.
  Après une panne de courant, vérifie aussi les données sur disque.
- **Catégories** — Choisis un nom sans `\`, sans `//` et sans `/` au début ou à la
  fin pour [Radarr](https://github.com/Radarr/Radarr/blob/develop/src/NzbDrone.Core/Download/Clients/QBittorrent/QBittorrentSettings.cs)
  et [Sonarr](https://github.com/Sonarr/Sonarr/blob/develop/src/NzbDrone.Core/Download/Clients/QBittorrent/QBittorrentSettings.cs).
  Si deux noms donnent le même dossier, Conveyarr ajoute un suffixe.
- **File** — Les transferts terminés restent en mémoire jusqu’au retrait.
  La base réutilise la place libérée sans réduire la taille du fichier.
- **Trackers privés** : tes fichiers sont importés sans attendre, mais le torrent
  reste partagé sur Debrid-Link pendant 72 h avant d'être retiré. Règle cette
  durée selon ce que ton tracker impose. Elle ne s'applique qu'aux fichiers
  `.torrent` marqués privés : un magnet ne dit pas s'il l'est.
- **Torrent supprimé sur le site de Debrid-Link** pendant un transfert :
  Conveyarr l'ajoute de nouveau et garde les fichiers déjà rapatriés.
- **Release refusée** par Debrid-Link : les recherches automatiques de Radarr et
  Sonarr l'ignorent pendant 1 h ou 24 h selon la raison. Un ajout à la main
  redemande toujours.
- **Limites de Debrid-Link** : le nombre de torrents et le volume par jour sont
  affichés en haut des transferts.
- **Accès depuis Internet** : place Conveyarr derrière un proxy en HTTPS.
- **Saison incomplète** : Sonarr laisse le téléchargement en attente tant que
  tous les épisodes annoncés n'ont pas été importés. La raison est affichée.

## Développer

```bash
go test ./...
```

Les tests lancent un vrai `aria2c` et un faux Debrid-Link
(`internal/fakedebrid`). Pour l'interface, lance Conveyarr puis, dans `web` :

```bash
npm run dev
```

Pour publier une version, crée-la dans la page Releases de GitHub avec un tag
comme `v1.2.3`, ou pousse ce tag : GitHub lance les tests, puis publie l'image.

| Dossier | Contenu |
| --- | --- |
| `internal/engine` | File d'attente, suivi, reprise, nettoyage |
| `internal/debridlink` | Client de l'API Debrid-Link v2 |
| `internal/aria2` | Lancement et pilotage d'aria2 |
| `internal/arr` | Radarr, Sonarr et Prowlarr |
| `internal/server` | API qBittorrent émulée et API de l'interface |
| `web` | Interface en React et TypeScript |
