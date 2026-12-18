package media

import (
	"bytes"
	"encoding/binary"

	"github.com/gen2brain/webp"
)

// webpScan is what the RIFF chunks say before any decoder runs.
type webpScan struct {
	animated         bool
	frames           int
	hasCanvas        bool
	canvasW, canvasH int
	hasFrame         bool
	frameW, frameH   int
}

// inspectWebP checks the container before any decoder runs. ANIM or ANMF chunks, the animation flag of VP8X, and more
// than one image chunk mean a sequence. The VP8X canvas must be within the limits, and it must equal the size in the
// frame header. A library size that disagrees with the frame is contradictory too.
func inspectWebP(data []byte) (Info, error) {
	scan, err := scanWebP(data)
	if err != nil {
		return Info{}, reject(ReasonInvalid)
	}
	if scan.animated || scan.frames > 1 {
		return Info{}, reject(ReasonAnimated)
	}
	if scan.hasCanvas {
		if _, err := checkDimensions(Info{Width: scan.canvasW, Height: scan.canvasH}); err != nil {
			return Info{}, err
		}
	}
	if !scan.hasFrame {
		return Info{}, reject(ReasonInvalid)
	}
	if scan.hasCanvas && (scan.canvasW != scan.frameW || scan.canvasH != scan.frameH) {
		return Info{}, reject(ReasonInvalid)
	}
	info, err := checkDimensions(Info{Format: "webp", Width: scan.frameW, Height: scan.frameH})
	if err != nil {
		return Info{}, err
	}
	cfg, err := webp.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width != info.Width || cfg.Height != info.Height {
		return Info{}, reject(ReasonInvalid)
	}
	return info, nil
}

// scanWebP reads the chunk headers and the frame headers. It never reads pixel data.
func scanWebP(data []byte) (webpScan, error) {
	var s webpScan
	pos := 12
	for pos+8 <= len(data) {
		fourCC := string(data[pos : pos+4])
		size := uint64(binary.LittleEndian.Uint32(data[pos+4:]))
		body := pos + 8
		if uint64(body)+size > uint64(len(data)) {
			return s, errMalformed
		}
		payload := data[body : body+int(size)]
		switch fourCC {
		case "ANIM", "ANMF":
			s.animated = true
		case "VP8X":
			if len(payload) < 10 {
				return s, errMalformed
			}
			s.animated = s.animated || payload[0]&0x02 != 0
			s.hasCanvas = true
			s.canvasW = 1 + int(le24(payload[4:7]))
			s.canvasH = 1 + int(le24(payload[7:10]))
		case "VP8 ", "VP8L":
			s.frames++
			if !s.hasFrame {
				w, h, err := frameSize(fourCC, payload)
				if err != nil {
					return s, err
				}
				s.hasFrame, s.frameW, s.frameH = true, w, h
			}
		}
		pos = body + int(size) + int(size&1) // chunks are padded to an even length
	}
	return s, nil
}

// frameSize reads the size from a VP8 or VP8L frame header. Only the fixed header bytes are read.
func frameSize(fourCC string, payload []byte) (int, int, error) {
	if fourCC == "VP8L" {
		if len(payload) < 5 || payload[0] != 0x2f {
			return 0, 0, errMalformed
		}
		bits := binary.LittleEndian.Uint32(payload[1:5])
		return int(bits&0x3fff) + 1, int((bits>>14)&0x3fff) + 1, nil
	}
	if len(payload) < 10 || payload[3] != 0x9d || payload[4] != 0x01 || payload[5] != 0x2a {
		return 0, 0, errMalformed
	}
	return int(binary.LittleEndian.Uint16(payload[6:8]) & 0x3fff), int(binary.LittleEndian.Uint16(payload[8:10]) & 0x3fff), nil
}

func le24(b []byte) uint32 {
	return uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16
}
