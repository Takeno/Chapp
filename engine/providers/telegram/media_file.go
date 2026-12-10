package telegram

import (
	"bytes"
	"encoding/binary"
	"iter"
	"math"

	"github.com/gotd/td/tg"
)

func opusDuration(data []byte) (int, bool) {
	const headerSize = 27
	var stream uint32
	var preSkip, samples uint64
	first := true
	for len(data) >= headerSize && bytes.HasPrefix(data, []byte("OggS")) {
		body := headerSize + int(data[26])
		if body > len(data) {
			break
		}
		end := body
		for _, segment := range data[headerSize:body] {
			end += int(segment)
		}
		if end > len(data) {
			break
		}
		serial := binary.LittleEndian.Uint32(data[14:18])
		if first {
			if end-body < 19 || !bytes.HasPrefix(data[body:end], []byte("OpusHead")) || data[body+9] == 0 {
				return 0, false
			}
			stream = serial
			preSkip = uint64(binary.LittleEndian.Uint16(data[body+10 : body+12]))
			first = false
		}
		if serial == stream {
			granule := binary.LittleEndian.Uint64(data[6:14])
			if granule <= math.MaxInt64 {
				samples = max(samples, granule)
			}
		}
		data = data[end:]
	}
	if first || samples <= preSkip {
		return 0, false
	}
	// An Ogg Opus granule counts samples at a fixed 48 kHz.
	seconds := (samples - preSkip + 47_999) / 48_000
	if seconds > math.MaxInt32 {
		return 0, false
	}
	return int(seconds), true
}

func telegramVideoAttribute(data []byte) *tg.DocumentAttributeVideo {
	video := &tg.DocumentAttributeVideo{}
	seenMedia := false
	for atom := range mp4Atoms(data) {
		switch atom.kind {
		case "mdat":
			seenMedia = true
		case "moov":
			video.SupportsStreaming = !seenMedia
			for child := range mp4Atoms(atom.body) {
				switch child.kind {
				case "mvhd":
					video.Duration = movieDuration(child.body)
				case "trak":
					if video.W == 0 {
						video.W, video.H = trackDimensions(child.body)
					}
				}
			}
			return video
		}
	}
	return video
}

type mp4Atom struct {
	kind string
	body []byte
}

func mp4Atoms(data []byte) iter.Seq[mp4Atom] {
	return func(yield func(mp4Atom) bool) {
		for len(data) >= 8 {
			header := uint64(8)
			size := uint64(binary.BigEndian.Uint32(data[:4]))
			switch size {
			case 0:
				size = uint64(len(data))
			case 1:
				header = 16
				if len(data) < int(header) {
					return
				}
				size = binary.BigEndian.Uint64(data[8:16])
			}
			if size < header || size > uint64(len(data)) || !yield(mp4Atom{kind: string(data[4:8]), body: data[header:size]}) {
				return
			}
			data = data[size:]
		}
	}
}

func movieDuration(header []byte) float64 {
	var scale uint32
	var duration uint64
	switch {
	case len(header) >= 20 && header[0] == 0:
		scale = binary.BigEndian.Uint32(header[12:16])
		duration = uint64(binary.BigEndian.Uint32(header[16:20]))
		if duration == math.MaxUint32 {
			return 0
		}
	case len(header) >= 32 && header[0] == 1:
		scale = binary.BigEndian.Uint32(header[20:24])
		duration = binary.BigEndian.Uint64(header[24:32])
	}
	if scale == 0 || duration == math.MaxUint64 {
		return 0
	}
	return float64(duration) / float64(scale)
}

func trackDimensions(track []byte) (int, int) {
	for atom := range mp4Atoms(track) {
		if atom.kind != "tkhd" {
			continue
		}
		var offset int
		switch {
		case len(atom.body) >= 84 && atom.body[0] == 0:
			offset = 76
		case len(atom.body) >= 96 && atom.body[0] == 1:
			offset = 88
		default:
			return 0, 0
		}
		width := int(binary.BigEndian.Uint32(atom.body[offset:]) >> 16)
		height := int(binary.BigEndian.Uint32(atom.body[offset+4:]) >> 16)
		if width > 0 && height > 0 {
			return width, height
		}
	}
	return 0, 0
}
