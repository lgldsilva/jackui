package local

import (
	"context"
	"errors"
	"os"
	"strconv"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/lgldsilva/jackui/internal/streamer"
)

const (
	localProbeLimit    = 60 * time.Second // one ffprobe run, whoever is waiting for it
	localProbeCacheMax = 2000
)

// How long a playback decision waits for the probe: the long wait is for files
// that would be converted without an answer.
var (
	localProbeWait     = 10 * time.Second
	localProbeLongWait = 45 * time.Second
)

var errEmptyProbe = errors.New("ffprobe found no container or streams")

// localProbeFn is the seam the tests use to count and delay probes.
var localProbeFn = streamer.ProbeLocal

// localProbeKey names one version of a file: replacing it changes the key.
type localProbeKey struct {
	path        string
	mtime, size int64
}

var (
	localProbeCacheMu sync.Mutex
	localProbeCache   = make(map[localProbeKey]streamer.ProbeResult)
	localProbeFlight  singleflight.Group
	// localProbeSem bounds the ffprobe runs, which outlive callers that gave up.
	localProbeSem = make(chan struct{}, 8)
)

// cachedLocalProbe probes a file once for every reader. The probe does not stop
// when the caller does: on a slow mount the next request finds it done instead
// of paying for the same cold reads again. Failures are not remembered.
func cachedLocalProbe(ctx context.Context, path string) (streamer.ProbeResult, error) {
	if err := ctx.Err(); err != nil {
		return streamer.ProbeResult{}, err
	}
	st, err := os.Stat(path)
	if err != nil {
		return streamer.ProbeResult{}, err
	}
	key := localProbeKey{path, st.ModTime().UnixNano(), st.Size()}
	if r, ok := rememberedProbe(key); ok {
		return r, nil
	}
	name := path + "\x00" + strconv.FormatInt(key.mtime, 10) + "\x00" + strconv.FormatInt(key.size, 10)
	probe := localProbeFn
	done := localProbeFlight.DoChan(name, func() (any, error) { return runLocalProbe(probe, key) })
	select {
	case <-ctx.Done():
		return streamer.ProbeResult{}, ctx.Err()
	case res := <-done:
		if res.Err != nil {
			return streamer.ProbeResult{}, res.Err
		}
		return res.Val.(streamer.ProbeResult), nil
	}
}

func runLocalProbe(probe func(context.Context, string) (streamer.ProbeResult, error), key localProbeKey) (any, error) {
	if r, ok := rememberedProbe(key); ok { // finished between the lookup and the flight
		return r, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), localProbeLimit)
	defer cancel()
	select {
	case localProbeSem <- struct{}{}:
		defer func() { <-localProbeSem }()
	case <-ctx.Done():
		return streamer.ProbeResult{}, ctx.Err()
	}
	r, err := probe(ctx, key.path)
	if err == nil && r.Container == "" && r.VideoCodec == "" && len(r.Audio) == 0 {
		err = errEmptyProbe // ffprobe prints "{}" for a file it could not read
	}
	if err != nil {
		return streamer.ProbeResult{}, err
	}
	localProbeCacheMu.Lock()
	defer localProbeCacheMu.Unlock()
	if len(localProbeCache) >= localProbeCacheMax {
		localProbeCache = make(map[localProbeKey]streamer.ProbeResult)
	}
	localProbeCache[key] = r
	return r, nil
}

func rememberedProbe(key localProbeKey) (streamer.ProbeResult, bool) {
	localProbeCacheMu.Lock()
	defer localProbeCacheMu.Unlock()
	r, ok := localProbeCache[key]
	return r, ok
}
