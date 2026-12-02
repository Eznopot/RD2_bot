package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"rd2bot/internal/mac"
)

// acquireLock empêche de lancer deux bots en même temps.
//
// Sans ce garde-fou, un second lancement ne provoquait aucune erreur visible :
// les deux instances se disputaient la souris et le nouveau bot semblait « ne
// rien faire ». Un fichier bot.pid contenant le PID vivant rend le conflit
// explicite.
func acquireLock(dir string) error {
	if dir == "" {
		dir = "."
	}
	path := filepath.Join(dir, "bot.pid")
	if data, err := os.ReadFile(path); err == nil {
		if pid, convErr := strconv.Atoi(strings.TrimSpace(string(data))); convErr == nil && pid > 0 {
			if syscall.Kill(pid, 0) == nil {
				return fmt.Errorf("un bot tourne déjà (PID %d)\nPour l'arrêter : kill %d", pid, pid)
			}
		}
	}
	return os.WriteFile(path, []byte(strconv.Itoa(os.Getpid())), 0o644)
}

// releaseLock supprime le fichier bot.pid au propre.
func releaseLock(dir string) {
	if dir == "" {
		dir = "."
	}
	_ = os.Remove(filepath.Join(dir, "bot.pid"))
}

// stopFileExists permet d'arrêter proprement le bot en créant un fichier STOP
// à la racine du projet (plus simple qu'un raccourci clavier quand le bot
// tourne sans terminal au premier plan).
func stopFileExists(dir string) bool {
	if dir == "" {
		dir = "."
	}
	for _, name := range []string{"STOP", "stop"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return true
		}
	}
	return false
}

// pauseFileExists permet de suspendre le bot sans le quitter : tant que le
// fichier PAUSE existe, aucun clic n'est envoyé.
func pauseFileExists(dir string) bool {
	if dir == "" {
		dir = "."
	}
	for _, name := range []string{"PAUSE", "pause"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return true
		}
	}
	return false
}

// macPermission expose l'état des autorisations macOS au binaire.
func macPermission() (screen, events bool, err error) {
	return mac.Permission()
}
