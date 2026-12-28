<div align="center">

<img src="web/public/icon.svg" width="104" alt="Logo de Conveyarr">

# Conveyarr

**Radarr et Sonarr téléchargent avec ton débrideur, sans qBittorrent.**

[![Version](https://img.shields.io/github/v/release/ItsMariusBC/Conveyarr?label=version&color=f4772e)](https://github.com/ItsMariusBC/Conveyarr/releases/latest)
[![CI](https://github.com/ItsMariusBC/Conveyarr/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/ItsMariusBC/Conveyarr/actions/workflows/ci.yml)
[![Image Docker](https://img.shields.io/badge/ghcr.io-amd64%20%7C%20arm64-17212b?logo=docker&logoColor=white)](https://github.com/ItsMariusBC/Conveyarr/pkgs/container/conveyarr)

[🚀 Installer](#-installer) · [✨ Fonctions](#-ce-que-conveyarr-fait-pour-toi) · [❓ Questions](#-questions-fréquentes) · [📖 Guide complet](docs/guide.md)

<br>

<img src="docs/images/transferts.png" alt="La page Transferts : huit films et séries en cours de téléchargement, en pause ou importés">

</div>

## 👋 C'est quoi ?

Conveyarr prend la place de qBittorrent dans ton installation. Radarr, Sonarr et Prowlarr s'en servent comme d'habitude, mais les torrents passent par ton compte [Debrid-Link](https://debrid-link.com), [TorBox](https://torbox.app), ou les deux.

1. 🎬 **Radarr ou Sonarr** demande un film ou un épisode.
2. ☁️ **Ton débrideur** télécharge le torrent à ta place.
3. ⚡ **Conveyarr** rapatrie les fichiers sur ton serveur, avec plusieurs connexions.
4. 📚 **Radarr ou Sonarr** les range dans ta médiathèque.

## ✨ Ce que Conveyarr fait pour toi

- 🔌 **Se branche en un clic.** « Connecter » règle Radarr et Sonarr à ta place et vérifie que le dossier est bien partagé.
- 🤝 **Utilise deux débrideurs ensemble.** Si l'un atteint sa limite ou ne répond plus, l'autre prend le relais.
- 🌱 **Continue le partage.** Tes torrents restent sur ton débrideur après l'import, pendant la durée ou jusqu'au ratio de ton choix.
- 🩹 **Écarte les torrents morts.** Sans sources, refusés ou sans vidéo, ils passent en liste noire dans Radarr ou Sonarr.
- 🔔 **Te prévient** sur Discord, ntfy ou un webhook, avec l'affiche du film. Tu choisis chaque alerte.
- 📊 **Montre tout.** Ce que ton serveur a reçu, ce que tes débrideurs ont envoyé, et l'historique de chaque transfert.
- 🔎 **Cherche avec Prowlarr**, ou ajoute toi-même un magnet ou un fichier `.torrent`.
- 🛟 **Reprend après une coupure** là où il en était, même après un redémarrage.

## 📸 En images

<table>
  <tr>
    <td width="50%"><img src="docs/images/statistiques.png" alt="La page Statistiques sur 30 jours"><br><div align="center">📊 <b>Statistiques</b>, de 24 h à plusieurs années</div></td>
    <td width="50%"><img src="docs/images/partage.png" alt="La page Partage avec le ratio de chaque torrent"><br><div align="center">🌱 <b>Partage</b>, torrent par torrent</div></td>
  </tr>
  <tr>
    <td width="50%"><img src="docs/images/alertes.png" alt="Les réglages des alertes avec l'aperçu d'un message Discord"><br><div align="center">🔔 <b>Alertes</b>, avec l'aperçu du message</div></td>
    <td width="50%"><img src="docs/images/historique.png" alt="La page Historique, jour par jour"><br><div align="center">🕘 <b>Historique</b>, jour par jour</div></td>
  </tr>
</table>

<div align="center"><sub>Données de démonstration, avec des films libres.</sub></div>

## 🚀 Installer

Il te faut **Docker** et un compte **Debrid-Link** ou **TorBox** qui accepte les torrents. L'image fonctionne sur les processeurs Intel, AMD et ARM en 64 bits.

> [!NOTE]
> Tu as déjà Radarr et Sonarr ? Ajoute seulement Conveyarr à ton installation : [voir le guide](docs/guide.md#installer-avec-docker).

**1. Prépare un dossier vide**, avec le compte qui gère tes médias :

```bash
curl -O https://raw.githubusercontent.com/ItsMariusBC/Conveyarr/main/docker-compose.yml
printf 'PUID=%s\nPGID=%s\n' "$(id -u)" "$(id -g)" > .env
mkdir -p data/downloads data/movies data/tv
```

**2. Lance Conveyarr**, avec Radarr, Sonarr et Prowlarr :

```bash
docker compose up -d
```

**3. Ouvre http://localhost:8585**, ou l'adresse locale de ton serveur, puis :

1. 👤 Crée ton compte.
2. 🔑 Colle ta clé API [Debrid-Link](https://debrid-link.com/webapp/apikey) ou [TorBox](https://torbox.app/settings) dans les réglages.
3. 🔌 Ajoute Radarr et Sonarr avec leur clé API, que tu trouves dans leurs réglages (Settings, General), puis clique sur « Connecter ». Avec ce fichier Compose, leurs adresses sont `http://radarr:7878` et `http://sonarr:8989`, et celle de Conveyarr `http://conveyarr:8585`.
4. 📁 Choisis `/data/movies` comme dossier racine dans Radarr et `/data/tv` dans Sonarr.

> [!IMPORTANT]
> - Crée ton compte tout de suite : tant qu'il n'existe pas, toute personne qui atteint la page peut le créer.
> - Conveyarr, Radarr et Sonarr doivent voir les fichiers **au même chemin**. Le fichier Compose s'en charge avec le dossier `/data`.

### 🔄 Mettre à jour

```bash
docker compose pull conveyarr
docker compose up -d conveyarr
```

## ❓ Questions fréquentes

<details>
<summary><b>Mes torrents restent-ils en partage ?</b></summary><br>

Oui, 72 h au départ. Tu changes cette durée ou tu fixes un ratio dans Réglages, « Partage ». C'est ton débrideur qui envoie les données, et la page Partage montre ce qu'il envoie vraiment. Les trackers privés ont leur propre durée minimale.
</details>

<details>
<summary><b>Conveyarr peut-il supprimer mes torrents ?</b></summary><br>

De lui-même, il ne retire que ceux qu'il a ajoutés, une fois leur partage terminé. Ceux que tu as ajoutés ailleurs restent, sauf si tu demandes leur retrait ou si tu leur choisis une fin.
</details>

<details>
<summary><b>Je peux l'utiliser sans Radarr ni Sonarr ?</b></summary><br>

Oui. Ajoute un magnet ou un fichier `.torrent` avec le bouton « Ajouter », ou cherche avec Prowlarr.
</details>

<details>
<summary><b>J'ai perdu mon mot de passe</b></summary><br>

Ajoute `CONVEYARR_RESET_LOGIN: 1` à la partie `environment` de Conveyarr, relance-le, recrée ton compte, puis retire cette ligne.
</details>

<details>
<summary><b>Que dois-je sauvegarder ?</b></summary><br>

Arrête Conveyarr, puis garde ensemble `config/conveyarr` et `data/downloads`, y compris son dossier caché `.incomplete`.
</details>

<details>
<summary><b>Je peux y accéder depuis Internet ?</b></summary><br>

Oui, derrière un proxy en HTTPS. Le [guide](docs/guide.md#bon-à-savoir) explique quoi régler, à la ligne « Accès depuis Internet ».
</details>

## 📚 Pour aller plus loin

- 📖 [Guide complet](docs/guide.md) : variables d'environnement, dossiers, partage, alertes et cas particuliers
- 🛠️ [Développer Conveyarr](docs/developper.md) : essayer sans Docker, lancer les tests, publier une version
- 🐛 [Signaler un problème](https://github.com/ItsMariusBC/Conveyarr/issues)
