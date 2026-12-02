package game

import (
	"fmt"
	"image"
	"math"
	"time"

	"rd2bot/internal/config"
	"rd2bot/internal/mac"
	"rd2bot/internal/vision"
)

// DimThreshold : une case est considérée comme « assombrie » si sa luminance a
// chuté de plus que ça pendant l'appui.
//
// Règle du jeu : quand on soulève un dé, les dés qui NE peuvent PAS fusionner
// sont assombris. Ceux qui gardent leur couleur normale sont les cibles.
const DimThreshold = 25.0

// EmptyCellThreshold : en dessous de cet écart-type, une case est vide.
const EmptyCellThreshold = 10.0

// SourceMinContrast : contraste minimal du dé SOURCE pour qu'il soit saisissable.
//
// Mesuré en jeu : un dé pleinement affiché donne 47-70, un dé encore en cours
// d'apparition (semi-transparent) 23-28. Appuyer sur cette deuxième catégorie ne
// déclenche aucun assombrissement — c'est la cause principale des appuis perdus.
const SourceMinContrast = 42.0

// TargetMinContrast : contraste minimal pour qu'une case puisse être une cible.
// Une case vide ne s'assombrit pas — elle passait donc le test de luminance et
// le bot glissait son dé dessus (ce qui déplace le dé au lieu de fusionner).
const TargetMinContrast = 20.0

// wiggleDist est la distance (en points écran) du petit aller-retour servant à
// annuler proprement. Une case fait ~59 points de large : 15 reste à l'intérieur.
const wiggleDist = 15

// MergeViaHighlight réalise une fusion en lisant la réponse du jeu.
//
// Deux temps, et c'est nécessaire :
//
//  1. appui LONG sur le dé pour LIRE quelles cases le jeu assombrit, puis
//     annulation SUR PLACE (petit aller-retour).
//  2. appui COURT et glissement direct vers la cible : c'est la seule forme de
//     geste que le jeu valide. Un maintien long suivi du glissement ne fusionne
//     pas — c'est ce qui a causé la régression du geste unique.
//
// L'annulation doit se faire sur place : relâcher sans mouvement ouvre la fiche
// du dé (qui assombrit tout l'écran et fausse les lectures suivantes), et
// relâcher hors du plateau produit un glissement vers le bas bien visible.
func (b *Bot) MergeViaHighlight(g config.Grid, source Cell) (Cell, bool, error) {
	cells := CellsOf(g)
	if len(cells) == 0 {
		return Cell{}, false, fmt.Errorf("game: grille invalide")
	}
	gest := b.Cfg.Gesture
	sx, sy := b.ToScreen(centerOf(source))

	// Capture fraîche juste avant l'appui : les dés s'animent en permanence.
	before, err := b.Capture()
	if err != nil {
		return Cell{}, false, err
	}

	// Le dé source doit être PLEINEMENT affiché. Un dé encore en cours
	// d'apparition (contraste 23-28 au lieu de 47-70) n'est pas saisissable :
	// appuyer dessus ne déclenche aucun assombrissement et fait perdre un cycle.
	srcStd := vision.StdDev(before.Gray, source.Inner(0.20))
	if srcStd < SourceMinContrast {
		if b.Debug != nil {
			b.Debug("merge: source (%d,%d) pas encore stable (%.1f), on saute", source.Row, source.Col, srcStd)
		}
		return Cell{}, false, nil
	}

	// On appuie IMMÉDIATEMENT après la capture, puis on calcule l'occupation
	// pendant le maintien : sinon la lecture des dés (100-150 ms) s'intercale
	// entre l'image et le clic, et le plateau a le temps de changer.
	mac.MouseDown(sx, sy)

	occupied := make(map[[2]int]bool, len(cells))
	for _, d := range b.ReadBoardIn(before, g, 20, 10) {
		occupied[[2]int{d.Cell.Row, d.Cell.Col}] = true
	}

	time.Sleep(time.Duration(gest.HoldMS) * time.Millisecond)

	during, err := b.Capture()
	if err != nil {
		mac.WiggleRelease(sx, sy, wiggleDist)
		return Cell{}, false, err
	}
	targets := MergeableCells(before, during, cells, source, occupied)
	mac.WiggleRelease(sx, sy, wiggleDist)
	if err != nil {
		return Cell{}, false, err
	}

	// Garde-fou : si presque tout le plateau paraît clair, l'assombrissement n'a
	// pas été appliqué (appui sans effet ou écran assombri par une fiche).
	if n := len(occupied); n > 0 && len(targets)*3 > n*2 {
		if b.Debug != nil {
			b.Debug("merge: %d/%d cibles — appui sans effet (assombri %.0f%%, source %.1f→%.1f)",
				len(targets), n,
				dimmedRatio(before, during, cells, occupied)*100,
				vision.StdDev(before.Gray, source.Inner(0.20)),
				vision.StdDev(during.Gray, source.Inner(0.20)))
		}
		return Cell{}, false, nil
	}
	if len(targets) == 0 {
		if b.Debug != nil {
			b.Debug("merge: source (%d,%d) — aucun dé de même valeur (tous assombris)", source.Row, source.Col)
		}
		return Cell{}, false, nil
	}

	// --- Temps 2 : geste court et sec vers la cible --------------------------
	target := chooseTarget(source, targets)
	tx, ty := b.ToScreen(centerOf(target))
	// Attente avant le second geste : trop courte, le jeu n'a pas fini de
	// traiter l'annulation et ignore l'appui suivant (d'où les « appui sans
	// effet » qui revenaient en masse).
	time.Sleep(400 * time.Millisecond)

	mac.MouseDown(sx, sy)
	time.Sleep(time.Duration(gest.GrabMS) * time.Millisecond)
	mac.DragHeld(sx, sy, tx, ty, gest.DragSteps, gest.DragStepMS, gest.DropPauseMS)

	// Vérification locale : après une fusion, la case source devient vide.
	time.Sleep(time.Duration(gest.VerifyMS) * time.Millisecond)
	after, err := b.Capture()
	if err != nil {
		return target, false, err
	}
	srcStd = vision.StdDev(after.Gray, source.Inner(0.20))
	if b.Debug != nil {
		b.Debug("merge: (%d,%d)→(%d,%d) %d cible(s) ; source après = %.1f",
			source.Row, source.Col, target.Row, target.Col, len(targets), srcStd)
	}
	if srcStd < EmptyCellThreshold {
		return target, true, nil
	}
	if b.Debug != nil {
		if p, err := b.SaveShot(after, "merge_echec"); err == nil {
			b.Debug("merge: échec, capture %s", p)
		}
	}
	return target, false, nil
}

// dimmedRatio renvoie la proportion de cases occupées que le jeu a assombries.
// C'est le signal que l'appui a bien été pris en compte : sans assombrissement,
// aucune conclusion n'est possible sur les cibles.
func dimmedRatio(before, during *Frame, cells []Cell, occupied map[[2]int]bool) float64 {
	if len(occupied) == 0 {
		return 0
	}
	dimmed := 0
	for _, c := range cells {
		if !occupied[[2]int{c.Row, c.Col}] {
			continue
		}
		if luminanceDrop(before, during, c) >= DimThreshold {
			dimmed++
		}
	}
	return float64(dimmed) / float64(len(occupied))
}

// MergeableCells renvoie les cases encore occupées qui ont GARDÉ leur couleur
// normale pendant l'appui : ce sont les dés identiques, seuls fusionnables.
func MergeableCells(before, during *Frame, cells []Cell, source Cell, occupied map[[2]int]bool) []Cell {
	if before == nil || during == nil || before.RGBA == nil || during.RGBA == nil {
		return nil
	}
	out := make([]Cell, 0, len(cells))
	for _, c := range cells {
		if c.Row == source.Row && c.Col == source.Col {
			continue
		}
		if len(occupied) > 0 && !occupied[[2]int{c.Row, c.Col}] {
			continue
		}
		// Une case VIDE n'est jamais une cible valide : elle ne s'assombrit pas,
		// donc elle franchissait le test de luminance. On exige un dé réel, avant
		// comme pendant l'appui.
		inner := c.Rect.Inset(6)
		if inner.Empty() {
			continue
		}
		if vision.StdDev(before.Gray, inner) < TargetMinContrast ||
			vision.StdDev(during.Gray, inner) < TargetMinContrast {
			continue
		}
		if luminanceDrop(before, during, c) < DimThreshold {
			out = append(out, c)
		}
	}
	return out
}

// luminanceDrop mesure de combien une case s'est assombrie entre deux captures.
// Positif = assombrie (dé incompatible), proche de 0 = couleur conservée.
func luminanceDrop(before, during *Frame, c Cell) float64 {
	inner := c.Rect.Inset(6)
	if inner.Empty() {
		return 0
	}
	return luminance(before.RGBA, inner) - luminance(during.RGBA, inner)
}

func luminance(img *image.RGBA, r image.Rectangle) float64 {
	c := vision.MeanColor(img, r)
	return 0.299*float64(c.R) + 0.587*float64(c.G) + 0.114*float64(c.B)
}

// cellDelta mesure l'écart de couleur moyen d'une case entre deux captures.
func cellDelta(a, b *Frame, c Cell) float64 {
	if a == nil || b == nil || a.RGBA == nil || b.RGBA == nil {
		return 0
	}
	inner := c.Rect.Inset(6)
	if inner.Empty() {
		return 0
	}
	ca := vision.MeanColor(a.RGBA, inner)
	cb := vision.MeanColor(b.RGBA, inner)
	return math.Abs(float64(ca.R)-float64(cb.R)) +
		math.Abs(float64(ca.G)-float64(cb.G)) +
		math.Abs(float64(ca.B)-float64(cb.B))
}

// chooseTarget prend la cible la plus proche : le glissement est plus court
// donc plus fiable.
func chooseTarget(source Cell, targets []Cell) Cell {
	best := targets[0]
	bestD := math.MaxFloat64
	for _, t := range targets {
		dr := float64(t.Row - source.Row)
		dc := float64(t.Col - source.Col)
		if d := dr*dr + dc*dc; d < bestD {
			bestD = d
			best = t
		}
	}
	return best
}

// CancelPoint renvoie un point neutre HORS du plateau (entre le bas de la
// grille et le bouton Summon). Conservé pour le diagnostic.
func (b *Bot) CancelPoint(g config.Grid) config.Point {
	x := g.X + g.W/2
	y := g.Y + g.H + 30
	if p, ok := b.Cfg.Point("summon"); ok && p.Y > y+40 {
		y = (g.Y + g.H + p.Y) / 2
	}
	return config.Point{X: x, Y: y}
}

// CancelDrag sort le dé tenu du plateau et le relâche sur un point neutre.
// Conservé pour le diagnostic ; la fusion utilise WiggleRelease.
func (b *Bot) CancelDrag(sx, sy float64, g config.Grid) {
	cp := b.CancelPoint(g)
	cx, cy := b.ToScreen(cp)
	mac.DragHeld(sx, sy, cx, cy, 6, 12, 60)
}

// centerOf renvoie le centre d'une case en pixels de capture.
func centerOf(c Cell) config.Point {
	return config.Point{
		X: c.Rect.Min.X + c.Rect.Dx()/2,
		Y: c.Rect.Min.Y + c.Rect.Dy()/2,
	}
}
