package transcode

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
)

const (
	tsPacket     = 188
	tsClock      = 90000.0
	tsTolerance  = 0.05 // seconds between a planned and a real keyframe
	tsParamBytes = 2048 // how far into a segment its SPS and PPS may be
)

// errCopyDiverged means the stream does not match the plan the playlist was
// built from: serving it would shift or break playback.
var errCopyDiverged = errors.New("copied stream does not match its segment plan")

func diverged(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{errCopyDiverged}, args...)...)
}

// tsSplitter cuts one continuous MPEG-TS into the plan's segments, checking
// every cut. The cut is made here and not by ffmpeg because its segment muxer
// picks other keyframes after a seek in some versions.
type tsSplitter struct {
	dir    string
	plan   *copyPlan
	seg    int     // segment being written
	offset float64 // added by ffmpeg to every timestamp
	// published runs after a segment is in place and may block to pace ffmpeg.
	published func(seg int) error

	file    *os.File
	out     *bufio.Writer
	held    []byte // tables not written yet: they belong to what follows them
	pat     []byte
	pmt     []byte
	pmtPID  int
	started bool
	params  []byte // first video bytes of the segment, until SPS and PPS are seen
	seeking bool   // still looking for them
}

func (t *tsSplitter) segPath(i int) string {
	return filepath.Join(t.dir, fmt.Sprintf("seg_%05d.ts", i))
}

// run splits r until it ends. The segment being written then stays open: only
// the caller knows whether the end was a real one (finish) or not (discard).
func (t *tsSplitter) run(r io.Reader) error {
	if err := t.open(); err != nil {
		return err
	}
	in := bufio.NewReaderSize(r, tsPacket*512)
	p := make([]byte, tsPacket)
	for {
		if _, err := io.ReadFull(in, p); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return nil
			}
			return err
		}
		if p[0] != 0x47 {
			return diverged("lost packet sync")
		}
		if err := t.packet(p); err != nil {
			return err
		}
	}
}

// finish publishes the last segment, once ffmpeg is known to have ended well.
func (t *tsSplitter) finish() error {
	if !t.started || t.seg != t.plan.segments()-1 {
		return io.ErrUnexpectedEOF
	}
	if t.seeking {
		return diverged("segment %d has no parameter sets", t.seg)
	}
	return t.close()
}

func (t *tsSplitter) discard() {
	if t.file != nil {
		_ = t.file.Close()
		_ = os.Remove(t.file.Name())
		t.file = nil
	}
}

func (t *tsSplitter) open() error {
	// The session directory is never recreated: stop() may have removed it.
	f, err := os.CreateTemp(t.dir, "copy-*.tmp")
	if err != nil {
		return err
	}
	t.file, t.out = f, bufio.NewWriterSize(f, 256<<10)
	return nil
}

func (t *tsSplitter) close() error {
	name := t.file.Name()
	err := errors.Join(t.out.Flush(), t.file.Close())
	t.file = nil
	if err == nil {
		err = os.Rename(name, t.segPath(t.seg))
	}
	if err != nil {
		_ = os.Remove(name)
		return err
	}
	return t.published(t.seg)
}

func (t *tsSplitter) packet(p []byte) error {
	pid := int(p[1]&0x1F)<<8 | int(p[2])
	body, random := tsPayload(p)
	start := p[1]&0x40 != 0
	switch {
	case pid == 0:
		t.pat = append(t.pat[:0], p...)
		if start {
			t.pmtPID = patProgram(body)
		}
	case t.pmtPID != 0 && pid == t.pmtPID:
		t.pmt = append(t.pmt[:0], p...)
	}
	if pid == 0 || pid == 0x11 || (t.pmtPID != 0 && pid == t.pmtPID) {
		t.held = append(t.held, p...)
		return nil
	}
	video := start && len(body) >= 9 && bytes.HasPrefix(body, []byte{0, 0, 1}) && body[3]&0xF0 == 0xE0
	if video {
		if err := t.picture(body, random); err != nil {
			return err
		}
	}
	if !t.started && t.seg > 0 {
		t.held = t.held[:0] // a seek starts early on purpose
		return nil
	}
	if err := t.parameters(pid, body, video); err != nil {
		return err
	}
	if _, err := t.out.Write(t.held); err != nil {
		return err
	}
	t.held = t.held[:0]
	_, err := t.out.Write(p)
	return err
}

// picture checks one video frame against the plan and cuts before it when it is
// the keyframe the next segment starts on.
func (t *tsSplitter) picture(pes []byte, random bool) error {
	at, ok := pesTime(pes)
	if !ok {
		return diverged("frame with a missing or negative timestamp")
	}
	at -= t.offset
	if t.seeking {
		return diverged("segment %d has no parameter sets", t.seg)
	}
	if !t.started {
		return t.begin(at, random)
	}
	if t.seg+1 >= t.plan.segments() {
		return nil
	}
	next := t.plan.startOf(t.seg + 1)
	if random && math.Abs(at-next) <= tsTolerance {
		return t.cut()
	}
	if at > next+tsTolerance {
		return diverged("no keyframe at %.3f", next)
	}
	return nil
}

// begin looks for the keyframe the first segment of this run starts on.
func (t *tsSplitter) begin(at float64, random bool) error {
	want := t.plan.startOf(t.seg)
	switch {
	case random && math.Abs(at-want) <= tsTolerance:
		t.started = true
		t.expectParams()
		return nil
	case t.seg > 0 && at < want:
		return nil
	}
	return diverged("frame at %.3f before the keyframe at %.3f", at, want)
}

func (t *tsSplitter) cut() error {
	if err := t.close(); err != nil {
		return err
	}
	t.seg++
	if err := t.open(); err != nil {
		return err
	}
	t.expectParams()
	return nil
}

// expectParams opens a segment: tables first, then SPS and PPS.
func (t *tsSplitter) expectParams() {
	if len(t.held) == 0 {
		t.held = append(append(t.held, t.pat...), t.pmt...)
	}
	t.params, t.seeking = t.params[:0], true
}

// parameters requires SPS and PPS at the head of every segment: without them a
// player that starts there (a seek) decodes nothing.
func (t *tsSplitter) parameters(pid int, body []byte, video bool) error {
	if !t.seeking || (!video && pid != t.videoPID()) {
		return nil
	}
	t.params = append(t.params, body...)
	if hasNAL(t.params, 7) && hasNAL(t.params, 8) {
		t.seeking = false
	} else if len(t.params) > tsParamBytes {
		return diverged("segment %d has no parameter sets", t.seg)
	}
	return nil
}

// videoPID comes from the PMT ffmpeg writes: the only H.264 stream (type 0x1B).
func (t *tsSplitter) videoPID() int {
	body, _ := tsPayload(t.pmt)
	if len(body) < 13 {
		return -1
	}
	b := body[1+int(body[0])%max(len(body), 1):]
	if len(b) < 12 {
		return -1
	}
	for at := 12 + int(b[10]&0x0F)<<8 + int(b[11]); at+5 <= len(b); at += 5 + int(b[at+3]&0x0F)<<8 + int(b[at+4]) {
		if b[at] == 0x1B {
			return int(b[at+1]&0x1F)<<8 | int(b[at+2])
		}
	}
	return -1
}

// tsPayload returns the packet's payload and its random access flag.
func tsPayload(p []byte) (body []byte, random bool) {
	if len(p) < tsPacket {
		return nil, false
	}
	at := 4
	if p[3]&0x20 != 0 {
		at = 5 + int(p[4])
		random = p[4] > 0 && p[5]&0x40 != 0
	}
	if p[3]&0x10 == 0 || at > len(p) {
		return nil, random
	}
	return p[at:], random
}

// patProgram returns the PID of the first program's PMT.
func patProgram(b []byte) int {
	if len(b) == 0 || len(b) < 1+int(b[0])+12 {
		return 0
	}
	s := b[1+int(b[0]):]
	return int(s[10]&0x1F)<<8 | int(s[11])
}

// pesTime reads the presentation time, refusing one whose decode time went below
// zero: TS keeps 33 bits, so that shows up as 26 hours.
func pesTime(pes []byte) (float64, bool) {
	flags := pes[7] >> 6
	if flags&2 == 0 || len(pes) < 14 {
		return 0, false
	}
	pts := tsStamp(pes[9:14])
	dts := pts
	if flags == 3 {
		if len(pes) < 19 {
			return 0, false
		}
		dts = tsStamp(pes[14:19])
	}
	return float64(pts) / tsClock, pts < 1<<32 && dts < 1<<32
}

func tsStamp(b []byte) uint64 {
	return uint64(b[0]>>1&7)<<30 | uint64(b[1])<<22 | uint64(b[2]>>1)<<15 | uint64(b[3])<<7 | uint64(b[4]>>1)
}

func hasNAL(b []byte, kind byte) bool {
	for i := 0; i+3 < len(b); i++ {
		if b[i] == 0 && b[i+1] == 0 && b[i+2] == 1 && b[i+3]&0x1F == kind {
			return true
		}
	}
	return false
}
