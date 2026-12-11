package main

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/lgldsilva/jackui/internal/publicationbatch"
	"github.com/lgldsilva/jackui/internal/publicationrequest"
)

func TestPublicationBatchesMountsOnlyWithBoth(t *testing.T) {
	runner := publicationbatch.New(context.Background(), publicationbatch.Config{})
	if b := publicationBatches(nil, runner); b.Runner != nil || b.Validate != nil {
		t.Fatal("mounted without a request service")
	}
	svc, err := publicationrequest.New(publicationrequest.Config{})
	if err == nil || svc != nil {
		t.Fatalf("fixture: an empty config must be refused (%v)", err)
	}
	if b := publicationBatches(&publicationrequest.Service{}, nil); b.Runner != nil {
		t.Fatal("mounted without a runner")
	}
	b := publicationBatches(&publicationrequest.Service{}, runner)
	prepared, err := b.Validate(context.Background(), 5, publicationrequest.DirectBatchRequest{All: true})
	if !errors.Is(err, publicationrequest.ErrUnsupported) || prepared != nil {
		t.Fatalf("Prepare = %v, %v; want a nil interface and ErrUnsupported", prepared, err)
	}
}

func TestDriveThrottleMapsDriveErrors(t *testing.T) {
	if _, ok := driveThrottle(errors.New("nope")); ok {
		t.Fatal("a plain error is a throttle")
	}
	if _, ok := driveThrottle(fmt.Errorf("x: %w", context.Canceled)); ok {
		t.Fatal("a cancellation is a throttle")
	}
	if recordThrottle(nil, "node") != nil {
		t.Fatal("a hook without a node store")
	}
}
