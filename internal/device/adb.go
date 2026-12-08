package device

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// ADB pilote un appareil Android (ou un émulateur) via la commande adb.
//
// Correspondance des gestes :
//   - capture   : `adb exec-out screencap -p`
//   - tap       : `adb shell input tap`
//   - appui/glissement : `adb shell input motionevent DOWN/MOVE/UP`
//     (Android 9+ ; le script est envoyé en UNE commande, les pauses étant
//     exécutées sur l'appareil — sinon chaque pas coûterait un aller-retour adb)
type ADB struct {
	bin    string
	serial string
	capW   int
	capH   int
	// motion indique que `input motionevent` est disponible. Sans lui, les
	// gestes en deux temps (lire les cibles puis glisser) sont impossibles.
	motion bool
}

// FindADB cherche le binaire adb : variable d'environnement ADB, PATH, puis les
// emplacements habituels (Android Studio, Homebrew).
func FindADB() (string, error) {
	if p := os.Getenv("ADB"); p != "" {
		return p, nil
	}
	if p, err := exec.LookPath("adb"); err == nil {
		return p, nil
	}
	home, _ := os.UserHomeDir()
	candidats := []string{
		filepath.Join(home, "Library/Android/sdk/platform-tools/adb"),
		"/opt/homebrew/bin/adb",
		"/usr/local/bin/adb",
	}
	for _, c := range candidats {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c, nil
		}
	}
	return "", fmt.Errorf("adb introuvable : installe android-platform-tools " +
		"(brew install android-platform-tools) ou définis la variable ADB")
}

// NewADB prépare la cible. serial peut être vide s'il n'y a qu'un appareil.
func NewADB(serial string) (*ADB, error) {
	bin, err := FindADB()
	if err != nil {
		return nil, err
	}
	d := &ADB{bin: bin, serial: serial}
	if err := d.Refresh(); err != nil {
		return nil, err
	}
	return d, nil
}

func (d *ADB) Name() string {
	s := "appareil Android"
	if d.serial != "" {
		s = d.serial
	}
	return fmt.Sprintf("%s %dx%d (adb)", s, d.capW, d.capH)
}

// MotionEvents indique si l'appui maintenu est disponible sur cet appareil.
func (d *ADB) MotionEvents() bool { return d.motion }

func (d *ADB) args(rest ...string) []string {
	if d.serial == "" {
		return rest
	}
	return append([]string{"-s", d.serial}, rest...)
}

func (d *ADB) run(timeout time.Duration, rest ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, d.bin, d.args(rest...)...)
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("adb %s: %s", strings.Join(rest, " "), msg)
	}
	return out.Bytes(), nil
}

func (d *ADB) Refresh() error {
	// Un appareil est-il connecté ? Message clair sinon.
	if out, err := d.run(6*time.Second, "devices"); err == nil {
		lignes := strings.Split(strings.TrimSpace(string(out)), "\n")
		trouve := false
		for _, l := range lignes[1:] {
			if strings.Contains(l, "\tdevice") {
				trouve = true
			}
		}
		if !trouve {
			return fmt.Errorf("aucun appareil adb connecté (branche le téléphone, " +
				"active le débogage USB, puis autorise l'ordinateur)")
		}
	}

	out, err := d.run(8*time.Second, "shell", "wm", "size")
	if err != nil {
		return err
	}
	w, h := parseWMSize(string(out))
	if w == 0 || h == 0 {
		return fmt.Errorf("adb: taille d'écran illisible (%q)", strings.TrimSpace(string(out)))
	}
	d.capW, d.capH = w, h

	// `input motionevent` (appui maintenu) est indispensable au geste de fusion.
	// La commande `input` sans argument affiche l'aide : on y cherche la commande.
	if aide, err := d.run(6*time.Second, "shell", "input"); err == nil {
		d.motion = strings.Contains(string(aide), "motionevent")
	}
	return nil
}

// parseWMSize lit la sortie de `wm size` : « Physical size: 1080x2400 » et
// éventuellement « Override size: ... » qui a priorité.
func parseWMSize(s string) (int, int) {
	w, h := 0, 0
	for _, ligne := range strings.Split(s, "\n") {
		ligne = strings.TrimSpace(ligne)
		bas := strings.ToLower(ligne)
		if !strings.HasPrefix(bas, "physical size") && !strings.HasPrefix(bas, "override size") {
			continue
		}
		i := strings.LastIndex(ligne, ":")
		if i < 0 {
			continue
		}
		parts := strings.SplitN(strings.TrimSpace(ligne[i+1:]), "x", 2)
		if len(parts) != 2 {
			continue
		}
		pw, e1 := strconv.Atoi(strings.TrimSpace(parts[0]))
		ph, e2 := strconv.Atoi(strings.TrimSpace(parts[1]))
		if e1 != nil || e2 != nil || pw <= 0 || ph <= 0 {
			continue
		}
		w, h = pw, ph
		if strings.HasPrefix(bas, "override size") {
			break
		}
	}
	return w, h
}

func (d *ADB) CaptureSize() (int, int) { return d.capW, d.capH }

// ToInput est l'identité : sur Android, la capture est déjà en pixels écran et
// `input tap` attend ces mêmes pixels.
func (d *ADB) ToInput(px, py int) (float64, float64) {
	return float64(px), float64(py)
}

func (d *ADB) ToCapture(x, y float64) (int, int) { return int(x), int(y) }

func (d *ADB) Bounds() (float64, float64, float64, float64) {
	return 0, 0, float64(d.capW), float64(d.capH)
}

func (d *ADB) Capture() (*image.RGBA, error) {
	raw, err := d.run(20*time.Second, "exec-out", "screencap", "-p")
	if err != nil {
		return nil, err
	}
	img, derr := png.Decode(bytes.NewReader(raw))
	if derr != nil {
		// Certaines versions d'adb traduisent \n en \r\n dans le flux binaire :
		// le PNG est alors corrompu. On nettoie et on réessaie.
		propre := bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))
		img, derr = png.Decode(bytes.NewReader(propre))
		if derr != nil {
			return nil, fmt.Errorf("adb: image PNG illisible (%d octets) : %w", len(raw), derr)
		}
	}
	b := img.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(out, out.Bounds(), img, b.Min, draw.Src)
	d.capW, d.capH = b.Dx(), b.Dy()
	return out, nil
}

func (d *ADB) Tap(x, y float64) {
	_, _ = d.run(8*time.Second, "shell", "input", "tap",
		strconv.Itoa(int(x)), strconv.Itoa(int(y)))
}

func (d *ADB) Drag(x1, y1, x2, y2 float64, steps int) {
	// `input swipe` gère la durée ; on l'estime à partir du nombre de pas.
	duree := steps * 20
	if duree < 150 {
		duree = 150
	}
	_, _ = d.run(15*time.Second, "shell", "input", "swipe",
		strconv.Itoa(int(x1)), strconv.Itoa(int(y1)),
		strconv.Itoa(int(x2)), strconv.Itoa(int(y2)),
		strconv.Itoa(duree))
}

func (d *ADB) Press(x, y float64) {
	_, _ = d.run(8*time.Second, "shell", "input", "motionevent", "DOWN",
		strconv.Itoa(int(x)), strconv.Itoa(int(y)))
}

// DragHeld envoie tout le glissement en UNE commande shell : les pauses sont
// exécutées sur l'appareil, sinon chaque pas coûterait un aller-retour adb
// (~80 ms), soit plusieurs secondes par fusion.
func (d *ADB) DragHeld(x1, y1, x2, y2 float64, steps, stepMS, dropMS int) {
	if steps < 4 {
		steps = 4
	}
	if stepMS <= 0 {
		stepMS = 15
	}
	var b strings.Builder
	// Micro-déplacement de départ : sans lui, certains appareils voient un
	// appui immobile puis relâché.
	fmt.Fprintf(&b, "input motionevent MOVE %d %d", int(x1)+2, int(y1))
	for i := 1; i <= steps; i++ {
		t := float64(i) / float64(steps)
		x := x1 + (x2-x1)*t
		y := y1 + (y2-y1)*t
		fmt.Fprintf(&b, "; sleep %.3f; input motionevent MOVE %d %d",
			float64(stepMS)/1000, int(x), int(y))
	}
	fmt.Fprintf(&b, "; sleep %.3f; input motionevent UP %d %d",
		float64(dropMS)/1000, int(x2), int(y2))
	_, _ = d.run(25*time.Second, "shell", b.String())
}

// WiggleRelease annule par un aller-retour sur place, puis relâche : relâcher
// sans mouvement ouvrirait la fiche du dé.
func (d *ADB) WiggleRelease(x, y float64, dist int) {
	if dist < 6 {
		dist = 18
	}
	script := fmt.Sprintf(
		"input motionevent MOVE %d %d; sleep 0.045; "+
			"input motionevent MOVE %d %d; sleep 0.045; "+
			"input motionevent MOVE %d %d; sleep 0.045; "+
			"input motionevent UP %d %d",
		int(x)+dist, int(y),
		int(x)+dist, int(y)+dist/2,
		int(x), int(y),
		int(x), int(y))
	_, _ = d.run(15*time.Second, "shell", script)
}
