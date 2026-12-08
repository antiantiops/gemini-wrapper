package openai

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gemini-wrapper/model"
)

func TestPrepareChatImages(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	for _, format := range []string{"png", "jpeg"} {
		t.Run(format, func(t *testing.T) {
			var data bytes.Buffer
			img := image.NewRGBA(image.Rect(0, 0, 2, 2))
			img.Set(0, 0, color.RGBA{R: 255, A: 255})
			if format == "png" {
				if err := png.Encode(&data, img); err != nil {
					t.Fatal(err)
				}
			} else if err := jpeg.Encode(&data, img, nil); err != nil {
				t.Fatal(err)
			}
			mime := "image/" + format
			if format == "jpeg" {
				mime = "image/jpeg"
			}
			uri := "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data.Bytes())
			content := []interface{}{map[string]interface{}{"type": "image_url", "image_url": map[string]interface{}{"url": uri}}}
			req := model.OpenAIChatCompletionRequest{Messages: []model.OpenAIChatMessage{{Role: "user", Content: append(append([]interface{}{}, content...), content...)}}}
			originalURL := req.Messages[0].Content.([]interface{})[0].(map[string]interface{})["image_url"].(map[string]interface{})["url"]
			prepared, cleanup, err := PrepareChatImages(req)
			if err != nil {
				t.Fatal(err)
			}
			path := strings.TrimPrefix(prepared.Messages[0].Content.([]interface{})[0].(map[string]interface{})["text"].(string), "@")
			if !filepath.IsAbs(path) {
				t.Fatalf("path is not absolute: %q", path)
			}
			got, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(got, data.Bytes()) {
				t.Fatalf("image file mismatch: %v", err)
			}
			original := req.Messages[0].Content.([]interface{})
			if len(original) != 2 || original[0].(map[string]interface{})["type"] != "image_url" || original[0].(map[string]interface{})["image_url"].(map[string]interface{})["url"] != originalURL {
				t.Fatal("original message changed")
			}
			cleanup()
			invalid := append(append([]interface{}{}, content...), map[string]interface{}{"type": "image_url"})
			if _, _, err := PrepareChatImages(model.OpenAIChatCompletionRequest{Messages: []model.OpenAIChatMessage{{Content: invalid}}}); err == nil {
				t.Fatal("expected rejection of second part")
			}
			if files, err := os.ReadDir(tmp); err != nil || len(files) != 0 {
				t.Fatalf("temporary images leaked after invalid input: %v, %v", files, err)
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("image file survived cleanup: %v", err)
			}
		})
	}
	for _, uri := range []string{"https://example.com/image.png", "data:image/png;base64,not-base64"} {
		t.Run(uri, func(t *testing.T) {
			req := model.OpenAIChatCompletionRequest{Messages: []model.OpenAIChatMessage{{Content: []interface{}{map[string]interface{}{"type": "image_url", "image_url": map[string]interface{}{"url": uri}}}}}}
			if _, _, err := PrepareChatImages(req); err == nil {
				t.Fatal("expected invalid image error")
			}
		})
	}
}
