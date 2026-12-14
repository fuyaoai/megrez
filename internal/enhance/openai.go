package enhance

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"os"
	"time"
)

type openAIBackend struct {
	url   string // base, e.g. http://127.0.0.1:8080/v1
	key   string
	model string
}

func (o *openAIBackend) Name() string { return "model:" + o.model }

type chatRequest struct {
	Model       string        `json:"model"`
	Messages    []chatMessage `json:"messages"`
	Temperature float64       `json:"temperature"`
	MaxTokens   int           `json:"max_tokens,omitempty"`
}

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

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func (o *openAIBackend) Recognize(ctx context.Context, img image.Image, hint string) (string, error) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return "", err
	}
	dataURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())

	body, err := json.Marshal(chatRequest{
		Model: o.model,
		Messages: []chatMessage{
			{Role: "system", Content: []chatContent{{Type: "text", Text: hint}}},
			{Role: "user", Content: []chatContent{
				{Type: "text", Text: "识别这张图。"},
				{Type: "image_url", ImageURL: &imageURL{URL: dataURL}},
			}},
		},
		Temperature: 0,
		// Cap the answer: an unbounded table can generate 1500 tokens at 44
		// tokens/second, i.e. half a minute for one region.
		MaxTokens: 1200,
	})
	if err != nil {
		return "", err
	}

	timeout := 180 * time.Second
	if d := os.Getenv("MEGREZ_ENHANCE_TIMEOUT"); d != "" {
		if secs, err := time.ParseDuration(d); err == nil {
			timeout = secs
		}
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	endpoint := o.url
	if !bytes.HasSuffix([]byte(endpoint), []byte("/chat/completions")) {
		endpoint += "/chat/completions"
	}
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if o.key != "" {
		req.Header.Set("Authorization", "Bearer "+o.key)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("enhance %s: %w", o.Name(), err)
	}
	defer resp.Body.Close()

	var out chatResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", fmt.Errorf("enhance %s: decode: %w", o.Name(), err)
	}
	if out.Error != nil {
		return "", fmt.Errorf("enhance %s: %s", o.Name(), out.Error.Message)
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("enhance %s: http %d", o.Name(), resp.StatusCode)
	}
	if len(out.Choices) == 0 {
		return "", fmt.Errorf("enhance %s: empty response", o.Name())
	}
	return out.Choices[0].Message.Content, nil
}
