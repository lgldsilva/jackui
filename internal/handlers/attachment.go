package handlers

import (
	"io"
	"mime"
	"net/http"
	"path"

	"github.com/gin-gonic/gin"
)

// attachment is a file handed to the browser to keep. etag identifies its
// exact bytes: a paused download resumes only against the same ones.
func attachment(c *gin.Context, name, etag string) {
	disposition := mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(name)})
	if disposition == "" || name == "" { // unknown (old publications): the page names it
		disposition = "attachment"
	}
	h := c.Writer.Header()
	h.Set(HeaderContentDisp, disposition)
	h.Set("Content-Type", "application/octet-stream")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "private, no-store")
	h.Set("ETag", `"`+etag+`"`)
}

// openingWriter opens the body when the answer is about to start, so that a
// failure is still told as a status: after ServeContent has read the range and
// before anything is sent.
type openingWriter struct {
	gin.ResponseWriter
	open   func() error
	failed error
}

func (w *openingWriter) WriteHeader(code int) {
	if w.failed != nil {
		return
	}
	if code == http.StatusOK || code == http.StatusPartialContent {
		if w.failed = w.open(); w.failed != nil {
			return
		}
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *openingWriter) Write(p []byte) (int, error) {
	if w.failed != nil {
		return 0, w.failed
	}
	return w.ResponseWriter.Write(p)
}

// openedBody is what ServeContent copies from: once the answer failed to start
// it still reads, which would open the file again for nobody.
type openedBody struct {
	io.ReadSeeker
	w *openingWriter
}

func (b openedBody) Read(p []byte) (int, error) {
	if b.w.failed != nil {
		return 0, b.w.failed
	}
	return b.ReadSeeker.Read(p)
}

// withdraw drops the headers of the file that is not going to be sent.
func withdraw(c *gin.Context) {
	for _, name := range []string{HeaderContentDisp, "Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "ETag"} {
		c.Writer.Header().Del(name)
	}
}
