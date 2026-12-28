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

Le lanceur vise http://localhost:8585. Si tu limites l’écoute à une autre
adresse, ouvre-la toi-même. `./run.sh --demo` lance l’interface avec un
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
(par défaut, `1000` pour les deux). Crée les dossiers avec ce compte, sinon
Docker les crée au nom de root :

```bash
mkdir -p data/downloads data/movies data/tv
```

```bash
docker compose up -d --wait --wait-timeout 90
```

Pour sauvegarder ou restaurer, arrête Conveyarr et garde ensemble `/config`
(réglages et file) et `/data/downloads`, y compris son dossier caché
`.incomplete`. Un transfert en attente d’import dont tous les fichiers ont
disparu passe en échec au redémarrage.

Pour mettre à jour Conveyarr seul :

```bash
docker compose pull conveyarr
```

```bash
docker compose up -d --no-deps --wait --wait-timeout 90 conveyarr
```

Compose attend que l'interface réponde sur `/health`. Cette sonde ne vérifie
pas Debrid-Link. En cas d'échec, consulte `docker compose ps` et
`docker compose logs conveyarr`.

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

- **Retirer sans les fichiers** conserve aussi les épisodes terminés d’une saison
  en cours dans `.incomplete`. Le journal indique le dossier. Même si tu demandes
  l’effacement, Conveyarr garde les fichiers qu’il ne peut pas identifier.
- **Reprise** — En cas d’échec, clique sur « Réessayer » pour garder les fichiers
  déjà reçus. Le journal signale les dossiers conservés sans transfert connu.
  Après une panne de courant, vérifie aussi les données sur disque.
- **Doublons** — Rajouter un torrent dans sa catégorie ne change rien.
  Une application peut reprendre un ajout manuel sans suivi. Si une autre
  application le suit déjà, Conveyarr refuse le nouvel ajout.
- **Catégories** — Évite `\`, `//` et les noms qui commencent ou finissent par
  `/`. Conveyarr choisit le dossier et ajoute un suffixe si deux noms donnent
  le même chemin. Pour supprimer une catégorie, vide-la d’abord.
- **Réglages qBittorrent** — Même un fichier seul a son dossier. Le démarrage
  forcé respecte la file d’attente. L’ordre des morceaux et les changements
  de limites de partage après l’ajout restent sans effet.
- **Progression** — Radarr et Sonarr affichent les octets reçus sur ton serveur.
  Pour suivre aussi le téléchargement sur Debrid-Link, ouvre Conveyarr.
  Les fichiers ignorés restent dans la liste avec une priorité zéro.
- **Torrents v2** — Conveyarr les transmet à Debrid-Link, qui ne précise pas
  si sa seedbox accepte les torrents exclusivement v2.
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
  Pour le servir sous `/conveyarr/`, redirige `/conveyarr` vers `/conveyarr/`
  et retire le préfixe avant de transmettre chaque requête à Conveyarr.
  Si tes applications passent par ce proxy, indique aussi le préfixe dans
  l’adresse de Conveyarr dans les réglages.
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

Pour publier une version, crée-la dans la page Releases de GitHub avec un nouveau
tag comme `v1.2.3` ou `v1.2.3-rc.1`, ou pousse ce tag : GitHub lance les tests,
puis publie l'image. `latest`, `1` et `1.2` suivent la version stable la plus haute
de leur série, les préversions ne gardent que leur tag complet. En cas d'échec,
relance les tâches dans **Actions → Publication** : créer une version sur un tag
qui existe déjà ne relance rien.

| Dossier | Contenu |
| --- | --- |
| `internal/engine` | File d'attente, suivi, reprise, nettoyage |
| `internal/debridlink` | Client de l'API Debrid-Link v2 |
| `internal/aria2` | Lancement et pilotage d'aria2 |
| `internal/arr` | Radarr, Sonarr et Prowlarr |
| `internal/server` | API qBittorrent émulée et API de l'interface |
| `web` | Interface en React et TypeScript |
