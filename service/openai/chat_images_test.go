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

func TestPrepareChatAttachments(t *testing.T) {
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
			prepared, cleanup, err := PrepareChatAttachments(req)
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
			if _, _, err := PrepareChatAttachments(model.OpenAIChatCompletionRequest{Messages: []model.OpenAIChatMessage{{Content: invalid}}}); err == nil {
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
			if _, _, err := PrepareChatAttachments(req); err == nil {
				t.Fatal("expected invalid image error")
			}
		})
	}
}

func TestPrepareChatAttachmentsMixedAudio(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	fixtures := [][]byte{append(append([]byte("RIFF"), []byte{0, 0, 0, 0}...), []byte("WAVE")...), {0xff, 0xfb, 0x90, 0x64}, {0, 0, 0, 16, 'f', 't', 'y', 'p', 'm', 'p', '4', '2'}}
	formats := []string{"wav", "mp3", "mp4"}
	parts := make([]interface{}, 0, 3)
	for i, f := range formats {
		parts = append(parts, map[string]interface{}{"type": "input_audio", "input_audio": map[string]interface{}{"format": f, "data": base64.StdEncoding.EncodeToString(fixtures[i])}})
	}
	req := model.OpenAIChatCompletionRequest{Messages: []model.OpenAIChatMessage{{Content: parts}}}
	prepared, cleanup, err := PrepareChatAttachments(req)
	if err != nil {
		t.Fatal(err)
	}
	got := prepared.Messages[0].Content.([]interface{})
	if len(got) != 3 {
		t.Fatalf("parts=%d", len(got))
	}
	var paths []string
	for i, raw := range got {
		p := strings.TrimPrefix(raw.(map[string]interface{})["text"].(string), "@")
		paths = append(paths, p)
		data, e := os.ReadFile(p)
		if e != nil || !bytes.Equal(data, fixtures[i]) {
			t.Fatalf("fixture %d mismatch: %v", i, e)
		}
	}
	cleanup()
	for _, p := range paths {
		if _, e := os.Stat(p); !os.IsNotExist(e) {
			t.Fatalf("file survived cleanup: %v", e)
		}
	}
}
func TestPrepareChatAttachmentsInvalidAudioCleansTemp(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	valid := map[string]interface{}{"type": "input_audio", "input_audio": map[string]interface{}{"format": "wav", "data": base64.StdEncoding.EncodeToString([]byte("RIFFxxxxWAVE"))}}
	bad := map[string]interface{}{"type": "input_audio", "input_audio": map[string]interface{}{"format": "wav", "data": base64.StdEncoding.EncodeToString([]byte("bad"))}}
	_, _, err := PrepareChatAttachments(model.OpenAIChatCompletionRequest{Messages: []model.OpenAIChatMessage{{Content: []interface{}{valid, bad}}}})
	api, ok := err.(*APIError)
	if !ok || api.Code != "invalid_audio" {
		t.Fatalf("error=%v", err)
	}
	if files, e := os.ReadDir(tmp); e != nil || len(files) != 0 {
		t.Fatalf("temporary files leaked: %v, %v", files, e)
	}
}

func TestPrepareChatAttachmentsInjectsImageInstructionOnce(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	var data bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	if err := png.Encode(&data, img); err != nil {
		t.Fatal(err)
	}
	uri := "data:image/png;base64," + base64.StdEncoding.EncodeToString(data.Bytes())
	imgPart := map[string]interface{}{"type": "image_url", "image_url": map[string]interface{}{"url": uri}}
	textPart := map[string]interface{}{"type": "text", "text": "describe"}
	req := model.OpenAIChatCompletionRequest{
		Messages: []model.OpenAIChatMessage{
			{Role: "system", Content: "keep system"},
			{Role: "user", Content: []interface{}{textPart, imgPart}},
			{Role: "user", Content: []interface{}{imgPart}},
		},
	}
	prepared, cleanup, err := PrepareChatAttachments(req)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if prepared.Messages[0].Role != "system" || prepared.Messages[0].Content != "keep system" {
		t.Fatalf("system message mutated: %+v", prepared.Messages[0])
	}
	first := prepared.Messages[1].Content.([]interface{})
	if prepared.Messages[1].Role != "user" || len(first) != 3 {
		t.Fatalf("first image message=%+v", prepared.Messages[1])
	}
	if first[0].(map[string]interface{})["text"] != "describe" {
		t.Fatalf("existing text part mutated: %+v", first[0])
	}
	if !strings.HasPrefix(first[1].(map[string]interface{})["text"].(string), "@") {
		t.Fatalf("expected @path ref, got: %+v", first[1])
	}
	if first[2].(map[string]interface{})["type"] != "text" || first[2].(map[string]interface{})["text"] != chatImageInstruction {
		t.Fatalf("missing image instruction part: %+v", first[2])
	}
	second := prepared.Messages[2].Content.([]interface{})
	if prepared.Messages[2].Role != "user" || len(second) != 1 {
		t.Fatalf("second image message should not duplicate instruction: %+v", prepared.Messages[2])
	}
	if orig := req.Messages[1].Content.([]interface{}); len(orig) != 2 || orig[1].(map[string]interface{})["type"] != "image_url" {
		t.Fatalf("original message mutated: %+v", orig)
	}
}
