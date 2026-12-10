package core

import (
	"archive/zip"
	"encoding/json"
	"io"
	"os"
)

const maxStickerJSON = 4 << 20

// WAS contains a vector animation. Only expose a bounded JSON sidecar to the
// renderer. Saving the attachment always uses the untouched original archive.
func cachedAttachment(path string, media *Media) mediaFile {
	file := mediaFile{Path: path}
	if media.Kind != "sticker" || baseMediaMIME(media.MIME) != "application/was" {
		return file
	}
	preview := path + ".json"
	if cachedMedia(preview) {
		file.StickerPath = preview
		return file
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 2<<20 {
		return file
	}
	archive, err := zip.OpenReader(path)
	if err != nil {
		return file
	}
	defer archive.Close()
	if len(archive.File) > 64 {
		return file
	}
	for _, entry := range archive.File {
		// Never use an archive path as a filesystem path.
		if entry.Name != "animation/animation.json" && entry.Name != "animation.json" {
			continue
		}
		if !entry.Mode().IsRegular() || entry.UncompressedSize64 > maxStickerJSON {
			return file
		}
		stream, err := entry.Open()
		if err != nil {
			return file
		}
		defer stream.Close()
		data, err := io.ReadAll(io.LimitReader(stream, maxStickerJSON+1))
		if err == nil && len(data) <= maxStickerJSON && json.Valid(data) && cacheMedia(preview, data) == nil {
			file.StickerPath = preview
		}
		break
	}
	return file
}
