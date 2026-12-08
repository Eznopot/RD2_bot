// Commande rd2bot : boucle de farm automatique de Random Dice 2.
//
// Le bot capture la fenêtre du jeu, reconnaît l'écran courant et agit :
//   - en partie      : invocation de dés + fusion des paires identiques
//   - écran résultat : clic sur « suivant »
//   - lobby          : lancement d'une partie
//   - état inconnu   : pause et nouvelle tentative
package main

import (
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"rd2bot/internal/config"
	"rd2bot/internal/device"
	"rd2bot/internal/game"
	"rd2bot/internal/mac"
)

type options struct {
	dry      bool
	verbose  bool
	duration time.Duration
	dir      string
	adb      bool
	serial   string
}

func main() {
	var opt options
	flag.BoolVar(&opt.dry, "dry", false, "ne clique pas (observation seule)")
	flag.BoolVar(&opt.verbose, "v", false, "journal détaillé")
	flag.DurationVar(&opt.duration, "duration", 0, "durée max (ex: 8h), 0 = illimité")
	flag.StringVar(&opt.dir, "dir", ".", "dossier de travail")
	flag.BoolVar(&opt.adb, "adb", false, "piloter un appareil Android via adb au lieu d'une fenêtre macOS")
	flag.StringVar(&opt.serial, "serial", "", "numéro de série adb (si plusieurs appareils connectés)")
	flag.Parse()

	cfg, err := config.Load(opt.dir)
	if err != nil {
		fatal("%v", err)
	}
	cfg.TemplatesDir = filepath.Join(opt.dir, cfg.TemplatesDir)
	cfg.ShotsDir = filepath.Join(opt.dir, cfg.ShotsDir)

	// Instance unique : un second lancement doit être refusé explicitement,
	// sinon les deux bots se disputent la souris et le nouveau semble inactif.
	if err := acquireLock(opt.dir); err != nil {
		fatal("%v", err)
	}
	defer releaseLock(opt.dir)

	// Choix de la cible : fenêtre macOS (défaut) ou appareil Android via adb.
	createBot := func() (*game.Bot, error) {
		if opt.adb {
			dev, err := device.NewADB(opt.serial)
			if err != nil {
				return nil, err
			}
			if !dev.MotionEvents() {
				logf("ATTENTION: `input motionevent` indisponible (Android 9+ requis) — " +
					"la détection des cibles de fusion ne fonctionnera pas")
			}
			return game.NewWith(cfg, dev)
		}
		if err := checkPermissions(); err != nil {
			return nil, err
		}
		dev, err := device.NewMac(cfg.WindowOwner, cfg.WindowTitle)
		if err != nil {
			return nil, err
		}
		return game.NewWith(cfg, dev)
	}

	bot, err := createBot()
	// La cible peut être momentanément indisponible au démarrage (fenêtre en
	// cours de redessin, appareil adb encore en énumération) : on réessaie au
	// lieu d'abandonner, sinon une nuit de farm est perdue.
	for attempt := 1; attempt <= 3 && err != nil; attempt++ {
		logf("démarrage impossible (%v) — nouvel essai %d/3", err, attempt)
		time.Sleep(2 * time.Second)
		bot, err = createBot()
	}
	if err != nil {
		if opt.adb {
			fatal("appareil Android introuvable: %v\n"+
				"Vérifie `adb devices` (débogage USB activé et ordinateur autorisé sur le téléphone).", err)
		}
		fatal("jeu introuvable: %v\nLance Random Dice 2 puis réessaie.", err)
	}
	if opt.verbose {
		bot.Debug = func(format string, args ...any) { logf(format, args...) }
	}
	cw, ch := bot.Dev.CaptureSize()
	logf("cible: %s — capture %dx%d", bot.Dev.Name(), cw, ch)
	logf("templates: %-2d éléments calibrés, seuil %.2f", len(bot.Tpls), cfg.Threshold)
	if len(cfg.Points) == 0 {
		logf("ATTENTION: aucun point calibré — lance `go run ./cmd/rd2cal set summon`")
	}
	if opt.dry {
		logf("mode --dry: aucune action souris ne sera envoyée")
	}

	r := &runner{bot: bot, opt: opt, stats: newStats()}
	if mac.HotkeyStart() {
		logf("bascule : Ctrl+Alt+Cmd+T (ou créer/supprimer le fichier PAUSE)")
	} else {
		logf("raccourci de bascule indisponible — utilise le fichier PAUSE")
	}
	r.run()
}

type runner struct {
	bot   *game.Bot
	opt   options
	stats *stats

	lastSummon    time.Time
	lastMerge     time.Time
	lastUpgrade   time.Time
	lastRecover   time.Time
	unknownSince  time.Time
	lastNav       time.Time
	lastWindow    time.Time // dernier contrôle de position de la fenêtre
	lastSummonLog int       // dernier palier d'invocations journalisé
	paused        bool      // bascule utilisateur (raccourci clavier)
	filePaused    bool      // état précédent du fichier PAUSE
	upgradeOffLog bool      // message « amélioration désactivée » déjà émis
	lastLog       time.Time
	lastState     game.State
	recent        map[string]time.Time // cases récemment fusionnées
	noTargets     map[string]time.Time // dés sans cible surlignée récemment
	srcCursor     int                  // conservé pour compatibilité (non utilisé)
	// Dernière case traitée pour le balayage du plateau (-1 = aucune).
	lastRow   int
	lastCol   int
	dumped    map[string]bool      // captures d'écran d'erreur déjà prises
	uiClicks  map[string]time.Time // anti-rebond par bouton d'UI
	pairTries map[string]int       // tentatives de fusion par paire
	lastGrid  config.Grid          // dernière grille détectée
}

type stats struct {
	iterations int
	summons    int
	merges     int
	upgrades   int
	stateHits  map[game.State]int
}

func newStats() *stats { return &stats{stateHits: map[game.State]int{}} }

func (r *runner) run() {
	stop := make(chan struct{})
	var once bool
	shutdown := func() {
		if !once {
			once = true
			close(stop)
		}
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sig
		logf("arrêt demandé (signal)")
		shutdown()
	}()

	start := time.Now()
	r.recent = map[string]time.Time{}
	r.noTargets = map[string]time.Time{}
	r.lastRow, r.lastCol = -1, -1
	r.uiClicks = map[string]time.Time{}
	r.pairTries = map[string]int{}
	r.lastSummon = time.Now().Add(-time.Hour)
	r.lastMerge = time.Now().Add(-time.Hour)
	r.lastLog = time.Now()

	ticker := time.NewTicker(time.Duration(r.bot.Cfg.Timings.PollMS) * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-stop:
			r.report(start)
			return
		default:
		}

		if r.opt.duration > 0 && time.Since(start) > r.opt.duration {
			logf("durée maximale atteinte (%s)", r.opt.duration)
			r.report(start)
			return
		}
		if stopFileExists(r.opt.dir) {
			logf("fichier STOP détecté → arrêt")
			r.report(start)
			return
		}

		if err := r.tick(); err != nil {
			logf("erreur: %v", err)
			time.Sleep(2 * time.Second)
			if err := r.bot.Locate(); err != nil {
				logf("fenêtre perdue (%v), nouvelle tentative...", err)
				time.Sleep(5 * time.Second)
			}
		}

		<-ticker.C
	}
}

func (r *runner) tick() error {
	// Bascule activé/désactivé : raccourci clavier global (Ctrl+Alt+Cmd+T) ou
	// fichier PAUSE à la racine. Le clavier est le seul canal libre, le bot
	// utilisant déjà la souris.
	if mac.HotkeyToggled() {
		r.paused = !r.paused
		if r.paused {
			logf("PAUSE — clics suspendus (Ctrl+Alt+Cmd+T pour reprendre)")
		} else {
			logf("REPRISE — le bot reprend le jeu")
		}
	}
	if filePause := pauseFileExists(r.opt.dir); filePause != r.filePaused {
		r.filePaused = filePause
		if filePause {
			logf("PAUSE (fichier) — clics suspendus")
		} else {
			logf("REPRISE (fichier supprimé)")
		}
	}
	if r.paused || r.filePaused {
		time.Sleep(300 * time.Millisecond)
		return nil
	}

	// La fenêtre peut être lancée n'importe où et même bouger en cours de route :
	// on contrôle sa géométrie régulièrement et on se recale tout seul.
	if time.Since(r.lastWindow) > 3*time.Second {
		r.lastWindow = time.Now()
		if moved, err := r.bot.RefreshWindow(); err != nil {
			logf("fenêtre introuvable: %v", err)
		} else if moved {
			cw, ch := r.bot.Dev.CaptureSize()
			logf("cible recalée : %s — capture %dx%d", r.bot.Dev.Name(), cw, ch)
		}
	}

	f, err := r.bot.Capture()
	if err != nil {
		return err
	}
	r.stats.iterations++

	st := r.bot.Detect(f)
	r.stats.stateHits[st]++
	if st != game.StateUnknown {
		r.unknownSince = time.Time{}
	}
	if st != r.lastState {
		logf("état: %s -> %s", r.lastState, st)
		r.lastState = st
	}

	switch st {
	case game.StateInGame:
		return r.play(f)
	case game.StateResult:
		return r.pressUI(f, "next", "écran de résultat")
	case game.StateLobby:
		return r.lobby(f)
	default:
		if r.opt.verbose {
			r.dumpScores(f)
		}
		// Écran non reconnu (sous-menu, popup, arbre de dés...) : on tente de
		// revenir plutôt que d'attendre indéfiniment.
		if r.recover() {
			return nil
		}
		time.Sleep(time.Duration(r.bot.Cfg.Timings.IdleWaitMS) * time.Millisecond)
	}
	return nil
}

// recover clique sur le bouton de retour des sous-écrans, avec un cooldown pour
// ne pas spammer. Sans ça, le bot resterait bloqué toute la nuit si le jeu
// s'arrête sur un menu annexe.
func (r *runner) recover() bool {
	p, ok := r.bot.Cfg.Point("close")
	if !ok {
		return false
	}
	if r.unknownSince.IsZero() {
		r.unknownSince = time.Now()
		return true
	}
	// Après un clic de navigation (Co-op, bouton de fin de partie), l'écran
	// reste « inconnu » pendant le matchmaking ou les animations. Cliquer la
	// croix à ce moment peut annuler la recherche de partie : on laisse du temps.
	if time.Since(r.lastNav) < 12*time.Second {
		return true
	}
	// Un changement de partie provoque 1 à 2 frames d'état inconnu : on attend
	// 3 s avant d'agir, sinon le bot clique au hasard en pleine transition.
	if time.Since(r.unknownSince) < 3*time.Second {
		return true
	}
	if time.Since(r.lastRecover) < 4*time.Second {
		return true
	}
	r.lastRecover = time.Now()
	r.lastNav = time.Now()
	logf("écran inconnu depuis 3 s → clic de retour")
	if !r.opt.dry {
		r.bot.Click(p)
	}
	return true
}

// play applique la stratégie du jeu, en priorité stricte :
//
//  1. spawner tant qu'il reste une case vide,
//  2. fusionner quand le plateau est plein,
//  3. améliorer les dés quand plus aucune fusion n'est possible.
//
// C'est l'ordre attendu : la fusion sert à libérer de la place, et l'amélioration
// est le dernier recours quand le plateau est saturé sans paire exploitable.
func (r *runner) play(f *game.Frame) error {
	lay := r.bot.DetectGrid(f)
	if lay == nil {
		if r.opt.verbose {
			logf("plateau non détecté")
		}
		return nil
	}
	r.lastGrid = lay.Grid
	dies := r.bot.ReadBoardIn(f, lay.Grid, 20, 10)
	free := lay.Grid.Rows*lay.Grid.Cols - len(dies)

	// 1) Spawn à fond tant qu'une case est libre.
	//
	//    Pas d'heuristique « deux invocations sans nouveau dé = plateau plein » :
	//    un dé met une à deux frames à apparaître, la détection se déclenchait
	//    aussitôt et bloquait le spawn définitivement (il ne restait que
	//    l'amélioration). Si le plateau est réellement plein, la lecture des
	//    cases le voit, et un clic d'invocation en trop est simplement sans effet.
	if free > 0 {
		if r.opt.verbose && r.stats.summons-r.lastSummonLog >= 25 {
			r.lastSummonLog = r.stats.summons
			logf("spawn: %d invocations au total, plateau %d/%d",
				r.stats.summons, len(dies), lay.Grid.Rows*lay.Grid.Cols)
		}
		return r.summon(f)
	}
	// 2) Plateau plein : fusionner, en suivant les cibles surlignées par le jeu.
	if time.Since(r.lastMerge) >= time.Duration(r.bot.Cfg.Timings.MergeMS)*time.Millisecond {
		r.lastMerge = time.Now()
		if from, to, ok := r.tryMerge(lay.Grid, dies); ok {
			logf("fusion (%d,%d)→(%d,%d) confirmée", from.Row, from.Col, to.Row, to.Col)
			r.stats.merges++
			return nil
		}
	}
	// 3) Aucune fusion possible : on améliore les dés.
	return r.upgrade(f)
}

// tryMerge tente une fusion en s'appuyant sur le surlignage du jeu. Il essaie
// quelques dés sources et mémorise ceux qui n'ont aucune cible, pour ne pas les
// réessayer en boucle.
func (r *runner) tryMerge(g config.Grid, dies []game.Die) (game.Cell, game.Cell, bool) {
	const maxSources = 3
	n := len(dies)
	if n == 0 {
		return game.Cell{}, game.Cell{}, false
	}

	// Reprise du balayage : on cherche la première case qui vient APRÈS la
	// dernière case traitée, dans l'ordre ligne par ligne (retour au début à la
	// fin).
	//
	// Mémoriser un INDEX ne marchait pas : la liste des dés change à chaque image
	// (apparitions, fusions), donc le même index désignait une autre case et le
	// parcours semblait sauter au hasard : 0-3, 1-0, 1-4, 2-3...
	start := 0
	for i, d := range dies {
		if d.Cell.Row > r.lastRow || (d.Cell.Row == r.lastRow && d.Cell.Col > r.lastCol) {
			start = i
			break
		}
	}

	tried := 0
	for k := 0; k < n && tried < maxSources; k++ {
		d := dies[(start+k)%n]
		key := cellKey(d.Cell)
		if t, ok := r.noTargets[key]; ok && time.Since(t) < 5*time.Second {
			continue
		}
		tried++
		target, ok, err := r.bot.MergeViaHighlight(g, d.Cell)
		if err != nil {
			return game.Cell{}, game.Cell{}, false
		}
		r.lastRow, r.lastCol = d.Cell.Row, d.Cell.Col
		if ok {
			// Le plateau a changé : on oublie les impasses mémorisées.
			r.noTargets = map[string]time.Time{}
			return d.Cell, target, true
		}
		r.noTargets[key] = time.Now()
	}
	return game.Cell{}, game.Cell{}, false
}

// summon clique sur le bouton d'invocation détecté par couleur.
func (r *runner) summon(f *game.Frame) error {
	tim := r.bot.Cfg.Timings
	if time.Since(r.lastSummon) < time.Duration(tim.SummonMS)*time.Millisecond {
		return nil
	}
	p, ok := r.bot.Cfg.Point("summon")
	if !ok {
		return fmt.Errorf("point summon non calibré")
	}
	m := r.bot.GreenButtonIn(f, p, 200, 90, 12000)
	if m == nil {
		// Bouton absent ou grisé = pas assez de SP : on attend les gains de vague.
		return nil
	}
	cx, cy := m.Center()
	if !r.opt.dry {
		r.bot.ClickCapture(cx, cy)
	}
	r.stats.summons++
	r.lastSummon = time.Now()
	return nil
}

// pickPair choisit la meilleure paire exploitable, en ignorant les paires déjà
// refusées par le jeu et les cases tout juste modifiées.
func (r *runner) pickPair(dies []game.Die) *game.Pair {
	if len(dies) < 2 {
		return nil
	}
	var pairs []*game.Pair
	for _, th := range []float32{0.95, 0.92, 0.88} {
		if pairs = game.FindPairs(dies, th); len(pairs) > 0 {
			break
		}
	}
	for _, p := range pairs {
		if r.pairTries[pairKey(p)] >= 3 {
			continue
		}
		if r.cellCooldown(p.A) || r.cellCooldown(p.B) {
			continue
		}
		return p
	}
	return nil
}

func (r *runner) cellCooldown(c game.Cell) bool {
	t, ok := r.recent[cellKey(c)]
	return ok && time.Since(t) < 2500*time.Millisecond
}

// mergePair exécute une fusion et mémorise l'essai.
func (r *runner) mergePair(f *game.Frame, p *game.Pair) error {
	tim := r.bot.Cfg.Timings
	if time.Since(r.lastMerge) < time.Duration(tim.MergeMS)*time.Millisecond {
		return nil
	}
	r.lastMerge = time.Now()
	r.applyPair(f, p)
	r.stats.merges++
	r.pairTries[pairKey(p)]++
	r.recent[cellKey(p.A)] = time.Now()
	r.recent[cellKey(p.B)] = time.Now()
	return nil
}

// upgrade ouvre le panneau Dice Power-Up, achète les améliorations abordables
// (prix en blanc ; les prix inabordables passent au rouge), puis le referme.
func (r *runner) upgrade(f *game.Frame) error {
	// Interrupteur : coupe complètement les améliorations — le panneau n'est
	// même pas ouvert, donc aucun clic n'est envoyé au jeu.
	if r.bot.Cfg.Upgrade.Disabled {
		if r.opt.verbose && !r.upgradeOffLog {
			r.upgradeOffLog = true
			logf("upgrade: désactivé en configuration (upgrade.disabled = true)")
		}
		time.Sleep(300 * time.Millisecond)
		return nil
	}

	tim := r.bot.Cfg.Timings
	if time.Since(r.lastUpgrade) < time.Duration(tim.UpgradeMS)*time.Millisecond {
		time.Sleep(300 * time.Millisecond)
		return nil
	}
	r.lastUpgrade = time.Now()

	bar, ok := r.bot.Cfg.Point("powerup")
	if !ok {
		if r.opt.verbose {
			logf("upgrade: point « powerup » non calibré — `rd2cal set powerup`")
		}
		return nil
	}
	if r.opt.dry {
		logf("upgrade: (dry) panneau non ouvert")
		return nil
	}

	r.bot.Click(bar)
	time.Sleep(700 * time.Millisecond)

	after, err := r.bot.Capture()
	if err != nil {
		return err
	}
	btns := r.bot.UpgradeButtons(after)
	if len(btns) == 0 {
		// Panneau non ouvert : surtout ne pas cliquer sur la croix, dont la
		// position tombe sur le plateau quand le panneau est fermé.
		logf("upgrade: panneau non ouvert (boutons non reconnus), abandon")
		r.lastUpgrade = time.Now()
		return nil
	}

	buyable := 0
	for _, b := range btns {
		if b.Affordable {
			buyable++
		}
	}

	// Seuil minimal : on ne dépense que si assez de boutons sont abordables.
	// Le bot ne sait pas lire le SP (nombre dessiné, sans OCR) : le nombre de
	// boutons abordables sert de substitut d'« assez d'argent ».
	if min := r.bot.Cfg.Upgrade.MinAffordable; buyable < min {
		logf("upgrade: %d achetable(s) < minimum %d — on ne dépense pas", buyable, min)
		r.closePowerUp(bar)
		return nil
	}

	bought := 0
	for _, b := range btns {
		if !b.Affordable || bought >= 2 {
			continue
		}
		r.bot.Click(b.Center)
		bought++
		r.stats.upgrades++
		time.Sleep(320 * time.Millisecond)
	}

	r.closePowerUp(bar)
	logf("upgrade: %d boutons, %d achetables, %d achetés", len(btns), buyable, bought)
	return nil
}

// closePowerUp referme le panneau : croix si calibrée, sinon la barre qui l'a
// ouvert. Ne rien cliquer si le panneau n'a pas été ouvert.
func (r *runner) closePowerUp(bar config.Point) {
	r.lastUpgrade = time.Now()
	if c, ok := r.bot.Cfg.Point("powerup_close"); ok {
		r.bot.Click(c)
	} else {
		r.bot.Click(bar)
	}
	time.Sleep(420 * time.Millisecond)
}
func pairKey(p *game.Pair) string {
	a := fmt.Sprintf("%d-%d", p.A.Row, p.A.Col)
	b := fmt.Sprintf("%d-%d", p.B.Row, p.B.Col)
	if a > b {
		a, b = b, a
	}
	return a + ">" + b
}

func (r *runner) applyPair(f *game.Frame, p *game.Pair) {
	a := center(p.A)
	b := center(p.B)
	mode := r.bot.Cfg.MergeMode
	logf("fusion %s: (%d,%d)->(%d,%d) sim=%.3f [%s]",
		mode, p.A.Row, p.A.Col, p.B.Row, p.B.Col, p.Sim, r.describe(p))
	if r.opt.dry {
		return
	}
	switch mode {
	case "tap":
		r.bot.Click(a)
		time.Sleep(120 * time.Millisecond)
		r.bot.Click(b)
	default:
		r.bot.DragPoint(a, b)
	}
	time.Sleep(time.Duration(r.bot.Cfg.Timings.ClickPauseMS) * time.Millisecond)
}

func (r *runner) describe(p *game.Pair) string {
	return fmt.Sprintf("dist=%.0f", p.Dist)
}

func (r *runner) pressUI(f *game.Frame, name, why string) error {
	// Anti-rebond : sans ça, un bouton qui ne change pas d'écran instantanément
	// se fait cliquer à chaque frame du poll.
	if r.uiCooldown(name) {
		return nil
	}
	p, hasPoint := r.bot.Cfg.Point(name)
	m := r.bot.Find(f, name)

	if m == nil && !hasPoint {
		r.dumpOnce(fmt.Sprintf("%s_inconnu", name))
		time.Sleep(time.Duration(r.bot.Cfg.Timings.IdleWaitMS) * time.Millisecond)
		return nil
	}

	// On préfère cliquer sur la position réelle du bouton reconnu : c'est plus
	// robuste qu'un point figé si l'UI bouge de quelques pixels.
	if m != nil {
		cx, cy := m.Center()
		logf("%s: clic sur %q (score %.3f)", why, name, m.Score)
		if !r.opt.dry {
			r.bot.ClickCapture(cx, cy)
		}
	} else {
		logf("%s: clic sur %q (point calibré)", why, name)
		if !r.opt.dry {
			r.bot.Click(p)
		}
	}
	r.lastNav = time.Now()
	time.Sleep(time.Duration(r.bot.Cfg.Timings.ClickPauseMS) * time.Millisecond)
	return nil
}

// lobby choisit l'action de lancement : Co-op, sinon partie « start »,
// sinon pub pour recharger les tickets.
func (r *runner) lobby(f *game.Frame) error {
	for _, name := range []string{"coop", "start"} {
		if r.bot.HasTemplate(name) {
			return r.pressUI(f, name, "lobby: lancer une partie")
		}
	}
	if r.bot.HasTemplate("ad") {
		return r.pressUI(f, "ad", "lobby: tickets épuisés, pub")
	}
	r.dumpOnce("lobby_sans_bouton")
	time.Sleep(time.Duration(r.bot.Cfg.Timings.IdleWaitMS) * time.Millisecond)
	return nil
}

func (r *runner) dumpScores(f *game.Frame) {
	if time.Since(r.lastLog) < 2*time.Second {
		return
	}
	r.lastLog = time.Now()
	for name := range r.bot.Cfg.Points {
		if !r.bot.HasTemplate(name) {
			continue
		}
		if m := r.bot.Find(f, name); m != nil {
			logf("  %-9s %.3f", name, m.Score)
		}
	}
}

func (r *runner) dumpOnce(tag string) {
	if r.dumped != nil && r.dumped[tag] {
		return
	}
	if r.dumped == nil {
		r.dumped = map[string]bool{}
	}
	r.dumped[tag] = true
	f, err := r.bot.Capture()
	if err != nil {
		return
	}
	if p, err := r.bot.SaveShot(f, tag); err == nil {
		logf("écran non reconnu, capture sauvée: %s", p)
	}
}

func (r *runner) report(start time.Time) {
	el := time.Since(start).Round(time.Second)
	logf("--- bilan sur %s ---", el)
	logf("itérations: %d | invocations: %d | fusions: %d",
		r.stats.iterations, r.stats.summons, r.stats.merges)
	for st, n := range r.stats.stateHits {
		logf("  état %-12s %d frames", st, n)
	}
}

func cellKey(c game.Cell) string { return fmt.Sprintf("%d-%d", c.Row, c.Col) }

// uiCooldown empêche de recliquer sur le même bouton avant qu'il ait eu le
// temps de produire son effet (changement d'écran, animation de 1-2 s).
func (r *runner) uiCooldown(name string) bool {
	const minInterval = 2500 * time.Millisecond
	if t, ok := r.uiClicks[name]; ok && time.Since(t) < minInterval {
		return true
	}
	r.uiClicks[name] = time.Now()
	return false
}

func center(c game.Cell) config.Point {
	return config.Point{
		X: c.Rect.Min.X + c.Rect.Dx()/2,
		Y: c.Rect.Min.Y + c.Rect.Dy()/2,
	}
}

func checkPermissions() error {
	screen, events, err := macPermission()
	if err != nil {
		return err
	}
	if !screen {
		return fmt.Errorf("permission « Enregistrement de l'écran » manquante\n" +
			"Réglages Système > Confidentialité et sécurité > Enregistrement de l'écran\n" +
			"Ajoute Warp (ou ton terminal) puis relance")
	}
	if !events {
		return fmt.Errorf("permission « Accessibilité » manquante\n" +
			"Réglages Système > Confidentialité et sécurité > Accessibilité\n" +
			"Ajoute Warp (ou ton terminal) puis relance")
	}
	return nil
}

func logf(format string, args ...any) {
	fmt.Printf("[%s] %s\n", time.Now().Format("15:04:05"), fmt.Sprintf(format, args...))
}

func fatal(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "erreur: "+format+"\n", args...)
	os.Exit(1)
}
