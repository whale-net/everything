package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Viewport every screenshot is captured at.
const (
	viewportWidth  = 1440
	viewportHeight = 900
)

// chromeCandidates are looked up on PATH when CHROME_BIN is unset.
var chromeCandidates = []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "chrome"}

// findChrome returns CHROME_BIN if set, else the first Chrome/Chromium on PATH.
func findChrome(getenv func(string) string, lookPath func(string) (string, error)) (string, error) {
	if bin := getenv("CHROME_BIN"); bin != "" {
		if p, err := lookPath(bin); err == nil {
			return p, nil
		}
		return "", fmt.Errorf("CHROME_BIN=%q is not an executable Chrome/Chromium", bin)
	}
	for _, c := range chromeCandidates {
		if p, err := lookPath(c); err == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("no headless Chrome found: set CHROME_BIN to a Chrome/Chromium binary or put one of %s on PATH", strings.Join(chromeCandidates, ", "))
}

// Shot is one PNG to produce: a page variant served at Path.
type Shot struct {
	File string
	Path string
}

// ShotsFor lists the four captures for a page key, in a stable order.
func ShotsFor(key string) []Shot {
	var shots []Shot
	for _, variant := range []string{"build", "wireframe"} {
		for _, theme := range Themes {
			shots = append(shots, Shot{
				File: fmt.Sprintf("%s-%s-%s.png", key, variant, theme),
				Path: fmt.Sprintf("/%s/%s", variant, theme),
			})
		}
	}
	return shots
}

// newHandler serves /build/<theme> and /wireframe/<theme> for one fixture.
func newHandler(f Fixture, wireframeDir string) http.Handler {
	mux := http.NewServeMux()
	for _, theme := range Themes {
		mux.HandleFunc("/build/"+theme, func(w http.ResponseWriter, r *http.Request) {
			serveDoc(w, func() ([]byte, error) { return RenderBuild(f, theme) })
		})
		mux.HandleFunc("/wireframe/"+theme, func(w http.ResponseWriter, r *http.Request) {
			serveDoc(w, func() ([]byte, error) { return RenderWireframe(wireframeDir, f.Wireframe, theme) })
		})
	}
	// Fixture pages have no backend: answer their htmx fetches (polls, lazy
	// loads) with an empty 204 so no error toast lands in the shot.
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	return mux
}

func serveDoc(w http.ResponseWriter, render func() ([]byte, error)) {
	doc, err := render()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(doc)
}

// run renders the fixture and wireframe, serves them on loopback and
// captures every shot with headless Chrome.
func run(opts options) error {
	f, _ := Lookup(opts.Key)
	chrome, err := findChrome(os.Getenv, exec.LookPath)
	if err != nil {
		return err
	}
	// Render once up front so a broken fixture or missing wireframe fails
	// with its own error instead of a blank screenshot.
	for _, theme := range Themes {
		if _, err := RenderBuild(f, theme); err != nil {
			return err
		}
		if _, err := RenderWireframe(opts.WireframeDir, f.Wireframe, theme); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(opts.Out, 0o755); err != nil {
		return err
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: newHandler(f, opts.WireframeDir), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()
	base := "http://" + ln.Addr().String()

	for _, s := range ShotsFor(f.Key) {
		out := filepath.Join(opts.Out, s.File)
		if err := capture(chrome, base+s.Path, out); err != nil {
			return fmt.Errorf("%s: %w", s.File, err)
		}
		fmt.Println(out)
	}
	return nil
}

// capture screenshots url into out with a fresh profile, so no stored theme
// or other state leaks between shots.
func capture(chrome, url, out string) error {
	profile, err := os.MkdirTemp("", "screenshot-chrome-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(profile)
	_ = os.Remove(out)

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, chrome,
		"--headless=new",
		"--disable-gpu",
		"--no-sandbox",
		"--no-first-run",
		"--no-default-browser-check",
		"--hide-scrollbars",
		"--user-data-dir="+profile,
		fmt.Sprintf("--window-size=%d,%d", viewportWidth, viewportHeight),
		// Gives the CDN Tailwind runtime time to compile before the capture.
		"--virtual-time-budget=10000",
		"--screenshot="+out,
		url,
	)
	logs, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("chrome failed: %w\n%s", err, logs)
	}
	if st, err := os.Stat(out); err != nil || st.Size() == 0 {
		return errors.New("chrome produced no screenshot:\n" + string(logs))
	}
	return nil
}
