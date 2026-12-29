package publicationrequest

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/publicationintent"
)

// A cancellation can be found after Create conflicts. Exercise the same
// production Restage transaction, with the download gone at lock acquisition.
type cancelledLocal struct {
	*publicationintent.Store
	in publicationintent.Intent
}

func (c *cancelledLocal) Create(_ context.Context, in publicationintent.Intent) (publicationintent.Intent, error) {
	c.in = in
	c.in.State = publicationintent.Failed
	return publicationintent.Intent{}, publicationintent.ErrConflict
}
func (c *cancelledLocal) Get(context.Context, string) (publicationintent.Intent, error) {
	return c.in, nil
}

func TestLocalAdmissionRechecksAfterFileLock(t *testing.T) {
	doc, hash, sizes := torrentFixture(t)
	for _, restage := range []bool{false, true} {
		db := dbtest.NewFailRowsDB(t, nil, errors.New("attempted to write a missing source"))
		store, err := publicationintent.NewPostgresStore(db.DB)
		if err != nil {
			t.Fatal(err)
		}
		var journal Intents = store
		if restage {
			journal = &cancelledLocal{Store: store}
		}
		dls := fakeDownloads{1: {ID: 1, UserID: 5, InfoHash: hash.HexString(), FileIndex: 1, FileSize: sizes[1], FilePath: "/bulk/b", Status: downloads.StatusCompleted}}
		svc, err := New(Config{NodeID: "n", Downloads: dls, Metainfo: fakeMetainfo{hash: doc}, Authorizer: authz{}, Intents: journal,
			SourceAllowed: func(context.Context, int64, string) (bool, error) { delete(dls, 1); return true, nil }})
		if err != nil {
			t.Fatal(err)
		}
		_, err = svc.PublishDownload(t.Context(), 5, 1, "acct", "library")
		if !errors.Is(err, ErrNotFound) || db.Execs() != 1 || db.Queries() != 0 {
			t.Errorf("restage=%v: err=%v, lock calls=%d, journal queries=%d", restage, err, db.Execs(), db.Queries())
		}
	}
}

func TestDirectRestageMissingLocal(t *testing.T) {
	db := dbtest.NewFailRowsDBQueries(t, dbtest.QueryResult{Match: "FROM downloads"}, dbtest.QueryResult{Err: errors.New("attempted to write a missing source")})
	store, err := publicationintent.NewPostgresStore(db.DB)
	if err != nil {
		t.Fatal(err)
	}
	in := publicationintent.Intent{ID: "i", OwnerID: 5, State: publicationintent.Failed, SourcePath: localSourcePrefix + strings.Repeat("a", 40) + "/1"}
	s := Service{cfg: Config{Intents: &cancelledLocal{Store: store, in: in}}}
	_, err = s.existingDirect(t.Context(), 5, "i", placement{})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("restage without a completed local download: %v", err)
	}
}

type firstLookupFails struct {
	*cancelledLocal
	err error
}

func (f *firstLookupFails) Get(ctx context.Context, id string) (publicationintent.Intent, error) {
	if err := f.err; err != nil {
		f.err = nil
		return publicationintent.Intent{}, err
	}
	return f.cancelledLocal.Get(ctx, id)
}

func TestDirectRestageLookupFailure(t *testing.T) {
	db := dbtest.NewFailRowsDB(t, nil, errors.New("unexpected restage"))
	store, err := publicationintent.NewPostgresStore(db.DB)
	if err != nil {
		t.Fatal(err)
	}
	failed := errors.New("lookup failed")
	in := publicationintent.Intent{ID: "i", OwnerID: 5, State: publicationintent.Failed, SourcePath: localSourcePrefix + strings.Repeat("a", 40) + "/1"}
	s := Service{cfg: Config{Intents: &firstLookupFails{&cancelledLocal{Store: store, in: in}, failed}}}
	if _, err := s.existingDirect(t.Context(), 5, "i", placement{}); !errors.Is(err, failed) || db.Execs() != 0 {
		t.Fatalf("restaged after failed source lookup: %v, lock calls=%d", err, db.Execs())
	}
}
