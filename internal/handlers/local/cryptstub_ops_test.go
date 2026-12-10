package local

import (
	"context"
	"errors"

	lb "github.com/lgldsilva/jackui/internal/local"
)

var errStubOp = errors.New("crypt stub: unsupported")

func (s *cryptStub) Stat(string) (lb.CryptoEntry, error)                   { return lb.CryptoEntry{}, errStubOp }
func (s *cryptStub) Rename(string, string) error                           { return errStubOp }
func (s *cryptStub) Remove(string) error                                   { return errStubOp }
func (s *cryptStub) SealFrom(context.Context, string, lb.SealSource) error { return errStubOp }
