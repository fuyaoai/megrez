// Package ocr provides system and model OCR adapters behind one interface.
package ocr

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Line is one recognized text line in PDF point space (origin bottom-left).
type Line struct {
	Text string  `json:"text"`
	X    float64 `json:"x"`
	Y    float64 `json:"y"`
	W    float64 `json:"w"`
	H    float64 `json:"h"`
	Conf float64 `json:"conf"`
}

// Result is OCR output for a set of pages.
type Result struct {
	Engine string
	Pages  map[int][]Line
}

type wireDoc struct {
	Pages []struct {
		Page  int    `json:"page"`
		Lines []Line `json:"lines"`
	} `json:"pages"`
	Error string `json:"error"`
}

// System recognizes pages using the platform OCR engine (Vision / WinRT).
func System(pdf string, pages []int, lang string, scale float64) (*Result, error) {
	if len(pages) == 0 {
		return &Result{Engine: "system-ocr", Pages: map[int][]Line{}}, nil
	}
	var out []byte
	var err error
	switch runtime.GOOS {
	case "darwin":
		out, err = runDarwin(pdf, pages, lang, scale)
	case "windows":
		out, err = runWindows(pdf, pages, lang, scale)
	default:
		return nil, fmt.Errorf("system OCR not implemented on %s", runtime.GOOS)
	}
	if err != nil {
		return nil, err
	}
	var w wireDoc
	// helpers may print warnings before the JSON line: take the last JSON object
	if i := bytes.IndexByte(out, '{'); i > 0 {
		out = out[i:]
	}
	if err := json.Unmarshal(out, &w); err != nil {
		return nil, fmt.Errorf("ocr output: %w (%s)", err, truncate(string(out), 200))
	}
	if w.Error != "" {
		return nil, fmt.Errorf("ocr: %s", w.Error)
	}
	res := &Result{Engine: "system-ocr", Pages: map[int][]Line{}}
	for _, p := range w.Pages {
		res.Pages[p.Page] = p.Lines
	}
	return res, nil
}

func runDarwin(pdf string, pages []int, lang string, scale float64) ([]byte, error) {
	bin, err := darwinHelper()
	if err != nil {
		return nil, err
	}
	args := []string{pdf, joinInts(pages), strconv.FormatFloat(scale, 'f', 2, 64), lang}
	cmd := exec.Command(bin, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("vision helper: %w (%s)", err, truncate(stderr.String(), 300))
	}
	return out, nil
}

func runWindows(pdf string, pages []int, lang string, scale float64) ([]byte, error) {
	script, err := windowsScript()
	if err != nil {
		return nil, err
	}
	args := []string{"-NoProfile", "-ExecutionPolicy", "Bypass", "-File", script,
		"-Path", pdf, "-Pages", joinInts(pages), "-Scale", strconv.FormatFloat(scale, 'f', 2, 64), "-Lang", lang}
	cmd := exec.Command("powershell", args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("win ocr: %w (%s)", err, truncate(stderr.String(), 300))
	}
	return out, nil
}

// darwinHelper locates (or builds) the Swift Vision helper next to the binary.
func darwinHelper() (string, error) {
	if p := os.Getenv("MEGREZ_VISION"); p != "" {
		return p, nil
	}
	self, err := os.Executable()
	if err == nil {
		cand := filepath.Join(filepath.Dir(self), "megrez-vision")
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cand, nil
		}
	}
	// development fallback: compile the bundled Swift source into the user cache
	src, err := findAsset("megrez-vision.swift")
	if err != nil {
		return "", fmt.Errorf("megrez-vision helper not found (set MEGREZ_VISION or build it from platform/darwin)")
	}
	cache, _ := os.UserCacheDir()
	dir := filepath.Join(cache, "megrez")
	_ = os.MkdirAll(dir, 0o755)
	bin := filepath.Join(dir, "megrez-vision")
	st, serr := os.Stat(bin)
	srcMod, merr := modTime(src)
	if serr == nil && merr == nil && st.ModTime().After(srcMod) {
		return bin, nil
	}
	fmt.Fprintln(os.Stderr, "megrez: building the Vision helper (first run only)")
	cmd := exec.Command("swiftc", "-O", src, "-o", bin)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("build vision helper: %w (%s)", err, truncate(stderr.String(), 300))
	}
	return bin, nil
}

func windowsScript() (string, error) {
	if p := os.Getenv("MEGREZ_WINOCR"); p != "" {
		return p, nil
	}
	self, err := os.Executable()
	if err == nil {
		cand := filepath.Join(filepath.Dir(self), "megrez-winocr.ps1")
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cand, nil
		}
	}
	p, err := findAsset("megrez-winocr.ps1")
	if err != nil {
		return "", fmt.Errorf("megrez-winocr.ps1 not found (set MEGREZ_WINOCR)")
	}
	return p, nil
}

func findAsset(name string) (string, error) {
	exe, err := os.Executable()
	if err == nil {
		dir := filepath.Dir(exe)
		for _, cand := range []string{
			filepath.Join(dir, name),
			filepath.Join(dir, "..", "platform", "darwin", name),
			filepath.Join(dir, "..", "platform", "windows", name),
		} {
			if st, err := os.Stat(cand); err == nil && !st.IsDir() {
				return filepath.Clean(cand), nil
			}
		}
	}
	// source tree layout (go run / go test)
	wd, _ := os.Getwd()
	for ; wd != "/" && wd != ""; wd = filepath.Dir(wd) {
		for _, cand := range []string{
			filepath.Join(wd, "platform", "darwin", name),
			filepath.Join(wd, "platform", "windows", name),
		} {
			if st, err := os.Stat(cand); err == nil && !st.IsDir() {
				return cand, nil
			}
		}
	}
	return "", os.ErrNotExist
}

func modTime(p string) (time.Time, error) {
	st, err := os.Stat(p)
	if err != nil {
		return time.Time{}, err
	}
	return st.ModTime(), nil
}

func joinInts(v []int) string {
	parts := make([]string, len(v))
	for i, n := range v {
		parts[i] = strconv.Itoa(n)
	}
	return strings.Join(parts, ",")
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
