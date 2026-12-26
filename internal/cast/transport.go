package cast

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Transport states a renderer reports.
const (
	tvPlaying = "PLAYING"
	tvPaused  = "PAUSED_PLAYBACK"
	tvStopped = "STOPPED"
	tvEmpty   = "NO_MEDIA_PRESENT"
)

// reading is what the renderer says it is doing.
type reading struct {
	state    string
	uri      string
	position float64
	duration float64
}

func (r reading) idle() bool { return r.state == tvStopped || r.state == tvEmpty }

// unknown: the TV does something and does not say with which URL. That is not
// the same as somebody else's.
func (r reading) unknown() bool { return r.uri == "" && !r.idle() }

// read asks the renderer for its state, position and current URL.
func (c *Client) read(ctx context.Context, control string) (reading, error) {
	st, err := c.call(ctx, control, "GetTransportInfo")
	if err != nil {
		return reading{}, err
	}
	r := reading{state: st["CurrentTransportState"]}
	pos, err := c.call(ctx, control, "GetPositionInfo")
	if err != nil {
		return reading{}, err
	}
	r.uri, r.position, r.duration = pos["TrackURI"], parseClock(pos["RelTime"]), parseClock(pos["TrackDuration"])
	if r.uri == "" || r.uri == notImplemented {
		r.uri = ""
		media, err := c.call(ctx, control, "GetMediaInfo")
		if err != nil {
			return reading{}, err
		}
		if media["CurrentURI"] != notImplemented {
			r.uri = media["CurrentURI"]
		}
	}
	return r, nil
}

func (c *Client) setURI(ctx context.Context, control, uri, metadata string) error {
	_, err := c.call(ctx, control, "SetAVTransportURI", arg{"CurrentURI", uri}, arg{"CurrentURIMetaData", metadata})
	return err
}

func (c *Client) play(ctx context.Context, control string) error {
	_, err := c.call(ctx, control, "Play", arg{"Speed", "1"})
	return err
}

func (c *Client) pause(ctx context.Context, control string) error {
	_, err := c.call(ctx, control, "Pause")
	return err
}

func (c *Client) stop(ctx context.Context, control string) error {
	_, err := c.call(ctx, control, "Stop")
	return err
}

func (c *Client) seek(ctx context.Context, control string, seconds float64) error {
	_, err := c.call(ctx, control, "Seek", arg{"Unit", "REL_TIME"}, arg{"Target", formatClock(seconds)})
	return err
}

// formatClock renders seconds as the H:MM:SS UPnP wants.
func formatClock(seconds float64) string {
	s := int(max(seconds, 0))
	return fmt.Sprintf("%02d:%02d:%02d", s/3600, s/60%60, s%60)
}

// parseClock reads H:MM:SS[.fraction]; anything else (NOT_IMPLEMENTED) is 0.
func parseClock(v string) float64 {
	parts := strings.Split(strings.TrimSpace(v), ":")
	if len(parts) != 3 {
		return 0
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	s, err3 := time.ParseDuration(parts[2] + "s")
	if err1 != nil || err2 != nil || err3 != nil || h < 0 || m < 0 || s < 0 {
		return 0
	}
	return float64(h*3600+m*60) + s.Seconds()
}

// Containers the first real TV proved to play. Others are refused with a
// reason instead of leaving the user in front of a silent failure.
var mimeByExt = map[string]string{
	".mp4": "video/mp4",
	".m4v": "video/mp4",
	".mkv": "video/x-matroska",
}

const dlnaFeatures = "DLNA.ORG_OP=01;DLNA.ORG_CI=0"

type metadata struct {
	title, mime, uri, subtitle string
	size                       int64
}

// didl describes the item to the renderer. The subtitle goes in the three
// forms TVs look for: a second res, Samsung's sec:CaptionInfoEx, and LG's pv.
func (m metadata) didl() string {
	var pv, sub string
	if m.subtitle != "" {
		u := escape(m.subtitle)
		pv = ` xmlns:pv="http://www.pv.com/pvns/" pv:subtitleFileUri="` + u + `" pv:subtitleFileType="srt"`
		sub = `<res protocolInfo="http-get:*:text/srt:*">` + u + `</res><sec:CaptionInfoEx xmlns:sec="http://www.sec.co.kr/" sec:type="srt">` + u + `</sec:CaptionInfoEx>`
	}
	return `<DIDL-Lite xmlns="urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/" xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/">` +
		`<item id="0" parentID="-1" restricted="1"><dc:title>` + escape(m.title) + `</dc:title><upnp:class>object.item.videoItem</upnp:class>` +
		`<res protocolInfo="http-get:*:` + m.mime + `:` + dlnaFeatures + `"` + pv + ` size="` + strconv.FormatInt(m.size, 10) + `">` + escape(m.uri) + `</res>` + sub +
		`</item></DIDL-Lite>`
}
