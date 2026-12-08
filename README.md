# RD2 Bot — bot de farm pour Random Dice 2

Bot d'automatisation pour **Random Dice 2** (app iOS tournant nativement sur Mac
Apple Silicon). Il enchaîne les parties de co-op : lancement, invocations,
fusions de dés identiques, retour au lobby, et recommence.

Écrit en **Go pur** (+ cgo pour CoreGraphics). Aucune dépendance externe.

## ⚠️ À lire avant de lancer

- **La fenêtre du jeu doit rester au premier plan.** Les clics sont envoyés au
  niveau système (CGEvent) : ils vont à la fenêtre située sous le curseur. Si le
  jeu est recouvert par une autre fenêtre, le bot clique à côté.
- **Ceci viole probablement les conditions d'utilisation du jeu.** Un bannissement
  est possible. À utiliser en connaissance de cause.
- **Laisse la machine tranquille** pendant le farm, et empêche la mise en veille :
  `caffeinate -dims ./bin/rd2bot --duration 8h`
- Les parties de co-op coûtent un **ticket** (2/2 au départ). Le bot ne sait pas
  encore recharger les tickets (pub). Il s'arrêtera de lancer des parties quand
  il n'en aura plus.

## Prérequis

1. Random Dice 2 installé et **connecté** (l'écran de login doit être passé).
2. Autorisations macOS accordées au terminal (Warp/Terminal/iTerm2), dans
   *Réglages Système > Confidentialité et sécurité* :
   - **Enregistrement de l'écran** (capture de la fenêtre)
   - **Accessibilité** (injection des clics)

   Relance complètement le terminal (Cmd+Q) après avoir coché les cases : macOS
   n'applique les nouvelles autorisations qu'au démarrage de l'app.
3. Go 1.26+

```bash
go build -o bin/rd2cal ./cmd/rd2cal
go build -o bin/rd2bot ./cmd/rd2bot
go build -o bin/rd2rec ./cmd/rd2rec   # optionnel : enregistreur
```

### « fenêtre introuvable » ?

`./bin/rd2cal windows` liste les fenêtres et indique si la config trouve le jeu.

- Le nom du propriétaire varie selon l'installation (`RandomDice`,
  `Random Dice 2`…) : la recherche ignore la casse, les espaces et la
  ponctuation, donc `window_owner: "RandomDice"` couvre tous les cas.
- Une fenêtre marquée `[HORS ÉCRAN]` existe mais n'est pas sur le bureau
  courant : jeu réduit dans le Dock, sur un autre Space, ou terminal en **plein
  écran** (une app en plein écran a son propre Space, le jeu n'y est pas visible).
  Mets le terminal et le jeu côte à côte sur le même bureau.

## Mise en route (calibration, une seule fois)

Lance le jeu, mets-toi sur le **lobby**, puis :

```bash
# 1) vérifier que la fenêtre du jeu est trouvée (ligne « ✓ jeu trouvé »)
./bin/rd2cal windows

# 2) enregistrer les points d'UI : clique sur l'élément dans le jeu, le clic
#    est détecté tout seul (ou survole-le et appuie sur Entrée dans le terminal)
./bin/rd2cal set coop       # bouton Co-op du lobby
./bin/rd2cal set ad         # bouton « Watch Ad »
./bin/rd2cal set next       # bouton jaune de fin de partie (« Return to Lobby »)
./bin/rd2cal set summon     # bouton vert d'invocation (en partie)
```

`summon`, `coop` et `next` sont détectés **par couleur**, pas par template : leur
texte change en permanence (coût d'invocation, tickets, récompenses) et un
template figé casserait à la première invocation.

La géométrie du plateau, elle, est **ancrée au bouton Summon** (offsets dans
`config.json`) : inutile de calibrer les coins à la main, et le bot se recale tout
seul si la fenêtre change de taille.

```bash
./bin/rd2cal show     # résumé de la config
./bin/rd2cal probe    # état détecté + scores des éléments
```

## Lancer le bot

```bash
./bin/rd2bot --dry -v            # observation seule, aucun clic
./bin/rd2bot -v                  # farm en continu
./bin/rd2bot --duration 8h       # farm avec limite de durée
```

Pendant l'exécution :

- `Ctrl+C` arrête proprement (bilan affiché)
- créer un fichier nommé `STOP` à la racine arrête aussi le bot
- un écran non reconnu déclenche une capture de diagnostic dans `shots/`

## Outils de diagnostic

```bash
./bin/rd2cal shot                 # capture la fenêtre du jeu
./bin/rd2cal board                # grille détectée + occupation, image annotée
./bin/rd2cal mergetest            # vérifie que le glisser-déposer fusionne
./bin/rd2cal summon 12            # invoque 12 dés
./bin/rd2cal drag 0 0 1 0         # glisse le dé (0,0) vers (1,0)
./bin/rd2cal tapcell 2 3          # tape la case (2,3)
./bin/rd2rec --fps 3 --duration 5m  # enregistre une session en JPEG
```

## Comment ça marche

### Capture
`CGWindowListCreateImage` est marquée *obsoleted* dans les SDK récents mais
toujours exportée : elle est résolue dynamiquement via `dlsym`. La capture est
faite **par fenêtre**, pas par écran : elle fonctionne même si le jeu est
partiellement recouvert (mais pas pour les clics).

### Détection d'état
Par couleur, sur des zones ancrées à des points calibrés :

| État | Signal |
|---|---|
| `en partie` | bouton **vert** au-dessus de 12 000 px à la position `summon` |
| `résultat` | bouton **jaune** à la position `next` (zone réduite pour ne pas confondre avec `Watch Ad`, jaune lui aussi) |
| `lobby` | bouton **vert** à la position `coop` |

### Plateau
En co-op il y a **deux plateaux** : celui du partenaire (en haut) et le tien
(en bas, collé au bouton Summon). Chaque plateau fait **5 colonnes × 3 rangées**
avec un pas de **119 px** (sur une fenêtre de 642×951 points, capture 1284×1902).

La grille est calculée à partir du bouton Summon détecté :
`grid = centre_summon + (GridOffX, GridOffY)`.

### Stratégie

Priorité stricte, dans cet ordre :

1. **Spawner** tant qu'il reste une case vide sur le plateau.
2. **Fusionner** quand le plateau est plein (la fusion libère une case).
3. **Améliorer** les dés quand le plateau est plein *et* qu'aucune paire n'est
   exploitable.

C'est l'ordre naturel du jeu : on remplit, on fusionne pour faire de la place, et
on améliore quand on est bloqué.

### Fusion

Les dés sont comparés **entre eux**, sans reconnaître leur type : deux dés
identiques (même type, même nombre de points) ont la même apparence, donc une
signature proche. Le descripteur est en **couleur** (3 × 20 × 20), pas en niveaux
_de gris* : deux dés de types différents mais de même luminance (rouge vs bleu)
seraient sinon jugés identiques, et le jeu refuserait la fusion.

Toutes les paires candidates sont triées par similitude, et une paire déjà
refusée par le jeu est écartée au profit de la suivante — sinon une seule paire
récalcitrante bloquait toute la boucle.

### Amélioration des dés

Quand plus rien n'est fusionnable, le bot ouvre le panneau **Dice Power-Up**,
achète jusqu'à 2 améliorations abordables, puis le referme. Le prix est
**en rouge quand il dépasse le SP disponible** : c'est le critère d'achat, sans
avoir à lire le nombre. Si le panneau ne s'ouvre pas, le bot ne clique pas sur
la croix (dont la position tombe sur le plateau).

### Boucle
```
capture → détecte l'état
  en partie : toute case libre ? spawn
              sinon, paire fusionnable ? fusion
              sinon : amélioration (puis on reprend spawn/fusion)
  résultat  : clique « Return to Lobby »
  lobby     : clique « Co-op »
  inconnu   : attend, et sauvegarde une capture au premier passage
```

Garde-fous : anti-rebond de 2,5 s par bouton, compteur d'échecs par paire (une
paire que le jeu refuse n'est pas retentée indéfiniment), fichier `STOP`,
limite de durée.

## Structure

```
cmd/rd2cal/    calibration et diagnostic
cmd/rd2bot/    boucle de farm
cmd/rd2rec/    enregistreur de fenêtre
internal/mac/      cgo : fenêtres, capture, événements souris
internal/vision/   gris, template matching NCC, signatures, détection couleur
internal/game/     état, plateau, paires, logique de jeu
internal/config/   config.json
templates/     templates PNG éventuels
shots/         captures et diagnostics
```

## Configuration de référence (validée en jeu)

C'est la configuration qui donne les meilleurs résultats en pratique. Elle peut
servir de point de départ : copie-la dans `config.json`.

```json
{
  "window_owner": "RandomDice",
  "window_title": "Random Dice",
  "capture_w": 1284,
  "capture_h": 1902,
  "threshold": 0.72,
  "search_radius": 48,
  "grid": { "x": 360, "y": 1045, "w": 595, "h": 357, "rows": 3, "cols": 5 },
  "grid_off_x": -308,
  "grid_off_y": -613,
  "power_up": { "row_y": 1790, "x0": 259, "dx": 191, "count": 5, "w": 151, "h": 57 },
  "points": {
    "ad":            { "x": 949, "y": 1603 },
    "board_br":      { "x": 955, "y": 1521 },
    "board_tl":      { "x": 360, "y": 1045 },
    "close":         { "x": 96,  "y": 1785 },
    "coop":          { "x": 642, "y": 1441 },
    "next":          { "x": 642, "y": 1668 },
    "powerup":       { "x": 450, "y": 1855 },
    "powerup_close": { "x": 1076, "y": 1507 },
    "summon":        { "x": 642, "y": 1649 }
  },
  "merge_mode": "drag",
  "timings": {
    "poll_ms": 250,
    "summon_ms": 350,
    "merge_ms": 250,
    "upgrade_ms": 20000,
    "click_pause_ms": 250,
    "idle_wait_ms": 1500
  },
  "templates_dir": "templates",
  "shots_dir": "shots",
  "gesture": {
    "hold_ms": 500,
    "grab_ms": 150,
    "drag_steps": 15,
    "drag_step_ms": 10,
    "drop_pause_ms": 170,
    "verify_ms": 240
  },
  "upgrade": { "disabled": false, "min_affordable": 5 }
}
```

### Les valeurs qui comptent vraiment

| Réglage | Valeur | Pourquoi |
|---|---|---|
| `gesture.hold_ms` | **500** | Temps d'appui pour lire les dés assombris. Trop court = aucune cible vue. C'est le réglage le plus sensible : si les fusions cessent, c'est lui qu'il faut monter. |
| `gesture.drag_steps` × `drag_step_ms` | **15 × 10** | Glissement court et progressif, seule forme que le jeu valide. |
| `upgrade.min_affordable` | **5** | N'achète que si les 5 boutons sont payables : garde de la marge de SP au lieu de tout dépenser. |
| `timings.summon_ms` | **350** | Remplissage rapide du plateau. |
| `timings.poll_ms` | **250** | Réactivité de la boucle. En dessous, on capture pour rien. |
| `grid_off_x` / `grid_off_y` | **-308 / -613** | Position du plateau **relative au bouton Summon**. C'est ce qui rend la config indépendante de l'endroit où la fenêtre est lancée. |

> `capture_w`/`capture_h` correspondent à une capture Retina (2x). Si la fenêtre
> est sur un écran non-Retina, le bot divise tout par deux automatiquement —
> ces valeurs servent de référence, il ne faut pas les changer à la main.

## Mode Android (pilotage par ADB)

Par défaut le bot pilote la fenêtre macOS. Avec `-adb`, il pilote un téléphone
Android branché en USB : capture par `screencap`, gestes par `input`.

### Prérequis

- `adb` installé : `brew install android-platform-tools` (le dossier
  `platform-tools` d'Android Studio est aussi détecté automatiquement)
- débogage USB activé sur le téléphone, ordinateur autorisé
- **Android 9 ou plus** : la fusion utilise `input motionevent` (appui maintenu).
  Sans lui, le bot le signale au démarrage et les fusions ne fonctionnent pas.

```bash
adb devices                              # doit lister l'appareil en « device »
./bin/rd2bot -adb -v
./bin/rd2bot -adb -serial ABCD1234 -v    # si plusieurs appareils
```

### ⚠️ Il faut recalibrer pour le téléphone

Les coordonnées de `config.json` sont calibrées pour la fenêtre macOS
(642×951 points, ratio 0,68). Un téléphone a un ratio très différent (~0,45) :
la mise à l'échelle automatique ne suffit pas, les points tombent à côté.

Utilise donc un dossier dédié, avec sa propre configuration :

```bash
mkdir -p ~/rd2phone
./bin/rd2cal -adb -dir ~/rd2phone shot            # capture du téléphone
./bin/rd2cal -adb -dir ~/rd2phone put summon 540 2081
./bin/rd2cal -adb -dir ~/rd2phone put coop 540 1440
./bin/rd2bot -adb -dir ~/rd2phone -v
```

`rd2cal -adb` accepte les commandes basées sur la capture (`shot`, `put`,
`probe`, `board`, `pairs`, `summon`, `tapcell`, `drag`, `targets`). Les
commandes intrinsèquement macOS (`windows`, `set`, `hotkey`) sont refusées avec
un message explicite : sur un téléphone, on relève les coordonnées sur la
capture puis on les saisit avec `put`.

Le plateau reste ancré au bouton Summon, donc `grid_off_x` / `grid_off_y` sont
les deux valeurs à ajuster à la main pour une nouvelle taille d'écran.

### Performances

`adb exec-out screencap` coûte 200 à 400 ms par image, contre ~50 ms pour une
capture de fenêtre macOS. La boucle est donc plus lente : monte
`timings.poll_ms` à 500 et, si des fusions sont manquées, `gesture.hold_ms`.

Les gestes sont envoyés en **une seule commande shell** (les pauses sont
exécutées sur le téléphone) : sinon chaque pas du glissement coûterait un
aller-retour adb, soit plusieurs secondes par fusion.

### Ce qui n'est pas couvert

- Calibration interactive : `rd2cal set` (clic dans le jeu) est macOS uniquement,
  il faut passer par `shot` + `put` sur téléphone.
- `rd2rec` reste macOS uniquement.
- Plusieurs appareils : fonctionne via `-serial`, mais non testé en profondeur.

## Limites connues

- Ne recharge pas les tickets (pas de gestion de la pub) → nombre de parties
  limité par le stock de tickets.
- Ne lit pas le nombre de points (pips) des dés : la stratégie se limite à
  fusionner les paires strictement identiques.
- Choisit le mode Co-op ; Arena et les autres modes ne sont pas gérés.
- Le glisser-déposer a demandé trois correctifs, sans lesquels le geste était
  interprété comme un simple tap (qui ouvre la fiche du dé) :
  1. `CGEventSourceCreate(kCGEventSourceStateHIDSystemState)` — les jeux
     filtrent les événements sans source.
  2. **`kCGMouseEventDeltaX/DeltaY` renseignés** sur les
     `kCGEventLeftMouseDragged` — un drag sans delta est vu comme « bouton
     enfoncé mais immobile ».
  3. Geste ralenti (~770 ms) avec micro-déplacement de départ et pause sur la
     cible.
