package rest

// Tests for file.go: ReadFile behind a POST of one file, and SendFile
// behind a GET of a stored one. bareApp, reply, send and expect are
// base_test.go's.

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/mas-ony/go-toolkit/fileutil"
	"github.com/mas-ony/go-toolkit/internal/testutil"
	"github.com/rs/zerolog"
)

// fileBody returns a multipart body whose one part, "file", is a file
// called name, and the writer that wrote it, which knows the boundary.
func fileBody(
	t *testing.T,
	name, content string,
) (*bytes.Buffer, *multipart.Writer) {
	t.Helper()
	body := &bytes.Buffer{}
	w := multipart.NewWriter(body)
	part, err := w.CreateFormFile("file", name)
	if err == nil {
		_, err = io.WriteString(part, content)
	}
	if err == nil {
		err = w.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	return body, w
}

// serveFile returns an app whose POST /f answers with the name and the
// content ReadFile returns for the part pick finds. ReadFile logs to log.
func serveFile(
	log io.Writer,
	pick func(c fiber.Ctx) (*multipart.FileHeader, error),
) *fiber.App {
	b := NewBase(zerolog.New(log), "scan", "scan")
	app := bareApp()
	app.Post("/f", func(c fiber.Ctx) error {
		part, err := pick(c)
		if err != nil {
			return err
		}
		name, data, err := b.ReadFile(c, part)
		if err != nil {
			return err
		}
		return OK(c, []string{name, string(data)})
	})
	return app
}

// ReadFile returns a file with the name to store it under, up to both
// caps, and refuses each file fileutil keeps out with a status of its
// own. It checks the name it returns: the path of the second file is
// longer than the cap, and its name is not.
func TestReadFile(t *testing.T) {
	testutil.Set(t, &fileutil.MaxNameLen, 8)
	testutil.Set(t, &fileutil.MaxFileBytes, 4)
	var log bytes.Buffer
	app := serveFile(&log,
		func(c fiber.Ctx) (*multipart.FileHeader, error) {
			return c.FormFile("file")
		})

	for _, tc := range []struct {
		name, content string
		status        int
		msg           string
	}{
		{"scan.pdf", "%PDF", 200, "ok"},
		{`C:\in\scan.pdf`, "%PDF", 200, "ok"},
		{"scan1.html", "", 400, "a file name is over the 8 bytes limit"},
		{"x.html", "<p>", 415, "x.html is not an accepted file type (" +
			strings.Join(fileutil.AllowedExts(), " ") + ")"},
		{"scan.pdf", "", 400, "scan.pdf is empty"},
		{"scan.pdf", "%PDF-", 413, "scan.pdf is over the 4 bytes limit"},
	} {
		body, w := fileBody(t, tc.name, tc.content)
		req := httptest.NewRequest("POST", "/f", body)
		req.Header.Set("Content-Type", w.FormDataContentType())
		res := reply(t, app, req)
		expect(t, res, tc.status, tc.msg)
		if res.Success && string(res.Data) != `["scan.pdf","%PDF"]` {
			t.Errorf("%s: %s", tc.name, res.Data)
		}
	}
	if log.Len() > 0 {
		t.Errorf("a refused file was logged: %s", log.Bytes())
	}
}

// A file that cannot be read whole answers 500, never a file cut short,
// and its cause stays in the log. ReadForm(0) leaves the part in a
// temporary file, as the multipart reader leaves a large one.
func TestReadFileOfADamagedPart(t *testing.T) {
	body, w := fileBody(t, "scan.pdf", "%PDF")
	form, err := multipart.NewReader(body, w.Boundary()).ReadForm(0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = form.RemoveAll() })
	part := form.File["file"][0]
	f, err := part.Open()
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	path := f.(*os.File).Name()

	var log bytes.Buffer
	app := serveFile(&log,
		func(fiber.Ctx) (*multipart.FileHeader, error) { return part, nil })
	res := send(t, app, "", "POST", "/f", "")
	expect(t, res, 200, "ok")
	if string(res.Data) != `["scan.pdf","%PDF"]` {
		t.Errorf("from a temporary file: %s", res.Data)
	}

	damage := []func() error{
		func() error { return os.Truncate(path, 2) },
		func() error { return os.Remove(path) },
	}
	for _, do := range damage {
		if err := do(); err != nil {
			t.Fatal(err)
		}
		expect(t, send(t, app, "", "POST", "/f", ""),
			500, "failed to read uploaded file")
	}
	lines := testutil.LogLines(t, log.Bytes())
	if len(lines) != len(damage) || lines[0]["level"] != "error" ||
		lines[0]["error"] != io.ErrUnexpectedEOF.Error() {
		t.Errorf("500 log: %s", log.Bytes())
	}
}

// SendFile sends the version on disk at each request, whatever was sent
// before and whatever the config says about caching, and has the browser
// ask each time. The two versions are an hour apart, since a browser asks
// by the file's date.
func TestSendFile(t *testing.T) {
	var log bytes.Buffer
	b := NewBase(zerolog.New(&log), "scan", "scan")
	dir := t.TempDir()
	path := fileutil.Path(dir, 7, "scan.txt")
	app := bareApp()
	app.Get("/whole", func(c fiber.Ctx) error {
		return b.SendFile(c, path)
	})
	app.Get("/ranges", func(c fiber.Ctx) error {
		return b.SendFile(c, path, fiber.SendFile{ByteRange: true,
			CacheDuration: time.Hour, MaxAge: 3600})
	})
	store := func(content string, date time.Time) {
		t.Helper()
		_, err := fileutil.Write(dir, 7, "scan.txt", []byte(content))
		if err == nil {
			err = os.Chtimes(path, date, date)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	get := func(url, header, value string, status int, body string) {
		t.Helper()
		req := httptest.NewRequest("GET", url, nil)
		req.Header.Set(header, value)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		got, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != status || string(got) != body {
			t.Errorf("%s %s %q: %d %q, want %d %q", url, header, value,
				resp.StatusCode, got, status, body)
		}
		if cc := resp.Header.Get("Cache-Control"); cc != "no-cache" {
			t.Errorf("%s %s %q: Cache-Control %q", url, header, value, cc)
		}
	}

	second := time.Now().Add(-time.Hour)
	first := second.Add(-time.Hour)
	since := func(date time.Time) string {
		return date.UTC().Format(http.TimeFormat)
	}
	store("one", first)
	get("/whole", "If-Modified-Since", "", 200, "one")
	get("/ranges", "If-Modified-Since", "", 200, "one")
	store("two", second)
	get("/whole", "If-Modified-Since", "", 200, "two")
	get("/whole", "If-Modified-Since", since(first), 200, "two")
	get("/whole", "If-Modified-Since", since(second), 304, "")
	get("/whole", "Range", "bytes=1-2", 200, "two")
	get("/ranges", "Range", "bytes=1-2", 206, "wo")

	if log.Len() > 0 {
		t.Errorf("a file that was sent was logged: %s", log.Bytes())
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	expect(t, send(t, app, "", "GET", "/whole", ""), 404, "scan not found")
	line := testutil.Only(t, "log line", testutil.LogLines(t, log.Bytes()))
	if line["level"] != "warn" || line["disk_path"] != path {
		t.Errorf("404 log: %s", log.Bytes())
	}
}
