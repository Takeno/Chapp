package core

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"path/filepath"
	"strings"
)

const TelegramStickerMIME = "application/x-tgsticker"

// IsTelegramSticker checks the container and animation metadata for an outbound
// Telegram animated sticker. Telegram validates the artwork on upload.
func IsTelegramSticker(data []byte) bool {
	const maxCompressed = 64 << 10
	const maxJSON = 4 << 20
	if len(data) > maxCompressed || !bytes.HasPrefix(data, []byte{0x1f, 0x8b}) {
		return false
	}
	source := bytes.NewReader(data)
	reader, err := gzip.NewReader(source)
	if err != nil {
		return false
	}
	defer reader.Close()
	reader.Multistream(false)
	body, err := io.ReadAll(io.LimitReader(reader, maxJSON+1))
	if err != nil || len(body) > maxJSON || source.Len() != 0 {
		return false
	}
	var animation struct {
		Version string            `json:"v"`
		Width   int               `json:"w"`
		Height  int               `json:"h"`
		FPS     float64           `json:"fr"`
		First   float64           `json:"ip"`
		Last    float64           `json:"op"`
		Layers  []json.RawMessage `json:"layers"`
	}
	if err := json.Unmarshal(body, &animation); err != nil {
		return false
	}
	duration := animation.Last - animation.First
	if animation.Version == "" || animation.Width != 512 || animation.Height != 512 ||
		animation.FPS < 30 || animation.FPS > 60 || animation.First < 0 || duration <= 0 || duration > 3*animation.FPS || len(animation.Layers) == 0 {
		return false
	}
	for _, layer := range animation.Layers {
		if !bytes.HasPrefix(bytes.TrimSpace(layer), []byte("{")) {
			return false
		}
	}
	return true
}

// TelegramStickerName supplies an inert filename when the sticker has no .tgs name.
func TelegramStickerName(name string) string {
	name = safeMediaName(name)
	if strings.EqualFold(filepath.Ext(name), ".tgs") {
		return name
	}
	return "sticker.tgs"
}
