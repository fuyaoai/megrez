package ocr

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// ModelConfig describes an OpenAI-compatible vision endpoint (local llama.cpp,
// PaddleOCR-VL server, or a cloud OCR API behind the same shape).
type ModelConfig struct {
	BaseURL string // e.g. http://127.0.0.1:8080/v1
	APIKey  string
	Model   string
	Timeout time.Duration
	Prompt  string
}

// ModelFromEnv reads MEGREZ_MODEL_URL / MEGREZ_MODEL_KEY / MEGREZ_MODEL_NAME.
func ModelFromEnv() *ModelConfig {
	url := strings.TrimRight(os.Getenv("MEGREZ_MODEL_URL"), "/")
	if url == "" {
		return nil
	}
	name := os.Getenv("MEGREZ_MODEL_NAME")
	if name == "" {
		name = "default"
	}
	return &ModelConfig{
		BaseURL: url,
		APIKey:  os.Getenv("MEGREZ_MODEL_KEY"),
		Model:   name,
		Timeout: 180 * time.Second,
		Prompt:  DefaultPrompt,
	}
}

// DefaultPrompt asks for structure-preserving markdown only.
const DefaultPrompt = `你是文档 OCR 引擎。把这张扫描页转成 Markdown：
- 保留标题层级（#/##/###）、段落、列表
- 表格用 GFM 表格语法，保留表头；不要臆造缺失内容
- 手写体或无法辨认的字用 ⟪?⟫ 标出，不要猜
- 只输出 Markdown 正文，不要解释、不要代码块包裹`

type chatMessage struct {
	Role    string        `json:"role"`
	Content []chatContent `json:"content"`
}

type chatContent struct {
	Type     string    `json:"type"`
	Text     string    `json:"text,omitempty"`
	ImageURL *imageURL `json:"image_url,omitempty"`
}

type imageURL struct {
	URL string `json:"url"`
}

// Enhance sends one rendered page image to the model and returns markdown.
func Enhance(cfg *ModelConfig, pngPath string) (string, error) {
	raw, err := os.ReadFile(pngPath)
	if err != nil {
		return "", err
	}
	body := map[string]any{
		"model":       cfg.Model,
		"temperature": 0,
		"messages": []chatMessage{{
			Role: "user",
			Content: []chatContent{
				{Type: "text", Text: cfg.Prompt},
				{Type: "image_url", ImageURL: &imageURL{URL: "data:image/png;base64," + base64.StdEncoding.EncodeToString(raw)}},
			},
		}},
	}
	buf, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), cfg.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.BaseURL+"/chat/completions", bytes.NewReader(buf))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("model HTTP %d: %s", resp.StatusCode, truncate(string(data), 300))
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return "", fmt.Errorf("model response: %w", err)
	}
	if len(out.Choices) == 0 {
		return "", fmt.Errorf("model returned no choices")
	}
	return strings.TrimSpace(out.Choices[0].Message.Content), nil
}

// RenderPage writes a PNG of one page using the platform helper.
func RenderPage(pdf string, page int, scale float64, out string) error {
	switch runtime.GOOS {
	case "darwin":
		bin, err := darwinHelper()
		if err != nil {
			return err
		}
		cmd := exec.Command(bin, "--render", pdf, itoa(page), fmt.Sprintf("%.2f", scale), out)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("render: %w (%s)", err, truncate(stderr.String(), 200))
		}
		return nil
	case "windows":
		// the PowerShell helper only emits OCR; rendering is delegated to the
		// Windows build's own rasterizer when the model enhancer is enabled.
		return fmt.Errorf("model enhancer rendering is not implemented on windows yet")
	}
	return fmt.Errorf("unsupported platform %s", runtime.GOOS)
}

func itoa(n int) string {
	return fmt.Sprintf("%d", n)
}

// TempPNG returns a temp path for a rendered page.
func TempPNG(page int) string {
	dir := filepath.Join(os.TempDir(), "megrez")
	_ = os.MkdirAll(dir, 0o755)
	return filepath.Join(dir, fmt.Sprintf("page-%04d.png", page))
}
