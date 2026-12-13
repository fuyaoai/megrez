// Package enhance is the L2 layer: a pluggable OCR backend that re-reads the
// part of a page the audit flagged, and nothing else.
//
// The interface is deliberately narrow — one image in, text out — because the
// point is that *any* model can be plugged in: a local llama.cpp server running
// MiniCPM-OCR, a cloud OCR API, or a five-line shell script wrapping something
// exotic. If a backend cannot be swapped without touching the router, the layer
// is not a layer, it is a dependency.
package enhance

import (
	"context"
	"fmt"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Backend reads one image and returns markdown.
type Backend interface {
	// Name identifies the backend in the evidence file.
	Name() string
	// Recognize reads the image. hint is what the caller wants (a table, a
	// column of vertical text, a single number); backends may ignore it.
	Recognize(ctx context.Context, img image.Image, hint string) (string, error)
}

// PromptFor maps an issue kind to an instruction. Generic "OCR this" prompts
// make the model re-read a table as prose, which is exactly what we asked it to
// fix.
func PromptFor(kind string) string {
	switch kind {
	case "table_quality", "inconsistent":
		return `这是文档中的一个表格区域。请输出 HTML 表格，保留合并单元格（colspan/rowspan）。
只输出 <table> 标签及其内容，不要解释。无法辨认的单元格留空，不要猜测数字。`
	case "vertical_text":
		return `这是竖排文字（从上到下、从右到左）。请按阅读顺序输出纯文本，每列一段。
无法辨认的字写 ⟪?⟫，不要猜。只输出正文。`
	case "unmapped_glyphs", "garbage":
		return `这是文档的一个区域。请输出其中的文字，保留原有段落和列表。
无法辨认的字写 ⟪?⟫，不要猜。只输出正文。`
	default:
		return `把这张图转成 Markdown。保留标题层级和列表；表格用 HTML；无法辨认的字写 ⟪?⟫。
只输出内容，不要解释。`
	}
}

// FromEnv builds a backend from the environment:
//
//	MEGREZ_ENHANCE_CMD   an executable that takes an image path and prints text
//	MEGREZ_ENHANCE_URL   an OpenAI-compatible /chat/completions endpoint
//	MEGREZ_ENHANCE_KEY   bearer token for that endpoint
//	MEGREZ_ENHANCE_MODEL model name for that endpoint
//
// Command wins when both are set: it is the more explicit choice.
func FromEnv() (Backend, error) {
	if cmd := strings.TrimSpace(os.Getenv("MEGREZ_ENHANCE_CMD")); cmd != "" {
		return &commandBackend{cmd: cmd, name: filepath.Base(cmd)}, nil
	}
	url := strings.TrimRight(os.Getenv("MEGREZ_ENHANCE_URL"), "/")
	if url == "" {
		return nil, fmt.Errorf("no enhance backend: set MEGREZ_ENHANCE_CMD or MEGREZ_ENHANCE_URL")
	}
	name := os.Getenv("MEGREZ_ENHANCE_MODEL")
	if name == "" {
		name = "default"
	}
	return &openAIBackend{
		url:   url,
		key:   os.Getenv("MEGREZ_ENHANCE_KEY"),
		model: name,
	}, nil
}

// commandBackend runs an arbitrary executable: `my-ocr <image.png>` printing
// text on stdout. This is the escape hatch that keeps the layer honest — no
// matter what the model is, a shell wrapper is enough.
type commandBackend struct {
	cmd  string
	name string
}

func (c *commandBackend) Name() string { return "cmd:" + c.name }

func (c *commandBackend) Recognize(ctx context.Context, img image.Image, hint string) (string, error) {
	dir, err := os.MkdirTemp("", "megrez-enh")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "region.png")
	if err := writePNG(path, img); err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, c.cmd, path)
	cmd.Env = append(os.Environ(), "MEGREZ_ENHANCE_HINT="+hint)
	out, err := cmd.Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok && len(ee.Stderr) > 0 {
			return "", fmt.Errorf("enhance %s: %w: %s", c.name, err, strings.TrimSpace(string(ee.Stderr)))
		}
		return "", fmt.Errorf("enhance %s: %w", c.name, err)
	}
	return string(out), nil
}
