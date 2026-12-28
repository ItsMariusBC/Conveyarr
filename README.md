# Conveyarr

Conveyarr remplace qBittorrent pour Radarr, Sonarr et Prowlarr. Les torrents
passent par ton compte [Debrid-Link](https://debrid-link.com),
[TorBox](https://torbox.app) ou les deux à la fois, puis
[aria2](https://aria2.github.io) rapatrie les fichiers sur ton serveur avec
plusieurs connexions. Radarr et Sonarr importent chacun leurs téléchargements.

```
Radarr / Sonarr / Prowlarr ──▸ Conveyarr ──▸ Debrid-Link et/ou TorBox ──▸ aria2 ──▸ import
```

- **Rien à régler dans Radarr et Sonarr** : un clic sur « Connecter » y ajoute
  Conveyarr, qui vérifie aussi que le dossier est bien partagé.
- **Rapide** : un torrent déjà en cache démarre aussitôt. Pour une saison,
  chaque épisode est rapatrié dès qu'il est prêt, sans attendre les autres
  (TorBox attend la fin du torrent).
- **Se répare tout seul** : un torrent sans sources, refusé ou sans vidéo passe
  en liste noire dans Radarr ou Sonarr, qui peut alors chercher une autre
  version.
- **Deux débrideurs ensemble** : les torrents se répartissent entre tes deux
  comptes. Si l’un atteint sa limite ou ne répond plus, l’autre prend le relais.
- **Partage après le téléchargement** : les torrents restent sur ton débrideur
  pendant la durée de ton choix, 72 h au départ, ou jusqu’au ratio de ton choix.
- **Page « Partage »** : tous les torrents de tes comptes, leur ratio, leur envoi
  et leur fin de partage, avec les actions que chaque débrideur propose.
- **Statistiques** : ce que ton serveur a reçu et ce que tes débrideurs ont
  envoyé, sur 24 h comme sur plusieurs années, le trajet des fichiers jusqu’à tes
  applications, un calendrier de l’année et la vitesse en direct.
- **Alertes** : import, échec, partage terminé, compte presque plein, clé
  refusée… Choisis ce qui part vers Discord, ntfy ou un webhook, avec l’affiche du
  film et les détails de ton choix.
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
faux débrideur et des fichiers vides, pour essayer sans compte : des magnets à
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
`.incomplete`. Si tous les fichiers d’un transfert en attente d’import ont
disparu au redémarrage, Conveyarr interroge d’abord l’application associée
pour distinguer un import d’une perte.

Pour mettre à jour Conveyarr seul :

```bash
docker compose pull conveyarr
```

```bash
docker compose up -d --no-deps --wait --wait-timeout 90 conveyarr
```

Compose attend que l'interface réponde sur `/health`. Cette sonde ne vérifie
pas ton débrideur. En cas d'échec, consulte `docker compose ps` et
`docker compose logs conveyarr`.

Ouvre http://localhost:8585 ou utilise l’adresse IP privée du serveur,
par exemple http://192.168.1.10:8585. Pour la création du compte, y compris
après une réinitialisation, connecte-toi directement, sans proxy. Garde le
port sur un réseau de confiance tant que le compte n’existe pas. Toute
personne qui y a accès depuis ce réseau peut le créer.

1. Crée ton compte.
2. Dans les réglages, choisis ton débrideur et colle ta clé API
   [Debrid-Link](https://debrid-link.com/webapp/apikey) ou
   [TorBox](https://torbox.app/settings). « Les deux » demande une clé pour
   chacun. Conveyarr vérifie la clé avant de l’utiliser ou de remplacer celle
   que tu as déjà enregistrée.
3. Ajoute Radarr, Sonarr et, si tu veux chercher depuis Conveyarr, Prowlarr.
   Sur le réseau Compose, indique par exemple `http://radarr:7878` pour Radarr
   et `http://conveyarr:8585` pour l'adresse de Conveyarr vue par tes applications.
   Clique sur « Connecter » pour chacune. Si tu changes l’adresse de Conveyarr,
   clique sur « Reconfigurer » pour chaque application. Après un changement de
   catégorie, reconfigure l’application concernée. Les fichiers restent en place.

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
| `DEBRIDLINK_API_KEY` | | Clé Debrid-Link utilisée si aucune n'est enregistrée |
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
  en cours dans `.incomplete`. Le journal indique le dossier. Les morceaux
  inachevés sont effacés. Même si tu demandes
  l’effacement, Conveyarr garde les fichiers qu’il ne peut pas identifier.
- **Historique** : tu y retrouves les 500 derniers transferts retirés de la file,
  jour par jour. Si Radarr ou Sonarr ne répond pas au retrait, le transfert est
  marqué « À vérifier » : contrôle l’import dans l’application.
- **Journal** : il garde les 500 dernières lignes, même après un redémarrage.
- **Pause** : elle arrête le transfert vers ton serveur et l’import. Le débrideur
  continue de son côté.
- **Reprise** : rajouter un torrent en échec relance le transfert avec ses fichiers
  terminés. Un fichier inachevé qui a perdu son `.aria2` repart de zéro.
  Les dossiers sans transfert connu sont conservés et signalés dans le journal.
  Après une panne de courant, vérifie aussi les données sur disque.
- **Extensions exclues** : si tes réglages écartent la vidéo d'un torrent, il
  échoue sans passer en liste noire. Corrige les extensions puis clique sur
  « Réessayer ». Les fichiers déjà rapatriés sont conservés.
- **Doublons** : un torrent déjà suivi par une application est refusé à une autre.
  Une application peut en revanche reprendre un ajout fait à la main.
- **Catégories** : Radarr et Sonarr refusent un nom qui contient `\` ou `//`, ou
  qui commence ou finit par `/`. Si deux noms donnent le même dossier, Conveyarr
  ajoute un suffixe. Une catégorie encore utilisée ne peut pas être supprimée.
- **Options de qBittorrent sans effet** : disposition des fichiers (chaque torrent
  a son dossier), ordre des morceaux et démarrage forcé, qui respecte la file.
- **Progression** : Radarr et Sonarr affichent ce qui est arrivé sur ton serveur.
  Le téléchargement par le débrideur se suit dans Conveyarr.
- **Recherche** : Conveyarr interroge le premier Prowlarr configuré et affiche
  les torrents de la première page demandée (200 résultats). « Aucune source
  signalée » peut aussi vouloir dire que l’indexeur ne donne pas ce nombre.
  Relance la recherche après une heure ou si un résultat a expiré.
- **Nettoyage de la seedbox** : Conveyarr ne retire que les torrents qu’il a
  ajoutés. Dans le doute, le torrent reste sur ton compte et le journal le signale.
- **Partage** : tes fichiers sont importés sans attendre, mais chaque torrent
  ajouté par Conveyarr reste sur ton débrideur pendant 72 h après la fin de son
  téléchargement, puis il est retiré. Règle cette durée dans Réglages, « Partage »,
  ou mets 0 pour retirer les torrents publics juste après l’import. Tu peux
  aussi fixer un ratio qui met fin au partage plus tôt. La page « Partage »
  indique si le débrideur envoie vraiment chaque torrent : c’est lui qui décide,
  et il peut garder sans l’envoyer un torrent qu’il avait déjà en cache.
- **Faire de la place** : cette option de Réglages, « Partage », éteinte au départ,
  arrête le partage au meilleur ratio quand un transfert attend une place depuis
  15 secondes. Sur TorBox, l’envoi s’arrête et le torrent reste sur ton compte.
  Debrid-Link ne sait que supprimer : Conveyarr n’y retire que des torrents déjà
  importés, et seulement si le compteur de Debrid-Link montre que les partages
  occupent des places. Conveyarr ne touche ni aux torrents que tu as ajoutés
  toi-même, ni à ceux dont tu as choisi la fin, ni à ceux qui doivent encore
  rester pour un tracker privé, Radarr ou Sonarr. Si une place libérée n’a rien
  débloqué, il attend six heures avant d’en libérer une autre. Un quota du jour
  ou du mois ne se libère pas ainsi.
- **Fin du partage d’un torrent** : dans « Partage » ou dans les options d’ajout,
  choisis une durée, un ratio ou « Jamais ». Ce choix remplace les réglages pour
  ce torrent, y compris la durée minimale des trackers privés. Le ratio est
  vérifié toutes les dix minutes environ.
- **Actions sur le partage** : « Arrêter et retirer » supprime le torrent du
  compte, tes fichiers déjà téléchargés restent. Seul TorBox peut aussi arrêter
  l’envoi en gardant le torrent. Conveyarr ne peut pas relancer cet envoi.

  | Action | Debrid-Link | TorBox |
  |---|---|---|
  | Choisir la fin du partage, retirer | oui | oui |
  | Télécharger sur ton serveur, lien direct, ZIP | oui | oui |
  | Arrêter l’envoi sans retirer le torrent | non | oui |
  | Choisir les fichiers avant que le débrideur les télécharge | oui | non |
  | Chercher des pairs, reprendre, démarrer un torrent en file | non | oui |
  | Nom, étiquettes, protection contre l’expiration, export du `.torrent` | non | oui |

- **Statistiques** : elles commencent à l’installation de cette version et ne
  comptent que ce qui passe quand Conveyarr est allumé. Elles restent sur ton
  serveur, même après le retrait des transferts. Pour connaître l’envoi, Conveyarr
  relève les torrents de tes débrideurs toutes les dix minutes : un pic plus court
  n’apparaît pas.
- **Alertes dans « Journal »** : Conveyarr prévient quand un partage se termine,
  trois jours avant que TorBox supprime un torrent, à 90 % d’un quota de
  Debrid-Link et quand un compte n’accepte plus de torrent. Les 200 dernières
  restent.
- **Alertes ailleurs** : donne l’adresse d’un webhook Discord, d’un sujet ntfy ou
  d’un webhook qui accepte du JSON, puis choisis une par une celles qui partent.
  S’y ajoutent les étapes de chaque transfert et les problèmes à régler : clé
  refusée, disque plein, Radarr ou Sonarr muet depuis cinq minutes.
- **Contenu des alertes** : le nom, l’affiche et les détails se masquent
  séparément, et l’aperçu montre le message exact. Radarr et Sonarr donnent le
  titre et l’affiche, que Discord ou ntfy télécharge depuis un site public. Sans le
  nom, rien ne permet de reconnaître le film ou la série.
- **Envoi des alertes** : elles partent une par une, au rythme que Discord accepte.
  Un envoi raté est retenté deux fois. L’adresse est un secret, Conveyarr ne la
  montre plus une fois enregistrée.
- **Torrents ajoutés ailleurs** : la page « Partage » les affiche aussi. Conveyarr
  ne les retire que si tu le demandes ou si tu leur choisis une fin.
- **Partager seulement** : cette option d’ajout envoie le torrent sur ton
  débrideur sans rien télécharger sur ton serveur.
- **Choisir les fichiers** : le transfert attend ton choix. Avec TorBox, tout le
  torrent arrive sur ton compte, seuls les fichiers choisis vont sur ton serveur.
- **Trackers privés** : ils ont leur propre durée minimale, 72 h au départ.
  Règle-la selon ce que ton tracker impose. La plus longue s’applique, y compris
  celle que Radarr ou Sonarr demande. Seul un fichier `.torrent` indique que le
  tracker est privé. Conveyarr essaie donc le fichier avant le magnet quand
  Prowlarr propose les deux.
- **Deux débrideurs à la fois** : chaque nouveau torrent part sur le compte qui
  a le moins de téléchargements en cours. Il passe à l’autre si le premier est à
  sa limite, ne répond pas ou n’accepte pas ce torrent. Un refus pour atteinte
  aux droits ou fichier invalide est définitif, Conveyarr n’essaie pas l’autre.
  Un transfert en cours ne change de compte que si le sien ne donne plus de liens
  à cause d’une limite.
- **Changement de débrideur ou de compte** : les transferts repartent avec les
  fichiers déjà rapatriés, et les torrents de l’ancien compte y restent. Une
  nouvelle clé du même compte ne change rien à la file. Conveyarr garde la clé
  de chaque débrideur : tu peux revenir au premier sans la ressaisir.
- **Torrent supprimé sur le site du débrideur** pendant un transfert :
  Conveyarr l'ajoute de nouveau et garde les fichiers déjà rapatriés.
- **Torrent refusé dès l’ajout** par le débrideur : il n’est pas mis en liste
  noire, mais Radarr et Sonarr ne peuvent pas le redemander pendant 1 h ou 24 h
  selon la raison. Un ajout depuis Conveyarr redemande toujours.
- **Limites de Debrid-Link** : les compteurs sous la file sont relevés
  toutes les dix minutes. Seuls les nouveaux torrents que Debrid-Link doit
  télécharger comptent dans ces quotas. TorBox ne publie pas de compteurs :
  Conveyarr n’en affiche pas et réessaie plus tard quand une limite est atteinte.
- **File d’attente de TorBox** : un torrent y attend une place selon ton
  abonnement, puis Conveyarr le suit automatiquement. Si tu utilises aussi
  Debrid-Link et qu’il a de la place, le torrent y part au lieu d’attendre.
- **Accès depuis Internet** : place Conveyarr derrière un proxy en HTTPS.
  Renseigne son IP dans `CONVEYARR_TRUSTED_PROXY` et fais-lui remplacer
  `X-Forwarded-For` par l’IP du visiteur. Sinon tous les visiteurs du
  proxy partagent la même limite de dix essais en cinq minutes.
  Pour le servir sous `/conveyarr/`, redirige `/conveyarr` vers `/conveyarr/`
  et retire le préfixe avant de transmettre chaque requête à Conveyarr.
  Si tes applications passent par ce proxy, indique aussi le préfixe dans
  l’adresse de Conveyarr dans les réglages.
- **Saison incomplète** : Conveyarr attend que Sonarr ait importé tous les
  épisodes demandés, et affiche ce qui bloque.

## Développer

```bash
go test ./...
```

Les tests lancent un vrai `aria2c` et de faux services Debrid-Link et TorBox
(`internal/fakedebrid`). Pour l'interface, lance Conveyarr puis, dans `web` :

```bash
npm run dev
```

GitHub vérifie chaque pull request et chaque commit de `main`
([`ci.yml`](.github/workflows/ci.yml)) : style, secrets, failles, licences, tests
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

À la toute première publication, GitHub crée le paquet en privé et la CI s’arrête
en te le signalant : rends-le public dans ses réglages, puis relance la tâche.

| Dossier | Contenu |
| --- | --- |
| `internal/engine` | File d'attente, suivi, reprise, nettoyage, statistiques |
| `internal/debrid` | Ce que le moteur attend d'un débrideur |
| `internal/debridlink` | Client de l'API Debrid-Link v2 |
| `internal/torbox` | Client de l'API TorBox v1 |
| `internal/aria2` | Lancement et pilotage d'aria2 |
| `internal/arr` | Radarr, Sonarr et Prowlarr |
| `internal/server` | API qBittorrent émulée et API de l'interface |
| `web` | Interface en React et TypeScript |
