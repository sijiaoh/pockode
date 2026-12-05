package spa_test

import (
	"bytes"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/andybalholm/brotli"

	"github.com/pockode/server/spa"
)

const (
	indexHTML   = "<!doctype html><title>pockode</title>"
	indexBrotli = "brotli-index"
	onlyPlain   = "export const only = 1"

	immutable = "public, max-age=31536000, immutable"
	noCache   = "no-cache"
)

// compress returns real brotli, since a file with no uncompressed original is
// decoded for clients that do not accept brotli.
func compress(t *testing.T, plain string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := brotli.NewWriter(&buf)
	if _, err := w.Write([]byte(plain)); err != nil {
		t.Fatalf("compress: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("compress: %v", err)
	}
	return buf.Bytes()
}

func testFS(t *testing.T) fs.FS {
	onlyBrotli := compress(t, onlyPlain)
	return fstest.MapFS{
		"index.html":               &fstest.MapFile{Data: []byte(indexHTML)},
		"index.html.br":            &fstest.MapFile{Data: []byte(indexBrotli)},
		"assets/app-abc123.js":     &fstest.MapFile{Data: []byte("export const a = 1")},
		"assets/app-abc123.js.br":  &fstest.MapFile{Data: []byte("brotli-bytes")},
		"assets/style-abc123.css":  &fstest.MapFile{Data: []byte("body{}")},
		"assets/font-abc123.woff2": &fstest.MapFile{Data: []byte("wOF2")},
		// The shape every asset over the compression plugin's threshold has in
		// the real bundle: deleteOriginFile leaves only the .br variant.
		"assets/only-abc123.js.br": &fstest.MapFile{Data: onlyBrotli},
		"favicon.svg":              &fstest.MapFile{Data: []byte("<svg/>")},
		"only.js.br":               &fstest.MapFile{Data: onlyBrotli},
	}
}

// serve mirrors what the SPA handlers in main and cluster do, so these tests
// cover the resolve + serve contract the handlers rely on.
func serve(t *testing.T, urlPath, acceptEncoding string, headers ...http.Header) *http.Response {
	t.Helper()

	fsys := testFS(t)
	req := httptest.NewRequest(http.MethodGet, urlPath, nil)
	if acceptEncoding != "" {
		req.Header.Set("Accept-Encoding", acceptEncoding)
	}
	for _, h := range headers {
		for k, vs := range h {
			for _, v := range vs {
				req.Header.Add(k, v)
			}
		}
	}
	rec := httptest.NewRecorder()

	filePath, ok := spa.ResolvePath(fsys, req.URL.Path)
	if !ok {
		http.NotFound(rec, req)
	} else {
		spa.ServeFileWithBrotli(rec, req, fsys, filePath)
	}
	return rec.Result()
}

func TestServeStatus(t *testing.T) {
	tests := []struct {
		name           string
		path           string
		acceptEncoding string
		wantStatus     int
		wantBody       string
		wantEncoding   string
		wantCache      string
	}{
		{
			name:       "missing asset is not found",
			path:       "/assets/does-not-exist-abc123.js",
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "missing asset is not found even with a brotli-looking name",
			path:       "/assets/does-not-exist-abc123.js.br",
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "unknown non-asset path falls back to index.html",
			path:       "/sessions/123",
			wantStatus: http.StatusOK,
			wantBody:   indexHTML,
			wantCache:  noCache,
		},
		{
			name:       "root serves index.html",
			path:       "/",
			wantStatus: http.StatusOK,
			wantBody:   indexHTML,
			wantCache:  noCache,
		},
		{
			// "/assets" is not under the "assets/" prefix, so it keeps the SPA
			// fallback. What matters is that it never resolves to the directory
			// itself, which is not seekable and could only be answered with 500.
			name:       "the bare assets path falls back to index.html",
			path:       "/assets",
			wantStatus: http.StatusOK,
			wantBody:   indexHTML,
			wantCache:  noCache,
		},
		{
			name:       "the assets directory with a trailing slash is not found",
			path:       "/assets/",
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "traversal out of the assets directory is not found",
			path:       "/assets/../index.html",
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "existing asset is served",
			path:       "/assets/style-abc123.css",
			wantStatus: http.StatusOK,
			wantBody:   "body{}",
			wantCache:  immutable,
		},
		{
			name:           "existing asset prefers the brotli variant",
			path:           "/assets/app-abc123.js",
			acceptEncoding: "gzip, deflate, br",
			wantStatus:     http.StatusOK,
			wantBody:       "brotli-bytes",
			wantEncoding:   "br",
			wantCache:      immutable,
		},
		{
			name:       "existing asset is served uncompressed without brotli support",
			path:       "/assets/app-abc123.js",
			wantStatus: http.StatusOK,
			wantBody:   "export const a = 1",
			wantCache:  immutable,
		},
		{
			name:           "index.html is revalidated even when served brotli",
			path:           "/",
			acceptEncoding: "br",
			wantStatus:     http.StatusOK,
			wantBody:       indexBrotli,
			wantEncoding:   "br",
			wantCache:      noCache,
		},
		{
			name:           "asset that exists only pre-compressed is served brotli",
			path:           "/assets/only-abc123.js",
			acceptEncoding: "gzip, deflate, br",
			wantStatus:     http.StatusOK,
			wantBody:       string(compress(t, onlyPlain)),
			wantEncoding:   "br",
			wantCache:      immutable,
		},
		{
			// The shape of every request over plain HTTP to a LAN address:
			// browsers advertise br only on secure contexts.
			name:           "asset that exists only pre-compressed is decoded without brotli support",
			path:           "/assets/only-abc123.js",
			acceptEncoding: "gzip, deflate",
			wantStatus:     http.StatusOK,
			wantBody:       onlyPlain,
			wantCache:      immutable,
		},
		{
			// Naming a coding is how a client refuses it as well as how it asks
			// for it, so this header means the opposite of what a substring
			// match would read out of it.
			name:           "brotli refused with q=0 is served uncompressed",
			path:           "/assets/app-abc123.js",
			acceptEncoding: "gzip, deflate, br;q=0",
			wantStatus:     http.StatusOK,
			wantBody:       "export const a = 1",
			wantCache:      immutable,
		},
		{
			name:           "brotli refused with q=0 is decoded when only the variant exists",
			path:           "/assets/only-abc123.js",
			acceptEncoding: "br;q=0",
			wantStatus:     http.StatusOK,
			wantBody:       onlyPlain,
			wantCache:      immutable,
		},
		{
			name:       "a decoded file outside assets is revalidated",
			path:       "/only.js",
			wantStatus: http.StatusOK,
			wantBody:   onlyPlain,
			wantCache:  noCache,
		},
		{
			// The cache branch keys on the path, not on whether the resolve
			// fell back: a real file outside assets/ is no more immutable than
			// index.html is.
			name:       "a real file outside assets is revalidated too",
			path:       "/favicon.svg",
			wantStatus: http.StatusOK,
			wantBody:   "<svg/>",
			wantCache:  noCache,
		},
		{
			name:           "brotli ranked below another coding is still accepted",
			path:           "/assets/app-abc123.js",
			acceptEncoding: "gzip;q=1.0, br;q=0.5",
			wantStatus:     http.StatusOK,
			wantBody:       "brotli-bytes",
			wantEncoding:   "br",
			wantCache:      immutable,
		},
		{
			name:           "missing asset is not found even with brotli support",
			path:           "/assets/gone-abc123.js",
			acceptEncoding: "br",
			wantStatus:     http.StatusNotFound,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := serve(t, tt.path, tt.acceptEncoding)
			defer resp.Body.Close()

			if resp.StatusCode != tt.wantStatus {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tt.wantStatus)
			}
			if got := resp.Header.Get("Content-Encoding"); got != tt.wantEncoding {
				t.Errorf("Content-Encoding = %q, want %q", got, tt.wantEncoding)
			}
			// Whether a body is brotli depends on the request, so without this
			// a shared cache may hand the compressed one to a client that
			// asked for identity.
			if tt.wantStatus == http.StatusOK {
				if got := resp.Header.Get("Vary"); got != "Accept-Encoding" {
					t.Errorf("Vary = %q, want %q", got, "Accept-Encoding")
				}
			}
			if got := resp.Header.Get("Cache-Control"); got != tt.wantCache {
				t.Errorf("Cache-Control = %q, want %q", got, tt.wantCache)
			}
			if tt.wantBody == "" {
				return
			}
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatalf("read body: %v", err)
			}
			if string(body) != tt.wantBody {
				t.Errorf("body = %q, want %q", body, tt.wantBody)
			}
		})
	}
}

// The entry document declares no-cache, so every use of it costs a request
// unless the response also carries a validator that can answer 304.
func TestEntryDocumentETag(t *testing.T) {
	plain := serve(t, "/", "")
	defer plain.Body.Close()
	encoded := serve(t, "/", "br")
	defer encoded.Body.Close()

	plainTag := plain.Header.Get("ETag")
	brotliTag := encoded.Header.Get("ETag")
	if plainTag == "" || brotliTag == "" {
		t.Fatalf("ETag = %q (plain), %q (brotli), want both set", plainTag, brotliTag)
	}
	// Same URL, different bytes on the wire: sharing one tag would let a cache
	// hand a brotli body to a client that cannot decode it.
	if plainTag == brotliTag {
		t.Errorf("ETag = %q for both encodings, want them to differ", plainTag)
	}

	revalidated := serve(t, "/", "", http.Header{"If-None-Match": {plainTag}})
	defer revalidated.Body.Close()
	if revalidated.StatusCode != http.StatusNotModified {
		t.Errorf("status = %d, want %d", revalidated.StatusCode, http.StatusNotModified)
	}
}

// A decoded body is the original file to the client: typed by the original's
// name, sized by the decoded bytes, and validated against them, so its tag can
// neither collide with the brotli variant's nor fail to revalidate.
func TestDecodedResponse(t *testing.T) {
	asset := serve(t, "/assets/only-abc123.js", "")
	defer asset.Body.Close()
	// Compared with the package's own lookup: the host's mime.types may
	// override Go's .js entry, and what matters is that ".br" did not decide.
	if got, want := asset.Header.Get("Content-Type"), spa.GetContentType("app.js"); got != want {
		t.Errorf("Content-Type = %q, want %q", got, want)
	}
	if got := asset.Header.Get("Content-Length"); got != strconv.Itoa(len(onlyPlain)) {
		t.Errorf("Content-Length = %q, want %d", got, len(onlyPlain))
	}

	plain := serve(t, "/only.js", "")
	defer plain.Body.Close()
	encoded := serve(t, "/only.js", "br")
	defer encoded.Body.Close()
	plainTag := plain.Header.Get("ETag")
	if plainTag == "" || plainTag == encoded.Header.Get("ETag") {
		t.Fatalf("ETag = %q (decoded), %q (brotli), want distinct and set", plainTag, encoded.Header.Get("ETag"))
	}
	revalidated := serve(t, "/only.js", "", http.Header{"If-None-Match": {plainTag}})
	defer revalidated.Body.Close()
	if revalidated.StatusCode != http.StatusNotModified {
		t.Errorf("status = %d, want %d", revalidated.StatusCode, http.StatusNotModified)
	}
}

// Assets are immutable, so a validator on them is dead weight: nothing will
// ever revalidate them, and hashing every chunk on every request is not free.
func TestAssetsHaveNoETag(t *testing.T) {
	resp := serve(t, "/assets/style-abc123.css", "")
	defer resp.Body.Close()

	if got := resp.Header.Get("ETag"); got != "" {
		t.Errorf("ETag = %q, want none", got)
	}
}

// The bundled fonts are typed the same on every host, not by whatever its
// mime.types happens to say. Common desktop and CI hosts already map .woff2
// there, so this only fails on a host with no mime.types (a slim container).
func TestFontContentType(t *testing.T) {
	resp := serve(t, "/assets/font-abc123.woff2", "")
	defer resp.Body.Close()

	if got := resp.Header.Get("Content-Type"); got != "font/woff2" {
		t.Errorf("Content-Type = %q, want font/woff2", got)
	}
	if got := resp.Header.Get("Cache-Control"); got != immutable {
		t.Errorf("Cache-Control = %q, want %q", got, immutable)
	}
}

// readOnlyFS hands back files that cannot seek, which is what an embedded
// directory does. Serving one used to panic the handler; it has to be an error
// instead, because net/http recovering the panic kills the connection.
type readOnlyFS struct{ data string }

type readOnlyFile struct{ io.Reader }

func (readOnlyFile) Close() error               { return nil }
func (readOnlyFile) Stat() (fs.FileInfo, error) { return nil, fs.ErrInvalid }

func (f readOnlyFS) Open(string) (fs.File, error) {
	return readOnlyFile{strings.NewReader(f.data)}, nil
}

func TestServeUnseekableFileDoesNotPanic(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/index.html", nil)
	rec := httptest.NewRecorder()

	spa.ServeFileWithBrotli(rec, req, readOnlyFS{indexHTML}, "index.html")

	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusInternalServerError)
	}
}

// A .br that does not decode is a broken build, not a missing file, so it is
// reported as a server error rather than hidden behind a 404.
func TestServeCorruptBrotliIsServerError(t *testing.T) {
	fsys := fstest.MapFS{"assets/bad-abc123.js.br": &fstest.MapFile{Data: []byte("not brotli")}}
	req := httptest.NewRequest(http.MethodGet, "/assets/bad-abc123.js", nil)
	rec := httptest.NewRecorder()

	spa.ServeFileWithBrotli(rec, req, fsys, "assets/bad-abc123.js")

	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want %d", rec.Code, http.StatusInternalServerError)
	}
}
