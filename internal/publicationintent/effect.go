package publicationintent

import "context"

// EffectAuthorization is carried on the operation context so a provider can
// re-check the principal's authorization immediately before each remote or
// journal mutation (journal write, session initiation, revision pin). The
// per-read wrapper only covers bytes read from the body; a recovery path that
// reads nothing (a status probe of a completed session) would otherwise act
// on an authorization that was revoked while the uploader waited.
type effectAuthorizerKey struct{}

// WithEffectAuthorization returns a context whose AuthorizeEffect calls check.
func WithEffectAuthorization(ctx context.Context, check func(context.Context) error) context.Context {
	return context.WithValue(ctx, effectAuthorizerKey{}, check)
}

// AuthorizeEffect re-validates the operation. nil means the context carries no
// check: the caller is then responsible for its own authorization (direct use,
// tests); the executor always installs one.
func AuthorizeEffect(ctx context.Context) error {
	check, _ := ctx.Value(effectAuthorizerKey{}).(func(context.Context) error)
	if check == nil {
		return nil
	}
	return check(ctx)
}
