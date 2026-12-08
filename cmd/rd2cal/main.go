// Commande rd2cal : calibration interactive du bot.
//
// Principe : on lance le jeu, on lance rd2cal, et pour chaque élément d'UI on
// clique dessus dans le jeu (le clic est détecté directement). L'outil enregistre la
// position (en pixels de capture) et découpe automatiquement un template PNG
// autour du point, ce qui sert ensuite au bot à reconnaître l'élément.
package main

import (
	"bufio"
	"flag"
	"fmt"
	"image"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"rd2bot/internal/config"
	"rd2bot/internal/device"
	"rd2bot/internal/game"
	"rd2bot/internal/mac"
	"rd2bot/internal/vision"
)

// Mode de cible, choisi par les drapeaux -adb / -serial.
var (
	adbMode   bool
	adbSerial string
)

func main() {
	dir := flag.String("dir", ".", "dossier de travail (config.json, templates/, shots/)")
	flag.BoolVar(&adbMode, "adb", false, "cibler un appareil Android via adb au lieu de la fenêtre macOS")
	flag.StringVar(&adbSerial, "serial", "", "numéro de série adb (si plusieurs appareils)")
	flag.Usage = usage
	flag.Parse()

	if flag.NArg() == 0 {
		usage()
		os.Exit(2)
	}

	cfg, err := config.Load(*dir)
	if err != nil {
		fatal("%v", err)
	}
	cfg.TemplatesDir = filepath.Join(*dir, cfg.TemplatesDir)
	cfg.ShotsDir = filepath.Join(*dir, cfg.ShotsDir)

	switch cmd := flag.Arg(0); cmd {
	case "windows":
		requireMac("windows")
		cmdWindows(cfg)
	case "shot":
		cmdShot(cfg)
	case "set":
		requireMac("set")
		if flag.NArg() < 2 {
			fatal("usage: rd2cal set <element>")
		}
		cmdSet(cfg, *dir, flag.Arg(1))
	case "put":
		if flag.NArg() < 4 {
			fatal("usage: rd2cal put <element> <x> <y>  (pixels de capture)")
		}
		var x, y int
		if _, err := fmt.Sscanf(flag.Arg(2), "%d", &x); err != nil {
			fatal("x invalide: %s", flag.Arg(2))
		}
		if _, err := fmt.Sscanf(flag.Arg(3), "%d", &y); err != nil {
			fatal("y invalide: %s", flag.Arg(3))
		}
		cmdPut(cfg, *dir, flag.Arg(1), x, y)
	case "grid":
		cmdGrid(cfg, *dir, flag.Args()[1:])
	case "show":
		cmdShow(cfg)
	case "probe":
		cmdProbe(cfg)
	case "board":
		cmdBoard(cfg)
	case "drag":
		cmdDrag(cfg, flag.Args()[1:])
	case "mergetest":
		cmdMergeTest(cfg)
	case "upgrade":
		cmdUpgrade(cfg)
	case "pairs":
		cmdPairs(cfg)
	case "highlight":
		cmdHighlight(cfg, flag.Args()[1:])
	case "hotkey":
		requireMac("hotkey")
		mac.PressToggleHotkey()
		fmt.Println("raccourci Ctrl+Alt+Cmd+T envoyé")
	case "targets":
		cmdTargets(cfg, flag.Args()[1:])
	case "summon":
		cmdSummon(cfg, flag.Args()[1:])
	case "tapcell":
		cmdTapCell(cfg, flag.Args()[1:])
	case "click":
		if flag.NArg() < 2 {
			fatal("usage: rd2cal click <element>")
		}
		cmdClick(cfg, flag.Arg(1))
	default:
		fatal("commande inconnue: %s", cmd)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "Mode cible : -adb (téléphone Android via adb) | par défaut : fenêtre macOS")
	fmt.Fprintf(os.Stderr, `rd2cal — calibration du bot Random Dice 2

Commandes:
  windows            liste les fenêtres visibles (pour trouver le jeu)
  shot               capture la fenêtre du jeu dans shots/
  set <element>      enregistre un point d'UI (clique dans le jeu puis Entrée)
  put <element> <x> <y>      enregistre un point à des coordonnées explicites
  grid [--rows N --cols M]   calcule le plateau à partir de board_tl et board_br
  show               affiche la configuration actuelle
  probe              capture et affiche l'état détecté + les scores
  board              diagnostic du plateau (cases lues + image annotée)
  drag r1 c1 r2 c2   glisse le dé de (r1,c1) vers (r2,c2) — test de fusion
  mergetest          test automatique : choisit une paire, glisse, vérifie le résultat
  upgrade            test du panneau Dice Power-Up (ouverture, achat, fermeture)
  pairs              affiche les similitudes entre dés du plateau (capture seule)
  highlight r c [ms] maintient le dé (r,c) pendant ms et capture les cibles surlignées
  hotkey             envoie le raccourci de bascule (Ctrl+Alt+Cmd+T)
  targets r c [ms]         explique pourquoi chaque case est (ou non) une cible de fusion
  summon [n]         invoque n dés (défaut 10) en visant le bouton détecté
  tapcell r c        tape une case du plateau (coordonnées ligne colonne)
  click <element>    clique sur un point calibré (test)

Éléments calibratables:
`)
	keys := make([]string, 0, len(config.KnownElements))
	for k := range config.KnownElements {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(os.Stderr, "  %-9s %s\n", k, config.KnownElements[k])
	}
}

func cmdWindows(cfg *config.Config) {
	wins, err := mac.ListWindows()
	if err != nil {
		fatal("%v", err)
	}
	onScreen := map[uint32]bool{}
	for _, w := range wins {
		onScreen[w.ID] = true
		if w.Layer != 0 || w.W < 100 {
			continue
		}
		fmt.Printf("pid=%-6d %dx%d @%.0f,%.0f  owner=%-22s title=%q\n",
			w.PID, int(w.W), int(w.H), w.X, w.Y, w.Owner, w.Title)
	}

	// Fenêtres non affichées (autre Space, réduites, derrière un plein écran) :
	// on ne les liste que si elles ressemblent au jeu, sinon la liste est noyée.
	if all, err := mac.ListAllWindows(); err == nil {
		for _, w := range all {
			if onScreen[w.ID] || w.Layer != 0 || w.W < 100 || w.H < 100 {
				continue
			}
			if !strings.Contains(strings.ToLower(w.Owner), "dice") {
				continue
			}
			fmt.Printf("pid=%-6d %dx%d @%.0f,%.0f  owner=%-22s title=%q  [HORS ÉCRAN]\n",
				w.PID, int(w.W), int(w.H), w.X, w.Y, w.Owner, w.Title)
		}
	}

	fmt.Println()
	if w, err := mac.FindWindow(cfg.WindowOwner, ""); err == nil {
		fmt.Printf("✓ jeu trouvé avec window_owner=%q : owner=%q %dx%d\n",
			cfg.WindowOwner, w.Owner, int(w.W), int(w.H))
	} else {
		fmt.Printf("✗ %v\n", err)
	}
	if screen, events, _ := mac.Permission(); !screen || !events {
		fmt.Printf("⚠ permissions du terminal : enregistrement écran=%v, accessibilité=%v\n", screen, events)
	}
}

func newBot(cfg *config.Config) *game.Bot {
	if adbMode {
		dev, err := device.NewADB(adbSerial)
		if err != nil {
			fatal("appareil Android introuvable: %v\nVérifie `adb devices`.", err)
		}
		b, err := game.NewWith(cfg, dev)
		if err != nil {
			fatal("initialisation impossible: %v", err)
		}
		return b
	}
	b, err := game.New(cfg)
	if err != nil {
		fatal("jeu introuvable: %v\nLance Random Dice 2 puis réessaie.", err)
	}
	return b
}

// requireMac refuse les commandes intrinsèquement liées à macOS : capture de
// fenêtre, position de la souris, raccourci clavier global.
func requireMac(cmd string) {
	if !adbMode {
		return
	}
	fatal("« %s » est une commande macOS : elle n'a pas de sens en mode -adb.\n"+
		"Pour calibrer un téléphone : `rd2cal shot` pour la capture, puis "+
		"`rd2cal put <element> <x> <y>` avec les coordonnées relevées dessus.", cmd)
}

func cmdShot(cfg *config.Config) {
	b := newBot(cfg)
	f, err := b.Capture()
	if err != nil {
		fatal("%v", err)
	}
	path, err := b.SaveShot(f, "cal")
	if err != nil {
		fatal("%v", err)
	}
	fmt.Printf("capture %dx%d sur %s -> %s\n",
		f.RGBA.Bounds().Dx(), f.RGBA.Bounds().Dy(), b.Dev.Name(), path)
}

func cmdSet(cfg *config.Config, dir, name string) {
	if _, ok := config.KnownElements[name]; !ok {
		fatal("élément inconnu: %q (voir rd2cal sans argument)", name)
	}
	b := newBot(cfg)

	fmt.Printf("\n→ Clique sur « %s » dans le jeu\n  (%s)\n", name, config.KnownElements[name])
	fmt.Print("  (ou, sans quitter ce terminal, place la souris dessus et appuie sur Entrée)\n")

	f, cx, cy := waitPointInGame(b)

	cfg.Points[name] = config.Point{X: cx, Y: cy}
	if err := saveTemplateFor(cfg, f, name, cx, cy); err != nil {
		fatal("%v", err)
	}

	if name == "board_tl" || name == "board_br" {
		fmt.Print("  Astuce: pense à lancer `rd2cal grid` une fois les deux coins posés.\n")
	}

	if err := cfg.Save(dir); err != nil {
		fatal("%v", err)
	}
}

// saveTemplateFor découpe et enregistre le template PNG autour d'un point.
func saveTemplateFor(cfg *config.Config, f *game.Frame, name string, cx, cy int) error {
	// Les coins du plateau ne servent qu'à définir la géométrie : un template
	// n'aurait aucun sens (c'est une tuile vide au milieu d'autres tuiles).
	if strings.HasPrefix(name, "board_") {
		fmt.Printf("  point (%d,%d) enregistré (pas de template pour un repère géométrique)\n", cx, cy)
		return nil
	}
	const size = 96
	r := image.Rect(cx-size/2, cy-size/2, cx+size/2, cy+size/2).Intersect(f.Gray.Bounds())
	if r.Dx() < 24 || r.Dy() < 24 {
		fmt.Printf("  point (%d,%d) enregistré (template trop près du bord, ignoré)\n", cx, cy)
		return nil
	}
	if err := os.MkdirAll(cfg.TemplatesDir, 0o755); err != nil {
		return err
	}
	if err := f.Gray.Crop(r).SavePNG(cfg.TemplatePath(name)); err != nil {
		return fmt.Errorf("template: %w", err)
	}
	fmt.Printf("  point (%d,%d) + template %dx%d ok\n", cx, cy, r.Dx(), r.Dy())
	return nil
}

// cmdPut enregistre un point à des coordonnées explicites, sans interaction.
func cmdPut(cfg *config.Config, dir, name string, x, y int) {
	if _, ok := config.KnownElements[name]; !ok {
		fatal("élément inconnu: %q (voir rd2cal sans argument)", name)
	}
	b := newBot(cfg)
	f, err := b.Capture()
	if err != nil {
		fatal("%v", err)
	}
	if x < 0 || y < 0 || x >= f.Gray.W || y >= f.Gray.H {
		fatal("point (%d,%d) hors de la capture %dx%d", x, y, f.Gray.W, f.Gray.H)
	}
	cfg.Points[name] = config.Point{X: x, Y: y}
	if err := saveTemplateFor(cfg, f, name, x, y); err != nil {
		fatal("%v", err)
	}
	if err := cfg.Save(dir); err != nil {
		fatal("%v", err)
	}
}

func cmdGrid(cfg *config.Config, dir string, args []string) {
	fs := flag.NewFlagSet("grid", flag.ExitOnError)
	rows := fs.Int("rows", cfg.Grid.Rows, "nombre de lignes")
	cols := fs.Int("cols", cfg.Grid.Cols, "nombre de colonnes")
	_ = fs.Parse(args)

	tl, ok1 := cfg.Point("board_tl")
	br, ok2 := cfg.Point("board_br")
	if !ok1 || !ok2 {
		fatal("calibre d'abord board_tl et board_br (rd2cal set board_tl)")
	}
	cfg.Grid = config.Grid{
		X: tl.X, Y: tl.Y,
		W: br.X - tl.X, H: br.Y - tl.Y,
		Rows: *rows, Cols: *cols,
	}
	// Les cases sont carrées : on impose la hauteur à partir du pas horizontal,
	// sinon une calibration en 4 lignes laisserait une hauteur incohérente.
	if *cols > 0 && *rows > 0 {
		pitch := cfg.Grid.W / *cols
		if pitch > 40 {
			cfg.Grid.H = pitch * *rows
		}
	}
	if !cfg.Grid.Valid() || cfg.Grid.W <= 0 || cfg.Grid.H <= 0 {
		fatal("géométrie invalide: TL=(%d,%d) BR=(%d,%d)", tl.X, tl.Y, br.X, br.Y)
	}
	if err := cfg.Save(dir); err != nil {
		fatal("%v", err)
	}
	fmt.Printf("plateau: %dx%d px, %d lignes x %d colonnes (case %.0fx%.0f)\n",
		cfg.Grid.W, cfg.Grid.H, cfg.Grid.Rows, cfg.Grid.Cols,
		float64(cfg.Grid.W)/float64(cfg.Grid.Cols), float64(cfg.Grid.H)/float64(cfg.Grid.Rows))
	fmt.Printf("décalage ancre (bouton Summon): %d,%d\n", cfg.GridOffX, cfg.GridOffY)
}

func cmdShow(cfg *config.Config) {
	fmt.Printf("fenêtre     : owner=%q title=%q\n", cfg.WindowOwner, cfg.WindowTitle)
	fmt.Printf("capture     : %dx%d  seuil=%.2f  rayon=%d\n", cfg.CaptureW, cfg.CaptureH, cfg.Threshold, cfg.SearchRadius)
	fmt.Printf("fusion      : %s\n", cfg.MergeMode)
	fmt.Printf("cadences    : poll=%dms summon=%dms merge=%dms upgrade=%dms\n",
		cfg.Timings.PollMS, cfg.Timings.SummonMS, cfg.Timings.MergeMS, cfg.Timings.UpgradeMS)
	fmt.Printf("geste fusion: maintien=%dms pas=%dx%dms relache=%dms verif=%dms\n",
		cfg.Gesture.HoldMS, cfg.Gesture.DragSteps, cfg.Gesture.DragStepMS, cfg.Gesture.DropPauseMS, cfg.Gesture.VerifyMS)
	fmt.Printf("amélioration: %d boutons à partir de (%d,%d), pas %d\n",
		cfg.PowerUp.Count, cfg.PowerUp.X0, cfg.PowerUp.RowY, cfg.PowerUp.DX)
	if cfg.Upgrade.Disabled {
		fmt.Println("amélioration: DÉSACTIVÉE (upgrade.disabled = true)")
	} else {
		fmt.Printf("amélioration: achat seulement si au moins %d bouton(s) abordable(s)\n",
			cfg.Upgrade.MinAffordable)
	}
	if cfg.Grid.Valid() {
		fmt.Printf("plateau     : %d,%d %dx%d (%dx%d)\n", cfg.Grid.X, cfg.Grid.Y, cfg.Grid.W, cfg.Grid.H, cfg.Grid.Rows, cfg.Grid.Cols)
	} else {
		fmt.Println("plateau     : non calibré")
	}
	fmt.Println("points:")
	for k, v := range cfg.Points {
		mark := ""
		if _, err := os.Stat(cfg.TemplatePath(k)); err == nil {
			mark = " +template"
		}
		fmt.Printf("  %-9s (%d,%d)%s\n", k, v.X, v.Y, mark)
	}
}

func cmdProbe(cfg *config.Config) {
	b := newBot(cfg)
	f, err := b.Capture()
	if err != nil {
		fatal("%v", err)
	}
	fmt.Printf("capture %dx%d, templates chargés: %d noms\n", f.Gray.W, f.Gray.H, len(b.Tpls))
	for name := range cfg.Points {
		if !b.HasTemplate(name) {
			continue
		}
		m := b.Find(f, name)
		if m == nil {
			fmt.Printf("  %-9s absent (score < %.2f)\n", name, cfg.Threshold)
			continue
		}
		cxm, cym := m.Center()
		fmt.Printf("  %-9s score %.3f @ (%d,%d)\n", name, m.Score, cxm, cym)
	}
	fmt.Printf("état détecté: %s\n", b.Detect(f))

	dies := b.ReadBoard(f, 16, 6)
	fmt.Printf("plateau: %d dés lus\n", len(dies))
	if p := game.FindPair(dies, 0.90); p != nil {
		fmt.Printf("meilleure paire: sim=%.3f case(%d,%d)<->(%d,%d)\n",
			p.Sim, p.A.Row, p.A.Col, p.B.Row, p.B.Col)
	}
}

// cmdBoard affiche un diagnostic du plateau : quelles cases sont vues comme
// occupées, avec quel contraste, et sauvegarde une image annotée pour vérifier
// visuellement que la grille est bien alignée sur les tuiles.
func cmdBoard(cfg *config.Config) {
	b := newBot(cfg)
	f, err := b.Capture()
	if err != nil {
		fatal("%v", err)
	}

	lay := b.DetectGrid(f)
	if lay == nil {
		fatal("plateau non détecté — le jeu doit être en partie avec le bouton Summon visible")
	}
	if st := b.Detect(f); st != game.StateInGame {
		fatal("pas en partie (état détecté: %s) — le diagnostic du plateau n'a de sens qu'en jeu", st)
	}
	grid := lay.Grid
	cells := game.CellsOf(grid)

	const minContrast = 6
	dies := b.ReadBoardIn(f, grid, 20, minContrast)
	occupied := make(map[[2]int]game.Die, len(dies))
	for _, d := range dies {
		occupied[[2]int{d.Cell.Row, d.Cell.Col}] = d
	}

	fmt.Printf("grille détectée: %s  pas=%d  confiance=%.2f\n",
		game.DescribeGrid(grid), lay.Pitch, lay.Confiance)
	fmt.Printf("%d cases occupées sur %d (seuil contraste %.0f)\n",
		len(dies), grid.Rows*grid.Cols, float64(minContrast))
	fmt.Println("  [ 12.3] = dé détecté (écart-type)    [ . 2] = case vide")

	vis := image.NewRGBA(f.RGBA.Bounds())
	copy(vis.Pix, f.RGBA.Pix)
	red := color.RGBA{255, 0, 0, 255}
	blue := color.RGBA{0, 120, 255, 255}

	for r := 0; r < grid.Rows; r++ {
		fmt.Printf("  ligne %d: ", r)
		for c := 0; c < grid.Cols; c++ {
			cell := cellAt(cells, r, c)
			if d, ok := occupied[[2]int{r, c}]; ok {
				fmt.Printf("[%5.1f] ", d.Score)
				vision.DrawRect(vis, cell.Rect.Inset(2), red, 3)
			} else {
				sd := vision.StdDev(f.Gray, cell.Inner(0.18))
				fmt.Printf("[ .%3.0f ] ", sd)
				vision.DrawRect(vis, cell.Rect.Inset(2), blue, 1)
			}
		}
		fmt.Println()
	}

	if p, ok := cfg.Point("summon"); ok {
		if m := b.GreenButtonIn(f, p, 200, 90, 12000); m != nil {
			cx, cy := m.Center()
			fmt.Printf("bouton summon vert: %dx%d, centre (%d,%d)\n", m.W, m.H, cx, cy)
			vision.DrawRect(vis, image.Rect(m.X, m.Y, m.X+m.W, m.Y+m.H), color.RGBA{255, 255, 0, 255}, 3)
		} else {
			fmt.Println("bouton summon vert: NON détecté")
		}
	}

	if err := os.MkdirAll(cfg.ShotsDir, 0o755); err != nil {
		fatal("%v", err)
	}
	path := filepath.Join(cfg.ShotsDir, "board_debug.png")
	if err := vision.SaveRGBA(path, vis); err != nil {
		fatal("%v", err)
	}
	fmt.Printf("image annotée: %s\n", path)
}

func cellAt(cells []game.Cell, row, col int) game.Cell {
	for _, c := range cells {
		if c.Row == row && c.Col == col {
			return c
		}
	}
	return game.Cell{}
}

func center(c game.Cell) config.Point {
	return config.Point{
		X: c.Rect.Min.X + c.Rect.Dx()/2,
		Y: c.Rect.Min.Y + c.Rect.Dy()/2,
	}
}

// cmdDrag glisse un dé d'une case à une autre (test manuel de la fusion).
func cmdDrag(cfg *config.Config, args []string) {
	if len(args) < 4 {
		fatal("usage: rd2cal drag <r1> <c1> <r2> <c2>")
	}
	var v [4]int
	for i := 0; i < 4; i++ {
		if _, err := fmt.Sscanf(args[i], "%d", &v[i]); err != nil {
			fatal("argument %d invalide: %q", i+1, args[i])
		}
	}
	b := newBot(cfg)
	from := cellAt(b.Cells(), v[0], v[1])
	to := cellAt(b.Cells(), v[2], v[3])
	if from.Rect.Empty() || to.Rect.Empty() {
		fatal("cases hors plateau (%dx%d)", cfg.Grid.Rows, cfg.Grid.Cols)
	}
	a, bb := center(from), center(to)
	fmt.Printf("drag (%d,%d)->(%d,%d) : capture (%d,%d) -> (%d,%d)\n",
		v[0], v[1], v[2], v[3], a.X, a.Y, bb.X, bb.Y)
	b.DragPoint(a, bb)
	fmt.Println("fait")
}

// cmdTapCell tape une case du plateau.
func cmdTapCell(cfg *config.Config, args []string) {
	if len(args) < 2 {
		fatal("usage: rd2cal tapcell <r> <c>")
	}
	var r, c int
	fmt.Sscanf(args[0], "%d", &r)
	fmt.Sscanf(args[1], "%d", &c)
	b := newBot(cfg)
	cell := cellAt(b.Cells(), r, c)
	if cell.Rect.Empty() {
		fatal("case hors plateau (%dx%d)", cfg.Grid.Rows, cfg.Grid.Cols)
	}
	p := center(cell)
	fmt.Printf("tap case (%d,%d) : capture (%d,%d)\n", r, c, p.X, p.Y)
	b.Click(p)
}

// cmdMergeTest vérifie automatiquement que le glisser-déposer fusionne bien
// deux dés identiques.
//
// Déroulé : capture -> détection d'une paire de dés identiques -> glisser ->
// re-capture -> comparaison. Le verdict repose sur deux signaux : le nombre de
// dés sur le plateau (une fusion en consomme un) et la similitude des cases
// visées avant/après (une fusion les change fortement).
func cmdMergeTest(cfg *config.Config) {
	b := newBot(cfg)

	before, err := b.Capture()
	if err != nil {
		fatal("%v", err)
	}
	lay := b.DetectGrid(before)
	if lay == nil {
		fatal("plateau non détecté — mets-toi en partie avec le bouton Summon visible")
	}
	dies := b.ReadBoardIn(before, lay.Grid, 20, 20)
	if len(dies) < 2 {
		fatal("moins de 2 dés sur le plateau")
	}

	var pair *game.Pair
	for _, th := range []float32{0.95, 0.92, 0.88} {
		if pair = game.FindPair(dies, th); pair != nil {
			break
		}
	}
	if pair == nil {
		fatal("aucune paire de dés identiques — invoque d'abord quelques dés")
	}

	keyA := [2]int{pair.A.Row, pair.A.Col}
	keyB := [2]int{pair.B.Row, pair.B.Col}
	sigBefore := make(map[[2]int]*vision.Signature, len(dies))
	for _, d := range dies {
		sigBefore[[2]int{d.Cell.Row, d.Cell.Col}] = d.Sig
	}

	fmt.Printf("grille     : %s (confiance %.2f)\n", game.DescribeGrid(lay.Grid), lay.Confiance)
	fmt.Printf("dés lus    : %d\n", len(dies))
	fmt.Printf("paire      : (%d,%d) -> (%d,%d)  similitude %.3f\n",
		keyA[0], keyA[1], keyB[0], keyB[1], pair.Sim)

	saveAnnotated(b, before, lay.Grid, keyA, keyB, "mergetest_avant")

	fmt.Println("glisser-déposer...")
	b.DragPoint(center(pair.A), center(pair.B))
	time.Sleep(1600 * time.Millisecond)

	after, err := b.Capture()
	if err != nil {
		fatal("%v", err)
	}
	lay2 := b.DetectGrid(after)
	if lay2 == nil {
		fatal("plateau perdu après le glisser (écran changé ?)")
	}
	diesAfter := b.ReadBoardIn(after, lay2.Grid, 20, 20)
	sigAfter := make(map[[2]int]*vision.Signature, len(diesAfter))
	for _, d := range diesAfter {
		sigAfter[[2]int{d.Cell.Row, d.Cell.Col}] = d.Sig
	}
	saveAnnotated(b, after, lay2.Grid, keyA, keyB, "mergetest_apres")

	simA := vision.Similarity(sigBefore[keyA], sigAfter[keyA])
	simB := vision.Similarity(sigBefore[keyB], sigAfter[keyB])
	fmt.Printf("dés avant/après   : %d -> %d\n", len(dies), len(diesAfter))
	fmt.Printf("case (%d,%d)        : similitude %.3f\n", keyA[0], keyA[1], simA)
	fmt.Printf("case (%d,%d)        : similitude %.3f\n", keyB[0], keyB[1], simB)

	changed := simA < 0.90 || simB < 0.90
	consumed := len(diesAfter) < len(dies)
	switch {
	case changed && consumed:
		fmt.Println("RESULTAT: FUSION OK")
	case changed:
		fmt.Println("RESULTAT: FUSION PROBABLE (cases modifiées, compte ambigu)")
	case consumed:
		fmt.Println("RESULTAT: FUSION PROBABLE (un dé en moins, cases peu modifiées)")
	default:
		fmt.Println("RESULTAT: AUCUNE FUSION — le glisser n'est pas pris en compte")
	}
}

// saveAnnotated enregistre une capture avec la grille et la paire visée.
func saveAnnotated(b *game.Bot, f *game.Frame, g config.Grid, a, bb [2]int, tag string) {
	vis := image.NewRGBA(f.RGBA.Bounds())
	copy(vis.Pix, f.RGBA.Pix)
	for _, c := range game.CellsOf(g) {
		col := color.RGBA{0, 255, 0, 255}
		if (c.Row == a[0] && c.Col == a[1]) || (c.Row == bb[0] && c.Col == bb[1]) {
			col = color.RGBA{255, 0, 255, 255}
		}
		vision.DrawRect(vis, c.Rect.Inset(3), col, 3)
	}
	path, err := b.SaveShot(f, tag)
	if err != nil {
		return
	}
	if err := vision.SaveRGBA(path, vis); err != nil {
		fmt.Printf("  (impossible d'écrire %s: %v)\n", path, err)
		return
	}
	fmt.Printf("image: %s\n", path)
}

// cmdSummon invoque des dés en cliquant sur le bouton vert réellement détecté
// (et non sur un point figé), ce qui reste juste même si l'UI se décale.
func cmdSummon(cfg *config.Config, args []string) {
	n := 10
	if len(args) > 0 {
		fmt.Sscanf(args[0], "%d", &n)
	}
	b := newBot(cfg)
	p, ok := cfg.Point("summon")
	if !ok {
		fatal("point summon non calibré")
	}
	ok_ := 0
	for i := 0; i < n; i++ {
		f, err := b.Capture()
		if err != nil {
			fatal("%v", err)
		}
		m := b.GreenButtonIn(f, p, 200, 90, 12000)
		if m == nil {
			fmt.Printf("  %d/%d: bouton absent (SP insuffisant ou panneau ouvert)\n", i+1, n)
			time.Sleep(600 * time.Millisecond)
			continue
		}
		cx, cy := m.Center()
		b.ClickCapture(cx, cy)
		ok_++
		fmt.Printf("  %d/%d: summon @ (%d,%d)\n", i+1, n, cx, cy)
		time.Sleep(450 * time.Millisecond)
	}
	fmt.Printf("%d invocations sur %d\n", ok_, n)
}

// cmdUpgrade teste l'interaction avec le panneau « Dice Power-Up » :
// ouverture, lecture des boutons et de leur abordabilité, un achat, fermeture.
func cmdUpgrade(cfg *config.Config) {
	b := newBot(cfg)
	f, err := b.Capture()
	if err != nil {
		fatal("%v", err)
	}
	if st := b.Detect(f); st != game.StateInGame {
		fatal("il faut être en partie (état détecté: %s) — la barre Dice Power-Up n'existe qu'en jeu", st)
	}
	bar, ok := cfg.Point("powerup")
	if !ok {
		fatal("point powerup non calibré — `rd2cal set powerup`")
	}

	fmt.Printf("ouverture du panneau (clic en %d,%d)...\n", bar.X, bar.Y)
	b.Click(bar)
	time.Sleep(850 * time.Millisecond)

	f2, err := b.Capture()
	if err != nil {
		fatal("%v", err)
	}
	if path, err := b.SaveShot(f2, "upgrade_panneau"); err == nil {
		fmt.Printf("capture: %s\n", path)
	}

	btns := b.UpgradeButtons(f2)
	fmt.Printf("%d boutons détectés (attendu: %d)\n", len(btns), cfg.PowerUp.Count)
	if len(btns) == 0 {
		fatal("panneau non reconnu — la position du clic sur la barre est à ajuster")
	}

	buyable := 0
	for i, bt := range btns {
		state := "trop cher"
		if bt.Affordable {
			state = "achetable"
			buyable++
		}
		fmt.Printf("  bouton %d en (%d,%d): %s\n", i+1, bt.Center.X, bt.Center.Y, state)
	}

	bought := 0
	for _, bt := range btns {
		if !bt.Affordable {
			continue
		}
		fmt.Printf("  achat en (%d,%d)\n", bt.Center.X, bt.Center.Y)
		b.Click(bt.Center)
		bought++
		time.Sleep(450 * time.Millisecond)
		break
	}

	if c, ok := cfg.Point("powerup_close"); ok {
		b.Click(c)
	} else {
		b.Click(bar)
	}
	time.Sleep(400 * time.Millisecond)
	f3, err := b.Capture()
	if err == nil {
		if path, err := b.SaveShot(f3, "upgrade_apres"); err == nil {
			fmt.Printf("capture après: %s\n", path)
		}
	}
	fmt.Printf("résultat: %d achetables, %d acheté(s), panneau refermé\n", buyable, bought)
}

// cmdPairs affiche les similitudes calculées entre les dés du plateau.
// Outil de réglage : capture seule, aucun clic envoyé au jeu.
func cmdPairs(cfg *config.Config) {
	b := newBot(cfg)
	f, err := b.Capture()
	if err != nil {
		fatal("%v", err)
	}
	lay := b.DetectGrid(f)
	if lay == nil {
		fatal("plateau non détecté — il faut être en partie")
	}
	if st := b.Detect(f); st != game.StateInGame {
		fatal("pas en partie (état détecté: %s) — les mesures sur un autre écran "+
			"ne veulent rien dire (le décor produit de faux dés)", st)
	}
	dies := b.ReadBoardIn(f, lay.Grid, 20, 20)
	if len(dies) < 2 {
		fatal("%d dé(s) seulement sur le plateau", len(dies))
	}
	fmt.Printf("%d dés lus sur %d cases (grille %s)\n",
		len(dies), lay.Grid.Rows*lay.Grid.Cols, game.DescribeGrid(lay.Grid))

	pairs := game.FindPairs(dies, -1)
	fmt.Printf("%d paires retenues après pré-filtre couleur (seuil 0.80)\n", len(pairs))

	// Diagnostic brut : tous les couples, sans aucun filtre.
	type raw struct {
		a, b     game.Die
		colorSim float64
		ncc      float64
	}
	all := make([]raw, 0, len(dies)*(len(dies)-1)/2)
	for i := 0; i < len(dies); i++ {
		for j := i + 1; j < len(dies); j++ {
			all = append(all, raw{
				a: dies[i], b: dies[j],
				colorSim: float64(dies[i].Sig.Similarity(dies[j].Sig)),
				ncc:      vision.NCC(dies[i].Pat, dies[j].Pat),
			})
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].ncc > all[j].ncc })
	fmt.Println("meilleurs couples par motif (ncc) — couleur / motif :")
	for i, r := range all {
		if i >= 12 {
			break
		}
		fmt.Printf("  (%d,%d)<->(%d,%d)  couleur=%.3f  motif=%.3f\n",
			r.a.Cell.Row, r.a.Cell.Col, r.b.Cell.Row, r.b.Cell.Col, r.colorSim, r.ncc)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].colorSim > all[j].colorSim })
	fmt.Println("meilleurs couples par couleur :")
	for i, r := range all {
		if i >= 5 {
			break
		}
		fmt.Printf("  (%d,%d)<->(%d,%d)  couleur=%.3f  motif=%.3f\n",
			r.a.Cell.Row, r.a.Cell.Col, r.b.Cell.Row, r.b.Cell.Col, r.colorSim, r.ncc)
	}

	// Image annotée : permet de vérifier à l'œil quelles cases contiennent
	// réellement les mêmes dés.
	vis := image.NewRGBA(f.RGBA.Bounds())
	copy(vis.Pix, f.RGBA.Pix)
	for _, d := range dies {
		vision.DrawRect(vis, d.Cell.Rect.Inset(2), color.RGBA{0, 255, 0, 255}, 2)
	}
	if err := os.MkdirAll(cfg.ShotsDir, 0o755); err == nil {
		path := filepath.Join(cfg.ShotsDir, "pairs_board.png")
		if err := vision.SaveRGBA(path, vis); err == nil {
			fmt.Printf("image annotée: %s\n", path)
		}
	}
}

// cmdHighlight maintient un dé enfoncé et capture l'écran pour révéler quelles
// cases le jeu surligne comme cibles de fusion valides.
func cmdHighlight(cfg *config.Config, args []string) {
	if len(args) < 2 {
		fatal("usage: rd2cal highlight <r> <c>")
	}
	var row, col int
	fmt.Sscanf(args[0], "%d", &row)
	fmt.Sscanf(args[1], "%d", &col)
	delayMS := 320
	if len(args) > 2 {
		fmt.Sscanf(args[2], "%d", &delayMS)
	}

	b := newBot(cfg)
	before, err := b.Capture()
	if err != nil {
		fatal("%v", err)
	}
	lay := b.DetectGrid(before)
	if lay == nil {
		fatal("plateau non détecté")
	}
	if st := b.Detect(before); st != game.StateInGame {
		fatal("pas en partie (état: %s)", st)
	}

	cells := game.CellsOf(lay.Grid)
	cell := cellAt(cells, row, col)
	if cell.Rect.Empty() {
		fatal("case (%d,%d) hors plateau", row, col)
	}
	p := center(cell)
	sx, sy := b.ToScreen(p)

	fmt.Printf("appui sur la case (%d,%d) → écran (%.0f,%.0f), maintien %d ms\n", row, col, sx, sy, delayMS)
	mac.MouseDown(sx, sy)
	time.Sleep(time.Duration(delayMS) * time.Millisecond)

	during, err := b.Capture()
	// On relâche 4 px plus loin : un relâchement pile sur place ouvrirait la
	// fiche du dé, alors qu'un micro-glissement reste dans la même case.
	mac.Move(sx+4, sy)
	mac.MouseUp(sx+4, sy)
	if err != nil {
		fatal("%v", err)
	}

	if path, err := b.SaveShot(during, "highlight_pendant"); err == nil {
		fmt.Printf("capture pendant l'appui: %s\n", path)
	}

	type cellDiff struct {
		Cell game.Cell
		Diff float64
	}
	diffs := make([]cellDiff, 0, len(cells))
	for _, cc := range cells {
		inner := cc.Rect.Inset(6)
		ma := vision.MeanColor(before.RGBA, inner)
		mb := vision.MeanColor(during.RGBA, inner)
		d := math.Abs(float64(ma.R)-float64(mb.R)) + math.Abs(float64(ma.G)-float64(mb.G)) + math.Abs(float64(ma.B)-float64(mb.B))
		diffs = append(diffs, cellDiff{Cell: cc, Diff: d})
	}
	sort.Slice(diffs, func(i, j int) bool { return diffs[i].Diff > diffs[j].Diff })
	fmt.Println("cases les plus modifiées pendant l'appui (candidats surlignés) :")
	for i, d := range diffs {
		if i >= 15 {
			break
		}
		fmt.Printf("  (%d,%d) delta=%.1f\n", d.Cell.Row, d.Cell.Col, d.Diff)
	}
}

// cmdTargets explique, case par case, pourquoi elle est retenue ou non comme
// cible de fusion. Outil de diagnostic : il appuie réellement sur un dé.
func cmdTargets(cfg *config.Config, args []string) {
	if len(args) < 2 {
		fatal("usage: rd2cal targets <r> <c> [ms]")
	}
	var row, col int
	fmt.Sscanf(args[0], "%d", &row)
	fmt.Sscanf(args[1], "%d", &col)
	hold := cfg.Gesture.HoldMS
	if len(args) > 2 {
		fmt.Sscanf(args[2], "%d", &hold)
	}

	b := newBot(cfg)
	before, err := b.Capture()
	if err != nil {
		fatal("%v", err)
	}
	lay := b.DetectGrid(before)
	if lay == nil {
		fatal("plateau non détecté")
	}
	if st := b.Detect(before); st != game.StateInGame {
		fatal("pas en partie (état: %s)", st)
	}
	cells := game.CellsOf(lay.Grid)
	src := cellAt(cells, row, col)
	if src.Rect.Empty() {
		fatal("case (%d,%d) hors plateau", row, col)
	}

	occupied := make(map[[2]int]bool)
	for _, d := range b.ReadBoardIn(before, lay.Grid, 20, 10) {
		occupied[[2]int{d.Cell.Row, d.Cell.Col}] = true
	}

	pt := center(src)
	sx, sy := b.ToScreen(pt)
	boardLum := func(f *game.Frame) float64 {
		g := lay.Grid
		m := vision.MeanColor(f.RGBA, image.Rect(g.X, g.Y, g.X+g.W, g.Y+g.H))
		return 0.299*float64(m.R) + 0.587*float64(m.G) + 0.114*float64(m.B)
	}
	lumBefore := boardLum(before)

	fmt.Printf("appui sur (%d,%d), maintien %d ms\n\n", row, col, hold)
	mac.MouseDown(sx, sy)
	time.Sleep(time.Duration(hold) * time.Millisecond)
	during, err := b.Capture()
	b.CancelDrag(sx, sy, lay.Grid)
	if err != nil {
		fatal("%v", err)
	}

	// Contrôle : après annulation, le plateau doit retrouver sa luminosité.
	// S'il s'est assombri, le jeu a ouvert la fiche du dé et toute lecture
	// suivante serait fausse.
	time.Sleep(300 * time.Millisecond)
	if after, err := b.Capture(); err == nil {
		lumAfter := boardLum(after)
		state := "plateau normal"
		if lumBefore-lumAfter > 25 {
			state = "ÉCRAN ASSOMBRI (fiche du dé ouverte) — lecture invalide"
		}
		fmt.Printf("luminosité plateau : avant %.1f, après annulation %.1f → %s\n",
			lumBefore, lumAfter, state)

		// L'annulation a-t-elle déplacé le dé ? C'est ce qui fausserait toutes
		// les lectures suivantes.
		afterDice := make(map[[2]int]bool)
		for _, d := range b.ReadBoardIn(after, lay.Grid, 20, 10) {
			afterDice[[2]int{d.Cell.Row, d.Cell.Col}] = true
		}
		var moved []string
		for k := range occupied {
			if !afterDice[k] {
				moved = append(moved, fmt.Sprintf("(%d,%d) vidée", k[0], k[1]))
			}
		}
		for k := range afterDice {
			if !occupied[k] {
				moved = append(moved, fmt.Sprintf("(%d,%d) apparue", k[0], k[1]))
			}
		}
		sort.Strings(moved)
		if len(moved) == 0 {
			fmt.Printf("plateau après annulation : inchangé (%d dés)\n\n", len(afterDice))
		} else {
			fmt.Printf("plateau après annulation : MODIFIÉ — %v\n\n", moved)
		}
	}

	fmt.Println("case    occ  stdAvant  stdPend  baisse  verdict")
	for _, cc := range cells {
		inner := cc.Rect.Inset(6)
		sb := vision.StdDev(before.Gray, inner)
		sd := vision.StdDev(during.Gray, inner)
		ma := vision.MeanColor(before.RGBA, inner)
		mb := vision.MeanColor(during.RGBA, inner)
		la := 0.299*float64(ma.R) + 0.587*float64(ma.G) + 0.114*float64(ma.B)
		lb := 0.299*float64(mb.R) + 0.587*float64(mb.G) + 0.114*float64(mb.B)
		drop := la - lb
		isOcc := occupied[[2]int{cc.Row, cc.Col}]

		mark := "-"
		if isOcc {
			mark = "X"
		}
		verdict := "CIBLE"
		switch {
		case cc.Row == row && cc.Col == col:
			verdict = "source"
		case !isOcc:
			verdict = "refus: non occupee"
		case sb < game.TargetMinContrast:
			verdict = "refus: plat avant"
		case sd < game.TargetMinContrast:
			verdict = "refus: plat pendant"
		case drop >= game.DimThreshold:
			verdict = "refus: assombrie"
		}
		fmt.Printf("(%d,%d)   %s  %8.1f  %7.1f  %6.1f  %s\n",
			cc.Row, cc.Col, mark, sb, sd, drop, verdict)
	}
}

func cmdClick(cfg *config.Config, name string) {
	b := newBot(cfg)
	p, ok := cfg.Point(name)
	if !ok {
		fatal("point %q non calibré", name)
	}
	x, y := b.ToScreen(p)
	fmt.Printf("clic sur %s: capture(%d,%d) -> écran(%.1f,%.1f)\n", name, p.X, p.Y, x, y)
	b.Click(p)
}

// waitPointInGame attend que l'utilisateur désigne un point du jeu, et renvoie
// une capture prise AVANT le clic ainsi que le point en pixels de capture.
//
// Deux façons de désigner le point :
//   - cliquer dedans : le clic est détecté directement, sans repasser par le
//     terminal. C'est indispensable : lire la souris au moment de l'appui sur
//     Entrée donnait la position du terminal (il faut cliquer dessus pour lui
//     rendre le focus), d'où un « clic hors de la fenêtre » systématique ;
//   - survoler le point sans cliquer, le terminal gardant le focus, puis Entrée.
//
// La capture de référence est celle qui précède le clic : le jeu réagit au clic
// (changement d'écran), et le template découpé doit montrer le bouton lui-même.
func waitPointInGame(b *game.Bot) (*game.Frame, int, int) {
	enter := make(chan struct{}, 1)
	go func() {
		sc := bufio.NewScanner(os.Stdin)
		for sc.Scan() {
			enter <- struct{}{}
		}
	}()

	inGame := func(mx, my float64) (int, int, bool) {
		bx, by, bw, bh := b.Dev.Bounds()
		cx, cy := b.Dev.ToCapture(mx, my)
		ok := mx >= bx && my >= by && mx < bx+bw && my < by+bh
		return cx, cy, ok
	}

	var last *game.Frame
	var lastAt time.Time
	wasDown := mac.LeftButtonDown()
	for {
		// Capture glissante : on garde toujours une image récente d'avant le clic.
		if time.Since(lastAt) > 300*time.Millisecond {
			if _, err := b.RefreshWindow(); err != nil {
				fatal("%v", err)
			}
			f, err := b.Capture()
			if err != nil {
				fatal("%v", err)
			}
			last, lastAt = f, time.Now()
		}

		select {
		case <-enter:
			mx, my := mac.MouseLocation()
			cx, cy, ok := inGame(mx, my)
			if !ok || cx >= last.Gray.W || cy >= last.Gray.H {
				fmt.Printf("  la souris (%.0f,%.0f) n'est pas sur le jeu — place-la sur l'élément puis Entrée, ou clique dessus\n", mx, my)
				continue
			}
			return last, cx, cy
		default:
		}

		down := mac.LeftButtonDown()
		if down && !wasDown {
			mx, my := mac.MouseLocation()
			if cx, cy, ok := inGame(mx, my); ok && cx < last.Gray.W && cy < last.Gray.H {
				return last, cx, cy
			}
			// Clic ailleurs (typiquement : retour au terminal) : ignoré.
		}
		wasDown = down
		time.Sleep(10 * time.Millisecond)
	}
}

func fatal(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "erreur: "+format+"\n", args...)
	os.Exit(1)
}

var _ = vision.Match{}
