package local

import (
	"context"
	"errors"
)

// The mutating MountCrypto methods are not exercised by fakeCrypto's tests;
// they refuse so an accidental call is visible.
var errFakeOp = errors.New("fake crypto: unsupported")

func (f *fakeCrypto) Stat(string) (CryptoEntry, error)                   { return CryptoEntry{}, errFakeOp }
func (f *fakeCrypto) Rename(string, string) error                        { return errFakeOp }
func (f *fakeCrypto) Remove(string) error                                { return errFakeOp }
func (f *fakeCrypto) SealFrom(context.Context, string, SealSource) error { return errFakeOp }
