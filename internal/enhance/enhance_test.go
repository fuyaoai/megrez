package enhance

import (
	"context"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Re-reading a region instead of a page is what makes L2 affordable, so the crop
// must be exact and must never panic on a box that runs off the page.
func TestCropPixels(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 100, 100))
	c := CropPixels(img, 40, 40, 20, 20, 5)
	if got, want := c.Bounds().Dx(), 30; got != want {
		t.Errorf("width = %d, want %d (20 + 2*5 padding)", got, want)
	}
	// A box near the edge is clamped, not clipped to zero.
	c = CropPixels(img, 95, 95, 20, 20, 5)
	if c.Bounds().Dx() == 0 || c.Bounds().Dy() == 0 {
		t.Fatalf("edge crop collapsed: %v", c.Bounds())
	}
	// A box entirely outside falls back to the whole image rather than an empty
	// one: sending nothing to the model would look like "nothing found".
	c = CropPixels(img, 500, 500, 20, 20, 5)
	if c.Bounds() != img.Bounds() {
		t.Errorf("out-of-bounds crop = %v, want the full image", c.Bounds())
	}
}

func TestPromptMatchesIssueKind(t *testing.T) {
	if !strings.Contains(PromptFor("table_quality"), "<table>") {
		t.Error("a table finding must ask for a table, not prose")
	}
	if !strings.Contains(PromptFor("vertical_text"), "竖排") {
		t.Error("a vertical finding must say so; a generic OCR prompt returns nothing on vertical CJK")
	}
	if PromptFor("unknown_kind") == "" {
		t.Error("unknown kinds still need a usable prompt")
	}
}

// The command backend exists so any model can be plugged in without touching Go
// code. Prove the contract: image path in, text on stdout.
func TestCommandBackend(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "fake-ocr.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho \"read: $1\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	b := &commandBackend{cmd: script, name: "fake"}
	got, err := b.Recognize(context.Background(), image.NewRGBA(image.Rect(0, 0, 4, 4)), "hint")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "read: ") || !strings.HasSuffix(strings.TrimSpace(got), ".png") {
		t.Errorf("command backend returned %q", got)
	}
}

func TestFromEnvPrefersCommand(t *testing.T) {
	t.Setenv("MEGREZ_ENHANCE_CMD", "/bin/echo")
	t.Setenv("MEGREZ_ENHANCE_URL", "http://127.0.0.1:9/v1")
	b, err := FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(b.Name(), "cmd:") {
		t.Errorf("command should win when both are set, got %s", b.Name())
	}
}

func TestFromEnvEmpty(t *testing.T) {
	t.Setenv("MEGREZ_ENHANCE_CMD", "")
	t.Setenv("MEGREZ_ENHANCE_URL", "")
	if _, err := FromEnv(); err == nil {
		t.Error("expected an error when no backend is configured")
	}
}

var _ = color.RGBA{}
