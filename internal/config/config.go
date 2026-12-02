// Package config charge et sauvegarde la configuration du bot
// (points d'ancrage de l'UI, géométrie du plateau, cadences).
package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// Point est une coordonnée exprimée en pixels de la capture de référence
// (typiquement 1284x1902 pour la fenêtre RD2 sur un écran Retina).
type Point struct {
	X int `json:"x"`
	Y int `json:"y"`
}

// Grid décrit le plateau de dés.
type Grid struct {
	X    int `json:"x"`
	Y    int `json:"y"`
	W    int `json:"w"`
	H    int `json:"h"`
	Rows int `json:"rows"`
	Cols int `json:"cols"`
}

// Valid indique si la grille est exploitable.
func (g Grid) Valid() bool {
	return g.W > 20 && g.H > 20 && g.Rows > 0 && g.Cols > 0
}

// Timings regroupe les cadences de la boucle.
// PowerUp décrit l'emplacement des boutons d'amélioration du panneau
// « Dice Power-Up » (les dés qu'on améliore en dépensant du SP).
type PowerUp struct {
	RowY  int `json:"row_y"` // ordonnée du centre des boutons
	X0    int `json:"x0"`    // abscisse du premier bouton
	DX    int `json:"dx"`    // écart entre deux boutons
	Count int `json:"count"`
	W     int `json:"w"`
	H     int `json:"h"`
}

// Upgrade pilote les améliorations de dés (panneau Dice Power-Up).
type Upgrade struct {
	// Disabled coupe complètement la branche d'amélioration : le bot ne touche
	// plus au panneau. Utile pour garder le SP pour autre chose.
	Disabled bool `json:"disabled"`
	// MinAffordable n'achète que si au moins N boutons sont abordables.
	//
	// Le bot ne sait pas lire la valeur du SP (c'est un nombre dessiné dans
	// l'interface, sans OCR). Le nombre de boutons abordables sert donc de
	// substitut : peu de boutons abordables = peu d'argent. Laisser à 1 revient
	// au comportement d'origine (acheter dès qu'un bouton est payable).
	MinAffordable int `json:"min_affordable"`
}

// Gesture regroupe les durées du geste de fusion. Ce sont elles qui fixent la
// vitesse réelle : chaque fusion coûte environ
// hold + drag_steps*drag_step_ms + drop_pause + verify.
type Gesture struct {
	HoldMS      int `json:"hold_ms"`       // maintien pour LIRE les cibles (appui long)
	GrabMS      int `json:"grab_ms"`       // maintien du geste de fusion lui-même (court)
	DragSteps   int `json:"drag_steps"`    // nombre de pas du glissement
	DragStepMS  int `json:"drag_step_ms"`  // durée d'un pas
	DropPauseMS int `json:"drop_pause_ms"` // pause sur la cible avant relâche
	VerifyMS    int `json:"verify_ms"`     // attente avant la capture de vérification
}

type Timings struct {
	PollMS       int `json:"poll_ms"`        // intervalle de capture
	SummonMS     int `json:"summon_ms"`      // intervalle entre deux invocations
	MergeMS      int `json:"merge_ms"`       // intervalle entre deux tentatives de fusion
	UpgradeMS    int `json:"upgrade_ms"`     // intervalle entre deux sessions d'amélioration
	ClickPauseMS int `json:"click_pause_ms"` // pause après un clic d'UI
	IdleWaitMS   int `json:"idle_wait_ms"`   // pause quand l'état est inconnu
}

// Config est la configuration complète du bot.
type Config struct {
	WindowOwner  string  `json:"window_owner"`
	WindowTitle  string  `json:"window_title"`
	CaptureW     int     `json:"capture_w"`
	CaptureH     int     `json:"capture_h"`
	Threshold    float64 `json:"threshold"`
	SearchRadius int     `json:"search_radius"`
	Grid         Grid    `json:"grid"`
	// Décallage du plateau par rapport au bouton Summon : le bouton est stable
	// et détecté par couleur, donc il sert d'ancre. Le plateau, lui, bouge un
	// peu selon les panneaux ouverts.
	GridOffX     int              `json:"grid_off_x"`
	GridOffY     int              `json:"grid_off_y"`
	PowerUp      PowerUp          `json:"power_up"`
	Gesture      Gesture          `json:"gesture"`
	Upgrade      Upgrade          `json:"upgrade"`
	Points       map[string]Point `json:"points"`
	MergeMode    string           `json:"merge_mode"`
	Timings      Timings          `json:"timings"`
	TemplatesDir string           `json:"templates_dir"`
	ShotsDir     string           `json:"shots_dir"`

	dir string `json:"-"`
}

// KnownElements liste les points d'UI que la calibration sait enregistrer.
var KnownElements = map[string]string{
	"coop":          "bouton Co-op du lobby",
	"start":         "bouton pour lancer une partie (si différent de coop)",
	"ad":            "bouton « Watch Ad » (recharge les tickets)",
	"summon":        "bouton d'invocation (bas de l'écran, en partie)",
	"powerup":       "barre « Dice Power-Up » en bas (ouvre le panneau d'amélioration)",
	"powerup_close": "croix rouge de fermeture du panneau Dice Power-Up",
	"next":          "bouton après l'écran de résultat (continuer / rejouer)",
	"close":         "bouton de fermeture d'une popup ou d'une pub",
	"board_tl":      "coin haut-gauche du plateau de dés",
	"board_br":      "coin bas-droit du plateau de dés",
}

// Default renvoie une configuration de départ fonctionnelle.
func Default() *Config {
	return &Config{
		WindowOwner:  "RandomDice",
		WindowTitle:  "Random Dice",
		CaptureW:     1284,
		CaptureH:     1902,
		Threshold:    0.72,
		SearchRadius: 48,
		MergeMode:    "drag",
		GridOffX:     -308,
		GridOffY:     -613,
		PowerUp:      PowerUp{RowY: 1790, X0: 259, DX: 191, Count: 5, W: 151, H: 57},
		Gesture:      Gesture{HoldMS: 750, GrabMS: 150, DragSteps: 10, DragStepMS: 24, DropPauseMS: 170, VerifyMS: 240},
		Upgrade:      Upgrade{Disabled: false, MinAffordable: 1},
		Timings: Timings{
			PollMS:       300,
			SummonMS:     450,
			MergeMS:      250,
			UpgradeMS:    20000,
			ClickPauseMS: 250,
			IdleWaitMS:   1500,
		},
		TemplatesDir: "templates",
		ShotsDir:     "shots",
		Grid:         Grid{Rows: 3, Cols: 5},
	}
}

// Path renvoie le chemin du fichier de config dans dir.
func Path(dir string) string { return filepath.Join(dir, "config.json") }

// Load lit config.json s'il existe, sinon renvoie la config par défaut.
func Load(dir string) (*Config, error) {
	c := Default()
	c.dir = dir

	data, err := os.ReadFile(Path(dir))
	if err != nil {
		if os.IsNotExist(err) {
			return c, nil
		}
		return nil, fmt.Errorf("config: lecture: %w", err)
	}
	if err := json.Unmarshal(data, c); err != nil {
		return nil, fmt.Errorf("config: %s invalide: %w", Path(dir), err)
	}
	c.dir = dir
	if c.Points == nil {
		c.Points = map[string]Point{}
	}
	c.normalize()
	return c, nil
}

// normalize comble les champs absents d'un config.json plus ancien, pour que
// l'ajout d'un réglage ne casse pas une installation existante.
func (c *Config) normalize() {
	def := Default()
	if c.WindowOwner == "" {
		c.WindowOwner = def.WindowOwner
	}
	if c.CaptureW <= 0 {
		c.CaptureW = def.CaptureW
	}
	if c.CaptureH <= 0 {
		c.CaptureH = def.CaptureH
	}
	if c.Threshold <= 0 {
		c.Threshold = def.Threshold
	}
	if c.SearchRadius <= 0 {
		c.SearchRadius = def.SearchRadius
	}
	if c.MergeMode == "" {
		c.MergeMode = def.MergeMode
	}
	if c.Grid.Rows <= 0 {
		c.Grid.Rows = def.Grid.Rows
	}
	if c.Grid.Cols <= 0 {
		c.Grid.Cols = def.Grid.Cols
	}
	if c.PowerUp.Count <= 0 || c.PowerUp.W <= 0 || c.PowerUp.H <= 0 || c.PowerUp.DX <= 0 {
		c.PowerUp = def.PowerUp
	}
	if c.Gesture.HoldMS <= 0 {
		c.Gesture.HoldMS = def.Gesture.HoldMS
	}
	if c.Gesture.GrabMS <= 0 {
		c.Gesture.GrabMS = def.Gesture.GrabMS
	}
	if c.Gesture.DragSteps <= 0 {
		c.Gesture.DragSteps = def.Gesture.DragSteps
	}
	if c.Gesture.DragStepMS <= 0 {
		c.Gesture.DragStepMS = def.Gesture.DragStepMS
	}
	if c.Gesture.DropPauseMS <= 0 {
		c.Gesture.DropPauseMS = def.Gesture.DropPauseMS
	}
	if c.Gesture.VerifyMS <= 0 {
		c.Gesture.VerifyMS = def.Gesture.VerifyMS
	}
	if c.TemplatesDir == "" {
		c.TemplatesDir = def.TemplatesDir
	}
	if c.ShotsDir == "" {
		c.ShotsDir = def.ShotsDir
	}
	t := &c.Timings
	dt := def.Timings
	if t.PollMS <= 0 {
		t.PollMS = dt.PollMS
	}
	if t.SummonMS <= 0 {
		t.SummonMS = dt.SummonMS
	}
	if t.MergeMS <= 0 {
		t.MergeMS = dt.MergeMS
	}
	if t.UpgradeMS <= 0 {
		t.UpgradeMS = dt.UpgradeMS
	}
	if t.ClickPauseMS <= 0 {
		t.ClickPauseMS = dt.ClickPauseMS
	}
	if t.IdleWaitMS <= 0 {
		t.IdleWaitMS = dt.IdleWaitMS
	}
	if c.Upgrade.MinAffordable <= 0 {
		c.Upgrade.MinAffordable = def.Upgrade.MinAffordable
	}
}

// Save écrit la configuration sur disque.
func (c *Config) Save(dir string) error {
	if dir == "" {
		dir = c.dir
	}
	if dir == "" {
		dir = "."
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(Path(dir), data, 0o644)
}

// TemplatePath renvoie le chemin du template PNG d'un élément.
func (c *Config) TemplatePath(name string) string {
	return filepath.Join(c.TemplatesDir, name+".png")
}

// Point renvoie le point calibré d'un élément.
func (c *Config) Point(name string) (Point, bool) {
	p, ok := c.Points[name]
	return p, ok
}
