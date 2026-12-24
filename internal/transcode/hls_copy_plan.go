package transcode

import (
	"errors"
	"math"
)

const (
	copySegMin   = float64(hlsSegDur)
	copySegMax   = 12.0 // seconds; x264's default keyframe interval is up to 10.4 s
	copyFirstKey = 0.1
	copyMaxStart = 1.0
	// How far ahead of the player, in media seconds, a copy runs before it waits,
	// and how far past the finished part a request restarts it.
	copyAheadSec   = 120.0
	copyRestartSec = 60.0
)

var errUnsuitableKeyframes = errors.New("keyframes do not fit a segment plan")

// copyPlan cuts a file into segments that start on its own keyframes. Times are
// seconds from the start of the media.
type copyPlan struct {
	starts []float64
	end    float64
}

// planCopy cuts at the first keyframe at least copySegMin after the last cut, or
// at an earlier one when that would make the segment too long.
func planCopy(keys []float64, startTime, duration float64) (*copyPlan, error) {
	if len(keys) == 0 || !(duration > 0) || math.IsInf(duration, 0) || !(math.Abs(startTime) <= copyMaxStart) {
		return nil, errUnsuitableKeyframes
	}
	first := keys[0] - startTime
	if !(math.Abs(first) <= copyFirstKey) {
		return nil, errUnsuitableKeyframes
	}
	p := &copyPlan{starts: []float64{first}, end: duration}
	prev := first
	for _, k := range keys[1:] {
		at := k - startTime
		if !(at > prev) || !p.reach(at, prev) {
			return nil, errUnsuitableKeyframes
		}
		if at-p.lastCut() >= copySegMin {
			p.starts = append(p.starts, at)
		}
		prev = at
	}
	if !(duration > prev) || !p.reach(duration, prev) {
		return nil, errUnsuitableKeyframes
	}
	return p, nil
}

func (p *copyPlan) lastCut() float64 { return p.starts[len(p.starts)-1] }

// reach makes sure the open segment may extend to at, cutting at the previous
// keyframe when it would get too long. False when not even that is enough.
func (p *copyPlan) reach(at, prev float64) bool {
	if at-p.lastCut() > copySegMax && prev > p.lastCut() {
		p.starts = append(p.starts, prev)
	}
	return at-p.lastCut() <= copySegMax
}

func (p *copyPlan) segments() int { return len(p.starts) }

// startOf is where segment i begins; past the last one it is the end.
func (p *copyPlan) startOf(i int) float64 {
	if i >= len(p.starts) {
		return p.end
	}
	return p.starts[max(i, 0)]
}

func (p *copyPlan) durations() []float64 {
	out := make([]float64, len(p.starts))
	for i := range out {
		out[i] = p.startOf(i+1) - p.starts[i]
	}
	out[0] = p.startOf(1)
	return out
}
