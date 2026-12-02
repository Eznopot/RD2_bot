// Package vision fournit les primitives de vision par ordinateur du bot :
// conversion en niveaux de gris, template matching NCC et signatures
// compactes pour comparer rapidement deux dés entre eux.
//
// Tout est en Go pur, sans dépendance externe, pour rester facile à compiler
// et à modifier.
package vision

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"sort"
)

// Gray est une image en niveaux de gris stockée en float32 (0..255).
type Gray struct {
	W, H int
	Pix  []float32
}

// NewGray alloue une image grise.
func NewGray(w, h int) *Gray {
	return &Gray{W: w, H: h, Pix: make([]float32, w*h)}
}

// At renvoie le pixel (x, y) sans contrôle de bornes.
func (g *Gray) At(x, y int) float32 { return g.Pix[y*g.W+x] }

// Set écrit le pixel (x, y) sans contrôle de bornes.
func (g *Gray) Set(x, y int, v float32) { g.Pix[y*g.W+x] = v }

// Bounds renvoie le rectangle de l'image.
func (g *Gray) Bounds() image.Rectangle { return image.Rect(0, 0, g.W, g.H) }

// FromImage convertit une image quelconque en niveaux de gris.
func FromImage(img image.Image) *Gray {
	b := img.Bounds()
	g := NewGray(b.Dx(), b.Dy())
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			c := img.At(b.Min.X+x, b.Min.Y+y)
			r, gg, bb, _ := c.RGBA()
			// RGBA() renvoie des valeurs sur 16 bits.
			lum := 0.299*float32(r>>8) + 0.587*float32(gg>>8) + 0.114*float32(bb>>8)
			g.Pix[y*g.W+x] = lum
		}
	}
	return g
}

// FromRGBA convertit une image RGBA en niveaux de gris, sans passer par
// l'interface image.Image (beaucoup plus rapide sur les grosses captures).
func FromRGBA(img *image.RGBA) *Gray {
	b := img.Bounds()
	g := NewGray(b.Dx(), b.Dy())
	for y := 0; y < b.Dy(); y++ {
		row := img.Pix[(b.Min.Y+y-img.Rect.Min.Y)*img.Stride:]
		for x := 0; x < b.Dx(); x++ {
			i := x * 4
			r := float32(row[i])
			gg := float32(row[i+1])
			bb := float32(row[i+2])
			g.Pix[y*g.W+x] = 0.299*r + 0.587*gg + 0.114*bb
		}
	}
	return g
}

// Crop renvoie une copie du rectangle r (borné à l'image).
func (g *Gray) Crop(r image.Rectangle) *Gray {
	r = r.Intersect(g.Bounds())
	if r.Empty() {
		return NewGray(0, 0)
	}
	out := NewGray(r.Dx(), r.Dy())
	for y := 0; y < r.Dy(); y++ {
		copy(out.Pix[y*out.W:(y+1)*out.W], g.Pix[(r.Min.Y+y)*g.W+r.Min.X:])
	}
	return out
}

// Downscale réduit l'image d'un facteur entier par moyenne de blocs.
func (g *Gray) Downscale(f int) *Gray {
	if f <= 1 {
		return g
	}
	w, h := g.W/f, g.H/f
	if w < 1 || h < 1 {
		return NewGray(0, 0)
	}
	out := NewGray(w, h)
	inv := 1.0 / float32(f*f)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var sum float32
			for dy := 0; dy < f; dy++ {
				row := (y*f + dy) * g.W
				for dx := 0; dx < f; dx++ {
					sum += g.Pix[row+x*f+dx]
				}
			}
			out.Pix[y*w+x] = sum * inv
		}
	}
	return out
}

// Template est un motif gris centré (moyenne nulle) prêt pour le NCC.
type Template struct {
	Name string
	W, H int
	V    []float32 // valeurs centrées
	E    float64   // énergie Σ v²
	Mean float32
}

// NewTemplate construit un template à partir d'une zone de l'image.
func NewTemplate(name string, g *Gray, r image.Rectangle) (*Template, error) {
	c := g.Crop(r)
	if c.W < 4 || c.H < 4 {
		return nil, fmt.Errorf("vision: template trop petit (%dx%d)", c.W, c.H)
	}
	n := float32(len(c.Pix))
	var mean float32
	for _, v := range c.Pix {
		mean += v
	}
	mean /= n

	v := make([]float32, len(c.Pix))
	var e float64
	for i, px := range c.Pix {
		d := float64(px - mean)
		v[i] = float32(d)
		e += d * d
	}
	if e < 1e-6 {
		return nil, fmt.Errorf("vision: template %q uniforme (aucun contraste)", name)
	}
	return &Template{Name: name, W: c.W, H: c.H, V: v, E: e, Mean: mean}, nil
}

// LoadTemplate charge un template depuis un PNG.
func LoadTemplate(name, path string) (*Template, error) {
	img, err := LoadGray(path)
	if err != nil {
		return nil, err
	}
	return NewTemplate(name, img, img.Bounds())
}

// LoadGray lit un PNG en niveaux de gris.
func LoadGray(path string) (*Gray, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		return nil, fmt.Errorf("vision: décodage %s: %w", path, err)
	}
	return FromImage(img), nil
}

// SavePNG écrit une image grise (utile pour le debug et la calibration).
func (g *Gray) SavePNG(path string) error {
	img := image.NewGray(image.Rect(0, 0, g.W, g.H))
	for i, v := range g.Pix {
		if v < 0 {
			v = 0
		}
		if v > 255 {
			v = 255
		}
		img.Pix[i] = uint8(v + 0.5)
	}
	return SaveImage(path, img)
}

// SaveImage écrit n'importe quelle image en PNG.
func SaveImage(path string, img image.Image) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return png.Encode(f, img)
}

// SaveRGBA écrit une image RGBA en PNG.
func SaveRGBA(path string, img *image.RGBA) error {
	return SaveImage(path, img)
}

// Match décrit une occurrence d'un template dans une image.
type Match struct {
	X, Y, W, H int
	Score      float64
}

// Center renvoie le centre du match (coordonnées de l'image scannée).
func (m Match) Center() (x, y int) {
	return m.X + m.W/2, m.Y + m.H/2
}

// Overlaps indique si deux matches se recouvrent significativement.
func (m Match) Overlaps(o Match, minIoU float64) bool {
	ax1, ay1, ax2, ay2 := m.X, m.Y, m.X+m.W, m.Y+m.H
	bx1, by1, bx2, by2 := o.X, o.Y, o.X+o.W, o.Y+o.H
	ix1, iy1 := max(ax1, bx1), max(ay1, by1)
	ix2, iy2 := min(ax2, bx2), min(ay2, by2)
	if ix2 <= ix1 || iy2 <= iy1 {
		return false
	}
	inter := float64((ix2 - ix1) * (iy2 - iy1))
	union := float64(m.W*m.H + o.W*o.H)
	return inter/(union-inter) >= minIoU
}

// integral stocke les sommes cumulées pour calculer moyenne et écart-type
// d'une fenêtre en O(1).
type integral struct {
	w, h int
	s, q []float64
}

func newIntegral(g *Gray) *integral {
	it := &integral{w: g.W + 1, h: g.H + 1}
	it.s = make([]float64, it.w*it.h)
	it.q = make([]float64, it.w*it.h)
	for y := 0; y < g.H; y++ {
		var rowS, rowQ float64
		for x := 0; x < g.W; x++ {
			v := float64(g.Pix[y*g.W+x])
			rowS += v
			rowQ += v * v
			it.s[(y+1)*it.w+(x+1)] = it.s[y*it.w+(x+1)] + rowS
			it.q[(y+1)*it.w+(x+1)] = it.q[y*it.w+(x+1)] + rowQ
		}
	}
	return it
}

// window renvoie (somme, somme des carrés) de la fenêtre w*h en (x, y).
func (it *integral) window(x, y, w, h int) (float64, float64) {
	x1, y1 := x, y
	x2, y2 := x+w, y+h
	s := it.s[y2*it.w+x2] - it.s[y1*it.w+x2] - it.s[y2*it.w+x1] + it.s[y1*it.w+x1]
	q := it.q[y2*it.w+x2] - it.q[y1*it.w+x2] - it.q[y2*it.w+x1] + it.q[y1*it.w+x1]
	return s, q
}

// MatchAll cherche toutes les occurrences de tpl dans l'image g, restreint au
// rectangle roi (roi vide = image entière).
//
// step > 1 fait un balayage grossier puis un raffinement local, ce qui divise
// le coût par step² sur les grandes images.
func MatchAll(g *Gray, roi image.Rectangle, tpl *Template, thresh float64, step int) []Match {
	if roi.Empty() {
		roi = g.Bounds()
	}
	roi = roi.Intersect(g.Bounds())
	if roi.Dx() < tpl.W || roi.Dy() < tpl.H {
		return nil
	}
	if step < 1 {
		step = 1
	}
	it := newIntegral(g)
	maxX := roi.Max.X - tpl.W
	maxY := roi.Max.Y - tpl.H

	n := float64(tpl.W * tpl.H)
	score := func(x, y int) float64 {
		var num float64
		for ty := 0; ty < tpl.H; ty++ {
			row := (y+ty)*g.W + x
			base := ty * tpl.W
			for tx := 0; tx < tpl.W; tx++ {
				num += float64(tpl.V[base+tx]) * float64(g.Pix[row+tx])
			}
		}
		s, q := it.window(x, y, tpl.W, tpl.H)
		variance := q - s*s/n
		if variance <= 1e-9 || tpl.E <= 1e-9 {
			return 0
		}
		return num / math.Sqrt(tpl.E*variance)
	}

	coarse := make([]Match, 0, 64)
	for y := roi.Min.Y; y <= maxY; y += step {
		for x := roi.Min.X; x <= maxX; x += step {
			if sc := score(x, y); sc >= thresh {
				coarse = append(coarse, Match{X: x, Y: y, W: tpl.W, H: tpl.H, Score: sc})
			}
		}
	}

	if step == 1 {
		return nonMaxSuppression(coarse, 0.3)
	}

	// Raffinement pixel près autour des meilleurs candidats grossiers.
	sort.Slice(coarse, func(i, j int) bool { return coarse[i].Score > coarse[j].Score })
	if len(coarse) > 12 {
		coarse = coarse[:12]
	}
	var fine []Match
	for _, c := range coarse {
		best := c
		for dy := -step + 1; dy < step; dy++ {
			for dx := -step + 1; dx < step; dx++ {
				x, y := c.X+dx, c.Y+dy
				if x < roi.Min.X || y < roi.Min.Y || x > maxX || y > maxY {
					continue
				}
				if sc := score(x, y); sc > best.Score {
					best = Match{X: x, Y: y, W: tpl.W, H: tpl.H, Score: sc}
				}
			}
		}
		if best.Score >= thresh {
			fine = append(fine, best)
		}
	}
	return nonMaxSuppression(fine, 0.3)
}

// BestMatch renvoie le meilleur match, ou nil.
func BestMatch(g *Gray, roi image.Rectangle, tpl *Template, thresh float64, step int) *Match {
	ms := MatchAll(g, roi, tpl, thresh, step)
	if len(ms) == 0 {
		return nil
	}
	best := ms[0]
	for _, m := range ms[1:] {
		if m.Score > best.Score {
			best = m
		}
	}
	return &best
}

func nonMaxSuppression(ms []Match, minIoU float64) []Match {
	if len(ms) < 2 {
		return ms
	}
	sort.Slice(ms, func(i, j int) bool { return ms[i].Score > ms[j].Score })
	keep := make([]Match, 0, len(ms))
	for _, m := range ms {
		dup := false
		for _, k := range keep {
			if m.Overlaps(k, minIoU) {
				dup = true
				break
			}
		}
		if !dup {
			keep = append(keep, m)
		}
	}
	return keep
}

// Signature est un descripteur compact et normalisé d'une zone d'image.
// Elle sert à comparer deux dés entre eux (même type + même nombre de points
// donnent des signatures très proches).
type Signature struct {
	Size int
	V    []float32 // centré puis normalisé L2
}

// SignatureOf réduit le rectangle r à une grille size×size et la normalise.
func SignatureOf(g *Gray, r image.Rectangle, size int) *Signature {
	c := g.Crop(r)
	if c.W < size || c.H < size {
		return nil
	}
	bw, bh := c.W/size, c.H/size
	v := make([]float32, size*size)
	var sum float64
	for by := 0; by < size; by++ {
		for bx := 0; bx < size; bx++ {
			var acc float64
			var cnt int
			for y := by * bh; y < (by+1)*bh; y++ {
				for x := bx * bw; x < (bx+1)*bw; x++ {
					acc += float64(c.Pix[y*c.W+x])
					cnt++
				}
			}
			v[by*size+bx] = float32(acc / float64(cnt))
			sum += acc / float64(cnt)
		}
	}
	mean := float32(sum / float64(size*size))
	var norm float64
	for i := range v {
		v[i] -= mean
		norm += float64(v[i]) * float64(v[i])
	}
	norm = math.Sqrt(norm)
	if norm < 1e-6 {
		return &Signature{Size: size, V: v}
	}
	for i := range v {
		v[i] = float32(float64(v[i]) / norm)
	}
	return &Signature{Size: size, V: v}
}

// Similarity renvoie la corrélation cosinus (0..1) entre deux signatures.
func (s *Signature) Similarity(o *Signature) float32 {
	if s == nil || o == nil || len(s.V) != len(o.V) {
		return 0
	}
	var dot float64
	for i := range s.V {
		dot += float64(s.V[i]) * float64(o.V[i])
	}
	return float32(dot)
}

// SignatureOfRGB construit un descripteur COULEUR d'une zone.
//
// Le gris seul ne distingue pas deux dés de types différents mais de même
// luminance (par exemple un dé rouge et un dé bleu de même clarté) : deux dés
// jugés « identiques » à tort ne fusionnent jamais, ce qui bloque la boucle.
// Passer en couleur triple la séparation entre types de dés.
func SignatureOfRGB(img *image.RGBA, r image.Rectangle, size int) *Signature {
	r = r.Intersect(img.Bounds())
	if r.Dx() < size || r.Dy() < size {
		return nil
	}
	bw, bh := r.Dx()/size, r.Dy()/size
	chans := make([]float64, 3*size*size)
	counts := make([]int, size*size)

	for y := 0; y < r.Dy(); y++ {
		by := y / bh
		if by >= size {
			by = size - 1
		}
		row := (r.Min.Y + y - img.Rect.Min.Y) * img.Stride
		for x := 0; x < r.Dx(); x++ {
			bx := x / bw
			if bx >= size {
				bx = size - 1
			}
			i := row + (r.Min.X+x-img.Rect.Min.X)*4
			cell := by*size + bx
			chans[cell] += float64(img.Pix[i])
			chans[size*size+cell] += float64(img.Pix[i+1])
			chans[2*size*size+cell] += float64(img.Pix[i+2])
			counts[cell]++
		}
	}

	v := make([]float32, 3*size*size)
	for ch := 0; ch < 3; ch++ {
		base := ch * size * size
		var sum float64
		for i := 0; i < size*size; i++ {
			if counts[i] > 0 {
				v[base+i] = float32(chans[base+i] / float64(counts[i]))
			}
			sum += float64(v[base+i])
		}
		mean := sum / float64(size*size)
		for i := 0; i < size*size; i++ {
			v[base+i] -= float32(mean)
		}
	}

	var norm float64
	for _, x := range v {
		norm += float64(x) * float64(x)
	}
	norm = math.Sqrt(norm)
	if norm < 1e-6 {
		return &Signature{Size: size, V: v}
	}
	for i := range v {
		v[i] = float32(float64(v[i]) / norm)
	}
	return &Signature{Size: size, V: v}
}

// Resize renvoie l'image redimensionnée par un facteur (plus proche voisin).
// Sert à adapter les templates à la résolution de capture courante : une
// fenêtre déplacée sur un écran non-Retina est capturée à 1x au lieu de 2x.
func (g *Gray) Resize(f float64) *Gray {
	if g == nil || f <= 0 || math.Abs(f-1) < 1e-6 {
		return g
	}
	w := int(math.Round(float64(g.W) * f))
	h := int(math.Round(float64(g.H) * f))
	if w < 1 || h < 1 {
		return g
	}
	out := NewGray(w, h)
	for y := 0; y < h; y++ {
		sy := int(float64(y) / f)
		if sy >= g.H {
			sy = g.H - 1
		}
		for x := 0; x < w; x++ {
			sx := int(float64(x) / f)
			if sx >= g.W {
				sx = g.W - 1
			}
			out.Pix[y*w+x] = g.Pix[sy*g.W+sx]
		}
	}
	return out
}

// BoxBlur applique un flou moyen de rayon radius (séparable, bords étendus).
func (g *Gray) BoxBlur(radius int) *Gray {
	if g == nil || radius < 1 {
		return g
	}
	w, h := g.W, g.H
	if w < 2 || h < 2 {
		return g
	}
	clamp := func(v, lo, hi int) int {
		if v < lo {
			return lo
		}
		if v > hi {
			return hi
		}
		return v
	}
	win := float64(2*radius + 1)
	tmp := NewGray(w, h)
	for y := 0; y < h; y++ {
		var sum float64
		for x := -radius; x <= radius; x++ {
			sum += float64(g.Pix[y*w+clamp(x, 0, w-1)])
		}
		for x := 0; x < w; x++ {
			tmp.Pix[y*w+x] = float32(sum / win)
			sum += float64(g.Pix[y*w+clamp(x+radius+1, 0, w-1)]) - float64(g.Pix[y*w+clamp(x-radius, 0, w-1)])
		}
	}
	out := NewGray(w, h)
	for x := 0; x < w; x++ {
		var sum float64
		for y := -radius; y <= radius; y++ {
			sum += float64(tmp.Pix[clamp(y, 0, h-1)*w+x])
		}
		for y := 0; y < h; y++ {
			out.Pix[y*w+x] = float32(sum / win)
			sum += float64(tmp.Pix[clamp(y+radius+1, 0, h-1)*w+x]) - float64(tmp.Pix[clamp(y-radius, 0, h-1)*w+x])
		}
	}
	return out
}

// HighPassDiff renvoie l'image privée de ses basses fréquences (g - flou + 128).
//
// C'est la clé pour distinguer deux dés du même type ayant un nombre de points
// différent : la couleur et la silhouette sont retirées, il ne reste que les
// motifs — donc les points. Sans ça, un dé à 2 points et un dé à 6 points du
// même type sont jugés identiques, le jeu refuse la fusion, et le bot se bloque.
func HighPassDiff(g *Gray, radius int) *Gray {
	if g == nil {
		return nil
	}
	blur := g.BoxBlur(radius)
	if blur == nil || len(blur.Pix) != len(g.Pix) {
		return nil
	}
	out := NewGray(g.W, g.H)
	for i := range g.Pix {
		v := g.Pix[i] - blur.Pix[i] + 128
		if v < 0 {
			v = 0
		}
		if v > 255 {
			v = 255
		}
		out.Pix[i] = v
	}
	return out
}

// NCC renvoie la corrélation croisée normalisée (‑1..1) entre deux zones de
// même taille. 1 = identiques, 0 = sans rapport.
func NCC(a, b *Gray) float64 {
	if a == nil || b == nil || a.W != b.W || a.H != b.H || len(a.Pix) == 0 {
		return 0
	}
	n := float64(len(a.Pix))
	var sa, sb float64
	for i := range a.Pix {
		sa += float64(a.Pix[i])
		sb += float64(b.Pix[i])
	}
	ma, mb := sa/n, sb/n
	var num, da, db float64
	for i := range a.Pix {
		x := float64(a.Pix[i]) - ma
		y := float64(b.Pix[i]) - mb
		num += x * y
		da += x * x
		db += y * y
	}
	if da < 1e-9 || db < 1e-9 {
		return 0
	}
	return num / math.Sqrt(da*db)
}

// Similarity renvoie la corrélation entre deux signatures, en tolérant les nil
// (case devenue vide ou nouvellement remplie).
func Similarity(a, b *Signature) float32 {
	if a == nil || b == nil {
		return 0
	}
	return a.Similarity(b)
}

// MeanColor renvoie la couleur moyenne d'une zone (utile pour les heuristiques
// simples, par exemple "bouton actif" vs "bouton grisé").
func MeanColor(img image.Image, r image.Rectangle) color.RGBA {
	r = r.Intersect(img.Bounds())
	if r.Empty() {
		return color.RGBA{}
	}
	var sr, sg, sb, sa, n float64
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			c := color.RGBAModel.Convert(img.At(x, y)).(color.RGBA)
			sr += float64(c.R)
			sg += float64(c.G)
			sb += float64(c.B)
			sa += float64(c.A)
			n++
		}
	}
	return color.RGBA{uint8(sr / n), uint8(sg / n), uint8(sb / n), uint8(sa / n)}
}

// StdDev renvoie l'écart-type des luminances d'une zone. Une case vide du
// plateau est quasi uniforme, donc son écart-type est très bas.
func StdDev(g *Gray, r image.Rectangle) float64 {
	c := g.Crop(r)
	if len(c.Pix) == 0 {
		return 0
	}
	var sum float64
	for _, v := range c.Pix {
		sum += float64(v)
	}
	mean := sum / float64(len(c.Pix))
	var acc float64
	for _, v := range c.Pix {
		d := float64(v) - mean
		acc += d * d
	}
	return math.Sqrt(acc / float64(len(c.Pix)))
}

// PixelTest décrit un test de couleur RGB.
type PixelTest func(r, g, b int) bool

// IsGreen reconnaît le vert franc des boutons d'action (Summon, Co-op).
func IsGreen(r, g, b int) bool { return g >= 140 && g > r+70 && g > b+20 }

// IsYellow reconnaît le jaune doré des boutons de sortie (Return to Lobby).
func IsYellow(r, g, b int) bool { return r > 190 && g > 140 && g < 220 && b < 120 && r > b+90 }

// IsMint reconnaît le vert menthe des boutons d'achat/amélioration du jeu.
func IsMint(r, g, b int) bool {
	return g > 190 && r > 60 && r < 170 && b > 110 && b < 210 && g > r+60
}

// IsRedText reconnaît un texte rouge (prix inaccessible, alerte).
func IsRedText(r, g, b int) bool {
	return r > 140 && g < 90 && b < 90 && r > g+90
}

// ColorBox renvoie la boîte englobante des pixels satisfaisant test dans roi,
// ainsi que leur nombre. Sert à repérer les boutons du jeu sans dépendre de
// leur texte, qui change (coût d'invocation, tickets, récompenses...).
func ColorBox(img *image.RGBA, roi image.Rectangle, test PixelTest) (image.Rectangle, int) {
	roi = roi.Intersect(img.Bounds())
	if roi.Empty() {
		return image.Rectangle{}, 0
	}
	minX, minY := roi.Max.X, roi.Max.Y
	maxX, maxY := roi.Min.X-1, roi.Min.Y-1
	count := 0
	for y := roi.Min.Y; y < roi.Max.Y; y++ {
		row := img.Pix[(y-img.Rect.Min.Y)*img.Stride:]
		for x := roi.Min.X; x < roi.Max.X; x++ {
			i := (x - img.Rect.Min.X) * 4
			if !test(int(row[i]), int(row[i+1]), int(row[i+2])) {
				continue
			}
			count++
			if x < minX {
				minX = x
			}
			if x > maxX {
				maxX = x
			}
			if y < minY {
				minY = y
			}
			if y > maxY {
				maxY = y
			}
		}
	}
	if count == 0 {
		return image.Rectangle{}, 0
	}
	return image.Rect(minX, minY, maxX+1, maxY+1), count
}

// GreenBox renvoie la boîte englobante des pixels verts (boutons d'action).
func GreenBox(img *image.RGBA, roi image.Rectangle) (image.Rectangle, int) {
	return ColorBox(img, roi, IsGreen)
}

// YellowBox renvoie la boîte englobante des pixels jaunes (bouton de sortie).
func YellowBox(img *image.RGBA, roi image.Rectangle) (image.Rectangle, int) {
	return ColorBox(img, roi, IsYellow)
}

// DrawRect dessine un cadre épais sur une image RGBA (debug visuel).
func DrawRect(img *image.RGBA, r image.Rectangle, c color.RGBA, thickness int) {
	r = r.Intersect(img.Bounds())
	if r.Empty() {
		return
	}
	set := func(x, y int) {
		if x < img.Rect.Min.X || y < img.Rect.Min.Y || x >= img.Rect.Max.X || y >= img.Rect.Max.Y {
			return
		}
		i := (y-img.Rect.Min.Y)*img.Stride + (x-img.Rect.Min.X)*4
		img.Pix[i] = c.R
		img.Pix[i+1] = c.G
		img.Pix[i+2] = c.B
		img.Pix[i+3] = 255
	}
	for t := 0; t < thickness; t++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			set(x, r.Min.Y+t)
			set(x, r.Max.Y-1-t)
		}
		for y := r.Min.Y; y < r.Max.Y; y++ {
			set(r.Min.X+t, y)
			set(r.Max.X-1-t, y)
		}
	}
}

// DiffRatio renvoie la proportion de pixels différents (> tol) entre deux
// images grises de même taille. Sert à détecter qu'un écran n'a pas bougé.
func DiffRatio(a, b *Gray, tol float32) float64 {
	if a.W != b.W || a.H != b.H || len(a.Pix) == 0 {
		return 1
	}
	var n int
	for i := range a.Pix {
		d := a.Pix[i] - b.Pix[i]
		if d < 0 {
			d = -d
		}
		if d > tol {
			n++
		}
	}
	return float64(n) / float64(len(a.Pix))
}
