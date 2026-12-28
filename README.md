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

Il te faut Go 1.27, Node 24 (les versions utilisées en CI) et aria2. Sur macOS :

```bash
brew install go node aria2
```

```bash
./run.sh
```

L'interface s'ouvre sur http://localhost:8585. `./run.sh --demo` la lance avec un
faux Debrid-Link et des fichiers vides, pour essayer sans compte : des magnets à
coller s'affichent dans le terminal. La démo utilise son propre aria2 et garde
ses réglages et ses téléchargements dans `demo/`, même si tu as défini d'autres
chemins dans ton environnement.

## Installer avec Docker

L'image est publiée sur `ghcr.io/itsmariusbc/conveyarr`, pour les processeurs
Intel, AMD et ARM en 64 bits. [`docker-compose.yml`](docker-compose.yml) installe
aussi Radarr, Sonarr et Prowlarr. Tu les as déjà ? Ajoute `x-commun` et le
service `conveyarr` à ton projet, sur le même réseau que tes applications.

Place-toi à côté du fichier Compose avec le compte qui gère tes médias.
Dans `.env`, donne à `PUID` la valeur de `id -u` et à `PGID` celle de `id -g`
(par défaut, `1000` pour les deux). Prépare les dossiers avant le premier lancement.

```bash
mkdir -p ./data/downloads ./data/movies ./data/tv
for d in ./data/downloads ./data/movies ./data/tv; do
  test -w "$d" && test -x "$d" || echo "Droits à corriger sur $d"
done
```

Une fois les droits vérifiés, lance les services avec une version récente de
Compose.

```bash
docker compose up -d --wait --wait-timeout 90
```

Pour mettre à jour Conveyarr seul, utilise ces deux commandes.

```bash
docker compose pull conveyarr
docker compose up -d --no-deps --wait --wait-timeout 90 conveyarr
```

Compose attend que l'interface réponde sur `/health`. Cette sonde ne vérifie
ni aria2 ni Debrid-Link. En cas d'échec, consulte `docker compose ps` et
`docker compose logs conveyarr`.

Ouvre ensuite http://adresse-du-serveur:8585 :

1. Crée ton compte.
2. Dans les réglages, colle ta
   [clé API Debrid-Link](https://debrid-link.com/webapp/apikey).
3. Ajoute Radarr, Sonarr et, si tu veux chercher depuis Conveyarr, Prowlarr.
   Sur le réseau Compose, indique par exemple `http://radarr:7878` pour Radarr
   et `http://conveyarr:8585` pour l'adresse de Conveyarr vue par tes applications.
   Clique sur « Connecter » pour chacune.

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

Pour déplacer les données sur l'hôte, change la partie à gauche de `:` dans
`volumes` (par exemple `/srv/medias:/data`). Sauvegarde `./config/conveyarr`,
qui contient la base et les réglages. Si tu changes les chemins internes,
adapte aussi les montages, les chemins partagés et tes sauvegardes.

Utilise les mêmes `PUID` et `PGID` pour les trois services. Si tu les changes,
arrête les services et donne au nouveau compte les droits d'écriture sur les
téléchargements, fichiers en cours compris
(`sudo chown -R 1140:1141 ./data/downloads` pour le compte `1140:1141`).
Vérifie aussi les droits sur les médiathèques. Avec `user:` ou `--user`, prépare
toi-même les droits sur `/config` et `/data/downloads` avant le démarrage.

## Variables d'environnement

L'exemple lit `PUID`, `PGID`, `UMASK`, `TZ` (Europe/Paris) et `CONVEYARR_PORT`
dans ton shell ou dans `.env`. Le port choisi s'applique à l'hôte et au
conteneur. Ajoute les autres variables à `environment` du service `conveyarr`.
Pour une seconde installation, utilise un autre nom de projet (`docker compose -p`),
des dossiers distincts et d'autres ports hôtes pour chaque service.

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

Pour publier, pousse un tag à la fois, par exemple `v1.2.3` ou `v1.2.3-rc.1`
(SemVer sans métadonnées `+…`, 128 caractères au plus après le `v`). GitHub
lance les tests, publie l'image puis crée la version. Les préversions gardent
leur tag complet. `latest`, `1` et `1.2` suivent chacun la version stable la
plus haute de leur série.

Créer une version GitHub sur un tag existant ne relance rien. En cas d'échec,
relance les tâches en échec dans **Actions → Publication**. Les images de base,
paquets système et actions peuvent évoluer entre deux constructions du même tag.

| Dossier | Contenu |
| --- | --- |
| `internal/engine` | File d'attente, suivi, reprise, nettoyage |
| `internal/debridlink` | Client de l'API Debrid-Link v2 |
| `internal/aria2` | Lancement et pilotage d'aria2 |
| `internal/arr` | Radarr, Sonarr et Prowlarr |
| `internal/server` | API qBittorrent émulée et API de l'interface |
| `web` | Interface en React et TypeScript |
