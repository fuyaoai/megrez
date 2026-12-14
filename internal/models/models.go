// Package models is the download side of the optional backends.
//
// The core binary needs none of this. Every model here is a separate, explicit
// choice the user makes, because the smallest useful vision model is 1.7 GB and
// nobody should discover that by surprise.
//
// Two sources are kept per file (HuggingFace mirror and ModelScope) and the
// fastest one wins after a probe: HF direct is frequently unreachable from
// mainland China, and a single dead source should not fail an install.
package models

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// File is one artifact of a pack.
type File struct {
	Name   string
	Size   int64
	SHA256 string // empty when the publisher does not provide one
}

// Pack is a downloadable model: a chat model plus its vision projector.
type Pack struct {
	ID     string
	Name   string
	About  string
	SizeMB int
	Dir    string
	Files  []File
	// Sources lists candidate URLs for a file, fastest-probe order unspecified.
	Sources func(f File) []string
	// Serve is the llama-server invocation a user can run after installing.
	Serve string
}

// Dir is where model packs live. MEGREZ_MODELS overrides it.
func Dir() string {
	if d := os.Getenv("MEGREZ_MODELS"); d != "" {
		return d
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "models"
	}
	return filepath.Join(home, ".megrez", "models")
}

func hf(repo string) func(File) []string {
	return func(f File) []string {
		return []string{
			"https://hf-mirror.com/" + repo + "/resolve/main/" + f.Name,
			"https://huggingface.co/" + repo + "/resolve/main/" + f.Name,
		}
	}
}

// hfAndModelscope keeps both official mirrors: whichever answers first wins.
func hfAndModelscope(hfRepo, msRepo string) func(File) []string {
	return func(f File) []string {
		return []string{
			"https://hf-mirror.com/" + hfRepo + "/resolve/main/" + f.Name,
			"https://modelscope.cn/models/" + msRepo + "/resolve/master/" + f.Name,
			"https://huggingface.co/" + hfRepo + "/resolve/main/" + f.Name,
		}
	}
}

// All is the registry. Sizes and checksums for MiniCPM-OCR were verified against
// the files on disk; PaddleOCR-VL's were read from the ModelScope listing and
// have no published checksum, so those installs are integrity-checked by size.
var All = []Pack{
	{
		ID:     "minicpm-ocr",
		Name:   "MiniCPM-OCR 1.0（面壁智能）",
		About:  "1.3B，Apache-2.0。表格、公式、印章都能还原；中文和竖排表现好。",
		SizeMB: 1712,
		Dir:    "minicpm-ocr",
		Files: []File{
			{Name: "MiniCPM-OCR-1_0-Q8_0.gguf", Size: 811598432,
				SHA256: "791486a476bdacb48acb3f31aa3a18dbb5be87e723a4074bcd13a37d61c852e2"},
			{Name: "mmproj-model-f16-4x.gguf", Size: 901017536,
				SHA256: "ceed82261b3b1380c3165f8b37c10117a50093be1362cbfeeb692fa036444682"},
		},
		Sources: hfAndModelscope("openbmb/MiniCPM-OCR-1.0-gguf", "OpenBMB/MiniCPM-OCR-1.0-gguf"),
		Serve:   "llama-server -m %[1]s/MiniCPM-OCR-1_0-Q8_0.gguf --mmproj %[1]s/mmproj-model-f16-4x.gguf --n-gpu-layers 99 --flash-attn on --ctx-size 8192 --parallel 2 --host 127.0.0.1 --port 18080 --alias minicpm-ocr --jinja --reasoning off",
	},
	{
		ID:     "paddleocr-vl",
		Name:   "PaddleOCR-VL 1.8（百度）",
		About:  "0.9B。官方 GGUF，版面理解强，表格输出 HTML。中文文档覆盖广。",
		SizeMB: 1818,
		Dir:    "paddleocr-vl",
		Files: []File{
			{Name: "PaddleOCR-VL-1.8-GGUF.gguf", Size: 936000000},
			{Name: "PaddleOCR-VL-1.8-GGUF-mmproj.gguf", Size: 882000000},
		},
		Sources: hfAndModelscope("PaddlePaddle/PaddleOCR-VL-1.8-GGUF", "PaddlePaddle/PaddleOCR-VL-1.8-GGUF"),
		Serve:   "llama-server -m %[1]s/PaddleOCR-VL-1.8-GGUF.gguf --mmproj %[1]s/PaddleOCR-VL-1.8-GGUF-mmproj.gguf --n-gpu-layers 99 --ctx-size 8192 --host 127.0.0.1 --port 18080 --alias paddleocr-vl",
	},
}

// Find looks a pack up by id.
func Find(id string) (*Pack, error) {
	for i := range All {
		if All[i].ID == id {
			return &All[i], nil
		}
	}
	ids := make([]string, 0, len(All))
	for _, p := range All {
		ids = append(ids, p.ID)
	}
	return nil, fmt.Errorf("unknown model %q (available: %s)", id, strings.Join(ids, ", "))
}

// LegacyDirs are places earlier installs used. Checking them avoids making
// someone download 1.7 GB they already have.
func LegacyDirs() []string {
	if extra := os.Getenv("MEGREZ_LEGACY_MODELS"); extra != "" {
		return strings.Split(extra, string(os.PathListSeparator))
	}
	var out []string
	if home, err := os.UserHomeDir(); err == nil {
		out = append(out, filepath.Join(home, "Fuyao", "models"), filepath.Join(home, "models"))
	}
	return out
}

// ResolvedDir is the directory the pack's files actually live in.
func (p *Pack) ResolvedDir() string {
	if p.InstalledIn(Dir()) {
		return filepath.Join(Dir(), p.Dir)
	}
	for _, d := range LegacyDirs() {
		if p.InstalledIn(d) {
			return filepath.Join(d, p.Dir)
		}
	}
	return filepath.Join(Dir(), p.Dir)
}

// InstalledIn reports whether every file is present at full size under root.
func (p *Pack) InstalledIn(root string) bool {
	dir := filepath.Join(root, p.Dir)
	for _, f := range p.Files {
		st, err := os.Stat(filepath.Join(dir, f.Name))
		if err != nil || st.Size() != f.Size {
			return false
		}
	}
	return true
}

// Installed reports whether every file of the pack is present at full size.
func (p *Pack) Installed() bool {
	dir := p.ResolvedDir()
	for _, f := range p.Files {
		st, err := os.Stat(filepath.Join(dir, f.Name))
		if err != nil || st.Size() != f.Size {
			return false
		}
	}
	return true
}

// Path is the pack's directory.
func (p *Pack) Path() string { return p.ResolvedDir() }

// Probe measures each source for a file and returns them fastest first.
type Probe struct {
	URL   string
	Host  string
	MS    int64
	Error string
}

// Probes is exported so the CLI can show why a source was chosen.
func (p *Pack) Probes(ctx context.Context, timeout time.Duration) []Probe {
	if len(p.Files) == 0 {
		return nil
	}
	f := p.Files[0]
	urls := p.Sources(f)
	var wg sync.WaitGroup
	out := make([]Probe, len(urls))
	for i, u := range urls {
		wg.Add(1)
		go func(i int, u string) {
			defer wg.Done()
			start := time.Now()
			req, err := http.NewRequestWithContext(ctx, http.MethodHead, u, nil)
			if err != nil {
				out[i] = Probe{URL: u, Error: err.Error()}
				return
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				out[i] = Probe{URL: u, Host: hostOf(u), Error: err.Error()}
				return
			}
			resp.Body.Close()
			out[i] = Probe{URL: u, Host: hostOf(u), MS: time.Since(start).Milliseconds()}
			if resp.StatusCode >= 400 {
				out[i].Error = resp.Status
			}
		}(i, u)
	}
	wg.Wait()
	sort.SliceStable(out, func(i, j int) bool {
		if (out[i].Error == "") != (out[j].Error == "") {
			return out[i].Error == ""
		}
		return out[i].MS < out[j].MS
	})
	return out
}

func hostOf(u string) string {
	if i := strings.Index(u, "://"); i >= 0 {
		u = u[i+3:]
	}
	if i := strings.IndexByte(u, '/'); i >= 0 {
		u = u[:i]
	}
	return u
}

// Install downloads every file, preferring the fastest reachable source per
// file, and verifies what the publisher gave us a checksum for.
func (p *Pack) Install(ctx context.Context, progress func(file string, done, total int64), verbose bool) error {
	dir := p.Path()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, f := range p.Files {
		dest := filepath.Join(dir, f.Name)
		if st, err := os.Stat(dest); err == nil && st.Size() == f.Size {
			if verbose {
				fmt.Fprintf(os.Stderr, "  %s already present\n", f.Name)
			}
			continue
		}
		urls := p.Sources(f)
		var lastErr error
		ok := false
		for _, u := range urls {
			if err := downloadFile(ctx, u, dest, f, progress); err != nil {
				lastErr = err
				if verbose {
					fmt.Fprintf(os.Stderr, "  %s: %v\n", hostOf(u), err)
				}
				continue
			}
			ok = true
			break
		}
		if !ok {
			return fmt.Errorf("%s: all sources failed: %w", f.Name, lastErr)
		}
	}
	return nil
}

func downloadFile(ctx context.Context, url, dest string, f File, progress func(string, int64, int64)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("http %d", resp.StatusCode)
	}
	tmp := dest + ".part"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	h := sha256.New()
	var written int64
	buf := make([]byte, 1<<20)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil {
				out.Close()
				os.Remove(tmp)
				return werr
			}
			h.Write(buf[:n])
			written += int64(n)
			if progress != nil {
				progress(f.Name, written, f.Size)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			out.Close()
			os.Remove(tmp)
			return rerr
		}
	}
	out.Close()
	if f.Size > 0 && written != f.Size {
		os.Remove(tmp)
		return fmt.Errorf("size %d != expected %d", written, f.Size)
	}
	if f.SHA256 != "" {
		if got := hex.EncodeToString(h.Sum(nil)); got != f.SHA256 {
			os.Remove(tmp)
			return fmt.Errorf("sha256 mismatch: got %s", got)
		}
	}
	return os.Rename(tmp, dest)
}
