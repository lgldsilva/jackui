package transfer

import (
	"errors"
	"testing"
)

func TestPlacing(t *testing.T) {
	var none *Job
	none.OnPlace(func() error { return errors.New("never called") })
	if err := none.Placing(); err != nil {
		t.Errorf("nil job: %v", err)
	}
	job := New(1).Start("x", "promote", 1, 1)
	if err := job.Placing(); err != nil {
		t.Errorf("nothing set: %v", err)
	}
	want := errors.New("not recorded")
	job.OnPlace(func() error { return want })
	if err := job.Placing(); !errors.Is(err, want) {
		t.Errorf("err = %v, want %v", err, want)
	}
}
