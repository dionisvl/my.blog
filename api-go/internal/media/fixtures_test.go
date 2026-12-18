package media

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"testing"

	"github.com/gen2brain/avif"
	"github.com/gen2brain/webp"
	"github.com/stretchr/testify/require"
)

// Fixtures are built in code, so the repository holds no binary images.

func flatImage(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = 0x80
	}
	return img
}

func pngFixture(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, flatImage(w, h)))
	return buf.Bytes()
}

func jpegFixture(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, jpeg.Encode(&buf, flatImage(w, h), &jpeg.Options{Quality: 80}))
	return buf.Bytes()
}

func gifFixture(t *testing.T, frames int) []byte {
	t.Helper()
	anim := &gif.GIF{}
	for i := 0; i < frames; i++ {
		frame := image.NewPaletted(image.Rect(0, 0, 8, 8), color.Palette{color.Black, color.White})
		anim.Image = append(anim.Image, frame)
		anim.Delay = append(anim.Delay, 10)
	}
	var buf bytes.Buffer
	require.NoError(t, gif.EncodeAll(&buf, anim))
	return buf.Bytes()
}

func webpFixture(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, webp.Encode(&buf, flatImage(w, h), webp.Options{Quality: WebPQuality}))
	return buf.Bytes()
}

// avifFixture is a real, static AVIF produced by the encoder under test.
func avifFixture(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, avif.Encode(&buf, flatImage(w, h), avif.Options{Quality: WebPQuality}))
	return buf.Bytes()
}

// avifSequenceFixture is the real static AVIF with its major brand changed to avis, the brand of a sequence.
func avifSequenceFixture(t *testing.T) []byte {
	t.Helper()
	data := append([]byte{}, avifFixture(t, 16, 16)...)
	copy(data[8:12], "avis")
	return data
}

// avifMoovFixture is the real static AVIF with a top-level moov box appended, which marks a track: a sequence.
func avifMoovFixture(t *testing.T) []byte {
	t.Helper()
	data := append([]byte{}, avifFixture(t, 16, 16)...)
	return append(data, 0, 0, 0, 8, 'm', 'o', 'o', 'v')
}

// pngChunk builds one PNG chunk with a correct CRC.
func pngChunk(typ string, body []byte) []byte {
	out := make([]byte, 8, 8+len(body)+4)
	binary.BigEndian.PutUint32(out, uint32(len(body)))
	copy(out[4:], typ)
	out = append(out, body...)
	return binary.BigEndian.AppendUint32(out, crc32.ChecksumIEEE(out[4:]))
}

// pngHeaderFixture is a PNG whose header declares w by h, with an empty IDAT: enough for header checks, and no pixels.
func pngHeaderFixture(w, h uint32) []byte {
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], w)
	binary.BigEndian.PutUint32(ihdr[4:], h)
	ihdr[8], ihdr[9] = 8, 6
	data := []byte("\x89PNG\r\n\x1a\n")
	data = append(data, pngChunk("IHDR", ihdr)...)
	return append(data, pngChunk("IDAT", nil)...)
}

// apngFixture inserts an acTL chunk after IHDR, which turns a PNG into an animated one.
func apngFixture(t *testing.T) []byte {
	t.Helper()
	still := pngFixture(t, 8, 8)
	const afterIHDR = 8 + 8 + 13 + 4
	actl := pngChunk("acTL", []byte{0, 0, 0, 2, 0, 0, 0, 0})
	out := append([]byte{}, still[:afterIHDR]...)
	out = append(out, actl...)
	return append(out, still[afterIHDR:]...)
}

// riffChunk pads an odd payload, as RIFF requires.
func riffChunk(fourCC string, payload []byte) []byte {
	out := make([]byte, 8, 8+len(payload)+1)
	copy(out, fourCC)
	binary.LittleEndian.PutUint32(out[4:], uint32(len(payload)))
	out = append(out, payload...)
	if len(payload)%2 == 1 {
		out = append(out, 0)
	}
	return out
}

func riffFile(chunks ...[]byte) []byte {
	body := []byte("WEBP")
	for _, c := range chunks {
		body = append(body, c...)
	}
	out := []byte("RIFF")
	out = binary.LittleEndian.AppendUint32(out, uint32(len(body)))
	return append(out, body...)
}

// animatedWebPFixture sets the animation flag of VP8X and adds an ANIM chunk; no frame data is needed to refuse it.
func animatedWebPFixture() []byte {
	vp8x := make([]byte, 10)
	vp8x[0] = 0x02
	return riffFile(riffChunk("VP8X", vp8x), riffChunk("ANIM", make([]byte, 6)))
}

// isoFixture is an ISO-BMFF header with the given major brand.
func isoFixture(brand string) []byte {
	out := binary.BigEndian.AppendUint32(nil, 16)
	out = append(out, "ftyp"...)
	out = append(out, brand...)
	return append(out, 0, 0, 0, 0)
}

func reasonOf(err error) Reason {
	var rej *RejectError
	if errors.As(err, &rej) {
		return rej.Reason
	}
	return ""
}
