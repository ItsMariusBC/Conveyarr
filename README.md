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
- **Nouvelle recherche** en cas de torrent invalide ou sans progression.
  Seul le temps de suivi réussi compte. Une panne de Debrid-Link ne fait
  pas passer le torrent en liste noire.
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
- **Reprise** : rajouter un torrent en échec relance le transfert avec ses fichiers.
  Les dossiers sans transfert connu sont conservés et signalés dans le journal.
  Après une panne de courant, vérifie aussi les données sur disque.
- **Catégories** : Radarr et Sonarr refusent un nom qui contient `\` ou `//`, ou
  qui commence ou finit par `/`. Si deux noms donnent le même dossier, Conveyarr
  ajoute un suffixe.
- **Recherche** : Conveyarr interroge le premier Prowlarr configuré et affiche
  les torrents de la première page demandée (200 résultats). « Aucune source
  signalée » peut aussi vouloir dire que l’indexeur ne donne pas ce nombre.
  Relance la recherche après une heure ou si un résultat a expiré.
- Le **nettoyage de la seedbox** ne retire un torrent que si Debrid-Link
  confirme que Conveyarr l’a créé. Dans le doute, il reste sur ton compte
  et le journal te le signale. Cela vaut aussi pour les retraits prévus par
  les anciennes versions. Désactiver le nettoyage suspend les retraits.
- Si tu **changes de compte**, les transferts repartent avec les fichiers
  déjà rapatriés. Les torrents de l’ancien compte y restent. Renouveler la
  clé du même compte conserve la file.
- Le **délai de partage** demandé par Radarr ou Sonarr ne retarde pas l’import.
  Pour un tracker privé, Conveyarr applique aussi ton minimum (72 h par défaut)
  et garde la durée la plus longue. Le délai part de la fin confirmée du torrent
  entier sur Debrid-Link. Un torrent jamais terminé peut être retiré aussitôt.
  Conveyarr ne peut garantir ni le ratio ni le temps de partage effectif.
  Il reconnaît un tracker privé grâce au fichier `.torrent` et s’en souvient
  si tu rajoutes ensuite le même torrent par magnet.
- Si tu **supprimes le torrent sur Debrid-Link** pendant le transfert,
  Conveyarr le rajoute et garde les fichiers déjà rapatriés.
- Après un **refus de Debrid-Link**, Conveyarr écarte le même torrent pendant
  1 h si l’ajout a échoué ou 24 h si le fichier est invalide, trop gros ou
  interdit. Ce délai survit au redémarrage et vaut pour toute demande via
  l’API qBittorrent, même un choix manuel dans Radarr ou Sonarr. Pour réessayer
  tout de suite, ajoute le torrent depuis Conveyarr.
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
