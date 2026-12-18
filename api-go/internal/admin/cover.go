package admin

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"time"

	"api-go/internal/article"
	"api-go/internal/media"
	"api-go/internal/model"
)

// maxCoverBodyBytes caps the whole multipart body: one file at the limit and a small allowance for the fields.
const maxCoverBodyBytes = media.MaxFileBytes + 64<<10

// cleanupTimeout bounds the removal of objects after a failed request, which runs even if the client went away.
const cleanupTimeout = 10 * time.Second

const (
	msgCoverRefused = "Cover was not saved."
	msgCoverBusy    = "The server is processing another image. Try again later."
)

// coverReasonText is the Russian text for each reason a cover is refused.
var coverReasonText = map[media.Reason]string{
	media.ReasonEmpty:       "No file selected.",
	media.ReasonTooLarge:    "The file exceeds 5 MB.",
	media.ReasonUnsupported: "Unsupported format. Upload JPEG, PNG, GIF, WebP or AVIF.",
	media.ReasonAnimated:    "Animated images are not supported.",
	media.ReasonDimensions:  "The image exceeds 4000 px per side or 8 million pixels.",
	media.ReasonInvalid:     "The file cannot be read as an image.",
}

var (
	errCoverMalformed = errors.New("admin: malformed cover form")
	errCoverBodyLarge = errors.New("admin: cover body too large")
	errCoverFileLarge = errors.New("admin: cover file too large")
)

// coverForm is the multipart body of an upload, read into memory within the limits.
type coverForm struct {
	token string
	file  []byte
}

// readCoverForm reads the csrf_token and cover parts. Each part may appear once; any other part makes the request
// malformed. The file is read up to the file limit plus one byte, so an oversize file is detected without buffering
// more than that.
func readCoverForm(r *http.Request) (coverForm, error) {
	var form coverForm
	if r.ContentLength > maxCoverBodyBytes {
		return form, errCoverBodyLarge
	}
	mr, err := r.MultipartReader()
	if err != nil {
		return form, errCoverMalformed
	}
	seen := make(map[string]bool, 2)
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			return form, nil
		}
		if err != nil {
			return form, bodyError(err)
		}
		err = readCoverPart(part, &form, seen)
		_ = part.Close()
		if err != nil {
			return form, err
		}
	}
}

func readCoverPart(part *multipart.Part, form *coverForm, seen map[string]bool) error {
	name := part.FormName()
	if seen[name] {
		return errCoverMalformed
	}
	seen[name] = true
	switch name {
	case "csrf_token":
		b, err := io.ReadAll(io.LimitReader(part, 256))
		if err != nil {
			return bodyError(err)
		}
		form.token = string(b)
	case "cover":
		b, err := io.ReadAll(io.LimitReader(part, media.MaxFileBytes+1))
		if err != nil {
			return bodyError(err)
		}
		if len(b) > media.MaxFileBytes {
			return errCoverFileLarge
		}
		form.file = b
	default:
		return errCoverMalformed
	}
	return nil
}

// bodyError maps a read failure to the request cap or to a malformed body.
func bodyError(err error) error {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return errCoverBodyLarge
	}
	return errCoverMalformed
}

// coverUpload stores a new cover for a modular article. The original is archived privately under its content hash and
// is never deleted. The WebP gets a unique name and is the only object this request may later remove.
func (s *Server) coverUpload(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, locale, ok := editorParams(r)
	if !ok {
		http.NotFound(w, r)
		return
	}

	form, err := readCoverForm(r)
	switch {
	case err == nil:
	case errors.Is(err, errCoverBodyLarge):
		http.Error(w, msgTooLarge, http.StatusRequestEntityTooLarge)
		return
	case errors.Is(err, errCoverFileLarge):
		s.coverRefused(ctx, w, id, locale, media.ReasonTooLarge)
		return
	default:
		http.Error(w, msgMalformed, http.StatusBadRequest)
		return
	}
	if !s.csrfValid(ctx, form.token) {
		s.saveFailure(ctx, w, id, locale, http.StatusForbidden, nil, nil, msgCSRF)
		return
	}
	if len(form.file) == 0 {
		s.coverRefused(ctx, w, id, locale, media.ReasonEmpty)
		return
	}

	prepared, err := s.media.Prepare(ctx, media.TargetPost, form.file)
	if err != nil {
		s.coverPrepareFailed(ctx, w, id, locale, err)
		return
	}
	if err := s.media.Put(ctx, media.Private, prepared.OriginalKey, prepared.Original, prepared.OriginalType); err != nil {
		s.log.Error("cover original not stored")
		s.saveFailure(ctx, w, id, locale, http.StatusInternalServerError, nil, nil, msgInternal)
		return
	}
	if err := s.media.Put(ctx, media.Public, prepared.Key, prepared.WebP, "image/webp"); err != nil {
		// The name is unique to this upload, so no other request can own the object: removing it is safe.
		s.discardNew(ctx, prepared.Key)
		s.log.Error("cover WebP not stored")
		s.saveFailure(ctx, w, id, locale, http.StatusInternalServerError, nil, nil, msgInternal)
		return
	}

	name := prepared.Name
	s.finishCoverChange(ctx, w, r, id, locale, &name, prepared.Key, "saved")
}

// coverRemove clears the cover of a modular article. The replaced file is deleted after the row is cleared, if no
// other article names it.
func (s *Server) coverRemove(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, locale, ok := editorParams(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if !readForm(w, r) {
		return
	}
	if !s.csrfOK(r) {
		s.saveFailure(ctx, w, id, locale, http.StatusForbidden, nil, nil, msgCSRF)
		return
	}
	s.finishCoverChange(ctx, w, r, id, locale, nil, "", "removed")
}

// finishCoverChange runs the row change and writes the response: a redirect on success, the editor with a message on
// failure.
func (s *Server) finishCoverChange(ctx context.Context, w http.ResponseWriter, r *http.Request, id int64, locale string,
	next *string, newKey, flag string) {
	err := s.swapCover(ctx, id, next, newKey)
	switch {
	case err == nil:
		http.Redirect(w, r, articlePath(id, locale)+"?cover="+flag, http.StatusSeeOther)
	case errors.Is(err, sql.ErrNoRows):
		// Legacy posts and missing articles: the cover form does not change them.
		s.editorError(w, article.ErrNotFound)
	default:
		s.log.Error("cover row not changed")
		s.saveFailure(ctx, w, id, locale, http.StatusInternalServerError, nil, nil, msgInternal)
	}
}

// swapCover changes posts.image of a modular article in one transaction, with the row locked. newKey is the WebP this
// request wrote. It is removed only when the transaction is known to have failed before COMMIT. An error from COMMIT is
// ambiguous: the row may already name the new file, so nothing is removed. The replaced file is deleted only after a
// successful commit, and only when no other post names it.
func (s *Server) swapCover(ctx context.Context, id int64, next *string, newKey string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		s.discardNew(ctx, newKey)
		return err
	}
	var old string
	var row struct {
		Image *string `bun:"image"`
	}
	err = tx.NewRaw(`SELECT image FROM posts WHERE id = ? AND route_mode = ? FOR UPDATE`,
		id, model.RouteModeNeutral).Scan(ctx, &row)
	if err == nil {
		old = derefText(row.Image)
		_, err = tx.NewRaw(`UPDATE posts SET image = ?, updated_at = now() WHERE id = ?`, next, id).Exec(ctx)
	}
	if err != nil {
		_ = tx.Rollback()
		s.discardNew(ctx, newKey)
		return err
	}
	if err := tx.Commit(); err != nil {
		s.log.Error("cover commit outcome unknown; the new file is kept")
		return err
	}
	if old != "" && (next == nil || old != *next) {
		s.releaseCover(ctx, old)
	}
	return nil
}

// releaseCover deletes the public WebP of a replaced article cover.
func (s *Server) releaseCover(ctx context.Context, name string) {
	s.releaseImage(ctx, media.TargetPost, name)
}

// releaseImage deletes the public WebP of a replaced or removed image unless an article or a portfolio entry still names
// the file. Originals are private and are never removed here.
func (s *Server) releaseImage(ctx context.Context, t media.Target, name string) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()
	var inUse int
	if err := s.db.NewRaw(`SELECT (SELECT count(*) FROM posts WHERE image = ?) + (SELECT count(*) FROM portfolios WHERE image = ?)`,
		name, name).Scan(cleanup, &inUse); err != nil {
		s.log.Error("image reference check failed")
		return
	}
	if inUse > 0 {
		return
	}
	if err := s.media.RemoveImage(cleanup, t, name); err != nil {
		s.log.Error("replaced image not deleted")
	}
}

// discardNew removes the WebP this request wrote after a failed request. The cleanup outlives a cancelled request,
// but never for more than cleanupTimeout.
func (s *Server) discardNew(ctx context.Context, key string) {
	if key == "" {
		return
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()
	if err := s.media.Delete(cleanup, media.Public, key); err != nil {
		s.log.Error("new cover not removed after a failed write")
	}
}

func (s *Server) coverRefused(ctx context.Context, w http.ResponseWriter, id int64, locale string, reason media.Reason) {
	text, ok := coverReasonText[reason]
	if !ok {
		text = "File rejected."
	}
	issues := []article.Issue{{Path: "/cover", Code: string(reason), Message: text}}
	s.saveFailure(ctx, w, id, locale, http.StatusUnprocessableEntity, nil, issues, msgCoverRefused)
}

func (s *Server) coverPrepareFailed(ctx context.Context, w http.ResponseWriter, id int64, locale string, err error) {
	var rej *media.RejectError
	switch {
	case errors.As(err, &rej):
		s.coverRefused(ctx, w, id, locale, rej.Reason)
	case errors.Is(err, media.ErrBusy):
		s.saveFailure(ctx, w, id, locale, http.StatusServiceUnavailable, nil, nil, msgCoverBusy)
	default:
		s.log.Error("cover preparation failed")
		s.saveFailure(ctx, w, id, locale, http.StatusInternalServerError, nil, nil, msgInternal)
	}
}
