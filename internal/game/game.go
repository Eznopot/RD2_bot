// Package game contient le cœur du bot : capture de la fenêtre, clics,
// reconnaissance des éléments d'UI, lecture du plateau et boucle de jeu.
package game

import (
	"fmt"
	"image"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"rd2bot/internal/config"
	"rd2bot/internal/device"
	"rd2bot/internal/vision"
)

// State est l'état logique de l'écran du jeu.
type State string

const (
	StateUnknown State = "inconnu"
	StateLoading State = "chargement"
	StateResult  State = "resultat"
	StateLobby   State = "lobby"
	StateInGame  State = "en_partie"
)

// Frame est une capture décodée, prête pour l'analyse.
type Frame struct {
	RGBA *image.RGBA
	Gray *vision.Gray
	At   time.Time
}

// RefWidth est la largeur de capture pour laquelle la configuration a été
// conçue (fenêtre 642x951 points sur écran Retina). Elle sert de référence pour
// adapter seuils et templates à la résolution réellement capturée.
const RefWidth = 1284

// Bot pilote la cible : une fenêtre macOS ou un appareil Android (ADB).
type Bot struct {
	Cfg  *config.Config
	Dev  device.Device
	Tpls map[string][]*vision.Template
	// PxScale est le rapport entre la largeur capturée et RefWidth : 1 pour une
	// capture de 1284 px de large, 0.5 pour 642 px. Il sert à corriger les seuils
	// exprimés en pixels et la taille des templates.
	PxScale float64
	// Debug, si non nil, reçoit les messages de diagnostic de la fusion.
	Debug func(format string, args ...any)

	// dernier match connu par élément, pour éviter de relancer une recherche
	// complète à chaque frame
	lastHit map[string]hit

	Frames int
}

type hit struct {
	Match vision.Match
	At    time.Time
}

// New prépare le bot sur une fenêtre macOS.
func New(cfg *config.Config) (*Bot, error) {
	dev, err := device.NewMac(cfg.WindowOwner, cfg.WindowTitle)
	if err != nil {
		return nil, err
	}
	return NewWith(cfg, dev)
}

// NewWith prépare le bot sur une cible quelconque : fenêtre macOS ou appareil
// Android piloté par ADB. Toute la logique de jeu est indépendante de la cible.
func NewWith(cfg *config.Config, dev device.Device) (*Bot, error) {
	b := &Bot{Cfg: cfg, Dev: dev, Tpls: map[string][]*vision.Template{}, lastHit: map[string]hit{}}
	if err := b.Locate(); err != nil {
		return nil, err
	}
	b.LoadTemplates()
	return b, nil
}

// captureWithRetry capture une fenêtre en réessayant quelques fois : la capture
// échoue parfois transitoirement (fenêtre en cours de redessin, réveil d'écran).
// Sans réessai, le bot s'arrêtait complètement au démarrage.
func (b *Bot) captureWithRetry() (*image.RGBA, error) {
	var lastErr error
	for attempt := 0; attempt < 4; attempt++ {
		img, err := b.Dev.Capture()
		if err == nil && img != nil {
			return img, nil
		}
		lastErr = err
		time.Sleep(250 * time.Millisecond)
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("game: capture impossible")
	}
	return nil, lastErr
}

// RefreshWindow vérifie que la fenêtre n'a pas bougé et se recale si nécessaire.
//
// Le bot n'impose aucune position : il retrouve la fenêtre par son propriétaire
// (RandomDice) et recalcule les clics depuis sa position courante. C'est ce qui
// permet de lancer l'app n'importe où, sur n'importe quel écran, sans jamais
// régler une position à la main.
func (b *Bot) RefreshWindow() (bool, error) {
	beforeX, beforeY, beforeW, beforeH := b.Dev.Bounds()
	beforeCW, beforeCH := b.Dev.CaptureSize()
	if err := b.Dev.Refresh(); err != nil {
		return false, err
	}
	x, y, w, h := b.Dev.Bounds()
	cw, ch := b.Dev.CaptureSize()
	if x == beforeX && y == beforeY && w == beforeW && h == beforeH &&
		cw == beforeCW && ch == beforeCH {
		return false, nil
	}

	oldPx := b.PxScale
	if err := b.Locate(); err != nil {
		return false, err
	}
	if b.PxScale != oldPx {
		// La résolution de capture a changé : les templates doivent suivre.
		b.LoadTemplates()
	}
	return true, nil
}

// Locate (re)trouve la fenêtre du jeu et calcule le facteur d'échelle.
func (b *Bot) Locate() error {
	if err := b.Dev.Refresh(); err != nil {
		return err
	}
	img, err := b.captureWithRetry()
	if err != nil {
		return err
	}

	// Adaptation à la résolution réellement capturée : les coordonnées de la
	// config sont ramenées à la taille courante, et PxScale sert à corriger les
	// seuils exprimés en nombre de pixels ainsi que la taille des templates.
	if cw, ch := img.Bounds().Dx(), img.Bounds().Dy(); b.Cfg.CaptureW != cw || b.Cfg.CaptureH != ch {
		oldW, oldH := b.Cfg.CaptureW, b.Cfg.CaptureH
		if oldW > 0 && oldH > 0 {
			b.RescalePoints(oldW, oldH, cw, ch)
		}
		b.Cfg.CaptureW, b.Cfg.CaptureH = cw, ch
	}
	b.PxScale = float64(img.Bounds().Dx()) / float64(RefWidth)
	if b.PxScale <= 0 {
		b.PxScale = 1
	}
	return nil
}

// RescalePoints adapte les coordonnées calibrées à une nouvelle taille de
// capture (utile si le jeu change de résolution, par exemple quand la fenêtre
// est déplacée sur un écran non-Retina et capturée à 1x au lieu de 2x).
func (b *Bot) RescalePoints(oldW, oldH, newW, newH int) {
	fx := float64(newW) / float64(oldW)
	fy := float64(newH) / float64(oldH)
	for k, p := range b.Cfg.Points {
		b.Cfg.Points[k] = config.Point{X: int(float64(p.X) * fx), Y: int(float64(p.Y) * fy)}
	}
	g := &b.Cfg.Grid
	g.X = int(float64(g.X) * fx)
	g.Y = int(float64(g.Y) * fy)
	g.W = int(float64(g.W) * fx)
	g.H = int(float64(g.H) * fy)

	pu := &b.Cfg.PowerUp
	pu.RowY = int(float64(pu.RowY) * fy)
	pu.X0 = int(float64(pu.X0) * fx)
	pu.DX = int(float64(pu.DX) * fx)
	pu.W = int(float64(pu.W) * fx)
	pu.H = int(float64(pu.H) * fy)

	b.Cfg.GridOffX = int(float64(b.Cfg.GridOffX) * fx)
	b.Cfg.GridOffY = int(float64(b.Cfg.GridOffY) * fy)
}

// LoadTemplates charge tous les templates PNG du dossier.
func (b *Bot) LoadTemplates() {
	b.Tpls = map[string][]*vision.Template{}
	entries, err := os.ReadDir(b.Cfg.TemplatesDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(strings.ToLower(name), ".png") {
			continue
		}
		key := strings.TrimSuffix(name, filepath.Ext(name))
		full := filepath.Join(b.Cfg.TemplatesDir, name)
		g, err := vision.LoadGray(full)
		if err != nil {
			continue
		}
		// Les templates ont été découpés sur une capture de référence (2x) : on
		// les remet à l'échelle si la capture courante est plus petite.
		if b.PxScale > 0 && b.PxScale != 1 {
			g = g.Resize(b.PxScale)
		}
		t, err := vision.NewTemplate(key, g, g.Bounds())
		if err != nil {
			continue
		}
		b.Tpls[key] = append(b.Tpls[key], t)
	}
}

// Capture prend une capture de la fenêtre et la convertit en gris.
func (b *Bot) Capture() (*Frame, error) {
	img, err := b.Dev.Capture()
	if err != nil {
		return nil, err
	}
	b.Frames++
	return &Frame{RGBA: img, Gray: vision.FromRGBA(img), At: time.Now()}, nil
}

// ToScreen convertit un point de la capture en coordonnée d'entrée de la cible
// (points écran pour macOS, pixels écran pour Android).
func (b *Bot) ToScreen(p config.Point) (float64, float64) {
	return b.Dev.ToInput(p.X, p.Y)
}

// Click clique sur un point exprimé en pixels de capture.
func (b *Bot) Click(p config.Point) {
	x, y := b.ToScreen(p)
	b.Dev.Tap(x, y)
}

// ClickPoint clique sur un élément calibré.
func (b *Bot) ClickPoint(name string) error {
	p, ok := b.Cfg.Point(name)
	if !ok {
		return fmt.Errorf("game: point %q non calibré", name)
	}
	b.Click(p)
	return nil
}

// ClickCapture clique sur un point déjà exprimé en pixels de capture.
func (b *Bot) ClickCapture(x, y int) {
	b.Click(config.Point{X: x, Y: y})
}

// DragPoint glisse de l'élément from vers l'élément to (pixels de capture).
func (b *Bot) DragPoint(from, to config.Point) {
	x1, y1 := b.ToScreen(from)
	x2, y2 := b.ToScreen(to)
	b.Dev.Drag(x1, y1, x2, y2, 14)
}

// templatesOf renvoie les templates d'un nom (exact, puis préfixés).
func (b *Bot) templatesOf(name string) []*vision.Template {
	if ts, ok := b.Tpls[name]; ok {
		return ts
	}
	var out []*vision.Template
	for k, ts := range b.Tpls {
		if strings.HasPrefix(k, name+"_") {
			out = append(out, ts...)
		}
	}
	return out
}

// HasTemplate indique si un élément possède au moins un template.
func (b *Bot) HasTemplate(name string) bool { return len(b.templatesOf(name)) > 0 }

// Find cherche l'élément name autour de son point calibré (rayon configurable).
// Il renvoie nil si l'élément n'est pas présent.
func (b *Bot) Find(f *Frame, name string) *vision.Match {
	tpls := b.templatesOf(name)
	if len(tpls) == 0 {
		return nil
	}
	p, ok := b.Cfg.Point(name)
	if !ok {
		return nil
	}

	var best *vision.Match
	for _, t := range tpls {
		rad := b.Cfg.SearchRadius
		roi := image.Rect(
			p.X-t.W/2-rad, p.Y-t.H/2-rad,
			p.X+t.W/2+rad, p.Y+t.H/2+rad,
		).Intersect(f.Gray.Bounds())
		if roi.Empty() {
			continue
		}
		m := vision.BestMatch(f.Gray, roi, t, b.Cfg.Threshold, 2)
		if m != nil && (best == nil || m.Score > best.Score) {
			best = m
		}
	}
	if best != nil {
		b.lastHit[name] = hit{Match: *best, At: f.At}
	}
	return best
}

// FindGreenButton repère un bouton d'action vert autour de son point calibré.
// Il renvoie un Match dont le centre est le centre du bouton détecté.
//
// On ne fait pas de template matching ici : le texte du bouton change en
// permanence (coût d'invocation, nombre de tickets), ce qui invalide un
// template figé. La couleur, elle, reste stable.
func (b *Bot) FindGreenButton(name string, padW, padH int, minPixels int) *vision.Match {
	p, ok := b.Cfg.Point(name)
	if !ok {
		return nil
	}
	f, err := b.Capture()
	if err != nil {
		return nil
	}
	return b.GreenButtonIn(f, p, padW, padH, minPixels)
}

// GreenButtonIn cherche un bouton vert dans une zone déjà capturée.
func (b *Bot) GreenButtonIn(f *Frame, p config.Point, padW, padH, minPixels int) *vision.Match {
	return b.ColorButtonIn(f, p, padW, padH, minPixels, vision.IsGreen)
}

// YellowButtonIn cherche un bouton jaune (bouton de sortie de fin de partie).
func (b *Bot) YellowButtonIn(f *Frame, p config.Point, padW, padH, minPixels int) *vision.Match {
	return b.ColorButtonIn(f, p, padW, padH, minPixels, vision.IsYellow)
}

// ColorButtonIn renvoie la boîte englobante d'un bouton coloré autour d'un
// point calibré, si elle contient assez de pixels.
func (b *Bot) ColorButtonIn(f *Frame, p config.Point, padW, padH, minPixels int, test vision.PixelTest) *vision.Match {
	// La marge et le seuil sont exprimés dans l'espace de référence (capture 2x).
	// Sur un écran non-Retina (capture 1x) il faut les réduire, sinon la zone de
	// recherche englobe d'autres éléments colorés (barre du bas, bouton x1) et le
	// centre calculé part de travers — ce qui décalait toute la grille.
	if b.PxScale > 0 && b.PxScale != 1 {
		padW = int(float64(padW) * b.PxScale)
		padH = int(float64(padH) * b.PxScale)
	}
	roi := image.Rect(p.X-padW, p.Y-padH, p.X+padW, p.Y+padH).Intersect(f.RGBA.Bounds())
	if roi.Empty() {
		return nil
	}
	box, n := vision.ColorBox(f.RGBA, roi, test)
	// Le seuil est exprimé en pixels d'une capture 2x : sur un écran non-Retina
	// (capture 1x) la même zone contient 4 fois moins de pixels.
	need := int(float64(minPixels) * b.PxScale * b.PxScale)
	if need < 1 {
		need = 1
	}
	if n < need || box.Empty() {
		return nil
	}
	return &vision.Match{X: box.Min.X, Y: box.Min.Y, W: box.Dx(), H: box.Dy(), Score: float64(n)}
}

// FindAny cherche plusieurs éléments et renvoie le premier trouvé dans l'ordre.
func (b *Bot) FindAny(f *Frame, names ...string) (string, *vision.Match) {
	for _, n := range names {
		if m := b.Find(f, n); m != nil {
			return n, m
		}
	}
	return "", nil
}

// Detect détermine l'état courant à partir des éléments d'UI reconnus.
//
// Priorité au bouton Summon (vert, toujours présent en partie), puis aux
// templates calibrés pour les autres écrans.
func (b *Bot) Detect(f *Frame) State {
	// 1) En partie : le bouton Summon vert, en bas de l'écran.
	if p, ok := b.Cfg.Point("summon"); ok {
		if m := b.GreenButtonIn(f, p, 200, 90, 12000); m != nil {
			return StateInGame
		}
	}
	// 2) Fin de partie : le bouton jaune « Return to Lobby ».
	// padW = 170 pour rester à gauche du bouton « Watch Ad » du lobby (x≈826),
	// qui est jaune lui aussi et provoquerait une fausse détection.
	if p, ok := b.Cfg.Point("next"); ok {
		if m := b.YellowButtonIn(f, p, 170, 110, 12000); m != nil {
			return StateResult
		}
	}
	// 3) Lobby : le bouton Co-op vert.
	if p, ok := b.Cfg.Point("coop"); ok {
		if m := b.GreenButtonIn(f, p, 200, 90, 12000); m != nil {
			return StateLobby
		}
	}
	// 4) Repli sur les templates (popups, pubs...).
	for _, n := range []string{"result", "start"} {
		if b.HasTemplate(n) && b.Find(f, n) != nil {
			return StateResult
		}
	}
	return StateUnknown
}

// Cell décrit une case du plateau.
type Cell struct {
	Row, Col int
	Rect     image.Rectangle
}

// Cells découpe la grille calibrée en cases.
func (b *Bot) Cells() []Cell {
	g := b.Cfg.Grid
	if !g.Valid() {
		return nil
	}
	cw := float64(g.W) / float64(g.Cols)
	ch := float64(g.H) / float64(g.Rows)
	cells := make([]Cell, 0, g.Rows*g.Cols)
	for r := 0; r < g.Rows; r++ {
		for c := 0; c < g.Cols; c++ {
			x0 := g.X + int(float64(c)*cw)
			y0 := g.Y + int(float64(r)*ch)
			x1 := g.X + int(float64(c+1)*cw)
			y1 := g.Y + int(float64(r+1)*ch)
			cells = append(cells, Cell{Row: r, Col: c, Rect: image.Rect(x0, y0, x1, y1)})
		}
	}
	return cells
}

// Die est un dé lu sur le plateau.
type Die struct {
	Cell Cell
	// Sig est la signature couleur réduite : sert de pré-filtre rapide.
	Sig *vision.Signature
	// Pat est le motif haute fréquence en pleine résolution : c'est lui qui
	// distingue deux dés du même type ayant un nombre de points différent.
	Pat   *vision.Gray
	Score float64 // écart-type : mesure de contraste (0 = case vide)
}

// Inner renvoie la zone intérieure d'une case (on ignore les bords, qui
// contiennent le cadre et parfois l'animation d'apparition).
//
// Attention : image.Rectangle.Inset retire la marge des DEUX côtés. Enchaîner
// Inset(dx).Inset(dy) retire donc 2*dx et 2*dy, ce qui réduisait la case à 15 px
// en capture 1x au lieu de 37 — sous la taille minimale de la signature, d'où
// des plateaux lus comme entièrement vides.
func (c Cell) Inner(margin float64) image.Rectangle {
	dx := int(float64(c.Rect.Dx()) * margin)
	dy := int(float64(c.Rect.Dy()) * margin)
	r := c.Rect
	r.Min.X += dx
	r.Min.Y += dy
	r.Max.X -= dx
	r.Max.Y -= dy
	return r
}

// ReadBoard lit l'occupation du plateau.
func (b *Bot) ReadBoard(f *Frame, sigSize int, minContrast float64) []Die {
	cells := b.Cells()
	if len(cells) == 0 {
		return nil
	}
	dies := make([]Die, 0, len(cells))
	for _, c := range cells {
		inner := c.Inner(0.18)
		if inner.Empty() {
			continue
		}
		sd := vision.StdDev(f.Gray, inner)
		if sd < minContrast {
			continue
		}
		sig := vision.SignatureOfRGB(f.RGBA, inner, sigSize)
		if sig == nil {
			continue
		}
		dies = append(dies, Die{Cell: c, Sig: sig, Score: sd})
	}
	return dies
}

// Pair est une paire de dés identiques, candidates à la fusion.
type Pair struct {
	A, B   Cell
	Sim    float32
	Dist   float64
	Center config.Point // centre de B en pixels de capture
}

// FindPairs renvoie toutes les paires de dés identiques au-dessus du seuil,
// triées par similitude décroissante.
//
// Renvoyer la liste complète (et pas seulement la meilleure) est indispensable :
// si le jeu refuse une paire, l'appelant doit pouvoir essayer la suivante au
// lieu de rester bloqué dessus indéfiniment.
func FindPairs(dies []Die, minSim float32) []*Pair {
	pairs := make([]*Pair, 0, 16)
	for i := 0; i < len(dies); i++ {
		for j := i + 1; j < len(dies); j++ {
			// Pas de pré-filtre couleur : le fond du plateau transparaît dans
			// les cases et fait varier fortement la couleur moyenne, alors que
			// le motif reste stable. Le filtre écartait de vraies paires.
			sim := vision.NCC(dies[i].Pat, dies[j].Pat)
			if dies[i].Pat == nil || dies[j].Pat == nil {
				if dies[i].Sig == nil || dies[j].Sig == nil {
					continue
				}
				sim = float64(dies[i].Sig.Similarity(dies[j].Sig))
			}
			if float32(sim) < minSim {
				continue
			}
			dx := float64(dies[i].Cell.Rect.Min.X - dies[j].Cell.Rect.Min.X)
			dy := float64(dies[i].Cell.Rect.Min.Y - dies[j].Cell.Rect.Min.Y)
			pairs = append(pairs, &Pair{
				A: dies[i].Cell, B: dies[j].Cell, Sim: float32(sim), Dist: dx*dx + dy*dy,
				Center: config.Point{
					X: dies[j].Cell.Rect.Min.X + dies[j].Cell.Rect.Dx()/2,
					Y: dies[j].Cell.Rect.Min.Y + dies[j].Cell.Rect.Dy()/2,
				},
			})
		}
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].Sim > pairs[j].Sim })
	return pairs
}

// FindPair renvoie la meilleure paire de dés identiques (ou nil).
//
// Les dés du jeu ont tous la même taille : deux dés identiques (même type, même
// nombre de points) ont une signature quasi identique. C'est ce qui permet de
// fusionner sans reconnaître chaque type de dé.
func FindPair(dies []Die, minSim float32) *Pair {
	pairs := FindPairs(dies, minSim)
	if len(pairs) == 0 {
		return nil
	}
	return pairs[0]
}

// UpgradeButton est un bouton d'amélioration du panneau « Dice Power-Up ».
type UpgradeButton struct {
	Center     config.Point
	Affordable bool
}

// UpgradeButtons détecte les boutons d'amélioration du panneau Dice Power-Up.
//
// Le panneau affiche une rangée de cartes de dés, chacune avec un bouton vert
// portant son prix. Quand le prix dépasse le SP disponible, le texte passe au
// rouge : c'est notre critère d'achat, sans avoir à lire le nombre.
func (b *Bot) UpgradeButtons(f *Frame) []UpgradeButton {
	pu := b.Cfg.PowerUp
	if pu.Count <= 0 || pu.DX <= 0 || pu.W <= 0 || pu.H <= 0 {
		return nil
	}
	out := make([]UpgradeButton, 0, pu.Count)
	for i := 0; i < pu.Count; i++ {
		cx := pu.X0 + i*pu.DX
		cy := pu.RowY
		rect := image.Rect(cx-pu.W/2, cy-pu.H/2, cx+pu.W/2, cy+pu.H/2)
		box, mint := vision.ColorBox(f.RGBA, rect, vision.IsMint)
		minMint := int(1500 * b.PxScale * b.PxScale)
		if minMint < 1 {
			minMint = 1
		}
		if mint < minMint || box.Empty() {
			continue
		}
		// Le prix occupe la moitié basse du bouton.
		txt := image.Rect(box.Min.X+12, box.Min.Y+box.Dy()/2, box.Max.X-12, box.Max.Y-6)
		_, redPix := vision.ColorBox(f.RGBA, txt, vision.IsRedText)
		out = append(out, UpgradeButton{
			Center:     config.Point{X: cx, Y: cy},
			Affordable: redPix < 60,
		})
	}
	return out
}

// SortDiesByContrast trie les dés du plus net au moins net (debug).
func SortDiesByContrast(dies []Die) {
	sort.Slice(dies, func(i, j int) bool { return dies[i].Score > dies[j].Score })
}

// SaveShot enregistre une capture dans le dossier shots (debug).
func (b *Bot) SaveShot(f *Frame, name string) (string, error) {
	dir := b.Cfg.ShotsDir
	if dir == "" {
		dir = "shots"
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, time.Now().Format("20060102-150405")+"_"+name+".png")
	return path, vision.SaveRGBA(path, f.RGBA)
}
