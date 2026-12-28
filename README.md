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

Le lanceur vise http://localhost:8585. Si tu limites l’écoute à une autre
adresse, ouvre-la toi-même. `./run.sh --demo` lance l’interface avec un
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

Tout l'état est dans `/config` : c'est le seul dossier à sauvegarder.

Ouvre http://localhost:8585 ou utilise l’adresse IP privée du serveur,
par exemple http://192.168.1.10:8585. Pour la création du compte, y compris
après une réinitialisation, connecte-toi directement, sans proxy. Garde le
port sur un réseau de confiance tant que le compte n’existe pas. Toute
personne qui y a accès depuis ce réseau peut le créer.

1. Crée ton compte.
2. Dans les réglages, colle ta
   [clé API Debrid-Link](https://debrid-link.com/webapp/apikey). Conveyarr
   vérifie la clé avant de remplacer celle que tu as déjà enregistrée.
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
| `CONVEYARR_BIND` | toutes | Adresse d'écoute, par exemple `127.0.0.1` ou `::1` |
| `CONVEYARR_TRUSTED_PROXY` | | Adresse IP du seul proxy autorisé à indiquer l’adresse des visiteurs |
| `CONVEYARR_CONFIG` | `/config` | Réglages et état |
| `CONVEYARR_DOWNLOADS` | `/data/downloads` | Téléchargements |
| `DEBRIDLINK_API_KEY` | | Clé utilisée si aucune n'est enregistrée |
| `ARIA2_RPC_URL`, `ARIA2_RPC_SECRET` | | Utiliser un aria2 existant au lieu de celui fourni. Il doit voir le même dossier, au même chemin. Conveyarr lui impose ses limites de vitesse et de téléchargements simultanés |
| `CONVEYARR_RESET_LOGIN` | | Mettre `1` pour recréer un compte après un mot de passe perdu, puis retirer |
| `CONVEYARR_DEBUG` | | Mettre `1` pour un journal détaillé |

La sonde Docker `conveyarr healthcheck` interroge `/health` sur l’adresse
d’écoute. Si aria2 reste indisponible pendant 45 secondes, elle échoue
jusqu’à son retour. Si aria2 refuse de nouvelles limites, Conveyarr te le
signale dans les réglages et réessaie automatiquement.

À l’arrêt, Conveyarr attend la fin des requêtes puis sauvegarde la progression.
Si l’arrêt dépasse neuf secondes, le programme quitte avec une erreur.

## Bon à savoir

- **Recherche** : Conveyarr interroge le premier Prowlarr configuré et affiche
  les torrents de la première page demandée (200 résultats). « Aucune source
  signalée » peut aussi vouloir dire que l’indexeur ne donne pas ce nombre.
  Relance la recherche après une heure ou si un résultat a expiré.
- **Trackers privés** : tes fichiers sont importés sans attendre, mais le torrent
  reste partagé sur Debrid-Link pendant 72 h avant d'être retiré. Règle cette
  durée selon ce que ton tracker impose. Elle ne s'applique qu'aux fichiers
  `.torrent` marqués privés. Conveyarr essaie donc le fichier avant le magnet
  quand Prowlarr propose les deux.
- **Torrent supprimé sur le site de Debrid-Link** pendant un transfert :
  Conveyarr l'ajoute de nouveau et garde les fichiers déjà rapatriés.
- **Release refusée** par Debrid-Link : les recherches automatiques de Radarr et
  Sonarr l'ignorent pendant 1 h ou 24 h selon la raison. Un ajout à la main
  redemande toujours.
- **Limites de Debrid-Link** : les compteurs en haut des transferts sont relevés
  toutes les dix minutes. Seuls les nouveaux torrents que Debrid-Link doit
  télécharger comptent dans ces quotas.
- **Accès depuis Internet** : place Conveyarr derrière un proxy en HTTPS.
  Renseigne son IP dans `CONVEYARR_TRUSTED_PROXY` et fais-lui remplacer
  `X-Forwarded-For` par l’IP du visiteur. Sinon tous les visiteurs du
  proxy partagent la même limite de dix essais en cinq minutes.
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
