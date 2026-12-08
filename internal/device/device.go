// Package device abstrait la cible pilotée par le bot.
//
// Deux implémentations : une fenêtre macOS (CoreGraphics) et un appareil
// Android via ADB. Tout le reste du bot — vision, stratégie, boucle de jeu —
// ne connaît que cette interface, ce qui permet de viser un téléphone sans
// toucher à la logique de jeu.
package device

import "image"

// Device est une cible sur laquelle on peut capturer l'écran et injecter des
// gestes.
//
// Convention d'unités : les coordonnées échangées avec un Device sont exprimées
// dans SON espace d'entrée (points écran pour macOS, pixels écran pour ADB).
// La conversion depuis les pixels de capture se fait par ToInput.
type Device interface {
	// Name décrit la cible, pour les journaux.
	Name() string
	// Refresh (re)trouve la cible et met à jour sa géométrie. À appeler au
	// démarrage et si l'on soupçonne un changement (fenêtre déplacée, appareil
	// débranché).
	Refresh() error
	// CaptureSize renvoie la taille des images produites par Capture.
	CaptureSize() (w, h int)
	// ToInput convertit un pixel de capture en coordonnée d'entrée.
	ToInput(px, py int) (float64, float64)
	// ToCapture fait l'inverse : coordonnée d'entrée vers pixel de capture.
	ToCapture(x, y float64) (int, int)
	// Bounds renvoie la géométrie de la cible dans son espace d'entrée
	// (fenêtre macOS, écran Android).
	Bounds() (x, y, w, h float64)
	// Capture prend une image de l'écran de la cible.
	Capture() (*image.RGBA, error)

	// Tap clique en un point.
	Tap(x, y float64)
	// Drag est un glissement complet : appui, déplacement, relâchement.
	Drag(x1, y1, x2, y2 float64, steps int)
	// Press enfonce le doigt (ou le bouton) et le laisse enfoncé.
	Press(x, y float64)
	// DragHeld poursuit un geste commencé par Press, puis relâche sur la cible.
	DragHeld(x1, y1, x2, y2 float64, steps, stepMS, dropMS int)
	// WiggleRelease annule un geste en cours par un aller-retour sur place :
	// relâcher sans mouvement serait interprété comme un appui court par le jeu.
	WiggleRelease(x, y float64, dist int)
}
