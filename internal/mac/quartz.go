// Package mac expose le minimum de CoreGraphics nécessaire au bot :
// énumération des fenêtres, capture d'une fenêtre et injection d'événements souris.
//
// Tout passe par cgo pour rester au plus près du système (pas de dépendance
// externe, pas de processus intermédiaire).
package mac

/*
#cgo LDFLAGS: -framework CoreGraphics -framework CoreFoundation -framework AppKit -framework Carbon
#include <CoreGraphics/CoreGraphics.h>
#include <CoreFoundation/CoreFoundation.h>
#include <Carbon/Carbon.h>
#include <pthread.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>
#include <dlfcn.h>

// RunApplicationEventLoop est exporté par HIToolbox mais absent des en-têtes de
// ce SDK : déclaration explicite (le symbole existe bien à l'édition de liens).
extern void RunApplicationEventLoop(void);

// --- Raccourci clavier global de pause -------------------------------------
// Le bot pilote la souris : le clavier est le seul canal d'entrée libre quand
// le jeu a le focus. On enregistre un raccourci système (Ctrl+Alt+Cmd+T).
static volatile int g_rd2_toggle = 0;

static OSStatus rd2_hotkey_cb(EventHandlerCallRef next, EventRef ev, void *ud) {
	(void)next; (void)ev; (void)ud;
	g_rd2_toggle = 1;
	return noErr;
}

static void *rd2_hotkey_loop(void *arg) {
	(void)arg;
	EventTypeSpec spec = { kEventClassKeyboard, kEventHotKeyPressed };
	InstallApplicationEventHandler(&rd2_hotkey_cb, 1, &spec, NULL, NULL);
	EventHotKeyRef ref = NULL;
	EventHotKeyID kid;
	kid.signature = 'RD2B';
	kid.id = 1;
	OSStatus st = RegisterEventHotKey((UInt32)kVK_ANSI_T,
		(UInt32)cmdKey | (UInt32)controlKey | (UInt32)optionKey,
		kid, GetApplicationEventTarget(), 0, &ref);
	if (st != noErr) return NULL;
	RunApplicationEventLoop();
	return NULL;
}

static int rd2_hotkey_start(void) {
	pthread_t th;
	if (pthread_create(&th, NULL, rd2_hotkey_loop, NULL) != 0) return 0;
	pthread_detach(th);
	return 1;
}

static int rd2_hotkey_take(void) {
	int v = g_rd2_toggle;
	g_rd2_toggle = 0;
	return v;
}

// Envoie un raccourci clavier (sert uniquement à tester le toggle).
static void rd2_key_combo(unsigned short keycode, CGEventFlags flags) {
	CGEventSourceRef src = CGEventSourceCreate(kCGEventSourceStateHIDSystemState);
	CGEventRef down = CGEventCreateKeyboardEvent(src, keycode, true);
	CGEventRef up = CGEventCreateKeyboardEvent(src, keycode, false);
	if (down && up) {
		CGEventSetFlags(down, flags);
		CGEventSetFlags(up, flags);
		CGEventPost(kCGHIDEventTap, down);
		usleep(40000);
		CGEventPost(kCGHIDEventTap, up);
	} else {
		if (down) CFRelease(down);
		if (up) CFRelease(up);
		if (src) CFRelease(src);
		return;
	}
	CFRelease(down);
	CFRelease(up);
	if (src) CFRelease(src);
}


// CGWindowListCreateImage a été marqué "obsoleted in macOS 15.0" dans les SDK
// récents, donc l'appel direct ne compile plus. Le symbole reste néanmoins
// exporté par CoreGraphics à l'exécution : on le résout via dlsym.
typedef CGImageRef (*rd2_wlci_fn)(CGRect, CGWindowListOption, CGWindowID, CGWindowImageOption);

static rd2_wlci_fn g_rd2_wlci = NULL;
static int g_rd2_wlci_tried = 0;

static rd2_wlci_fn rd2_resolve_wlci(void) {
	if (!g_rd2_wlci_tried) {
		g_rd2_wlci_tried = 1;
		g_rd2_wlci = (rd2_wlci_fn)dlsym(RTLD_DEFAULT, "CGWindowListCreateImage");
		if (!g_rd2_wlci)
			g_rd2_wlci = (rd2_wlci_fn)dlsym(RTLD_DEFAULT, "_CGWindowListCreateImage");
	}
	return g_rd2_wlci;
}

static CGImageRef rd2_window_list_create_image(CGRect b, CGWindowListOption o,
                                               CGWindowID w, CGWindowImageOption i) {
	rd2_wlci_fn fn = rd2_resolve_wlci();
	if (!fn) return NULL;
	return fn(b, o, w, i);
}

typedef struct {
	uint32_t wid;
	int32_t  pid;
	int32_t  layer;
	double   x, y, w, h;
	char     owner[256];
	char     title[256];
} rd2_win;

static void rd2_cfstr(CFStringRef s, char *buf, size_t n) {
	buf[0] = 0;
	if (s && CFGetTypeID(s) == CFStringGetTypeID())
		CFStringGetCString(s, buf, (CFIndex)n, kCFStringEncodingUTF8);
}

// all = 0 : uniquement les fenêtres affichées sur l'espace (Space) courant.
// all = 1 : toutes les fenêtres, y compris réduites ou sur un autre Space.
static int rd2_list_windows(rd2_win **out, int all) {
	CGWindowListOption opt = all
		? (kCGWindowListOptionAll | kCGWindowListExcludeDesktopElements)
		: (kCGWindowListOptionOnScreenOnly | kCGWindowListExcludeDesktopElements);
	CFArrayRef arr = CGWindowListCopyWindowInfo(opt, kCGNullWindowID);
	if (!arr) { *out = NULL; return 0; }
	CFIndex n = CFArrayGetCount(arr);
	rd2_win *buf = calloc((size_t)n, sizeof(rd2_win));
	int k = 0;
	for (CFIndex i = 0; i < n; i++) {
		CFDictionaryRef d = (CFDictionaryRef)CFArrayGetValueAtIndex(arr, i);
		if (!d) continue;
		int32_t wid = 0, pid = 0, layer = 0;
		CFNumberRef v;
		if ((v = CFDictionaryGetValue(d, kCGWindowNumber)))
			CFNumberGetValue(v, kCFNumberSInt32Type, &wid);
		if ((v = CFDictionaryGetValue(d, kCGWindowOwnerPID)))
			CFNumberGetValue(v, kCFNumberSInt32Type, &pid);
		if ((v = CFDictionaryGetValue(d, kCGWindowLayer)))
			CFNumberGetValue(v, kCFNumberSInt32Type, &layer);
		CGRect r = CGRectZero;
		CFDictionaryRef bd = CFDictionaryGetValue(d, kCGWindowBounds);
		if (bd) CGRectMakeWithDictionaryRepresentation(bd, &r);

		buf[k].wid = (uint32_t)wid;
		buf[k].pid = pid;
		buf[k].layer = layer;
		buf[k].x = r.origin.x;
		buf[k].y = r.origin.y;
		buf[k].w = r.size.width;
		buf[k].h = r.size.height;
		rd2_cfstr(CFDictionaryGetValue(d, kCGWindowOwnerName), buf[k].owner, sizeof(buf[k].owner));
		rd2_cfstr(CFDictionaryGetValue(d, kCGWindowName), buf[k].title, sizeof(buf[k].title));
		k++;
	}
	CFRelease(arr);
	*out = buf;
	return k;
}

// Capture une fenêtre en RGBA8888 (ordre mémoire R,G,B,A).
static int rd2_capture_window(uint32_t wid, unsigned char **out, int *ow, int *oh) {
	CGImageRef img = rd2_window_list_create_image(CGRectNull,
		kCGWindowListOptionIncludingWindow, (CGWindowID)wid,
		kCGWindowImageBoundsIgnoreFraming);
	if (!img) { *out = NULL; return 0; }

	size_t W = CGImageGetWidth(img), H = CGImageGetHeight(img);
	unsigned char *buf = calloc(W * H * 4, 1);
	if (!buf) { CGImageRelease(img); *out = NULL; return 0; }

	CGColorSpaceRef cs = CGColorSpaceCreateDeviceRGB();
	CGContextRef ctx = CGBitmapContextCreate(buf, W, H, 8, W * 4, cs,
		kCGImageAlphaPremultipliedLast | kCGBitmapByteOrder32Big);
	CGContextDrawImage(ctx, CGRectMake(0, 0, (CGFloat)W, (CGFloat)H), img);
	CGContextRelease(ctx);
	CGColorSpaceRelease(cs);
	CGImageRelease(img);

	*out = buf;
	*ow = (int)W;
	*oh = (int)H;
	return 1;
}

static void rd2_mouse_location(double *x, double *y) {
	CGEventRef e = CGEventCreate(NULL);
	CGPoint p = CGEventGetLocation(e);
	if (x) *x = p.x;
	if (y) *y = p.y;
	if (e) CFRelease(e);
}

// Source d'événements « état HID » : les apps de jeu filtrent souvent les
// événements sans source (ils sont marqués comme purement synthétiques).
static CGEventSourceRef rd2_source(void) {
	return CGEventSourceCreate(kCGEventSourceStateHIDSystemState);
}

// Poste un événement souris complet : position + état du bouton + DELTAS.
// Les champs DeltaX/DeltaY sont indispensables : un kCGEventLeftMouseDragged
// posté sans delta est vu comme « bouton enfoncé, ne bouge pas » par beaucoup
// de moteurs, et le drag est alors ignoré (il retombe en simple clic).
static void rd2_post_mouse(CGEventSourceRef src, CGEventType type,
                            double x, double y, double dx, double dy) {
	CGEventRef e = CGEventCreateMouseEvent(src, type, CGPointMake(x, y), kCGMouseButtonLeft);
	if (!e) return;
	CGEventSetIntegerValueField(e, kCGMouseEventClickState, 1);
	CGEventSetIntegerValueField(e, kCGMouseEventDeltaX, (int64_t)dx);
	CGEventSetIntegerValueField(e, kCGMouseEventDeltaY, (int64_t)dy);
	CGEventPost(kCGHIDEventTap, e);
	CFRelease(e);
}

static void rd2_move(double x, double y) {
	CGEventSourceRef src = rd2_source();
	rd2_post_mouse(src, kCGEventMouseMoved, x, y, 0, 0);
	if (src) CFRelease(src);
}

static void rd2_mouse_down(double x, double y) {
	CGEventSourceRef src = rd2_source();
	rd2_post_mouse(src, kCGEventLeftMouseDown, x, y, 0, 0);
	if (src) CFRelease(src);
}

static void rd2_mouse_up(double x, double y) {
	CGEventSourceRef src = rd2_source();
	rd2_post_mouse(src, kCGEventLeftMouseUp, x, y, 0, 0);
	if (src) CFRelease(src);
}

static void rd2_tap(double x, double y) {
	CGEventSourceRef src = rd2_source();
	rd2_post_mouse(src, kCGEventMouseMoved, x, y, 0, 0);
	usleep(60000);
	rd2_post_mouse(src, kCGEventLeftMouseDown, x, y, 0, 0);
	usleep(90000);
	rd2_post_mouse(src, kCGEventLeftMouseUp, x, y, 0, 0);
	if (src) CFRelease(src);
}

// Glisser-déposer lent et progressif, pensé pour être indiscernable d'un geste
// humain : approche, appui maintenu, micro-déplacement de départ (nécessaire
// pour que l'app distingue un drag d'un tap), progression, pause sur la cible,
// puis relâche.
static void rd2_drag(double x1, double y1, double x2, double y2, int steps) {
	if (steps < 8) steps = 8;
	CGEventSourceRef src = rd2_source();

	rd2_post_mouse(src, kCGEventMouseMoved, x1, y1, 0, 0);
	usleep(150000);

	rd2_post_mouse(src, kCGEventLeftMouseDown, x1, y1, 0, 0);
	usleep(160000);

	// Micro-déplacement qui déclenche la reconnaissance du drag.
	double px = x1 + 2.0, py = y1;
	rd2_post_mouse(src, kCGEventLeftMouseDragged, px, py, 2, 0);
	usleep(40000);

	for (int i = 1; i <= steps; i++) {
		double t = (double)i / (double)steps;
		double x = x1 + (x2 - x1) * t;
		double y = y1 + (y2 - y1) * t;
		rd2_post_mouse(src, kCGEventLeftMouseDragged, x, y, x - px, y - py);
		px = x;
		py = y;
		usleep(32000);
	}

	// Pause sur la cible : le jeu valide la fusion avant le relâchement.
	usleep(220000);
	rd2_post_mouse(src, kCGEventLeftMouseUp, x2, y2, 0, 0);
	if (src) CFRelease(src);
}

// Continue un glisser dont le bouton est DÉJÀ enfoncé (voir rd2_mouse_down),
// puis relâche sur la cible. Sert au geste de fusion en deux temps : on appuie,
// on observe les cibles surlignées par le jeu, puis on glisse vers la bonne.
static void rd2_drag_held(double x1, double y1, double x2, double y2, int steps, int step_us, int drop_us) {
	if (steps < 4) steps = 4;
	CGEventSourceRef src = rd2_source();
	double px = x1 + 2.0, py = y1;
	rd2_post_mouse(src, kCGEventLeftMouseDragged, px, py, 2, 0);
	usleep(step_us);
	for (int i = 1; i <= steps; i++) {
		double t = (double)i / (double)steps;
		double x = x1 + (x2 - x1) * t;
		double y = y1 + (y2 - y1) * t;
		rd2_post_mouse(src, kCGEventLeftMouseDragged, x, y, x - px, y - py);
		px = x;
		py = y;
		usleep(step_us);
	}
	usleep(drop_us);
	// Dernier mouvement juste avant le relâchement : si le pointeur reste
	// immobile, certains jeux considèrent le geste comme abandonné.
	rd2_post_mouse(src, kCGEventLeftMouseDragged, x2, y2, 1, 0);
	usleep(25000);
	rd2_post_mouse(src, kCGEventLeftMouseUp, x2, y2, 0, 0);
	if (src) CFRelease(src);
}

// Annule un dé tenu SANS le déplacer : petit aller-retour dans la même case,
// puis relâchement sur place. Un relâchement sans mouvement serait pris pour un
// appui et ouvrirait la fiche du dé ; un glissement hors du plateau (approche
// précédente) donnait un mouvement vers le bas visible et risqué.
static void rd2_drag_wiggle(double x, double y, int dist) {
	CGEventSourceRef src = rd2_source();
	rd2_post_mouse(src, kCGEventLeftMouseDragged, x + dist, y, dist, 0);
	usleep(45000);
	rd2_post_mouse(src, kCGEventLeftMouseDragged, x + dist, y + dist / 2, 0, dist / 2);
	usleep(45000);
	rd2_post_mouse(src, kCGEventLeftMouseDragged, x, y, -dist, -dist / 2);
	usleep(45000);
	rd2_post_mouse(src, kCGEventLeftMouseUp, x, y, 0, 0);
	if (src) CFRelease(src);
}

// État courant du bouton gauche, tous périphériques confondus. Ne nécessite
// aucune autorisation (pas de tap d'événements).
static int rd2_left_button_down(void) {
	return CGEventSourceButtonState(kCGEventSourceStateCombinedSessionState, kCGMouseButtonLeft) ? 1 : 0;
}

static int rd2_has_screen_access(void) { return CGPreflightScreenCaptureAccess() ? 1 : 0; }
static int rd2_capture_available(void) { return rd2_resolve_wlci() != NULL ? 1 : 0; }
static int rd2_has_event_access(void)  { return CGPreflightPostEventAccess() ? 1 : 0; }
*/
import "C"

import (
	"errors"
	"fmt"
	"image"
	"strings"
	"unicode"
	"unsafe"
)

// Window décrit une fenêtre à l'écran.
type Window struct {
	ID    uint32
	PID   int32
	Layer int32
	Title string
	Owner string
	// Bounds en points (coordonnées globales, origine en haut à gauche).
	X, Y, W, H float64
}

// Rect renvoie les bornes de la fenêtre en points.
func (w Window) Rect() image.Rectangle {
	return image.Rect(int(w.X), int(w.Y), int(w.X+w.W), int(w.Y+w.H))
}

// ListWindows énumère les fenêtres visibles à l'écran.
func ListWindows() ([]Window, error) { return listWindows(false) }

// ListAllWindows énumère toutes les fenêtres, y compris celles qui ne sont pas
// affichées (réduites dans le Dock, sur un autre Space, derrière une app en
// plein écran). Sert au diagnostic.
func ListAllWindows() ([]Window, error) { return listWindows(true) }

func listWindows(all bool) ([]Window, error) {
	var out *C.rd2_win
	flag := C.int(0)
	if all {
		flag = 1
	}
	n := C.rd2_list_windows(&out, flag)
	if n <= 0 || out == nil {
		return nil, errors.New("mac: aucune fenêtre énumérable")
	}
	defer C.free(unsafe.Pointer(out))

	sl := unsafe.Slice(out, int(n))
	wins := make([]Window, 0, len(sl))
	for _, c := range sl {
		wins = append(wins, Window{
			ID:    uint32(c.wid),
			PID:   int32(c.pid),
			Layer: int32(c.layer),
			Owner: C.GoString(&c.owner[0]),
			Title: C.GoString(&c.title[0]),
			X:     float64(c.x), Y: float64(c.y),
			W: float64(c.w), H: float64(c.h),
		})
	}
	return wins, nil
}

// FindWindow cherche une fenêtre dont le propriétaire contient ownerSub et, si
// titleSub n'est pas vide, dont le titre le contient.
//
// La comparaison ignore la casse, les espaces et la ponctuation : selon la
// version / la langue de l'installation, macOS nomme le propriétaire
// « RandomDice », « RandomDice2 » ou « Random Dice 2 ». Les trois doivent
// correspondre à la même config.
//
// Seules les fenêtres de couche 0 (fenêtres normales) sont considérées.
func FindWindow(ownerSub, titleSub string) (Window, error) {
	wins, err := ListWindows()
	if err != nil {
		return Window{}, err
	}
	if best, ok := pickWindow(wins, ownerSub, titleSub); ok {
		return best, nil
	}

	// Rien à l'écran : on regarde si la fenêtre existe ailleurs pour donner un
	// message utile plutôt qu'un simple « introuvable ».
	if all, err := ListAllWindows(); err == nil {
		if w, ok := pickWindow(all, ownerSub, titleSub); ok {
			return Window{}, fmt.Errorf("mac: fenêtre %q trouvée (owner=%q) mais pas affichée à l'écran : "+
				"elle est réduite, sur un autre bureau (Space) ou derrière une app en plein écran. "+
				"Ramène-la sur le bureau courant", ownerSub, w.Owner)
		}
	}
	return Window{}, fmt.Errorf("mac: fenêtre %q introuvable (vérifie `rd2cal windows` et le champ window_owner de config.json)", ownerSub)
}

func pickWindow(wins []Window, ownerSub, titleSub string) (Window, bool) {
	var best *Window
	for i := range wins {
		w := &wins[i]
		if w.Layer != 0 || w.W < 100 || w.H < 100 {
			continue
		}
		if !looseContains(w.Owner, ownerSub) {
			continue
		}
		if titleSub != "" && !looseContains(w.Title, titleSub) {
			continue
		}
		if best == nil || w.W*w.H > best.W*best.H {
			best = w
		}
	}
	if best == nil {
		return Window{}, false
	}
	return *best, true
}

// looseContains indique si sub apparaît dans s, en ignorant la casse et tout
// ce qui n'est pas une lettre ou un chiffre.
func looseContains(s, sub string) bool {
	return strings.Contains(normalizeName(s), normalizeName(sub))
}

func normalizeName(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// CaptureWindow capture une fenêtre en pixels (donc 2x les points sur écran Retina).
func CaptureWindow(id uint32) (*image.RGBA, error) {
	var buf *C.uchar
	var w, h C.int
	if ok := C.rd2_capture_window(C.uint32_t(id), &buf, &w, &h); ok == 0 || buf == nil {
		return nil, fmt.Errorf("mac: capture de la fenêtre %d impossible (permission Écran ?)", id)
	}
	defer C.free(unsafe.Pointer(buf))

	width, height := int(w), int(h)
	src := unsafe.Slice((*byte)(unsafe.Pointer(buf)), width*height*4)
	dst := image.NewRGBA(image.Rect(0, 0, width, height))
	copy(dst.Pix, src)
	return dst, nil
}

// Permission renvoie l'état des autorisations nécessaires.
func Permission() (screen, events bool, err error) {
	screen = C.rd2_has_screen_access() != 0
	events = C.rd2_has_event_access() != 0
	return screen, events, nil
}

// MouseLocation renvoie la position de la souris en points écran.
func MouseLocation() (x, y float64) {
	var cx, cy C.double
	C.rd2_mouse_location(&cx, &cy)
	return float64(cx), float64(cy)
}

// LeftButtonDown indique si le bouton gauche de la souris est enfoncé.
func LeftButtonDown() bool { return C.rd2_left_button_down() != 0 }

// Move déplace la souris.
func Move(x, y float64) { C.rd2_move(C.double(x), C.double(y)) }

// Tap effectue un clic gauche complet à la position écran (en points).
func Tap(x, y float64) { C.rd2_tap(C.double(x), C.double(y)) }

// MouseDown / MouseUp permettent les appuis maintenus (glisser un dé).
func MouseDown(x, y float64) { C.rd2_mouse_down(C.double(x), C.double(y)) }
func MouseUp(x, y float64)   { C.rd2_mouse_up(C.double(x), C.double(y)) }

// Drag glisse de (x1,y1) à (x2,y2) en points écran.
func Drag(x1, y1, x2, y2 float64, steps int) {
	if steps <= 0 {
		steps = 12
	}
	C.rd2_drag(C.double(x1), C.double(y1), C.double(x2), C.double(y2), C.int(steps))
}

// DragHeld poursuit un glisser dont le bouton est déjà enfoncé par MouseDown,
// puis relâche sur la cible. stepMS cadence chaque pas, dropMS est la pause sur
// la cible avant relâchement (le jeu doit valider la fusion).
func DragHeld(x1, y1, x2, y2 float64, steps, stepMS, dropMS int) {
	if steps <= 0 {
		steps = 8
	}
	C.rd2_drag_held(C.double(x1), C.double(y1), C.double(x2), C.double(y2),
		C.int(steps), C.int(stepMS*1000), C.int(dropMS*1000))
}

// CancelPress annule un appui en cours : micro-glissement dans la même case puis
// relâchement. Relâcher pile sur place ouvrirait la fiche du dé.
func CancelPress(x, y float64) {
	Move(x+4, y)
	MouseUp(x+4, y)
}

// WiggleRelease annule un dé tenu sans le déplacer : aller-retour de `dist`
// pixels à l'intérieur de la case, puis relâchement sur place.
func WiggleRelease(x, y float64, dist int) {
	if dist < 6 {
		dist = 18
	}
	C.rd2_drag_wiggle(C.double(x), C.double(y), C.int(dist))
}

// HotkeyStart enregistre Ctrl+Alt+Cmd+T comme raccourci global de bascule.
func HotkeyStart() bool { return C.rd2_hotkey_start() != 0 }

// HotkeyToggled renvoie vrai si le raccourci a été pressé depuis le dernier appel.
func HotkeyToggled() bool { return C.rd2_hotkey_take() != 0 }

// PressToggleHotkey simule le raccourci de bascule (auto-test).
func PressToggleHotkey() {
	const (
		kVK_ANSI_T  = 17
		flagControl = 1 << 18
		flagOption  = 1 << 19
		flagCommand = 1 << 20
	)
	C.rd2_key_combo(C.ushort(kVK_ANSI_T), C.CGEventFlags(flagControl|flagOption|flagCommand))
}
