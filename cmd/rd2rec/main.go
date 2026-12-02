// Commande rd2rec : enregistre la fenêtre du jeu en série d'images.
//
// Sert à constituer des exemples réels de gameplay (lobby -> partie -> résultat)
// pour calibrer la reconnaissance du plateau et les transitions d'écran.
//
// Les images sont écrites en JPEG pour rester légères, avec un index horodaté.
package main

import (
	"flag"
	"fmt"
	"image/jpeg"
	"os"
	"path/filepath"
	"time"

	"rd2bot/internal/config"
	"rd2bot/internal/mac"
)

func main() {
	fps := flag.Float64("fps", 3, "images par seconde")
	duration := flag.Duration("duration", 5*time.Minute, "durée d'enregistrement")
	out := flag.String("out", "rec", "dossier de sortie")
	quality := flag.Int("q", 85, "qualité JPEG (1-100)")
	dir := flag.String("dir", ".", "dossier de travail (config.json)")
	flag.Parse()

	cfg, err := config.Load(*dir)
	if err != nil {
		fatal("%v", err)
	}

	win, err := mac.FindWindow(cfg.WindowOwner, "")
	if err != nil {
		fatal("jeu introuvable: %v", err)
	}

	screen, _, _ := mac.Permission()
	if !screen {
		fatal("permission « Enregistrement de l'écran » manquante")
	}

	session := filepath.Join(*out, time.Now().Format("20060102-150405"))
	if err := os.MkdirAll(session, 0o755); err != nil {
		fatal("%v", err)
	}
	index, err := os.Create(filepath.Join(session, "index.csv"))
	if err != nil {
		fatal("%v", err)
	}
	defer index.Close()
	fmt.Fprintln(index, "frame,elapsed_ms,file")

	fmt.Printf("enregistrement de %q (%dx%d) pendant %s à %.1f fps\n",
		win.Title, int(win.W), int(win.H), *duration, *fps)
	fmt.Printf("sortie: %s\n", session)
	fmt.Println("joue normalement — je ne clique sur rien pendant ce temps.")

	interval := time.Duration(float64(time.Second) / *fps)
	start := time.Now()
	frame := 0

	for time.Since(start) < *duration {
		t0 := time.Now()
		img, err := mac.CaptureWindow(win.ID)
		if err != nil {
			fmt.Fprintf(os.Stderr, "capture: %v\n", err)
			time.Sleep(time.Second)
			continue
		}
		frame++
		name := fmt.Sprintf("frame_%05d.jpg", frame)
		path := filepath.Join(session, name)
		f, err := os.Create(path)
		if err != nil {
			fatal("%v", err)
		}
		if err := jpeg.Encode(f, img, &jpeg.Options{Quality: *quality}); err != nil {
			f.Close()
			fatal("%v", err)
		}
		f.Close()
		fmt.Fprintf(index, "%d,%d,%s\n", frame, time.Since(start).Milliseconds(), name)

		if frame%30 == 0 {
			fmt.Printf("  %d images, %s écoulées\n", frame, time.Since(start).Round(time.Second))
		}

		// Respecte la cadence en tenant compte du temps d'encodage.
		if sleep := interval - time.Since(t0); sleep > 0 {
			time.Sleep(sleep)
		}
	}

	fmt.Printf("terminé: %d images dans %s\n", frame, session)
}

func fatal(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "erreur: "+format+"\n", args...)
	os.Exit(1)
}
