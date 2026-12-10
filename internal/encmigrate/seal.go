package encmigrate

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/lgldsilva/jackui/internal/atrestfs"
)

// SealFile is the completion half of cache-then-move: it encrypts the
// plaintext file src, which lives OUTSIDE the mount (the piece cache), into ns
// at the mount-relative path rel, then removes src. The container is staged,
// verified against src by SHA-256 and committed before the name becomes
// resolvable, so the mount never holds plaintext or a half-written file.
//
// A container already committed at rel with src's size is a previous attempt
// that crashed before removing src: it is verified and src is dropped. Any
// other existing entry is replaced, since a completed download is authoritative.
// onBytes (nil-safe) receives the plaintext bytes written, as deltas.
func SealFile(ctx context.Context, ns *atrestfs.Namespace, scopeKey []byte, src, rel string, onBytes func(int64)) (int64, error) {
	if ns == nil {
		return 0, errors.New("encmigrate: nil namespace")
	}
	st, err := os.Stat(src)
	if err != nil {
		return 0, err
	}
	if !st.Mode().IsRegular() {
		return 0, fmt.Errorf("encmigrate: %q is not a regular file", src)
	}
	if done, err := alreadySealed(ctx, ns, scopeKey, src, rel, st.Size()); err != nil || done {
		if err != nil {
			return 0, err
		}
		report(onBytes, st.Size())
		return st.Size(), removeUnchanged(src, st)
	}
	var last int64
	progress := func(p Progress) {
		report(onBytes, p.BytesDone-last)
		last = p.BytesDone
	}
	job := sealJob{ns: ns, scopeKey: scopeKey, src: src, rel: rel, size: st.Size(), progress: progress, state: &Progress{}, before: st}
	if err := stageSealed(ctx, job); err != nil {
		return 0, err
	}
	return st.Size(), removeUnchanged(src, st)
}

// alreadySealed reports whether rel already resolves to a container holding
// exactly src's bytes.
func alreadySealed(ctx context.Context, ns *atrestfs.Namespace, scopeKey []byte, src, rel string, size int64) (bool, error) {
	mapped, err := ns.Resolve(rel)
	if err != nil {
		return false, nil // nothing there yet (or a dangling name): seal it
	}
	enc, got, err := isContainer(mapped)
	if err != nil || !enc || got != size {
		return false, nil
	}
	if verifyEqual(ctx, src, mapped, scopeKey) != nil {
		return false, nil
	}
	return true, nil
}

func report(onBytes func(int64), n int64) {
	if onBytes != nil && n > 0 {
		onBytes(n)
	}
}
