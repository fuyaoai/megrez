package models

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFind(t *testing.T) {
	if _, err := Find("minicpm-ocr"); err != nil {
		t.Fatal(err)
	}
	if _, err := Find("nope"); err == nil {
		t.Fatal("unknown id must fail, not return a zero pack")
	}
}

func TestInstalledRequiresEveryFileAtFullSize(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MEGREZ_MODELS", dir)
	t.Setenv("MEGREZ_LEGACY_MODELS", filepath.Join(dir, "none"))

	p, err := Find("minicpm-ocr")
	if err != nil {
		t.Fatal(err)
	}
	if p.Installed() {
		t.Fatal("empty dir must not look installed")
	}
	pdir := filepath.Join(dir, p.Dir)
	if err := os.MkdirAll(pdir, 0o755); err != nil {
		t.Fatal(err)
	}
	// A file of the wrong size is a half-finished download, not an install.
	for _, f := range p.Files {
		if err := os.WriteFile(filepath.Join(pdir, f.Name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if p.Installed() {
		t.Fatal("truncated files must not count as installed")
	}
}

func TestSourcesCoverBothMirrors(t *testing.T) {
	for _, p := range All {
		urls := p.Sources(p.Files[0])
		var hasHFMirror, hasModelScope bool
		for _, u := range urls {
			if len(u) > 20 && u[:20] == "https://hf-mirror.co" {
				hasHFMirror = true
			}
			if contains(u, "modelscope.cn") {
				hasModelScope = true
			}
		}
		if !hasHFMirror || !hasModelScope {
			t.Errorf("%s: sources = %v, want both an HF mirror and ModelScope", p.ID, urls)
		}
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestEveryPackServes(t *testing.T) {
	for _, p := range All {
		if p.Serve == "" || !contains(p.Serve, "llama-server") {
			t.Errorf("%s: no runnable serve command", p.ID)
		}
	}
}
