package cast

import (
	"context"
	"errors"
	"net"
	"net/url"
	"strconv"
	"sync"
	"syscall"
	"time"
)

// Where a TV that moved is looked for. An LG webOS does not keep its port: from
// one day to the next it went from 1921 to 1873, and its other services were
// near. A TV with a fixed port needs no search.
const (
	firstSearchPort = 1024
	lastSearchPort  = 4999
	searchers       = 32
	searchTime      = 15 * time.Second
	probeTime       = 3 * time.Second
)

// Find describes a registered TV, looking for it on the other ports of the same
// address when its own no longer leads to it, and returns where it is. Nothing
// but the port may differ, and only the approved identity is accepted. A TV
// that is not found gets the registered address's own answer.
func (c *Client) Find(ctx context.Context, d Device) (Endpoint, string, error) {
	ep, err := c.Describe(ctx, d.Location)
	if !moved(ep, err, d.UDN) {
		return ep, d.Location, err
	}
	if there, location, ok := c.search(ctx, d); ok {
		return there, location, nil
	}
	return ep, d.Location, err
}

// moved reports whether the TV may be on another port: the device is on, but
// what answers at the registered one is nobody or something else. Silence is
// a TV that is off, and not worth a search.
func moved(ep Endpoint, err error, udn string) bool {
	if err == nil {
		return ep.UDN != udn
	}
	var f fault
	return errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, ErrNotRenderer) || errors.As(err, &f)
}

type sighting struct {
	ep       Endpoint
	location string
}

// search asks for the same description on every port of the range.
func (c *Client) search(ctx context.Context, d Device) (Endpoint, string, bool) {
	base, _, err := c.target(d.Location)
	if err != nil {
		return Endpoint{}, "", false
	}
	ctx, cancel := context.WithTimeout(ctx, searchTime)
	defer cancel()
	ports := make(chan int)
	go func() {
		defer close(ports)
		for p := firstSearchPort; p <= lastSearchPort; p++ {
			select {
			case ports <- p:
			case <-ctx.Done():
				return
			}
		}
	}()
	found := make(chan sighting, searchers) // each searcher stops at its first
	var wg sync.WaitGroup
	for range searchers {
		wg.Go(func() {
			for p := range ports {
				at := withPort(base, p)
				if ep, ok := c.probe(ctx, at, d.UDN); ok {
					found <- sighting{ep, at}
					cancel()
					return
				}
			}
		})
	}
	wg.Wait()
	close(found)
	s, ok := <-found
	return s.ep, s.location, ok
}

func (c *Client) probe(ctx context.Context, location, udn string) (Endpoint, bool) {
	ctx, cancel := context.WithTimeout(ctx, probeTime)
	defer cancel()
	ep, err := c.Describe(ctx, location)
	return ep, err == nil && ep.UDN == udn
}

func withPort(u *url.URL, port int) string {
	at := *u
	at.Host = net.JoinHostPort(u.Hostname(), strconv.Itoa(port))
	return at.String()
}
