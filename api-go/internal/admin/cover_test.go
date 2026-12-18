package admin

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"io/fs"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"

	"api-go/internal/media"
)

const (
	msgUnknownFormat = "Unsupported format. Upload JPEG, PNG, GIF, WebP or AVIF."
	msgAnimated      = "Animated images are not supported."
	msgDimensions    = "The image exceeds 4000 px per side or 8 million pixels."
	msgUnreadable    = "The file cannot be read as an image."
)

// coverSession logs in an administrator on a fresh database whose covers go to temporary directories.
func coverSession(t *testing.T) (*client, *bun.DB, mediaRoots) {
	t.Helper()
	db := migratedDB(t).DB
	seedUser(t, db, seed{"cover@ok.test", "correct-horse-cover", "$2a$", true})
	srv, roots := newTestServerRoots(t, db)
	c := newClient(t, srv.Handler())
	require.Equal(t, http.StatusSeeOther, c.login("cover@ok.test", "correct-horse-cover").Code)
	return c, db, roots
}

func covEditPath(id int64, locale string) string {
	return "/admin/articles/" + strconv.FormatInt(id, 10) + "/" + locale
}

// covPost sends a multipart form. fields are text parts; a nil file sends no cover part.
func covPost(t *testing.T, c *client, path string, fields map[string]string, file []byte) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for k, v := range fields {
		require.NoError(t, mw.WriteField(k, v))
	}
	if file != nil {
		fw, err := mw.CreateFormFile("cover", "cover.bin")
		require.NoError(t, err)
		_, err = fw.Write(file)
		require.NoError(t, err)
	}
	require.NoError(t, mw.Close())

	req := httptest.NewRequest(http.MethodPost, testOrigin+path, &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Origin", testOrigin)
	for _, ck := range c.cookies {
		req.AddCookie(ck)
	}
	rec := httptest.NewRecorder()
	c.h.ServeHTTP(rec, req)
	return rec
}

// covUpload uploads a valid cover through the form and returns the stored file name.
func covUpload(t *testing.T, c *client, db *bun.DB, id int64, file []byte) string {
	t.Helper()
	path := covEditPath(id, "ru")
	rec := covPost(t, c, path+"/cover", map[string]string{"csrf_token": c.csrf(path)}, file)
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	return covImageName(t, db, id)
}

func covImageName(t *testing.T, db *bun.DB, id int64) string {
	t.Helper()
	var name *string
	require.NoError(t, db.NewRaw(`SELECT image FROM posts WHERE id = ?`, id).Scan(context.Background(), &name))
	require.NotNil(t, name, "the article has a cover")
	return *name
}

// covFiles lists the regular files under root, relative and sorted. A missing root is empty.
func covFiles(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if !d.IsDir() {
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	require.NoError(t, err)
	sort.Strings(out)
	return out
}

// covArmFailure makes the next writes to posts fail: before the update (a known rollback), or at COMMIT with a
// deferred constraint trigger (an unknown outcome). Call the returned function to disarm.
func covArmFailure(t *testing.T, db *bun.DB, atCommit bool) func() {
	t.Helper()
	ctx := context.Background()
	_, err := db.ExecContext(ctx, `CREATE FUNCTION media_test_refuse() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF EXISTS (SELECT 1 FROM pg_class WHERE relname = 'media_test_switch') THEN
				RAISE EXCEPTION 'forced failure';
			END IF;
			RETURN NEW;
		END $$`)
	require.NoError(t, err)
	if atCommit {
		_, err = db.ExecContext(ctx, `CREATE CONSTRAINT TRIGGER media_test_refuse AFTER UPDATE ON posts
			DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION media_test_refuse()`)
	} else {
		_, err = db.ExecContext(ctx, `CREATE TRIGGER media_test_refuse BEFORE UPDATE ON posts
			FOR EACH ROW EXECUTE FUNCTION media_test_refuse()`)
	}
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `CREATE TABLE media_test_switch (id integer)`)
	require.NoError(t, err)
	return func() {
		_, _ = db.ExecContext(ctx, `DROP TABLE media_test_switch`)
	}
}

// Fixtures for the refusal cases, built here because the media package's fixtures are test-only there.

func covPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = 0x60
	}
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))
	return buf.Bytes()
}

func covAnimatedGIF(t *testing.T) []byte {
	t.Helper()
	anim := &gif.GIF{}
	for i := 0; i < 2; i++ {
		anim.Image = append(anim.Image, image.NewPaletted(image.Rect(0, 0, 4, 4), color.Palette{color.Black, color.White}))
		anim.Delay = append(anim.Delay, 5)
	}
	var buf bytes.Buffer
	require.NoError(t, gif.EncodeAll(&buf, anim))
	return buf.Bytes()
}

func covChunk(typ string, body []byte) []byte {
	out := make([]byte, 8, 8+len(body)+4)
	binary.BigEndian.PutUint32(out, uint32(len(body)))
	copy(out[4:], typ)
	out = append(out, body...)
	return binary.BigEndian.AppendUint32(out, crc32.ChecksumIEEE(out[4:]))
}

// covAPNG inserts an acTL chunk right after IHDR, which makes the PNG an animation.
func covAPNG(t *testing.T) []byte {
	t.Helper()
	still := covPNG(t, 8, 8)
	const afterIHDR = 8 + 8 + 13 + 4
	out := append([]byte{}, still[:afterIHDR]...)
	out = append(out, covChunk("acTL", []byte{0, 0, 0, 2, 0, 0, 0, 0})...)
	return append(out, still[afterIHDR:]...)
}

// covPNGHeader declares a PNG size with no pixel data: enough for the header checks, which run before any decoding.
func covPNGHeader(w, h uint32) []byte {
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], w)
	binary.BigEndian.PutUint32(ihdr[4:], h)
	ihdr[8], ihdr[9] = 8, 6
	data := []byte("\x89PNG\r\n\x1a\n")
	data = append(data, covChunk("IHDR", ihdr)...)
	return append(data, covChunk("IDAT", nil)...)
}

func covRIFFChunk(fourCC string, payload []byte) []byte {
	out := make([]byte, 8, 8+len(payload)+1)
	copy(out, fourCC)
	binary.LittleEndian.PutUint32(out[4:], uint32(len(payload)))
	out = append(out, payload...)
	if len(payload)%2 == 1 {
		out = append(out, 0)
	}
	return out
}

func covRIFF(chunks ...[]byte) []byte {
	body := []byte("WEBP")
	for _, c := range chunks {
		body = append(body, c...)
	}
	out := []byte("RIFF")
	out = binary.LittleEndian.AppendUint32(out, uint32(len(body)))
	return append(out, body...)
}

// covAnimatedWebP sets the animation flag of VP8X and adds an ANIM chunk.
func covAnimatedWebP() []byte {
	vp8x := make([]byte, 10)
	vp8x[0] = 0x02
	return covRIFF(covRIFFChunk("VP8X", vp8x), covRIFFChunk("ANIM", make([]byte, 6)))
}

// covISO is an ISO-BMFF header with the given major brand.
func covISO(brand string) []byte {
	out := binary.BigEndian.AppendUint32(nil, 16)
	out = append(out, "ftyp"...)
	out = append(out, brand...)
	return append(out, 0, 0, 0, 0)
}

func TestCoverUploadStoresTheWebPPublicAndTheOriginalPrivate(t *testing.T) {
	c, db, roots := coverSession(t)
	id := createArticle(t, c, "cover-ok")
	path := covEditPath(id, "ru")

	name := covUpload(t, c, db, id, covPNG(t, 40, 30))
	assert.Regexp(t, regexp.MustCompile(`^\d{4}-\d{2}-\d{2}_\d{2}-\d{2}-\d{2}_[0-9a-f]{16}\.webp$`), name)
	assert.Equal(t, []string{"uploads/" + name}, covFiles(t, roots.public), "the public tree holds only the WebP")

	originals := covFiles(t, roots.private)
	require.Len(t, originals, 1)
	assert.Regexp(t, regexp.MustCompile(`^originals/uploads/[0-9a-f]{64}\.png$`), originals[0])

	body := c.send(http.MethodGet, path, nil, nil).Body.String()
	assert.Contains(t, body, `href="/storage/uploads/`+name+`"`)
	assert.Contains(t, c.send(http.MethodGet, path+"?cover=saved", nil, nil).Body.String(), "Cover saved.")
}

func TestCoverRefusesBadFilesAndChangesNothing(t *testing.T) {
	c, db, roots := coverSession(t)
	id := createArticle(t, c, "cover-refused")
	path := covEditPath(id, "ru")
	tests := []struct {
		name   string
		file   []byte
		reason string
	}{
		{"animated gif", covAnimatedGIF(t), msgAnimated},
		{"apng", covAPNG(t), msgAnimated},
		{"animated webp", covAnimatedWebP(), msgAnimated},
		{"avif sequence", covISO("avis"), msgAnimated},
		{"avif brand without data", covISO("avif"), msgUnreadable},
		{"text file", []byte("not an image"), msgUnknownFormat},
		{"too many pixels", covPNGHeader(2900, 2900), msgDimensions},
		{"side above the limit", covPNGHeader(media.MaxSide+1, 1), msgDimensions},
		{"undecodable payload", covPNGHeader(16, 16), msgUnreadable},
		{"no file", nil, "No file selected."},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := covPost(t, c, path+"/cover", map[string]string{"csrf_token": c.csrf(path)}, tc.file)
			assert.Equal(t, http.StatusUnprocessableEntity, rec.Code)
			assert.Contains(t, rec.Body.String(), tc.reason)
			assert.Contains(t, rec.Body.String(), "Cover was not saved.")

			var name *string
			require.NoError(t, db.NewRaw(`SELECT image FROM posts WHERE id = ?`, id).Scan(context.Background(), &name))
			assert.Nil(t, name, "the article keeps no cover")
			assert.Empty(t, covFiles(t, roots.public))
			assert.Empty(t, covFiles(t, roots.private), "a refused file is not archived either")
		})
	}
}

func TestCoverRequestLimitsAreEnforced(t *testing.T) {
	c, db, roots := coverSession(t)
	id := createArticle(t, c, "cover-limits")
	path := covEditPath(id, "ru")
	tok := c.csrf(path)

	// Larger than the body cap: refused before parsing.
	rec := covPost(t, c, path+"/cover", map[string]string{"csrf_token": tok}, make([]byte, media.MaxFileBytes+(64<<10)))
	assert.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)

	// A file one byte over the file limit, inside the body cap: a Russian refusal.
	rec = covPost(t, c, path+"/cover", map[string]string{"csrf_token": tok}, make([]byte, media.MaxFileBytes+1))
	assert.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	assert.Contains(t, rec.Body.String(), "The file exceeds 5 MB.")

	// A part that is not expected makes the request malformed, even with a valid token.
	rec = covPost(t, c, path+"/cover", map[string]string{"csrf_token": tok, "evil": "x"}, covPNG(t, 8, 8))
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	// A form that is not multipart is malformed.
	rec = c.send(http.MethodPost, path+"/cover", url.Values{"csrf_token": {tok}}, nil)
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	var name *string
	require.NoError(t, db.NewRaw(`SELECT image FROM posts WHERE id = ?`, id).Scan(context.Background(), &name))
	assert.Nil(t, name)
	assert.Empty(t, covFiles(t, roots.public))
	assert.Empty(t, covFiles(t, roots.private))
}

func TestCoverWrongTokenStoresNothing(t *testing.T) {
	c, db, roots := coverSession(t)
	id := createArticle(t, c, "cover-token")
	path := covEditPath(id, "ru")

	rec := covPost(t, c, path+"/cover", map[string]string{"csrf_token": "wrong"}, covPNG(t, 40, 30))
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Empty(t, covFiles(t, roots.public))
	assert.Empty(t, covFiles(t, roots.private))

	rec = c.send(http.MethodPost, path+"/cover/remove", url.Values{"csrf_token": {"wrong"}}, nil)
	assert.Equal(t, http.StatusForbidden, rec.Code)

	var name *string
	require.NoError(t, db.NewRaw(`SELECT image FROM posts WHERE id = ?`, id).Scan(context.Background(), &name))
	assert.Nil(t, name)
}

func TestCoverReplaceRemovesTheOldWebPAndKeepsOriginals(t *testing.T) {
	c, db, roots := coverSession(t)
	id := createArticle(t, c, "cover-swap")
	first := covUpload(t, c, db, id, covPNG(t, 40, 30))
	second := covUpload(t, c, db, id, covPNG(t, 41, 30))

	require.NotEqual(t, first, second)
	assert.Equal(t, []string{"uploads/" + second}, covFiles(t, roots.public), "the replaced WebP is gone")
	assert.Len(t, covFiles(t, roots.private), 2, "originals are kept")
}

func TestCoverReplaceKeepsAFileAnotherArticleStillNames(t *testing.T) {
	c, db, roots := coverSession(t)
	idX := createArticle(t, c, "cover-shared-x")
	idY := createArticle(t, c, "cover-shared-y")
	shared := covUpload(t, c, db, idX, covPNG(t, 40, 30))
	_, err := db.NewRaw(`UPDATE posts SET image = ? WHERE id = ?`, shared, idY).Exec(context.Background())
	require.NoError(t, err)

	covUpload(t, c, db, idX, covPNG(t, 41, 30))

	assert.Contains(t, covFiles(t, roots.public), "uploads/"+shared, "another article still names this file")
	assert.Equal(t, shared, covImageName(t, db, idY))
}

// The same picture on two articles gets two public files. A rollback of one upload removes only its own file.
func TestCoverRollbackOfOneArticleKeepsTheOtherArticlesFile(t *testing.T) {
	c, db, roots := coverSession(t)
	idX := createArticle(t, c, "cover-twin-x")
	idY := createArticle(t, c, "cover-twin-y")
	picture := covPNG(t, 40, 30)
	covUpload(t, c, db, idX, picture)
	nameY := covUpload(t, c, db, idY, picture)
	before := covFiles(t, roots.public)

	disarm := covArmFailure(t, db, false)
	defer disarm()
	path := covEditPath(idY, "ru")
	rec := covPost(t, c, path+"/cover", map[string]string{"csrf_token": c.csrf(path)}, picture)
	assert.Equal(t, http.StatusInternalServerError, rec.Code)

	assert.Equal(t, before, covFiles(t, roots.public), "only the failed upload's own file was removed")
	assert.Equal(t, nameY, covImageName(t, db, idY))
}

func TestCoverRemoveClearsTheRowAndTheUnusedFile(t *testing.T) {
	c, db, roots := coverSession(t)
	id := createArticle(t, c, "cover-remove")
	covUpload(t, c, db, id, covPNG(t, 40, 30))
	path := covEditPath(id, "ru")

	rec := c.send(http.MethodPost, path+"/cover/remove", url.Values{"csrf_token": {c.csrf(path)}}, nil)
	require.Equal(t, http.StatusSeeOther, rec.Code)
	assert.Equal(t, path+"?cover=removed", rec.Header().Get("Location"))

	var name *string
	require.NoError(t, db.NewRaw(`SELECT image FROM posts WHERE id = ?`, id).Scan(context.Background(), &name))
	assert.Nil(t, name)
	assert.Empty(t, covFiles(t, roots.public))
	assert.Len(t, covFiles(t, roots.private), 1, "the original stays private")
}

// A failure before COMMIT is a known rollback: the new WebP is removed, the old cover stays, and the archived original
// stays too.
func TestCoverRollsBackWhenTheRowCannotBeWritten(t *testing.T) {
	c, db, roots := coverSession(t)
	id := createArticle(t, c, "cover-rollback")
	old := covUpload(t, c, db, id, covPNG(t, 40, 30))
	publicBefore := covFiles(t, roots.public)
	privateBefore := covFiles(t, roots.private)

	disarm := covArmFailure(t, db, false)
	defer disarm()
	path := covEditPath(id, "ru")
	rec := covPost(t, c, path+"/cover", map[string]string{"csrf_token": c.csrf(path)}, covPNG(t, 41, 30))
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Contains(t, rec.Body.String(), "Something went wrong.")

	assert.Equal(t, old, covImageName(t, db, id), "the old cover is still the cover")
	assert.Equal(t, publicBefore, covFiles(t, roots.public), "the new WebP was removed again")
	assert.Len(t, covFiles(t, roots.private), len(privateBefore)+1, "the new original is archived, not deleted")
}

// A failure at COMMIT is unknown: the row may already name the new file. Nothing is removed, so the file that the row
// might name stays. The row itself was rolled back by the database, so the old cover is still in place.
func TestCoverKeepsTheNewFileWhenTheCommitOutcomeIsUnknown(t *testing.T) {
	c, db, roots := coverSession(t)
	id := createArticle(t, c, "cover-commit")
	old := covUpload(t, c, db, id, covPNG(t, 40, 30))

	disarm := covArmFailure(t, db, true)
	defer disarm()
	path := covEditPath(id, "ru")
	rec := covPost(t, c, path+"/cover", map[string]string{"csrf_token": c.csrf(path)}, covPNG(t, 41, 30))
	assert.Equal(t, http.StatusInternalServerError, rec.Code)

	assert.Equal(t, old, covImageName(t, db, id))
	assert.Len(t, covFiles(t, roots.public), 2, "the old file and the unknown-outcome file are both kept")
}

func TestCoverIsRefusedForLegacyPosts(t *testing.T) {
	c, db, roots := coverSession(t)
	insertArticle(t, db, articleFixture{title: "Legacy", slug: "cover-legacy", visible: true, original: "ru",
		created: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)})
	var id int64
	require.NoError(t, db.NewRaw(`SELECT id FROM posts WHERE slug = ?`, "cover-legacy").Scan(context.Background(), &id))
	path := covEditPath(id, "ru")

	// The legacy editor page is not served, so the token comes from the landing page, which is.
	rec := covPost(t, c, path+"/cover", map[string]string{"csrf_token": c.csrf("/admin/")}, covPNG(t, 40, 30))
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Empty(t, covFiles(t, roots.public), "the new WebP is removed for a post the form does not change")
	assert.Len(t, covFiles(t, roots.private), 1, "the original is archived, never deleted")
}

func TestCoverFormIsGuardedAndLabelled(t *testing.T) {
	c, db, _ := coverSession(t)
	id := createArticle(t, c, "cover-markup")
	path := covEditPath(id, "ru")
	covUpload(t, c, db, id, covPNG(t, 40, 30))

	rec := c.send(http.MethodGet, path, nil, nil)
	body := rec.Body.String()
	// Both cover forms are transitions: the script blocks them while the editor has unsaved text.
	assert.Contains(t, body, `action="`+path+`/cover" enctype="multipart/form-data" data-transition>`)
	assert.Contains(t, body, `action="`+path+`/cover/remove" data-transition data-confirm>`)
	assert.Contains(t, body, `type="file" name="cover"`)
	assert.NotContains(t, body, "onclick=", "no inline handlers")
	assert.Contains(t, body, `<section class="card" aria-labelledby="cover-h">`)
	// The cover is a link on the same origin, never an image: img-src stays 'self' with nothing to load.
	assert.NotContains(t, body, "<img")
	assert.Contains(t, rec.Header().Get("Content-Security-Policy"), "form-action 'self'")
}
