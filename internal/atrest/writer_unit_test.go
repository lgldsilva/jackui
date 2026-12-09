package atrest

import "testing"

func TestUnitStateAddSpan(t *testing.T) {
	u := &unitState{buf: make([]byte, 32)}
	u.addSpan(span{10, 20})
	u.addSpan(span{0, 5}) // before
	u.addSpan(span{40, 40})
	u.addSpan(span{5, 10}) // adjacent on the left: merges
	if len(u.have) != 1 || u.have[0] != (span{0, 20}) {
		t.Fatalf("spans = %v, want one [0,20)", u.have)
	}
	u.addSpan(span{30, 40}) // after with a gap
	if len(u.have) != 2 || u.have[0] != (span{0, 20}) || u.have[1] != (span{30, 40}) {
		t.Fatalf("spans = %v, want [0,20) [30,40)", u.have)
	}
	u.addSpan(span{18, 32}) // overlaps both and bridges them
	if len(u.have) != 1 || u.have[0] != (span{0, 40}) {
		t.Fatalf("spans = %v, want one [0,40)", u.have)
	}
	u.addSpan(span{5, 5}) // empty span ignored
	if len(u.have) != 1 {
		t.Fatalf("empty span changed state: %v", u.have)
	}
}

func TestUnitStateComplete(t *testing.T) {
	u := &unitState{}
	if !u.complete(0) {
		t.Fatal("zero-length unit must be complete")
	}
	if u.complete(10) {
		t.Fatal("empty unit reported complete")
	}
	u.addSpan(span{0, 5})
	if u.complete(10) {
		t.Fatal("partial unit reported complete")
	}
	u.addSpan(span{5, 10})
	if !u.complete(10) {
		t.Fatal("fully written unit reported incomplete")
	}
	if u.complete(11) {
		t.Fatal("unit complete beyond its length")
	}
}

func TestUnitStateWriteAtCopies(t *testing.T) {
	u := &unitState{buf: make([]byte, 8)}
	u.writeAt([]byte{1, 2, 3}, 2)
	if u.buf[2] != 1 || u.buf[4] != 3 || u.buf[5] != 0 {
		t.Fatalf("buffer = %v", u.buf)
	}
	if len(u.have) != 1 || u.have[0] != (span{2, 5}) {
		t.Fatalf("spans = %v", u.have)
	}
}
