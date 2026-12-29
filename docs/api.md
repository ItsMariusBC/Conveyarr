# Afficher Conveyarr dans un tableau de bord

Conveyarr donne un résumé de ses transferts à un tableau de bord comme [Homepage](https://gethomepage.dev). Le jeton qui l'ouvre ne permet que de le lire : il n'ouvre ni les réglages, ni le journal, et ne modifie rien.

## Créer le jeton

Dans **Réglages > Compte**, clique sur **Créer un jeton** et copie-le tout de suite. Conveyarr n'en garde que l'empreinte et ne pourra plus te le montrer. Si tu le perds, révoque-le et crée-en un autre.

Il n'y a qu'un jeton à la fois. Changer ton mot de passe ne le révoque pas.

## Lire le résumé

```sh
curl -H "Authorization: Bearer TON_JETON" http://conveyarr:8585/api/summary
```

```json
{
  "active": 3,
  "speed": 48200000,
  "left": 5557452800,
  "diskFree": 964335697920,
  "debrids": [
    { "id": "debridlink", "name": "Debrid-Link", "ok": true, "full": false }
  ],
  "failed": 1,
  "failures": [
    { "name": "Nom du torrent", "error": "aucune progression sur Debrid-Link pendant 60 min de suivi" }
  ]
}
```

| Champ | Contenu |
| --- | --- |
| `active` | Transferts en cours ou en attente, sans ceux en pause |
| `speed` | Débit en ce moment, en octets par seconde |
| `left` | Reste à télécharger pour ces transferts, en octets |
| `diskFree` | Place libre dans le dossier de téléchargement, en octets |
| `debrids` | Débrideurs utilisés. `ok` : le compte répond. `full` : il est à sa limite et ne prend plus de torrent pour l'instant |
| `failed` | Transferts en échec dans la file, et échecs des dernières 24 heures |
| `failures` | Cinq de ces échecs au plus, avec leur raison |

De nouveaux champs pourront s'ajouter. Ceux-ci ne changeront pas.

| Réponse | Raison |
| --- | --- |
| `401` | Jeton absent, faux ou révoqué |
| `429` | Dix jetons faux depuis la même adresse. Réessaie dans 5 minutes |

## Exemple pour Homepage

Dans `services.yaml` :

```yaml
- Téléchargements:
    - Conveyarr:
        href: http://conveyarr:8585
        widget:
          type: customapi
          url: http://conveyarr:8585/api/summary
          headers:
            Authorization: Bearer TON_JETON
          mappings:
            - field: active
              label: En cours
              format: number
            - field: speed
              label: Débit
              format: bytes
              suffix: /s
            - field: left
              label: Reste
              format: bytes
            - field: failed
              label: Échecs
              format: number
```
