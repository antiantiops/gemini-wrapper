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
	maxChatImages     = 8
	maxChatAudio      = 4
	maxChatAudioBytes = 24 << 20
	maxImageBytes     = 16 << 20
	maxImageSide      = 8192
	maxImagePixels    = 24_000_000
)

// PrepareChatAttachments replaces supported inline image and audio parts with private, absolute @file refs.
func PrepareChatAttachments(req model.OpenAIChatCompletionRequest) (model.OpenAIChatCompletionRequest, func(), error) {
	cleanup := func() {}
	total, count := 0, 0
	audioTotal, audioCount := 0, 0
	var dir string
	messagesCopied := false
	store := func(name string, data []byte) (string, error) {
		if dir == "" {
			root, err := filepath.Abs(os.TempDir())
			if err != nil {
				return "", err
			}
			dir, err = os.MkdirTemp(root, "openai-chat-attachments-")
			if err != nil {
				return "", err
			}
			cleanup = func() { _ = os.RemoveAll(dir) }
		}
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0600); err != nil {
			return "", err
		}
		return path, nil
	}
	for i := range req.Messages {
		content, ok := req.Messages[i].Content.([]interface{})
		if !ok {
			continue
		}
		var copied []interface{}
		for j, raw := range content {
			part, ok := raw.(map[string]interface{})
			if !ok {
				continue
			}
			if part["type"] == "input_audio" {
				failAudio := func() (model.OpenAIChatCompletionRequest, func(), error) {
					cleanup()
					return req, func() {}, invalidAudio()
				}
				if audioCount >= maxChatAudio {
					return failAudio()
				}
				audio, _ := part["input_audio"].(map[string]interface{})
				format, _ := audio["format"].(string)
				encoded, _ := audio["data"].(string)
				ext := ""
				switch format {
				case "wav":
					ext = ".wav"
				case "mp3":
					ext = ".mp3"
				case "mp4":
					ext = ".mp4"
				case "m4a":
					ext = ".mp4"
				default:
					return failAudio()
				}
				if len(encoded) > base64.StdEncoding.EncodedLen(maxChatAudioBytes-audioTotal) {
					return failAudio()
				}
				data, err := base64.StdEncoding.DecodeString(encoded)
				if err != nil || len(data) == 0 || len(data) > maxChatAudioBytes-audioTotal || !validAudio(data, format) {
					return failAudio()
				}
				name := fmt.Sprintf("audio-%d%s", audioCount, ext)
				path, err := store(name, data)
				if err != nil {
					cleanup()
					return req, func() {}, serverAudioError()
				}
				if copied == nil {
					copied = append([]interface{}(nil), content...)
				}
				copied[j] = map[string]interface{}{"type": "text", "text": "@" + path}
				audioTotal += len(data)
				audioCount++
				continue
			}
			if part["type"] != "image_url" {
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
			name := fmt.Sprintf("image-%d%s", count, ext)
			path, err := store(name, data)
			if err != nil {
				cleanup()
				return req, func() {}, serverImageError()
			}
			if copied == nil {
				copied = append([]interface{}(nil), content...)
			}
			copied[j] = map[string]interface{}{"type": "text", "text": "@" + path}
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

func invalidAudio() error {
	return &APIError{HTTPStatus: 400, Type: "invalid_request_error", Code: "invalid_audio", Message: "Invalid audio input"}
}
func serverAudioError() error {
	return &APIError{HTTPStatus: 500, Type: "server_error", Code: "audio_storage_failed", Message: "Unable to prepare audio input"}
}
func validAudio(b []byte, format string) bool {
	switch format {
	case "wav":
		return len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WAVE"
	case "mp3":
		return len(b) >= 3 && (string(b[:3]) == "ID3" || (b[0] == 0xff && b[1]&0xe0 == 0xe0))
	case "mp4", "m4a":
		return len(b) >= 8 && string(b[4:8]) == "ftyp"
	}
	return false
}
