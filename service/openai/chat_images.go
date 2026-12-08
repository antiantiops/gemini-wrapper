package openai

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"strings"

	"gemini-wrapper/model"
)

const (
	maxChatImages  = 8
	maxImageBytes  = 16 << 20
	maxImageSide   = 8192
	maxImagePixels = 24_000_000
)

// PrepareChatImages replaces supported inline image parts with private, absolute @file refs.
func PrepareChatImages(req model.OpenAIChatCompletionRequest) (model.OpenAIChatCompletionRequest, func(), error) {
	cleanup := func() {}
	total, count := 0, 0
	var dir string
	messagesCopied := false
	for i := range req.Messages {
		content, ok := req.Messages[i].Content.([]interface{})
		if !ok {
			continue
		}
		var copied []interface{}
		for j, raw := range content {
			part, ok := raw.(map[string]interface{})
			if !ok || part["type"] != "image_url" {
				continue
			}
			if count >= maxChatImages {
				cleanup()
				return req, func() {}, invalidImage()
			}
			imageURL, _ := part["image_url"].(map[string]interface{})
			uri, _ := imageURL["url"].(string)
			var prefix, ext string
			switch {
			case strings.HasPrefix(uri, "data:image/png;base64,"):
				prefix, ext = "data:image/png;base64,", ".png"
			case strings.HasPrefix(uri, "data:image/jpeg;base64,"):
				prefix, ext = "data:image/jpeg;base64,", ".jpg"
			default:
				cleanup()
				return req, func() {}, invalidImage()
			}
			encoded := strings.TrimPrefix(uri, prefix)
			if len(encoded) > base64.StdEncoding.EncodedLen(maxImageBytes-total) {
				cleanup()
				return req, func() {}, invalidImage()
			}
			data, err := base64.StdEncoding.DecodeString(encoded)
			if err != nil || len(data) == 0 || len(data) > maxImageBytes-total {
				cleanup()
				return req, func() {}, invalidImage()
			}
			cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
			if err != nil || (format != "png" && format != "jpeg") ||
				(format == "png" && ext != ".png") || (format == "jpeg" && ext != ".jpg") ||
				cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxImageSide || cfg.Height > maxImageSide || cfg.Width > maxImagePixels/cfg.Height {
				cleanup()
				return req, func() {}, invalidImage()
			}
			if dir == "" {
				root, err := filepath.Abs(os.TempDir())
				if err != nil {
					return req, cleanup, serverImageError()
				}
				dir, err = os.MkdirTemp(root, "openai-chat-images-")
				if err != nil {
					return req, cleanup, serverImageError()
				}
				cleanup = func() { _ = os.RemoveAll(dir) }
			}
			name := filepath.Join(dir, fmt.Sprintf("image-%d%s", count, ext))
			if err := os.WriteFile(name, data, 0600); err != nil {
				cleanup()
				return req, func() {}, serverImageError()
			}
			if copied == nil {
				copied = append([]interface{}(nil), content...)
			}
			copied[j] = map[string]interface{}{"type": "text", "text": "@" + name}
			total += len(data)
			count++
		}
		if copied != nil {
			if !messagesCopied {
				req.Messages = append([]model.OpenAIChatMessage(nil), req.Messages...)
				messagesCopied = true
			}
			req.Messages[i].Content = copied
		}
	}
	return req, cleanup, nil
}

func invalidImage() error {
	return &APIError{HTTPStatus: 400, Type: "invalid_request_error", Code: "invalid_image", Message: "Invalid image input"}
}

func serverImageError() error {
	return &APIError{HTTPStatus: 500, Type: "server_error", Code: "image_storage_failed", Message: "Unable to prepare image input"}
}
