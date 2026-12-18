package media

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image/gif"
	"image/jpeg"
	"image/png"

	"github.com/gen2brain/avif"
)

// Reason is why an upload was refused. The admin page maps each reason to a Russian message.
type Reason string

const (
	ReasonEmpty       Reason = "empty"
	ReasonTooLarge    Reason = "too_large"
	ReasonUnsupported Reason = "unsupported"
	ReasonAnimated    Reason = "animated"
	ReasonDimensions  Reason = "dimensions"
	ReasonInvalid     Reason = "invalid"
)

// RejectError is a refused upload. Its reason is safe to show; nothing else about the file is.
type RejectError struct {
	Reason Reason
}

func (e *RejectError) Error() string {
	return "media: rejected: " + string(e.Reason)
}

func reject(r Reason) error {
	return &RejectError{Reason: r}
}

// Info is what the header says about an upload. Inspect never decodes pixels.
type Info struct {
	Format        string // "jpeg", "png", "gif", "webp" or "avif"
	Width, Height int
}

var errMalformed = errors.New("media: malformed container")

// Inspect identifies the format by its signature, refuses animations and sequences, and checks the dimensions. Only
// headers are read: every library call here is a DecodeConfig, never a Decode.
func Inspect(data []byte) (Info, error) {
	switch {
	case len(data) == 0:
		return Info{}, reject(ReasonEmpty)
	case bytes.HasPrefix(data, []byte{0xFF, 0xD8, 0xFF}):
		return inspectJPEG(data)
	case bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		return inspectPNG(data)
	case bytes.HasPrefix(data, []byte("GIF87a")) || bytes.HasPrefix(data, []byte("GIF89a")):
		return inspectGIF(data)
	case len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		return inspectWebP(data)
	case len(data) >= 12 && string(data[4:8]) == "ftyp":
		return inspectAVIF(data)
	}
	return Info{}, reject(ReasonUnsupported)
}

// checkDimensions applies the size rules to a size taken from a header. A zero or negative size is a malformed file,
// so it is invalid. A size over the limits is a dimensions refusal.
func checkDimensions(info Info) (Info, error) {
	if info.Width < 1 || info.Height < 1 {
		return Info{}, reject(ReasonInvalid)
	}
	if info.Width > MaxSide || info.Height > MaxSide || info.Width*info.Height > MaxPixels {
		return Info{}, reject(ReasonDimensions)
	}
	return info, nil
}

func inspectJPEG(data []byte) (Info, error) {
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return Info{}, reject(ReasonInvalid)
	}
	return checkDimensions(Info{Format: "jpeg", Width: cfg.Width, Height: cfg.Height})
}

// inspectPNG reads the size from IHDR and walks the chunks up to the first IDAT. An acTL chunk before it marks an
// animated PNG (APNG).
func inspectPNG(data []byte) (Info, error) {
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return Info{}, reject(ReasonInvalid)
	}
	info := Info{Format: "png", Width: cfg.Width, Height: cfg.Height}
	pos := 8
	for {
		if pos+8 > len(data) {
			return Info{}, reject(ReasonInvalid)
		}
		length := uint64(binary.BigEndian.Uint32(data[pos:]))
		body := pos + 8
		if uint64(body)+length+4 > uint64(len(data)) {
			return Info{}, reject(ReasonInvalid)
		}
		switch string(data[pos+4 : pos+8]) {
		case "acTL":
			return Info{}, reject(ReasonAnimated)
		case "IDAT":
			return checkDimensions(info)
		case "IEND":
			return Info{}, reject(ReasonInvalid)
		}
		pos = body + int(length) + 4
	}
}

// inspectGIF counts image descriptors. A second frame makes the file an animation.
func inspectGIF(data []byte) (Info, error) {
	cfg, err := gif.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return Info{}, reject(ReasonInvalid)
	}
	frames, err := countGIFFrames(data)
	if err != nil {
		return Info{}, reject(ReasonInvalid)
	}
	if frames > 1 {
		return Info{}, reject(ReasonAnimated)
	}
	return checkDimensions(Info{Format: "gif", Width: cfg.Width, Height: cfg.Height})
}

// countGIFFrames walks the GIF blocks without decoding LZW data. It stops at the second frame.
func countGIFFrames(data []byte) (int, error) {
	if len(data) < 13 {
		return 0, errMalformed
	}
	pos := 13
	if flags := data[10]; flags&0x80 != 0 {
		pos += 3 * (1 << ((flags & 7) + 1))
	}
	frames := 0
	for {
		if pos >= len(data) {
			return 0, errMalformed
		}
		switch data[pos] {
		case 0x3B: // trailer
			return frames, nil
		case 0x21: // extension: introducer and label, then sub-blocks
			var ok bool
			if pos, ok = skipSubBlocks(data, pos+2); !ok {
				return 0, errMalformed
			}
		case 0x2C: // image descriptor
			frames++
			if frames > 1 {
				return frames, nil
			}
			if pos+10 > len(data) {
				return 0, errMalformed
			}
			flags := data[pos+9]
			pos += 10
			if flags&0x80 != 0 {
				pos += 3 * (1 << ((flags & 7) + 1))
			}
			pos++ // LZW minimum code size
			var ok bool
			if pos, ok = skipSubBlocks(data, pos); !ok {
				return 0, errMalformed
			}
		default:
			return 0, errMalformed
		}
	}
}

func skipSubBlocks(data []byte, pos int) (int, bool) {
	for {
		if pos >= len(data) {
			return 0, false
		}
		n := int(data[pos])
		pos++
		if n == 0 {
			return pos, true
		}
		pos += n
		if pos > len(data) {
			return 0, false
		}
	}
}

// inspectAVIF accepts the still-image brand only. A sequence (major brand avis, or a top-level moov box) is refused
// before any decoder runs. Other brands are unsupported.
func inspectAVIF(data []byte) (Info, error) {
	switch string(data[8:12]) {
	case "avis":
		return Info{}, reject(ReasonAnimated)
	case "avif":
	default:
		return Info{}, reject(ReasonUnsupported)
	}
	hasMoov, err := hasTopLevelBox(data, "moov")
	if err != nil {
		return Info{}, reject(ReasonInvalid)
	}
	if hasMoov {
		return Info{}, reject(ReasonAnimated)
	}
	cfg, err := avif.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return Info{}, reject(ReasonInvalid)
	}
	return checkDimensions(Info{Format: "avif", Width: cfg.Width, Height: cfg.Height})
}

// hasTopLevelBox walks the ISO-BMFF boxes and reports whether one of the given type is at the top level.
func hasTopLevelBox(data []byte, typ string) (bool, error) {
	pos := 0
	for pos+8 <= len(data) {
		size := uint64(binary.BigEndian.Uint32(data[pos:]))
		header := uint64(8)
		switch size {
		case 0: // the box runs to the end of the file
			size = uint64(len(data) - pos)
		case 1: // a 64-bit size follows the type
			if pos+16 > len(data) {
				return false, errMalformed
			}
			size = binary.BigEndian.Uint64(data[pos+8:])
			header = 16
		}
		if size < header || uint64(pos)+size > uint64(len(data)) {
			return false, errMalformed
		}
		if string(data[pos+4:pos+8]) == typ {
			return true, nil
		}
		pos += int(size)
	}
	return false, nil
}
