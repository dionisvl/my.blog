package media

import (
	"encoding/binary"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInspectAcceptsStillImagesAndReadsDimensionsFromHeaders(t *testing.T) {
	tests := []struct {
		name          string
		data          []byte
		format        string
		width, height int
	}{
		{"jpeg", jpegFixture(t, 40, 30), "jpeg", 40, 30},
		{"png", pngFixture(t, 40, 30), "png", 40, 30},
		{"gif with one frame", gifFixture(t, 1), "gif", 8, 8},
		{"lossy webp", webpFixture(t, 40, 30), "webp", 40, 30},
		{"static avif", avifFixture(t, 40, 30), "avif", 40, 30},
		{"largest side at the limit", pngHeaderFixture(MaxSide, MaxPixels/MaxSide), "png", MaxSide, MaxPixels / MaxSide},
		{"largest pixel count at the limit", pngHeaderFixture(2828, 2828), "png", 2828, 2828},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			info, err := Inspect(tc.data)
			require.NoError(t, err)
			assert.Equal(t, tc.format, info.Format)
			assert.Equal(t, tc.width, info.Width)
			assert.Equal(t, tc.height, info.Height)
		})
	}
}

func TestInspectRefusesAnimationsAndSequences(t *testing.T) {
	tests := []struct {
		name string
		data []byte
	}{
		{"two-frame gif", gifFixture(t, 2)},
		{"apng", apngFixture(t)},
		{"animated webp", animatedWebPFixture()},
		{"avif sequence by brand", avifSequenceFixture(t)},
		{"avif sequence by moov box", avifMoovFixture(t)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Inspect(tc.data)
			assert.Equal(t, ReasonAnimated, reasonOf(err))
		})
	}
}

func TestInspectRefusesUnsupportedFormats(t *testing.T) {
	tests := []struct {
		name string
		data []byte
		want Reason
	}{
		{"heic", isoFixture("heic"), ReasonUnsupported},
		{"plain text", []byte("hello, this is not an image"), ReasonUnsupported},
		{"svg markup", []byte("<svg xmlns=\"http://www.w3.org/2000/svg\"><script>alert(1)</script></svg>"), ReasonUnsupported},
		{"empty", nil, ReasonEmpty},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Inspect(tc.data)
			assert.Equal(t, tc.want, reasonOf(err))
		})
	}
}

// The dimension checks run on the header alone. The fixtures below have no pixel data, so a refusal here proves that
// nothing was decoded.
func TestInspectChecksDimensionsBeforeAnyDecoding(t *testing.T) {
	tests := []struct {
		name string
		data []byte
	}{
		{"side above the limit", pngHeaderFixture(MaxSide+1, 1)},
		{"pixels above the limit", pngHeaderFixture(2829, 2829)},
		{"webp canvas above the side limit", riffFile(riffChunk("VP8X", webpCanvas(MaxSide+1, 1)))},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Inspect(tc.data)
			assert.Equal(t, ReasonDimensions, reasonOf(err))
		})
	}
}

// A VP8X canvas that disagrees with the frame header is contradictory and is refused before any decoding. The frame
// is a real one from a lossy encode; only the canvas is changed, by one pixel.
func TestInspectRefusesContradictoryWebP(t *testing.T) {
	frame := webpFrameChunk(t, webpFixture(t, 40, 30))

	_, err := Inspect(riffFile(riffChunk("VP8X", webpCanvas(41, 30)), frame))
	assert.Equal(t, ReasonInvalid, reasonOf(err))

	info, err := Inspect(riffFile(riffChunk("VP8X", webpCanvas(40, 30)), frame))
	require.NoError(t, err, "the matching canvas is accepted")
	assert.Equal(t, Info{Format: "webp", Width: 40, Height: 30}, info)
}

// webpFrameChunk returns the first VP8 or VP8L chunk of a WebP file, with its header and padding.
func webpFrameChunk(t *testing.T, data []byte) []byte {
	t.Helper()
	for pos := 12; pos+8 <= len(data); {
		size := int(binary.LittleEndian.Uint32(data[pos+4:]))
		end := pos + 8 + size + size&1
		if fourCC := string(data[pos : pos+4]); fourCC == "VP8 " || fourCC == "VP8L" {
			return data[pos:end]
		}
		pos = end
	}
	require.FailNow(t, "no frame chunk in the fixture")
	return nil
}

func webpCanvas(w, h int) []byte {
	p := make([]byte, 10)
	p[4], p[5], p[6] = byte((w-1)&0xff), byte(((w-1)>>8)&0xff), byte(((w-1)>>16)&0xff)
	p[7], p[8], p[9] = byte((h-1)&0xff), byte(((h-1)>>8)&0xff), byte(((h-1)>>16)&0xff)
	return p
}

func TestInspectRefusesMalformedImages(t *testing.T) {
	png := pngFixture(t, 40, 30)
	gif := gifFixture(t, 1)
	avif := avifFixture(t, 40, 30)
	badFirstChunk := append([]byte{}, png[:8]...)
	badFirstChunk = append(badFirstChunk, pngChunk("tEXt", []byte("x\x00y"))...)

	tests := []struct {
		name string
		data []byte
	}{
		{"truncated png", png[:len(png)/2]},
		{"png without IHDR first", badFirstChunk},
		{"truncated gif", gif[:len(gif)-4]},
		{"truncated jpeg header", jpegFixture(t, 40, 30)[:6]},
		{"truncated avif", avif[:len(avif)/2]},
		{"zero width is malformed, not an oversize", pngHeaderFixture(0, 10)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Inspect(tc.data)
			assert.Equal(t, ReasonInvalid, reasonOf(err))
		})
	}
}
