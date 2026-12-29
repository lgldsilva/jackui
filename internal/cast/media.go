package cast

import (
	"context"
	"net/http"
	"net/netip"
	"strings"
	"time"
)

const (
	mediaPrefix  = "/m/"
	subtitleName = "sub.srt"
	maxRequests  = 8 // answers in flight for one session
)

// ServeHTTP is the media port: only the file and subtitle of a live session,
// only to the TV it plays on. Everything else is the same 404, and nothing is
// logged: the URL carries the session's token.
func (m *Manager) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s, name := m.mediaSession(r)
	if s == nil {
		http.NotFound(w, r)
		return
	}
	select {
	case s.requests <- struct{}{}:
		defer func() { <-s.requests }()
	default:
		http.Error(w, "too many requests", http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	// The session's end cuts an answer in progress, blocked or not.
	rc := http.NewResponseController(w)
	defer context.AfterFunc(s.ctx, func() {
		cancel()
		_ = rc.SetWriteDeadline(time.Now())
	})()
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("transferMode.dlna.org", "Streaming")
	h.Set("contentFeatures.dlna.org", dlnaFeatures)
	if len(s.req.Subtitle) > 0 {
		h["CaptionInfo.sec"] = []string{s.mediaURL(subtitleName)}
	}
	out := &liveWriter{ResponseWriter: w, ctx: s.ctx}
	if name == subtitleName {
		// It is kept in memory: nothing else would ask. Not telling is the watch's.
		if ok, err := m.cfg.Allowed(ctx, s.req.Claims, s.req.Device.ID, s.req.Hash, s.req.files()); err == nil && !ok {
			http.NotFound(w, r)
			return
		}
		h.Set("Content-Type", "text/srt; charset=utf-8")
		http.ServeContent(out, r, "", time.Time{}, strings.NewReader(string(s.req.Subtitle)))
		return
	}
	body, err := m.cfg.Content.Open(ctx, s.req.Claims.UserID, s.req.Hash, s.req.File, s.file)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer func() { _ = body.Close() }()
	h.Set("Content-Type", mimeByExt[s.ext])
	http.ServeContent(out, r, "", time.Time{}, body)
}

// mediaSession resolves /m/<token>/<name>, nil unless all of it holds.
func (m *Manager) mediaSession(r *http.Request) (*session, string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return nil, ""
	}
	token, name, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, mediaPrefix), "/")
	if !ok || !strings.HasPrefix(r.URL.Path, mediaPrefix) {
		return nil, ""
	}
	m.mu.Lock()
	s := m.tokens[token]
	m.mu.Unlock()
	if s == nil || s.ctx.Err() != nil {
		return nil, ""
	}
	from, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil || from.Addr().Unmap().String() != s.req.Device.Host {
		return nil, ""
	}
	if name == "video"+s.ext || name == subtitleName && len(s.req.Subtitle) > 0 {
		return s, name
	}
	return nil, ""
}

// liveWriter refuses to write once the session ended.
type liveWriter struct {
	http.ResponseWriter
	ctx context.Context // NOSONAR: Write has no context parameter; this is the session's
}

func (w *liveWriter) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	return w.ResponseWriter.Write(p)
}
