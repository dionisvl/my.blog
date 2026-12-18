package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"

	"github.com/gen2brain/avif"
	"github.com/gen2brain/webp"
)

// Prepared is an upload ready to be stored. Preparing writes nothing.
type Prepared struct {
	Name         string // file name stored in posts.image, unique per upload
	Key          string // public key of the WebP: the target prefix and Name
	WebP         []byte
	OriginalKey  string // private key of the original, named by its content hash
	Original     []byte
	OriginalType string // MIME type of the original
}

var mimeByFormat = map[string]string{
	"jpeg": "image/jpeg", "png": "image/png", "gif": "image/gif", "webp": "image/webp", "avif": "image/avif",
}

var extByFormat = map[string]string{"jpeg": "jpg", "png": "png", "gif": "gif", "webp": "webp", "avif": "avif"}

// Prepare checks the upload and re-encodes it to WebP at WebPQuality. Header checks run first and reject without
// decoding; decoding and encoding run only in one of the concurrency slots.
func (s *Service) Prepare(ctx context.Context, t Target, data []byte) (Prepared, error) {
	if len(data) == 0 {
		return Prepared{}, reject(ReasonEmpty)
	}
	if len(data) > MaxFileBytes {
		return Prepared{}, reject(ReasonTooLarge)
	}
	info, err := Inspect(data)
	if err != nil {
		return Prepared{}, err
	}

	select {
	case s.slots <- struct{}{}:
	case <-ctx.Done():
		return Prepared{}, ErrBusy
	}
	defer func() { <-s.slots }()

	encoded, err := reencode(data, info.Format)
	if err != nil {
		return Prepared{}, err
	}

	// The name is random, so two uploads of the same picture never share a public key.
	name := s.now().UTC().Format("2006-01-02_15-04-05") + "_" + randomHex(8) + ".webp"
	origSum := sha256.Sum256(data)
	return Prepared{
		Name:         name,
		Key:          t.Key(name),
		WebP:         encoded,
		OriginalKey:  fmt.Sprintf("originals/%s/%x.%s", t, origSum, extByFormat[info.Format]),
		Original:     data,
		OriginalType: mimeByFormat[info.Format],
	}, nil
}

// reencode decodes an upload that Inspect has accepted, and returns its WebP. A decoder panic becomes an invalid-file
// rejection, so a malformed file cannot take the process down.
func reencode(data []byte, format string) (out []byte, err error) {
	defer func() {
		if r := recover(); r != nil {
			out, err = nil, reject(ReasonInvalid)
		}
	}()

	img, err := decodeImage(format, data)
	if err != nil || img == nil {
		return nil, reject(ReasonInvalid)
	}
	var buf bytes.Buffer
	if err := webp.Encode(&buf, img, webp.Options{Quality: WebPQuality}); err != nil {
		return nil, fmt.Errorf("media: encode WebP: %w", err)
	}
	if buf.Len() == 0 {
		return nil, errors.New("media: encode WebP produced no data")
	}
	return buf.Bytes(), nil
}

// decodeImage runs the decoder of one format. Only formats Inspect has accepted reach this point.
func decodeImage(format string, data []byte) (image.Image, error) {
	r := bytes.NewReader(data)
	switch format {
	case "jpeg":
		return jpeg.Decode(r)
	case "png":
		return png.Decode(r)
	case "gif":
		return gif.Decode(r)
	case "webp":
		return webp.Decode(r)
	case "avif":
		return avif.Decode(r)
	}
	return nil, reject(ReasonUnsupported)
}
