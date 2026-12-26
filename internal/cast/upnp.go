// Package cast plays a torrent file on a DLNA renderer (a TV): the server
// commands the renderer over UPnP AVTransport and the renderer fetches the
// video from a media-only port. See docs/TV_CAST.md.
package cast

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

const (
	avTransport     = "urn:schemas-upnp-org:service:AVTransport:1"
	maxXMLBytes     = 256 << 10
	callTimeout     = 12 * time.Second // a real TV took over 8 s to answer a Seek
	maxXMLDepth     = 32
	notImplemented  = "NOT_IMPLEMENTED"
	maxLocationSize = 2048
)

var (
	// ErrAddress: the URL is not a renderer this server may talk to.
	ErrAddress = errors.New("the address must be http://<IPv4>:<port>/... inside the allowed network")
	// ErrNotRenderer: something answered, but it cannot be commanded.
	ErrNotRenderer = errors.New("the device does not offer AVTransport (DLNA renderer)")
	// ErrUnreachable: the device did not answer.
	ErrUnreachable = errors.New("the device did not answer")
)

// fault is a UPnP error answer. The command may still run: a real TV answered
// 501 to a Play it then obeyed.
type fault struct{ status int }

func (f fault) Error() string { return fmt.Sprintf("the device answered HTTP %d", f.status) }

// Endpoint is what a renderer's description says about it.
type Endpoint struct {
	Name       string
	UDN        string
	ControlURL string
}

// Client talks UPnP to registered renderers only: IPv4 literals inside subnet,
// never through a proxy, never following a redirect.
type Client struct {
	subnet netip.Prefix
	self   netip.Addr // the media port's own address: never a target
	http   *http.Client
}

// NewClient returns a client confined to subnet.
func NewClient(subnet netip.Prefix, self netip.Addr) *Client {
	c := &Client{subnet: subnet, self: self}
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	c.http = &http.Client{
		Timeout: callTimeout,
		Transport: &http.Transport{
			// The address is checked again where the connection is made.
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				ap, err := netip.ParseAddrPort(addr)
				if err != nil || !c.permits(ap.Addr()) {
					return nil, ErrAddress
				}
				return dialer.DialContext(ctx, "tcp4", addr)
			},
			DisableKeepAlives: true, // old TVs close idle connections silently
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return c
}

func (c *Client) permits(a netip.Addr) bool {
	return a.Is4() && c.subnet.Contains(a) && a != c.self
}

// target validates a device URL and returns its address.
func (c *Client) target(raw string) (*url.URL, netip.Addr, error) {
	if len(raw) > maxLocationSize {
		return nil, netip.Addr{}, ErrAddress
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "http" || u.User != nil || u.Fragment != "" {
		return nil, netip.Addr{}, ErrAddress
	}
	addr, err := netip.ParseAddr(u.Hostname())
	if err != nil || !c.permits(addr) {
		return nil, netip.Addr{}, ErrAddress
	}
	return u, addr, nil
}

// Host returns the validated address of a description URL.
func (c *Client) Host(location string) (string, error) {
	_, addr, err := c.target(location)
	if err != nil {
		return "", err
	}
	return addr.String(), nil
}

func (c *Client) do(req *http.Request) ([]byte, error) {
	resp, err := c.http.Do(req) // #nosec G107 -- target() confined it to a registered LAN renderer
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fault{status: resp.StatusCode}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxXMLBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxXMLBytes {
		return nil, errors.New("the device's answer is too large")
	}
	return body, nil
}

type xmlService struct {
	Type       string `xml:"serviceType"`
	ControlURL string `xml:"controlURL"`
}

type xmlDevice struct {
	Name     string       `xml:"friendlyName"`
	UDN      string       `xml:"UDN"`
	Services []xmlService `xml:"serviceList>service"`
	Devices  []xmlDevice  `xml:"deviceList>device"`
}

// renderer finds the device (or embedded device) that offers AVTransport.
func (d xmlDevice) renderer() (xmlDevice, string, bool) {
	for _, s := range d.Services {
		if strings.HasPrefix(strings.TrimSpace(s.Type), strings.TrimSuffix(avTransport, "1")) {
			return d, strings.TrimSpace(s.ControlURL), true
		}
	}
	for _, child := range d.Devices {
		if found, control, ok := child.renderer(); ok {
			return found, control, true
		}
	}
	return xmlDevice{}, "", false
}

// Describe reads and validates a renderer's description.
func (c *Client) Describe(ctx context.Context, location string) (Endpoint, error) {
	base, addr, err := c.target(location)
	if err != nil {
		return Endpoint{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base.String(), nil)
	if err != nil {
		return Endpoint{}, ErrAddress
	}
	body, err := c.do(req)
	if err != nil {
		return Endpoint{}, fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	if !shallow(body) {
		return Endpoint{}, ErrNotRenderer
	}
	var root struct {
		URLBase string    `xml:"URLBase"`
		Device  xmlDevice `xml:"device"`
	}
	if err := xml.Unmarshal(body, &root); err != nil {
		return Endpoint{}, ErrNotRenderer
	}
	dev, control, ok := root.Device.renderer()
	udn := strings.TrimSpace(dev.UDN)
	if !ok || udn == "" || len(udn) > 256 {
		return Endpoint{}, ErrNotRenderer
	}
	if b, err := base.Parse(strings.TrimSpace(root.URLBase)); err == nil {
		base = b
	}
	ref, err := base.Parse(control)
	if err != nil {
		return Endpoint{}, ErrNotRenderer
	}
	// A description may not send the commands to another host.
	u, controlAddr, err := c.target(ref.String())
	if err != nil || controlAddr != addr {
		return Endpoint{}, ErrAddress
	}
	return Endpoint{Name: strings.TrimSpace(dev.Name), UDN: udn, ControlURL: u.String()}, nil
}

// shallow refuses a document nested deeper than any description is.
func shallow(doc []byte) bool {
	dec := xml.NewDecoder(bytes.NewReader(doc))
	depth := 0
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return true
		}
		if err != nil {
			return false
		}
		switch tok.(type) {
		case xml.StartElement:
			if depth++; depth > maxXMLDepth {
				return false
			}
		case xml.EndElement:
			depth--
		}
	}
}

type arg struct{ name, value string }

// call sends one AVTransport action and returns the answer's text elements.
func (c *Client) call(ctx context.Context, control, action string, args ...arg) (map[string]string, error) {
	u, _, err := c.target(control)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	b.WriteString(`<?xml version="1.0" encoding="utf-8"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body><u:` +
		action + ` xmlns:u="` + avTransport + `"><InstanceID>0</InstanceID>`)
	for _, a := range args {
		b.WriteString("<" + a.name + ">" + escape(a.value) + "</" + a.name + ">")
	}
	b.WriteString("</u:" + action + "></s:Body></s:Envelope>")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), &b)
	if err != nil {
		return nil, ErrAddress
	}
	req.Header.Set("Content-Type", `text/xml; charset="utf-8"`)
	req.Header["SOAPACTION"] = []string{`"` + avTransport + "#" + action + `"`}
	body, err := c.do(req)
	if err != nil {
		return nil, err
	}
	return texts(body)
}

// texts collects the text of every leaf element by local name.
func texts(doc []byte) (map[string]string, error) {
	out := map[string]string{}
	dec := xml.NewDecoder(bytes.NewReader(doc))
	var name string
	var text strings.Builder
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, errors.New("the device's answer is not valid XML")
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name = t.Name.Local
			text.Reset()
		case xml.CharData:
			text.Write(t)
		case xml.EndElement:
			if t.Name.Local == name {
				out[name] = strings.TrimSpace(text.String())
			}
			name = ""
		}
	}
}

func escape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s)) // a Buffer never fails
	return b.String()
}

// delivered reports whether a failed command may have reached the device: only
// a connection that was never made proves it did not.
func delivered(err error) bool {
	var op *net.OpError
	if errors.Is(err, ErrAddress) || errors.As(err, &op) && op.Op == "dial" {
		return false
	}
	return err != nil
}
