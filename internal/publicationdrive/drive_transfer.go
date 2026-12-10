package publicationdrive

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
)

// sessionExpiredError reports a 404 from the resumable session endpoint.
// consumed=false: the status probe (before any body byte) — safe to restart in
// place. consumed=true: the data PUT after body bytes were read — the caller
// must restart from byte zero of its source (RestartFromSource).
type sessionExpiredError struct{ consumed bool }

func (*sessionExpiredError) Error() string           { return "Drive resumable session expired" }
func (*sessionExpiredError) RestartFromSource() bool { return true }

// sessionTarget is the resumable session one transfer resumes.
type sessionTarget struct {
	c           *http.Client
	session, id string
	size        int64
}

// sessionProbe is the status probe's answer: either the session is already
// complete (meta is the file resource) or Drive acknowledged offset bytes.
type sessionProbe struct {
	complete bool
	meta     fileMeta
	offset   int64
}

// transfer resumes one resumable session. consumed reports whether THIS call
// sent body bytes to Drive: false means the status probe found the session
// already complete and the caller's body was never read (a lost final
// acknowledgement), which is a reconciliation, not an upload of this body.
func (p *Provider) transfer(ctx context.Context, c *http.Client, uploadBase, session, id string, size int64, body io.Reader) (remote fileMeta, consumed bool, err error) {
	if !p.validSessionURL(session, uploadBase) {
		return fileMeta{}, false, ErrUnsupported
	}
	// The body's own read failures are remembered, so a refusal the SOURCE
	// raised while Drive read (an authorization guard, a cancellation) keeps
	// its classification through the transport below.
	src := &bodyReadTracker{body: body}
	target := sessionTarget{c: c, session: session, id: id, size: size}
	probe, err := p.probeSession(ctx, target)
	if err != nil || probe.complete {
		return probe.meta, false, err
	}
	if err := skipAcknowledged(src, probe.offset); err != nil {
		return fileMeta{}, false, err
	}
	return p.putRemainder(ctx, target, src, probe.offset)
}

// probeSession sends the resumable status probe (no body byte is read).
func (p *Provider) probeSession(ctx context.Context, t sessionTarget) (sessionProbe, error) {
	probe, err := http.NewRequestWithContext(ctx, http.MethodPut, t.session, nil)
	if err != nil {
		return sessionProbe{}, err
	}
	probe.Header.Set("Authorization", "Bearer "+p.Token)
	probe.Header.Set("Content-Range", fmt.Sprintf("bytes */%d", t.size))
	resp, err := p.do(ctx, t.c, probe)
	if err != nil {
		return sessionProbe{}, err
	}
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusCreated {
		defer resp.Body.Close()
		meta, err := decodeUploadResponse(resp, t.id)
		return sessionProbe{complete: true, meta: meta}, err
	}
	if resp.StatusCode == http.StatusNotFound {
		defer resp.Body.Close()
		return sessionProbe{}, &sessionExpiredError{}
	}
	if resp.StatusCode != 308 {
		defer resp.Body.Close()
		return sessionProbe{}, httpStatus(resp)
	}
	offset, err := parseAckOffset(resp.Header.Get("Range"), t.size)
	if err != nil {
		resp.Body.Close()
		return sessionProbe{}, err
	}
	if err := resp.Body.Close(); err != nil {
		return sessionProbe{}, err
	}
	return sessionProbe{offset: offset}, nil
}

// parseAckOffset reads a 308's Range header, "bytes=0-<end>": the
// acknowledged prefix, parsed explicitly instead of with an Sscanf dummy
// variable, so the header's shape is not guessed at. No header means offset 0.
func parseAckOffset(raw string, size int64) (int64, error) {
	if raw == "" {
		return 0, nil
	}
	_, rest, ok := strings.Cut(raw, "bytes=0-")
	end, parseErr := int64(-1), error(nil)
	if ok {
		end, parseErr = strconv.ParseInt(rest, 10, 64)
	}
	if !ok || parseErr != nil || end < 0 || end >= size {
		return 0, errors.New("invalid Drive resumable offset")
	}
	return end + 1, nil
}

// skipAcknowledged discards the prefix Drive already acknowledged: a
// resumable body first jumps to its latest checkpoint at or before it, and
// only the bytes between that checkpoint and the offset are re-read.
func skipAcknowledged(src *bodyReadTracker, offset int64) error {
	if offset <= 0 {
		return nil
	}
	jumped, _ := src.resumeTo(offset)
	if failed := src.failure(); failed != nil {
		return failed
	}
	if offset -= jumped; offset == 0 {
		return nil
	}
	_, copyErr := io.CopyN(io.Discard, src, offset)
	// A source that failed (an authorization guard, a cancellation, a
	// deadline, any other read error) is reported as itself, sanitized —
	// ALSO when CopyN reports success: it does once the count is reached,
	// even if the read that reached it returned a failure together with the
	// last bytes (n>0 with an error is legal for an io.Reader), and even
	// when that failure wraps io.EOF. The data PUT must not start on a
	// body that failed, whatever it would deliver on the next read.
	if failed := src.failure(); failed != nil {
		return failed
	}
	if copyErr != nil {
		return errors.New("staged source shorter than Drive acknowledged offset")
	}
	return nil
}

// putRemainder sends the data PUT for the bytes after offset.
func (p *Provider) putRemainder(ctx context.Context, t sessionTarget, src *bodyReadTracker, offset int64) (fileMeta, bool, error) {
	remaining := t.size - offset
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, t.session, io.LimitReader(src, remaining))
	if err != nil {
		return fileMeta{}, false, err
	}
	req.Header.Set("Authorization", "Bearer "+p.Token)
	req.ContentLength = remaining
	if remaining > 0 {
		req.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", offset, t.size-1, t.size))
	} else {
		req.Header.Set("Content-Range", fmt.Sprintf("bytes */%d", t.size))
	}
	src.beginPut()
	resp, err := p.do(ctx, t.c, req)
	if err != nil {
		// The transport reports a body that stopped producing bytes as a send
		// failure; when the cause was the source's own failure, that failure
		// is the result — never the sanitized transport error.
		src.stop()
		if failed := src.failure(); failed != nil {
			return fileMeta{}, true, failed
		}
		return fileMeta{}, true, err
	}
	return putResponse(resp, src, remaining, t.id)
}

// putResponse classifies the data PUT's answer; body bytes were consumed.
func putResponse(resp *http.Response, src *bodyReadTracker, remaining int64, id string) (fileMeta, bool, error) {
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusCreated {
		// The response may arrive BEFORE the transport's writer returned from
		// the body's last Read. failure() only sees reads that returned, so a
		// clean-looking 200 proves nothing until the body is at rest and the
		// completed reads add up to the announced remainder. Otherwise the
		// success is refused: consumed (bytes were sent), no meta to journal.
		// Closing the response cancels the request's context and releases the
		// connection; the read in course is NOT waited for — it ends when the
		// source returns (a cooperative source, once its owner closes it; a
		// source stuck in Read keeps that transport goroutine) — and no new
		// read may begin (stop). Nothing here recalls the bytes already sent.
		if err := src.settle(remaining); err != nil {
			resp.Body.Close()
			return fileMeta{}, true, err
		}
		defer resp.Body.Close()
		meta, err := decodeUploadResponse(resp, id)
		return meta, true, err
	}
	src.stop()
	if failed := src.failure(); failed != nil {
		resp.Body.Close()
		return fileMeta{}, true, failed
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		// Body bytes may already have been consumed: never reuse this reader.
		return fileMeta{}, true, &sessionExpiredError{consumed: true}
	}
	// 409 and every other status: surfaced as the HTTP status.
	return fileMeta{}, true, httpStatus(resp)
}
