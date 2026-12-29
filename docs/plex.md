# Lire les titres en streaming dans Plex

Plex suit les liens symboliques que Radarr et Sonarr importent dans ta
médiathèque. Leur cible est une vidéo sur le montage WebDAV de Conveyarr.
Seul rclone monte ce dossier. Conveyarr ne lance rien et garde ses droits
habituels. La lecture a été essayée avec un vrai Plex et un vrai rclone, mais pas
encore le partage du montage entre conteneurs décrit plus bas.

**Si le montage disparaît, Radarr ou Sonarr peut croire les vidéos supprimées
et les télécharger à nouveau.** Arrête Radarr, Sonarr et Plex avant toute
intervention sur rclone ou la révocation de son accès. Garde une sauvegarde
des réglages et de la base de Conveyarr, qui contient les identifiants des
titres.

## Préparer l’hôte

Cet exemple utilise Docker Engine sous Linux avec FUSE et Docker Compose.
La [propagation des montages](https://docs.docker.com/engine/storage/bind-mounts/#configure-bind-propagation)
ne fonctionne pas sous Docker Desktop. Vérifie que `/dev/fuse` existe.

Place-toi dans le dossier du projet. Renseigne `PUID` et `PGID` dans `.env`
comme dans le [guide](guide.md). Crée un parent réservé au montage, en dehors
de la médiathèque.

```bash
mkdir -p data/{downloads,movies,tv} config/{conveyarr,rclone,radarr,sonarr,plex} cache montages/plex
chmod 700 config/rclone
sudo mount --bind "$PWD/montages" "$PWD/montages"
sudo mount --make-rshared "$PWD/montages"
findmnt -o TARGET,PROPAGATION "$PWD/montages"
```

Tu dois voir `shared`. Rétablis ce montage au démarrage de l’hôte avant de
lancer le projet. Le conteneur rclone propage le montage à l’hôte avec
`rshared`. Les autres conteneurs le reçoivent avec `rslave`. Monte le
**parent** dans tous les conteneurs, avec le même chemin interne.

## Créer le projet

Il faut Conveyarr 1.0.1 ou plus récent. Pour une nouvelle installation, enregistre
ce fichier sous `compose.yaml`. Si tu as déjà un fichier Compose, garde-le.
Ajoutes-y le service `rclone`, les volumes `/mnt` et les `depends_on`, puis
retire `restart` : il relancerait les applications sans attendre le montage.

Seul le [conteneur rclone](https://rclone.org/install/#docker)
a besoin de FUSE et de la capacité `SYS_ADMIN`. Si AppArmor bloque le montage,
adapte son profil pour ce conteneur.

```yaml
x-env: &env
  PUID: ${PUID:-1000}
  PGID: ${PGID:-1000}
  UMASK: "002"
  TZ: Europe/Paris

x-attendre: &attendre
  rclone:
    condition: service_healthy

services:
  conveyarr:
    image: ghcr.io/itsmariusbc/conveyarr:latest
    environment: *env
    ports:
      - "127.0.0.1:8585:8585"
    volumes:
      - ./config/conveyarr:/config
      - ./data:/data
      - ./montages:/mnt:ro,rslave

  rclone:
    image: rclone/rclone:latest
    depends_on:
      conveyarr:
        condition: service_healthy
    devices:
      - /dev/fuse:/dev/fuse
    cap_add: [SYS_ADMIN]
    volumes:
      - ./config/rclone:/config/rclone:ro
      - ./cache:/cache
      - ./montages:/mnt:rshared
    command:
      - mount
      - "conveyarr:"
      - /mnt/plex
      - --read-only
      - --allow-other
      - --dir-cache-time=10s
      - --poll-interval=0
      - --vfs-cache-mode=full
      - --cache-dir=/cache
      - --vfs-cache-max-size=20G
      - --vfs-cache-max-age=1h
    healthcheck:
      test: ["CMD-SHELL", "test -s /mnt/plex/.conveyarr && rclone cat conveyarr:.conveyarr --retries 1 --low-level-retries 1 | cmp - /mnt/plex/.conveyarr"]
      interval: 30s
      timeout: 10s
      retries: 3
      start_period: 15s

  radarr:
    image: lscr.io/linuxserver/radarr:latest
    environment: *env
    depends_on: *attendre
    ports:
      - "7878:7878"
    volumes:
      - ./config/radarr:/config
      - ./data:/data
      - ./montages:/mnt:ro,rslave

  sonarr:
    image: lscr.io/linuxserver/sonarr:latest
    environment: *env
    depends_on: *attendre
    ports:
      - "8989:8989"
    volumes:
      - ./config/sonarr:/config
      - ./data:/data
      - ./montages:/mnt:ro,rslave

  plex:
    image: lscr.io/linuxserver/plex:latest
    environment:
      <<: *env
      VERSION: docker
    depends_on: *attendre
    ports:
      - "32400:32400"
    volumes:
      - ./config/plex:/config
      - ./data:/data:ro
      - ./montages:/mnt:ro,rslave
```

## Activer l’accès et vérifier les chemins

1. Lance `docker compose up -d --wait conveyarr`. Sur l’hôte, ouvre
   http://localhost:8585. Dans **Réglages → Téléchargement → Streaming**,
   active **WebDAV pour Plex**. Choisis ton identifiant et copie le mot de
   passe maintenant. Tu ne pourras plus l’afficher.
2. Configure [WebDAV dans rclone](https://rclone.org/webdav/) avec cette
   commande interactive. Elle évite de placer le mot de passe dans le fichier
   Compose ou dans l’historique de ton terminal.

   ```bash
   docker run --rm -it --user "$(id -u):$(id -g)" \
     -v "$PWD/config/rclone:/config/rclone" rclone/rclone config
   ```

   Crée un accès nommé `conveyarr` de type `webdav`. Indique
   `http://conveyarr:8585/webdav/`, choisis `other` comme fournisseur et saisis
   l’identifiant et le mot de passe WebDAV. Garde `rclone.conf` privé, le
   masquage du mot de passe est réversible. L’exemple utilise le réseau privé
   du projet. Si la connexion sort de ce réseau, utilise HTTPS.
3. Lance `docker compose up -d --wait rclone`. Dans Conveyarr, indique
   `/mnt/plex` comme **Dossier du montage** puis clique sur **Vérifier et
   enregistrer**. Conveyarr lit son fichier témoin, même si tu n’as encore
   aucun titre. Un dossier vide ou le montage d’une autre instance ne suffit pas.
4. Lance `docker compose up -d --wait`. Vérifie que chaque application voit
   le même témoin, puis connecte Radarr et Sonarr comme dans le guide.

   ```bash
   for service in conveyarr radarr sonarr plex
   do
     docker compose exec -T "$service" test -s /mnt/plex/.conveyarr || echo "$service ne voit pas le montage"
   done
   ```

5. Dans **Réglages → Applications**, modifie Radarr ou Sonarr et choisis
   **En streaming → Plex**. Tu peux aussi choisir le lecteur pour un seul
   ajout ou une recherche. Le choix par défaut reste le fichier `.strm` pour
   Jellyfin et Emby. Le réglage s’applique aux prochains ajouts.
6. Choisis `/data/movies` dans Radarr et `/data/tv` dans Sonarr. Dans Plex,
   ajoute ces deux bibliothèques. Après le premier import, vérifie le lien
   avec `ls -l` dans la bibliothèque et avance dans la vidéo dans Plex.
   Le nom du lien peut changer, sa cible doit rester sous `/mnt/plex`.

## Si un titre attend

Conveyarr vérifie que le montage répond et que les vidéos ont la taille
attendue avant de publier les liens. Il réessaie toutes les dix secondes.
Compare `docker compose exec rclone rclone lsl conveyarr:` au contenu de
`/mnt/plex` dans Conveyarr. Si l’un des conteneurs ne voit plus le montage,
arrête les trois applications et vérifie `docker compose ps`, la propagation
et les droits de lecture. Le titre qui attend n’est pas encore dans ces listes.

[Compose attend la sonde au démarrage](https://docs.docker.com/compose/how-tos/startup-order/).
Elle compare le témoin monté et celui du serveur WebDAV. Une panne ultérieure
ne met pas les applications en pause. Surveille la sonde et relance le projet
avec `docker compose up -d --wait` après réparation. Évite les redémarrages
automatiques indépendants qui sauteraient cette vérification.

Les [options de montage](https://rclone.org/commands/rclone_mount/) limitent
les accès. `--read-only` interdit les écritures et `--allow-other` autorise les
autres utilisateurs à lire les fichiers. `--dir-cache-time=10s` garde la liste
des titres pendant dix secondes, sans trop retarder les nouveaux. Lire cette
liste ne contacte pas le débrideur. `--vfs-cache-mode=full` conserve sur disque
les portions lues et évite de redemander les mêmes octets. Adapte les 20 Gio
à ton disque. Le cache peut dépasser cette limite pendant la lecture.

**Garder sur le disque** télécharge la vidéo et attend que l’application
confirme le remplacement du lien. **Arrêter le streaming** retire la cible
WebDAV. Les liens déjà importés restent dans la bibliothèque et les données
déjà en cache peuvent rester lisibles le temps de leur expiration.
