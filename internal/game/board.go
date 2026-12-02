package game

import (
	"fmt"
	"image"

	"rd2bot/internal/config"
	"rd2bot/internal/vision"
)

// Layout décrit la grille de tuiles détectée dans une image.
type Layout struct {
	Grid      config.Grid
	Pitch     int
	Confiance float64 // 1 = ancrée sur le bouton Summon, <1 = repli heuristique
}

// DetectGrid retrouve le plateau du joueur.
//
// Le plateau est ancré au bouton Summon : ce bouton est stable et détecté par
// couleur (son texte de coût change en permanence, sa couleur non), alors que
// le plateau se décale de quelques dizaines de pixels selon les panneaux
// ouverts en bas de l'écran. Un simple offset suffit, et il se recalcule tout
// seul si la fenêtre change de taille.
//
// En partie de co-op il y a deux plateaux (le tien en bas, celui du partenaire
// au-dessus) : c'est celui du bas, collé au bouton Summon, que le bot pilote.
func (b *Bot) DetectGrid(f *Frame) *Layout {
	rows, cols := b.Cfg.Grid.Rows, b.Cfg.Grid.Cols
	if rows <= 0 {
		rows = 3
	}
	if cols <= 0 {
		cols = 5
	}
	pitch := b.cfgPitch()

	if p, ok := b.Cfg.Point("summon"); ok {
		if m := b.GreenButtonIn(f, p, 200, 90, 12000); m != nil {
			cx, cy := m.Center()
			g := config.Grid{
				X:    cx + b.Cfg.GridOffX,
				Y:    cy + b.Cfg.GridOffY,
				W:    cols * pitch,
				H:    rows * pitch,
				Rows: rows,
				Cols: cols,
			}
			if g.X > 0 && g.Y > 0 && g.X+g.W < f.Gray.W && g.Y+g.H < f.Gray.H {
				return &Layout{Grid: g, Pitch: pitch, Confiance: 1}
			}
		}
	}

	// Repli 1 : la grille calibrée à la main.
	if b.Cfg.Grid.Valid() {
		g := b.Cfg.Grid
		g.Rows, g.Cols = rows, cols
		return &Layout{Grid: g, Pitch: pitch, Confiance: 0.5}
	}

	// Repli 2 : recherche par peigne.
	return b.detectGridByComb(f, pitch, rows, cols)
}

// detectGridByComb cherche la phase d'un peigne de pas `pitch` qui maximise
// l'énergie de gradient : les bords des tuiles forment ce peigne. Utilisé
// uniquement quand le bouton Summon n'est pas visible.
func (b *Bot) detectGridByComb(f *Frame, pitch, rows, cols int) *Layout {
	summon, ok := b.Cfg.Point("summon")
	if !ok {
		return nil
	}
	// On reste sous la moitié haute : la zone au-dessus contient le plateau du
	// partenaire, qui fausserait l'alignement.
	roi := image.Rect(
		summon.X-420, summon.Y-700,
		summon.X+420, summon.Y-180,
	).Intersect(f.Gray.Bounds())
	if roi.Dx() < cols*pitch/2 || roi.Dy() < rows*pitch/2 {
		return nil
	}

	profY := make([]float64, roi.Dy())
	profX := make([]float64, roi.Dx())
	for y := 0; y < roi.Dy()-1; y++ {
		var acc float64
		base := (roi.Min.Y + y) * f.Gray.W
		next := (roi.Min.Y + y + 1) * f.Gray.W
		for x := 0; x < roi.Dx(); x++ {
			d := float64(f.Gray.Pix[next+roi.Min.X+x] - f.Gray.Pix[base+roi.Min.X+x])
			if d < 0 {
				d = -d
			}
			acc += d
		}
		profY[y] = acc
	}
	for x := 0; x < roi.Dx()-1; x++ {
		var acc float64
		for y := 0; y < roi.Dy(); y++ {
			i := (roi.Min.Y+y)*f.Gray.W + roi.Min.X + x
			d := float64(f.Gray.Pix[i+1] - f.Gray.Pix[i])
			if d < 0 {
				d = -d
			}
			acc += d
		}
		profX[x] = acc
	}

	offY, _, _ := combPhase(profY, pitch, rows+1)
	offX, _, _ := combPhase(profX, pitch, cols+1)

	return &Layout{
		Grid: config.Grid{
			X:    roi.Min.X + offX,
			Y:    roi.Min.Y + offY,
			W:    cols * pitch,
			H:    rows * pitch,
			Rows: rows,
			Cols: cols,
		},
		Pitch:     pitch,
		Confiance: 0.3,
	}
}

// cfgPitch renvoie le pas de grille configuré, ou 119 px par défaut.
func (b *Bot) cfgPitch() int {
	if b.Cfg.Grid.Valid() && b.Cfg.Grid.Cols > 0 {
		if p := b.Cfg.Grid.W / b.Cfg.Grid.Cols; p > 40 {
			return p
		}
	}
	return 119
}

// combPhase cherche le décalage [0, pitch) qui maximise la somme du profil aux
// positions off + k*pitch. Renvoie aussi le score et l'énergie totale.
func combPhase(prof []float64, pitch, n int) (off int, score, total float64) {
	if pitch <= 1 || len(prof) < pitch {
		return 0, 0, 0
	}
	for _, v := range prof {
		total += v
	}
	bestScore := -1.0
	bestOff := 0
	for ph := 0; ph < pitch; ph++ {
		var s float64
		count := 0
		for k := 0; k < n; k++ {
			i := ph + k*pitch
			if i >= len(prof) {
				break
			}
			s += prof[i]
			count++
		}
		if count < 2 {
			continue
		}
		if s > bestScore {
			bestScore = s
			bestOff = ph
		}
	}
	if bestScore < 0 {
		return 0, 0, total
	}
	return bestOff, bestScore, total
}

// CellsOf découpe une grille en cases.
func CellsOf(g config.Grid) []Cell {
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

// ReadBoardIn lit l'occupation d'une grille donnée.
func (b *Bot) ReadBoardIn(f *Frame, g config.Grid, sigSize int, minContrast float64) []Die {
	cells := CellsOf(g)
	if len(cells) == 0 {
		return nil
	}
	dies := make([]Die, 0, len(cells))
	for _, c := range cells {
		inner := c.Inner(0.20)
		if inner.Empty() {
			continue
		}
		sd := vision.StdDev(f.Gray, inner)
		if sd < minContrast {
			continue
		}
		// Taille de signature adaptée à la place disponible : en capture 1x une
		// case ne fait que ~37 px de côté, on ne peut pas y mettre une grille 20x20.
		size := sigSize
		if n := min(inner.Dx(), inner.Dy()); n < size {
			size = n
		}
		if size < 8 {
			continue
		}
		sig := vision.SignatureOfRGB(f.RGBA, inner, size)
		if sig == nil {
			continue
		}
		// Motif haute fréquence : ce qui reste quand on retire les basses
		// fréquences. Un rayon faible est important : un flou trop large
		// effacerait les points du dé, qui sont justement ce qui distingue
		// deux dés du même type.
		pat := vision.HighPassDiff(f.Gray.Crop(inner), 2)
		dies = append(dies, Die{Cell: c, Sig: sig, Pat: pat, Score: sd})
	}
	return dies
}

// DescribeGrid formate une grille pour les logs.
func DescribeGrid(g config.Grid) string {
	if !g.Valid() {
		return "aucune"
	}
	return fmt.Sprintf("%d,%d %dx%d (%dx%d)",
		g.X, g.Y, g.W, g.H, g.Rows, g.Cols)
}
