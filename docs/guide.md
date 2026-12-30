# Guide de Conveyarr

Tout ce que le [README](../README.md) ne détaille pas : installation, variables,
débrideurs, applications, streaming, partage, alertes et cas particuliers.

## Installer avec Docker

L'image est publiée sur `ghcr.io/itsmariusbc/conveyarr`, pour les processeurs
Intel, AMD et ARM en 64 bits. [`docker-compose.yml`](../docker-compose.yml) installe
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

1. Crée ton compte. La mise en route s’ouvre ensuite.
2. Suis ses trois étapes : ton [débrideur](#débrideurs), tes
   [applications](#applications), puis le dossier partagé. Conveyarr vérifie
   chacune et te dit quoi corriger. Si tu t’arrêtes avant la fin, la page
   « Transferts » te propose de reprendre.
3. Sur le réseau Compose, indique par exemple `http://radarr:7878` pour Radarr
   et `http://conveyarr:8585` pour l'adresse de Conveyarr vue par tes applications.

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

La même règle vaut pour Lidarr, Readarr et Whisparr. La mise en route demande à
chaque application si elle voit un fichier de test. Si ce n’est pas le cas, elle
te donne la ligne `volumes` à corriger.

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
| `CONVEYARR_RESET_LOGIN` | | Mettre `1` pour recréer un compte après un mot de passe perdu, puis retirer. Oublie aussi le compte OIDC lié |
| `CONVEYARR_DEBUG` | | Mettre `1` pour un journal détaillé |

La sonde Docker `conveyarr healthcheck` interroge `/health` sur l’adresse
d’écoute. Si aria2 reste indisponible pendant 45 secondes, elle échoue
jusqu’à son retour. Si aria2 refuse de nouvelles limites, Conveyarr te le
signale dans les réglages et réessaie automatiquement.

À l’arrêt, Conveyarr attend la fin des requêtes puis sauvegarde la progression.
Si l’arrêt dépasse neuf secondes, le programme quitte avec une erreur.

## Débrideurs

Dans Réglages, « Débrideur », choisis ton service et colle sa clé API. Conveyarr
vérifie la clé avant de l’utiliser ou de remplacer celle que tu as déjà
enregistrée. « Plusieurs services » en combine au moins deux, avec une clé pour
chacun.

| Service | Clé API | Partage réglable | Cache affiché dans Recherche | Usenet | Liens d’hébergeurs |
| --- | --- | --- | --- | --- | --- |
| Debrid-Link | [Ouvrir](https://debrid-link.com/webapp/apikey) | oui | non | non | oui |
| TorBox | [Ouvrir](https://torbox.app/settings) | oui | oui | oui | oui |
| AllDebrid | [Ouvrir](https://alldebrid.com/apikeys) | non | non | non | non |
| Real-Debrid | [Ouvrir](https://real-debrid.com/apitoken) | non | non | non | non |
| Premiumize | [Ouvrir](https://www.premiumize.me/account) | non | oui | non | non |

- **AllDebrid** : il peut te demander de confirmer une nouvelle adresse IP sur ton
  compte. Confirme-la, puis réessaie.
- **Real-Debrid** : utilise ton compte depuis une seule adresse IP publique à la
  fois. Conveyarr et aria2 doivent avoir la même. N’ouvre un lien direct que si
  ton navigateur l’a aussi. Si Real-Debrid regroupe les fichiers dans une
  archive, Conveyarr réessaie avec les vidéos et leurs sous-titres. Si l’archive
  revient, choisis un seul fichier ou une autre version.
- **Premiumize** : un torrent déjà présent sur ton compte est repris si Conveyarr
  l’identifie avec certitude. Il reste ensuite sur ton compte. Retirer un
  transfert n’efface que sa ligne, les fichiers restent dans ton espace Premiumize.
- **Débit** : « Tester » mesure la vitesse entre un service et ton serveur. Il faut
  un torrent déjà terminé sur ce compte. Le test télécharge au plus 100 Mo ou
  pendant dix secondes. Il ne garde rien, mais il compte dans ton quota. Si le test
  est lent aussi, la lenteur vient du service ou de ta connexion. Sinon, regarde
  ton disque, la limite de vitesse et le nombre de connexions.

## Applications

Dans Réglages, « Applications », ajoute celles que tu utilises avec leur adresse
et leur clé API. Donne une catégorie différente à chacune, puis clique sur
« Connecter ».

| Application | Contenu | Port habituel |
| --- | --- | --- |
| Radarr | Films | 7878 |
| Sonarr | Séries | 8989 |
| Lidarr | Musique | 8686 |
| Readarr | Livres et livres audio | 8787 |
| Whisparr 2 ou 3 | Vidéos pour adultes | 6969 |
| Prowlarr | Recherche | 9696 |

- **Reconfigurer** : si tu changes l’adresse de Conveyarr, clique sur
  « Reconfigurer » pour chaque application. Après un changement de catégorie,
  reconfigure l’application concernée. Les fichiers restent en place.
- **Prowlarr** : il sert à la recherche. Les autres applications n’importent pas
  les torrents qu’il envoie directement à Conveyarr.
- **Débrideur et cache par application** : la fenêtre de chaque application a son
  « Débrideur préféré », si tu en utilises plusieurs. « Seulement si déjà en
  cache » y remplace le réglage général pour cette application.
- **Recherche après un échec** : Radarr et Sonarr ne cherchent une autre version
  que si ce réglage est actif chez eux. S’il ne l’est pas, Conveyarr te propose
  « Activer la recherche ».
- **Usenet** : active « Usenet avec TorBox », puis clique sur « Reconfigurer » pour
  chaque application. Conveyarr y ajoute un client SABnzbd nommé « Conveyarr
  Usenet ». Tu peux aussi déposer un fichier `.nzb` dans Conveyarr, ou choisir un
  résultat « Usenet » dans Recherche. TorBox télécharge, répare et extrait, puis
  Conveyarr rapatrie les fichiers. Ces transferts ne se partagent pas. Si tu
  éteins Usenet, désactive aussi ce client dans tes applications.
- **Liens magnet** : « Activer » ouvre dans Conveyarr les magnets sur lesquels tu
  cliques. Le réglage vaut pour ce navigateur seulement. Il faut Chrome, Edge ou
  Firefox sur ordinateur, et une adresse en HTTPS ou `localhost`. Sinon, colle le
  magnet n’importe où dans Conveyarr.

## Regarder en streaming avec Jellyfin, Emby ou Plex

Une vidéo peut rester sur ton débrideur. Radarr, Sonarr ou Whisparr range alors un
petit fichier `.strm` dans ta médiathèque. Jellyfin et Emby s’en servent pour lire
la vidéo à travers Conveyarr.

Plex passe par un montage WebDAV : rclone affiche tes vidéos en ligne comme un
dossier de ton serveur. Suis [la page consacrée à Plex](plex.md), écrite pour Docker
sous Linux. rclone lit bien les vidéos, mais le montage et Plex n’ont pas encore été
essayés en vrai.

Pour Jellyfin et Emby :

1. Dans Réglages, « Téléchargement », vérifie « Adresse de Conveyarr pour Jellyfin
   et Emby ». Ton lecteur doit pouvoir l’ouvrir. Au départ, c’est celle que tu as
   donnée à tes applications : `http://conveyarr:8585` ne marche que sur le réseau
   Compose.
2. Choisis « En streaming » dans la fenêtre d’une application. Pour un seul titre,
   fais ce choix à l’ajout ou dans Recherche.

- **Sur ton serveur** : seules les vidéos restent en ligne. Les sous-titres et les
  autres fichiers du torrent arrivent sur ton disque.
- **Lecture** : elle passe par Conveyarr, qui doit rester allumé, et par la
  connexion de ton serveur.
- **Adresse secrète** : chaque fichier `.strm` contient l’adresse de sa vidéo.
  Toute personne qui l’a peut la lire sans mot de passe. Ne partage pas ces
  fichiers.
- **Changement d’adresse** : il ne modifie pas les fichiers `.strm` déjà importés.
- **Sur ton débrideur** : le torrent y reste tant que le titre est en streaming.
  S’il disparaît, Conveyarr l’ajoute de nouveau, une fois par jour au plus. S’il
  n’y arrive pas, le titre devient « Indisponible ».
- **Garder sur le disque** : le bouton « Streaming » de la page « Transferts »
  affiche tes titres. « Garder sur le disque » télécharge les vidéos, puis demande à
  l’application de les importer à la place des fichiers `.strm` ou des liens de
  Plex. Le streaming marche jusqu’à cet import.
- **Arrêter le streaming** : les fichiers `.strm` et les liens de Plex restent dans
  ta médiathèque, mais ne marchent plus.
- **Usenet** : ces fichiers vont toujours sur le disque.

## Bon à savoir

- **Retirer sans les fichiers** conserve aussi les épisodes terminés d’une saison
  en cours dans `.incomplete`. Le journal indique le dossier. Les morceaux
  inachevés sont effacés. Même si tu demandes
  l’effacement, Conveyarr garde les fichiers qu’il ne peut pas identifier.
- **Historique** : tu y retrouves les 500 derniers transferts retirés de la file,
  jour par jour. Si Radarr ou Sonarr ne répond pas au retrait, le transfert est
  marqué « À vérifier » : contrôle l’import dans l’application.
- **Trouver une autre version** : dans « Historique », ce bouton met en liste noire
  une version importée par Radarr ou Sonarr et en cherche une autre. Ton fichier
  reste en place jusqu’à l’arrivée du nouveau. Si rien n’est trouvé, tu le gardes.
- **Import bloqué** : si Radarr ou Sonarr n’importe pas un transfert terminé, ouvre
  son détail. « Importer quand même » exige que chaque fichier corresponde avec
  certitude à un film ou à un épisode. « Refuser et chercher ailleurs » supprime
  les fichiers, met la version en liste noire et relance la recherche. « Refuser un
  import bloqué après », dans Réglages, « Téléchargement », le fait à ta place après
  un délai. Il est à 0 au départ, donc désactivé.
- **Journal** : il garde les 500 dernières lignes, même après un redémarrage.
- **Diagnostic** : dans « Journal », « Télécharger un diagnostic » prépare un fichier
  texte à joindre à un signalement. Les clés, les adresses, ton identifiant et les
  noms y sont masqués.
- **Pause** : elle arrête le transfert vers ton serveur et l’import. Le débrideur
  continue de son côté.
- **Reprise** : rajouter un torrent en échec relance le transfert avec ses fichiers
  terminés. Un fichier inachevé qui a perdu son `.aria2` repart de zéro.
  Les dossiers sans transfert connu sont conservés et signalés dans le journal.
  Après une panne de courant, vérifie aussi les données sur disque.
- **Filtres de fichiers** : dans Réglages, « Téléchargement », tu peux exclure des
  extensions, n’en autoriser que certaines ou fixer une taille minimale par vidéo.
  Cette taille ne concerne pas les sous-titres. Une extension exclue le reste même
  si tu l’autorises. Avec la liste de départ, Readarr garde quand même les fichiers
  TXT, HTML et HTM.
- **Tout est exclu** : si tes réglages écartent tous les fichiers utiles d'un
  torrent, il échoue sans passer en liste noire. Corrige les filtres puis clique
  sur « Réessayer ». Les fichiers déjà rapatriés sont conservés.
- **Nouveaux torrents du compte** : « Télécharger les nouveaux torrents du compte »,
  éteint au départ, rapatrie ceux que tu ajoutes sur le site de ton débrideur. Tu
  choisis leur catégorie. Les torrents ajoutés avant l’activation sont ignorés, et
  ceux que tu retires dans Conveyarr ne reviennent pas.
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
  les torrents de la première page demandée (200 résultats), et les NZB si Usenet
  est actif. « Aucune source signalée » peut aussi vouloir dire que l’indexeur ne
  donne pas ce nombre. Relance la recherche après une heure ou si un résultat a
  expiré.
- **Cache** : « En cache chez … » s’affiche dans Recherche avec TorBox et
  Premiumize, qui répondent avant l’ajout. Conveyarr ne leur envoie que
  l’empreinte des torrents. « N’accepter que les torrents déjà en cache » refuse
  tous les autres. Pour le savoir, Conveyarr doit ajouter le torrent sur AllDebrid
  et Real-Debrid, puis il le retire s’il n’y est pas.
- **Liens d’hébergeurs** : colle-les dans la fenêtre d’ajout, un par ligne.
  Conveyarr indique quel service accepte chaque lien. Seuls TorBox et Debrid-Link
  en prennent, avec un mot de passe si besoin. Une adresse dont aucun service ne
  connaît le domaine est lue comme un fichier `.torrent`. Il faut un lien par
  fichier, pas un dossier. Si le quota de l’hébergeur est atteint, le transfert
  attend. L’application choisie importe le fichier si son nom permet de
  reconnaître le film ou l’épisode. Sinon, importe-le à la main depuis sa file.
  Un lien ne se partage pas.
- **Nettoyage de la seedbox** : Conveyarr ne retire que les torrents qu’il a
  ajoutés. Dans le doute, le torrent reste sur ton compte et le journal le signale.
- **Faire le ménage** : dans « Partage », ce bouton cherche les torrents que tes
  applications n’ont plus ou ont remplacés, même ajoutés ailleurs. Vérifie le motif
  de chaque ligne avant de confirmer. Conveyarr garde ceux qui sont protégés, ceux
  qu’il ne reconnaît pas et ceux d’un tracker privé dont la durée reste à vérifier.
  Les fichiers de ton serveur restent.
- **Partage** : il se règle avec Debrid-Link et TorBox seulement. Sur les autres
  services, Conveyarr retire ses transferts dès l’import. Tes fichiers sont
  importés sans attendre, mais chaque torrent ajouté par Conveyarr sur Debrid-Link
  ou TorBox y reste pendant 72 h après la fin de son téléchargement, puis il est
  retiré. Règle cette durée dans Réglages, « Partage »,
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

  | Action | Debrid-Link | TorBox | AllDebrid | Real-Debrid | Premiumize |
  |---|---|---|---|---|---|
  | Retirer, télécharger sur ton serveur, lien direct | oui | oui | oui | oui | oui |
  | Choisir la fin du partage | oui | oui | non | non | non |
  | Télécharger en ZIP | oui | oui | non | non | oui |
  | Arrêter l’envoi sans retirer le torrent | non | oui | non | non | non |
  | Choisir les fichiers avant que le débrideur les télécharge | oui | non | non | oui | non |
  | Chercher des pairs, reprendre, démarrer un torrent en file | non | oui | non | non | non |
  | Nom, étiquettes, protection contre l’expiration, export du `.torrent` | non | oui | non | non | non |

- **Statistiques** : elles commencent à l’installation de cette version et ne
  comptent que ce qui passe quand Conveyarr est allumé. Elles restent sur ton
  serveur, même après le retrait des transferts. Pour connaître l’envoi, Conveyarr
  relève les torrents de tes débrideurs toutes les dix minutes : un pic plus court
  n’apparaît pas.
- **Alertes dans « Journal »** : Conveyarr prévient quand un partage se termine,
  trois jours avant que TorBox supprime un torrent, à 90 % d’un quota de
  Debrid-Link et quand un compte n’accepte plus de torrent. Il prévient aussi sept
  jours puis un jour avant la fin d’un abonnement. Les 200 dernières restent.
- **Alertes ailleurs** : donne l’adresse d’un webhook Discord, d’un sujet ntfy ou
  d’un webhook qui accepte du JSON, puis choisis une par une celles qui partent.
  S’y ajoutent les étapes de chaque transfert et les problèmes à régler : clé
  refusée, disque plein, application muette depuis cinq minutes. Si tu avais déjà
  réglé cet envoi avec la version 1.0, coche « Fin d’abonnement » pour la recevoir.
- **Contenu des alertes** : le nom, l’affiche et les détails se masquent
  séparément, et l’aperçu montre le message exact. Ton application donne le titre et,
  si elle en a une, l’affiche ou la couverture, que Discord ou ntfy télécharge
  depuis un site public. Sans le nom, rien ne permet de reconnaître le titre.
- **Envoi des alertes** : elles partent une par une, au rythme que Discord accepte.
  Un envoi raté est retenté deux fois. L’adresse est un secret, Conveyarr ne la
  montre plus une fois enregistrée.
- **Torrents ajoutés ailleurs** : la page « Partage » les affiche aussi. Conveyarr
  ne les retire que si tu le demandes ou si tu leur choisis une fin.
- **Partager seulement** : cette option d’ajout envoie le torrent sur Debrid-Link ou
  TorBox sans rien télécharger sur ton serveur.
- **Choisir les fichiers** : le transfert attend ton choix. Avec TorBox, AllDebrid et
  Premiumize, tout le torrent arrive sur ton compte, seuls les fichiers choisis
  vont sur ton serveur.
- **Trackers privés** : ils ont leur propre durée minimale, 72 h au départ.
  Règle-la selon ce que ton tracker impose. La plus longue s’applique, y compris
  celle que Radarr ou Sonarr demande. Seul un fichier `.torrent` indique que le
  tracker est privé. Conveyarr essaie donc le fichier avant le magnet quand
  Prowlarr propose les deux.
- **Plusieurs débrideurs à la fois** : chaque nouveau torrent part sur le débrideur
  préféré de son application. Sans préférence, il part sur un service qui l’a en
  cache, sinon sur celui qui a le moins de téléchargements en cours. Un service à
  sa limite passe son tour.
- **Essais sur les autres débrideurs** : si un service refuse un torrent, ne répond
  pas ou n’avance plus, Conveyarr essaie chaque autre service une fois avant
  l’échec. « Réessayer » remet ces essais à zéro. Un refus pour atteinte aux droits
  ou fichier invalide dès l’ajout est définitif. Conveyarr ne change pas de service
  pour un tracker privé, ni si tu as choisi le débrideur toi-même.
- **Envoyer sur un autre débrideur** : le menu d’un transfert inachevé propose
  « Envoyer sur … ». Le transfert reste ensuite sur ce service. Pour un tracker
  privé, Conveyarr demande confirmation : le tracker peut voir deux adresses IP et
  suspendre ton compte.
- **Changement de débrideur ou de compte** : les transferts repartent avec les
  fichiers déjà rapatriés, et les torrents de l’ancien compte y restent. Une
  nouvelle clé du même compte ne change rien à la file. Conveyarr garde la clé
  de chaque débrideur : tu peux revenir au premier sans la ressaisir.
- **Torrent supprimé sur le site du débrideur** pendant un transfert :
  Conveyarr l'ajoute de nouveau et garde les fichiers déjà rapatriés.
- **Torrent refusé dès l’ajout** par le débrideur : il n’est pas mis en liste
  noire, mais Radarr et Sonarr ne peuvent pas le redemander pendant 1 h ou 24 h
  selon la raison. Un ajout depuis Conveyarr redemande toujours.
- **Limites des débrideurs** : les compteurs de Debrid-Link sous la file sont relevés
  toutes les dix minutes. Seuls les nouveaux torrents que Debrid-Link doit
  télécharger comptent dans ces quotas. Réglages, « Débrideur », montre aussi les
  torrents actifs de Real-Debrid et le quota utilisé de Premiumize. AllDebrid et
  TorBox n’ont pas de compteurs : Conveyarr n’en affiche pas et réessaie plus tard
  quand une limite est atteinte.
- **File d’attente de TorBox** : un torrent y attend une place selon ton
  abonnement, puis Conveyarr le suit automatiquement. Si tu utilises aussi un
  autre service et qu’il a de la place, le torrent y part au lieu d’attendre.
- **Pause des ajouts de TorBox** : TorBox peut suspendre les ajouts pendant un
  moment. L’heure de reprise s’affiche dans Réglages, « Débrideur ».
- **Tableau de bord** : un jeton créé dans Réglages, « Compte », donne un résumé en
  lecture seule à un outil comme Homepage. Ce résumé contient les noms des
  transferts en échec. Un [exemple est prêt à copier](api.md).
- **Nouvelles versions** : Conveyarr demande une fois par jour à GitHub s’il existe
  une nouvelle version, sans rien envoyer sur ton installation. « Signaler les
  nouvelles versions », dans Réglages, « Compte », permet de l’éteindre.
- **Accès depuis Internet** : place Conveyarr derrière un proxy en HTTPS.
  Renseigne son IP dans `CONVEYARR_TRUSTED_PROXY` et fais-lui remplacer
  `X-Forwarded-For` par l’IP du visiteur. Sinon tous les visiteurs du
  proxy partagent la même limite de dix essais en cinq minutes.
  Pour le servir sous `/conveyarr/`, redirige `/conveyarr` vers `/conveyarr/`
  et retire le préfixe avant de transmettre chaque requête à Conveyarr.
  Si tes applications passent par ce proxy, indique aussi le préfixe dans
  l’adresse de Conveyarr dans les réglages.
- **Connexion OIDC** : Authelia, Authentik, Keycloak, Pocket ID ou un autre
  fournisseur OpenID Connect peut remplacer la saisie du mot de passe. Déclare
  Conveyarr chez lui avec l’adresse de retour affichée dans Réglages, « Compte »,
  puis « Configurer ». Elle finit par `/api/oidc/callback` et dépend de l’adresse
  où tu ouvres Conveyarr : déclare-les toutes si tu en utilises plusieurs. Le
  fournisseur doit répondre à la même adresse pour ton navigateur et pour le
  conteneur. Avec Authentik, choisis une clé de signature (« Signing Key »).
  Seul le compte que tu lies peut entrer, pas les autres comptes du fournisseur.
  Ton mot de passe reste utilisable, même si le fournisseur est en panne.
- **Saison incomplète** : Conveyarr attend que Sonarr ait importé tous les
  épisodes demandés, et affiche ce qui bloque.
