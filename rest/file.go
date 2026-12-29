package rest

import (
	"io"
	"math"
	"mime/multipart"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/mas-ony/go-toolkit/fileutil"
)

// readPart returns the content of part, whole or not at all. A large part
// waits in a temporary file, and io.ReadAll would return one that lost
// its tail cut short, where ReadFull fails.
func readPart(part *multipart.FileHeader) ([]byte, error) {
	f, err := part.Open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data := make([]byte, part.Size)
	_, err = io.ReadFull(f, data)
	return data, err
}

// ReadFile reads part, a file of a multipart body, and returns its content
// and the name to store it under, which is part's own with
// fileutil.SafeName applied. It refuses a file that fileutil's limits or
// allowlist keep out, before it reads the content:
//
//	400  a name over fileutil.MaxNameLen, or an empty file
//	413  a file over fileutil.MaxFileBytes
//	415  an extension fileutil.HasAllowedExt does not admit
//
// The checks are made on the name returned, so what is stored is what was
// checked, and on the size the multipart reader counted, which no client
// can understate. Whether the content is what the extension says is not
// checked; fileutil.DetectContentType tells.
//
//	part, err := c.FormFile("scan")
//	if err != nil {
//		return rest.BadRequest("scan is required")
//	}
//	name, data, err := h.ReadFile(c, part)
//	if err != nil {
//		return err
//	}
//	stored, err := fileutil.Write(uploadDir, id, name, data)
func (b Base) ReadFile(
	c fiber.Ctx,
	part *multipart.FileHeader,
) (name string, data []byte, err error) {
	name = fileutil.SafeName(part.Filename)
	switch {
	// First, because the other messages quote the name.
	case fileutil.NameTooLong(name):
		return "", nil, BadRequest("a file name is over the " +
			fileutil.MaxNameLabel() + " limit")
	case !fileutil.HasAllowedExt(name):
		return "", nil, fiber.NewError(fiber.StatusUnsupportedMediaType,
			name+" is not an accepted file type ("+
				strings.Join(fileutil.AllowedExts(), " ")+")")
	case part.Size == 0:
		return "", nil, BadRequest(name + " is empty")
	// The int64 is compared first, so a size that the conversion would
	// wrap on a 32-bit build cannot pass.
	case part.Size > math.MaxInt || fileutil.TooLarge(int(part.Size)):
		return "", nil, fiber.NewError(fiber.StatusRequestEntityTooLarge,
			name+" is over the "+fileutil.MaxFileLabel()+" limit")
	}

	data, err = readPart(part)
	if err != nil {
		return "", nil, b.Internal(c, err, "failed to read uploaded file")
	}
	return name, data, nil
}

// SendFile answers with the file at path as c.SendFile does, but in the
// version that is on disk now, and with NotFound when there is none:
//
//	return h.SendFile(c, fileutil.Path(uploadDir, id, name))
//
// c.SendFile alone goes on sending a file that was replaced or deleted
// for some seconds, because it keeps the files it opened, and leaves a
// browser free to show its own copy without asking, usually for a tenth
// of the file's age. SendFile opens the file on every request, and its
// "Cache-Control: no-cache" has the browser ask each time, which costs a
// 304 without a body while nothing changed. The browser asks by the
// file's date, in whole seconds, so it misses a version stored in the
// same second as the one it has.
//
// config is c.SendFile's, for a route that answers byte ranges. Its
// CacheDuration and MaxAge have no effect.
func (b Base) SendFile(
	c fiber.Ctx,
	path string,
	config ...fiber.SendFile,
) error {
	var cfg fiber.SendFile
	if len(config) > 0 {
		cfg = config[0]
	}
	cfg.CacheDuration = -1
	c.Set(fiber.HeaderCacheControl, "no-cache")
	if err := c.SendFile(path, cfg); err != nil {
		logAt(b.Log.Warn().Err(err).Str("disk_path", path), c,
			"failed to send stored file")
		return b.NotFound()
	}
	return nil
}
