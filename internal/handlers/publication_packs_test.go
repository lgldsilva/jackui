package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/publicationbatch"
	"github.com/lgldsilva/jackui/internal/publicationdrive"
	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/publicationnodes"
	"github.com/lgldsilva/jackui/internal/publicationrequest"
)

const packTestHash = "abcdefabcdefabcdefabcdefabcdefabcdefabcd"

type fakePacks struct {
	mu    sync.Mutex
	calls []string
	err   error
}

func (f *fakePacks) log(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, s)
}

func (f *fakePacks) Packs(_ context.Context, owner int64, limit int, _ []string) ([]publicationintent.PackSummary, error) {
	f.log(fmt.Sprintf("packs %d %d", owner, limit))
	if f.err != nil {
		return nil, f.err
	}
	return []publicationintent.PackSummary{{PackKey: publicationintent.PackKey{InfoHash: packTestHash, AccountID: "a", LogicalID: "l"},
		Folder: "Pack [abcdefab]", Total: 14140, Running: 1, Waiting: 14000, Verified: 139, TotalBytes: 362 << 30,
		Nodes: []string{"oci-ampere-1"}, RunningIDs: []string{"pub-run", "pub-elsewhere"}}}, nil
}

func (f *fakePacks) PackPage(_ context.Context, owner int64, k publicationintent.PackKey, flt publicationintent.PackFilter, offset, limit int, _ []string) ([]publicationintent.Intent, error) {
	f.log(fmt.Sprintf("page %d %s %s %s %s %d %d", owner, k.InfoHash, k.AccountID, k.LogicalID, flt, offset, limit))
	if !publicationintent.ValidPackFilter(flt) || limit > publicationintent.MaxPackPage {
		return nil, publicationintent.ErrInvalid
	}
	return []publicationintent.Intent{{ID: "pub-1", OwnerID: owner, State: publicationintent.Staged, SourcePath: "swarm/x/1",
		Remote: &publicationintent.RemoteObject{ObjectID: "secret-drive-id"}}}, f.err
}

func (f *fakePacks) FilesOf(_ context.Context, owner int64, hashes, _ []string) ([]publicationintent.FileState, error) {
	f.log(fmt.Sprintf("files %d %d", owner, len(hashes)))
	return []publicationintent.FileState{{AssetID: "torrent:" + packTestHash + ":3", State: publicationintent.Failed, AccountID: "a", LogicalID: "l"}}, f.err
}

func (f *fakePacks) CancelPack(_ context.Context, owner int64, k publicationintent.PackKey) (int64, error) {
	f.log(fmt.Sprintf("cancel %d %s %s %s", owner, k.InfoHash, k.AccountID, k.LogicalID))
	return 7, f.err
}

func (f *fakePacks) RestagePack(_ context.Context, owner int64, k publicationintent.PackKey) (int64, error) {
	f.log(fmt.Sprintf("resume %d %s", owner, k.InfoHash))
	return 3, f.err
}

func (f *fakePacks) ForOwnerStandalone(_ context.Context, owner int64, limit int, _ []string) ([]publicationintent.Intent, error) {
	f.log(fmt.Sprintf("standalone %d %d", owner, limit))
	return []publicationintent.Intent{{ID: "pub-alone", OwnerID: owner}}, nil
}

type fakeThrottles struct{ asked []string }

func (f *fakeThrottles) Throttles(_ context.Context, accounts []string) ([]publicationnodes.Throttle, error) {
	f.asked = accounts
	until := time.Date(2026, 12, 11, 13, 0, 0, 0, time.UTC)
	return []publicationnodes.Throttle{
		{NodeID: "homelab", AccountID: "a", Until: until, Reason: "userRateLimitExceeded"},  // not a node of the pack
		{NodeID: "oci-ampere-1", AccountID: "other", Until: until, Reason: "quotaExceeded"}, // another account
		{NodeID: "oci-ampere-1", AccountID: "a", Until: until.Add(time.Hour), Reason: "dailyLimitExceeded"},
	}, nil
}

func packsRouter(user int64, packs *fakePacks, batches PublicationBatches, seeds PublicationSeeds) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	RegisterPublicationUser(r.Group("/api"), PublicationUserDeps{Publisher: &fakePublisher{}, Intents: &fakeOwnerIntents{},
		Destinations: fakeGranted{}, Packs: packs, Batches: batches, Seeds: seeds, Throttles: &fakeThrottles{},
		Progress: fakeProgress{"pub-run": 1000},
		UserOf:   func(*gin.Context) (int64, bool) { return user, true }})
	return r
}

func TestPackRoutesActForTheCaller(t *testing.T) {
	packs := &fakePacks{}
	r := packsRouter(5, packs, PublicationBatches{}, nil)
	code, body := call(t, r, http.MethodGet, "/api/publication/packs", "")
	var list []map[string]any
	if err := json.Unmarshal([]byte(body), &list); code != http.StatusOK || err != nil || len(list) != 1 {
		t.Fatalf("packs: %d %s", code, body)
	}
	p := list[0]
	if p["total"] != float64(14140) || p["progressBytes"] != float64(1000) || p["folder"] != "Pack [abcdefab]" {
		t.Fatalf("pack view %v", p)
	}
	// Only its account's throttle on one of its nodes.
	if p["throttledNode"] != "oci-ampere-1" || p["throttleReason"] != "dailyLimitExceeded" || p["throttledUntil"] != "2026-12-11T14:00:00Z" {
		t.Fatalf("pack throttle %v", p)
	}
	if _, leaked := p["runningIds"]; leaked || strings.Contains(body, "pub-run") {
		t.Fatalf("pack view leaks intent ids: %s", body)
	}
	code, body = call(t, r, http.MethodGet, "/api/publication/packs/"+strings.ToUpper(packTestHash)+"/intents?accountId=a&logicalId=l&filter=failed&offset=50&limit=25", "")
	if code != http.StatusOK || !strings.Contains(body, `"pub-1"`) || strings.Contains(body, "secret-drive-id") || strings.Contains(body, "swarm/x") {
		t.Fatalf("page: %d %s", code, body)
	}
	if code, body := call(t, r, http.MethodPost, "/api/publication/packs/"+packTestHash+"/cancel", `{"accountId":"a","logicalId":"l"}`); code != http.StatusOK || !strings.Contains(body, `"cancelled":7`) {
		t.Fatalf("cancel: %d %s", code, body)
	}
	// Resuming needs a grant on the destination (fakeGranted: acct/lib-<user>).
	if code, body := call(t, r, http.MethodPost, "/api/publication/packs/"+packTestHash+"/resume", `{"accountId":"a","logicalId":"l"}`); code != http.StatusForbidden {
		t.Fatalf("resume without a grant: %d %s", code, body)
	}
	if code, body := call(t, r, http.MethodPost, "/api/publication/packs/"+packTestHash+"/resume", `{"accountId":"acct","logicalId":"lib-5"}`); code != http.StatusOK || !strings.Contains(body, `"resumed":3`) {
		t.Fatalf("resume: %d %s", code, body)
	}
	if code, body := call(t, r, http.MethodGet, "/api/publication/intents?standalone=1", ""); code != http.StatusOK || !strings.Contains(body, "pub-alone") {
		t.Fatalf("standalone: %d %s", code, body)
	}
	want := []string{"packs 5 200", "page 5 " + packTestHash + " a l failed 50 25", "cancel 5 " + packTestHash + " a l", "resume 5 " + packTestHash, "standalone 5 500"}
	if strings.Join(packs.calls, "|") != strings.Join(want, "|") {
		t.Fatalf("calls %v, want %v", packs.calls, want)
	}
}

func TestPackRoutesRefuseBadRequests(t *testing.T) {
	packs := &fakePacks{}
	r := packsRouter(5, packs, PublicationBatches{}, nil)
	for _, c := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/publication/packs/" + packTestHash + "/intents?offset=-1", ""},
		{http.MethodGet, "/api/publication/packs/" + packTestHash + "/intents?limit=x", ""},
		{http.MethodGet, "/api/publication/packs/" + packTestHash + "/intents?filter=nope", ""},
		{http.MethodGet, "/api/publication/packs/" + packTestHash + "/intents?limit=100000", ""},
		{http.MethodPost, "/api/publication/packs/" + packTestHash + "/cancel", "not json"},
	} {
		if code, body := call(t, r, c.method, c.path, c.body); code != http.StatusBadRequest {
			t.Fatalf("%s %s: %d %s", c.method, c.path, code, body)
		}
	}
	packs.err = publicationintent.ErrInvalid
	if code, _ := call(t, r, http.MethodPost, "/api/publication/packs/zz/cancel", `{"accountId":"a","logicalId":"l"}`); code != http.StatusBadRequest {
		t.Fatalf("invalid key: %d", code)
	}
	packs.err = errors.New("db down")
	for _, path := range []string{"/api/publication/packs", "/api/publication/packs/" + packTestHash + "/intents?accountId=a&logicalId=l"} {
		if code, body := call(t, r, http.MethodGet, path, ""); code != http.StatusInternalServerError || strings.Contains(body, "db down") {
			t.Fatalf("%s: %d %s", path, code, body)
		}
	}
	if code, _ := call(t, r, http.MethodPost, "/api/publication/packs/"+packTestHash+"/resume", `{"accountId":"acct","logicalId":"lib-5"}`); code != http.StatusInternalServerError {
		t.Fatalf("resume db down: %d", code)
	}
	// A grant lookup that fails is a 500 too, never a resume.
	gin.SetMode(gin.TestMode)
	broken := gin.New()
	RegisterPublicationUser(broken.Group("/api"), PublicationUserDeps{Publisher: &fakePublisher{}, Intents: &fakeOwnerIntents{},
		Destinations: failingGrants{}, Packs: &fakePacks{}, UserOf: func(*gin.Context) (int64, bool) { return 5, true }})
	if code, _ := call(t, broken, http.MethodPost, "/api/publication/packs/"+packTestHash+"/resume", `{"accountId":"acct","logicalId":"lib-5"}`); code != http.StatusInternalServerError {
		t.Fatalf("resume with grants down: %d", code)
	}
}

func TestLookupPublishedFiles(t *testing.T) {
	const path = "/api/publication/files/lookup"
	good := `{"infoHashes":["` + packTestHash + `"]}`
	for _, tc := range []struct {
		body string
		err  error
		code int
		want string
	}{
		{good, nil, http.StatusOK, `[{"assetId":"torrent:` + packTestHash + `:3","state":"failed","accountId":"a","logicalId":"l"}]`},
		{`{}`, nil, http.StatusBadRequest, ""},
		{`{"infoHashes":["nope"]}`, nil, http.StatusBadRequest, ""},
		{good, publicationintent.ErrInvalid, http.StatusBadRequest, ""},
		{good, errors.New("db down"), http.StatusInternalServerError, ""},
	} {
		packs := &fakePacks{err: tc.err}
		code, body := call(t, packsRouter(5, packs, PublicationBatches{}, nil), http.MethodPost, path, tc.body)
		if code != tc.code || (tc.want != "" && strings.TrimSpace(body) != tc.want) || strings.Contains(body, "db down") {
			t.Errorf("%s (%v): %d %s", tc.body, tc.err, code, body)
		}
		if tc.code == http.StatusOK && !slices.Equal(packs.calls, []string{"files 5 1"}) {
			t.Errorf("calls %v", packs.calls)
		}
	}
}

type failingGrants struct{}

func (failingGrants) GrantedTo(context.Context, int64) ([]publicationdrive.UserDestination, error) {
	return nil, errors.New("grants down")
}

// fakeBatch is a PreparedBatch that creates n intents, refusing file 1.
type fakeBatch struct {
	key string
	n   int
	err error
}

func (b fakeBatch) Key() string { return b.key }

func (b fakeBatch) Run(_ context.Context, report func(publicationrequest.BatchProgress), each func(publicationintent.Intent)) (publicationrequest.BatchProgress, error) {
	p := publicationrequest.BatchProgress{Total: b.n}
	report(p)
	if b.err != nil {
		return p, b.err
	}
	for i := 0; i < b.n; i++ {
		p.Done++
		if i == 1 {
			p.Failed++
			p.FirstError = publicationrequest.ErrOtherNode
			p.Files = append(p.Files, publicationrequest.FileResult{Index: i, Err: publicationrequest.ErrOtherNode},
				publicationrequest.FileResult{Index: 9, Folder: "Show/Season 01"}, publicationrequest.FileResult{Index: 8, Err: errors.New("pq: secret")})
		} else {
			p.Created++
			if each != nil {
				each(publicationintent.Intent{ID: fmt.Sprintf("pub-d-%d", i)})
			}
		}
		report(p)
	}
	return p, nil
}

func batchRouter(t *testing.T, prepare func(context.Context, int64, publicationrequest.DirectBatchRequest) (PreparedBatch, error), seeds PublicationSeeds) (*gin.Engine, *publicationbatch.Runner) {
	t.Helper()
	runner := publicationbatch.New(context.Background(), publicationbatch.Config{})
	return packsRouter(5, &fakePacks{}, PublicationBatches{Validate: prepare, Runner: runner}, seeds), runner
}

// A batch request is checked synchronously, then runs in the background:
// the 202 names a job its owner polls until it finished, seeding asked for
// every file it created.
func TestBatchRouteRunsTheRequestInTheBackground(t *testing.T) {
	var got publicationrequest.DirectBatchRequest
	seeds := &fakeSeeds{}
	r, runner := batchRouter(t, func(_ context.Context, user int64, req publicationrequest.DirectBatchRequest) (PreparedBatch, error) {
		got = req
		return fakeBatch{key: "k", n: 4}, nil
	}, seeds)
	code, body := call(t, r, http.MethodPost, "/api/publication/direct/batch",
		`{"infoHash":"`+packTestHash+`","all":true,"accountId":"a","logicalId":"l","seed":true,"targetNodeId":"oci-ampere-1","subdir":"Show/Season 02"}`)
	if code != http.StatusAccepted {
		t.Fatalf("batch: %d %s", code, body)
	}
	if !got.All || got.InfoHash != packTestHash || got.Account != "a" || got.Logical != "l" || got.TargetNode != "oci-ampere-1" || got.Subdir != "Show/Season 02" {
		t.Fatalf("prepared %+v", got)
	}
	var job batchView
	if err := json.Unmarshal([]byte(body), &job); err != nil || job.ID == "" {
		t.Fatalf("job %s err=%v", body, err)
	}
	runner.Wait()
	code, body = call(t, r, http.MethodGet, "/api/publication/direct/batch/"+job.ID, "")
	if err := json.Unmarshal([]byte(body), &job); code != http.StatusOK || err != nil || job.Status != publicationbatch.Finished ||
		job.Created != 3 || job.Failed != 1 || job.Total != 4 || job.FirstError != "this file is already being published on another node" {
		t.Fatalf("job: %d %s", code, body)
	}
	wantFiles := []batchFileView{{Index: 1, Status: "failed", Error: job.FirstError},
		{Index: 9, Status: "existing", Folder: "Show/Season 01"}, {Index: 8, Status: "failed", Error: genericBatchError}}
	if !slices.Equal(job.Files, wantFiles) {
		t.Fatalf("files = %+v, want %+v", job.Files, wantFiles)
	}
	if len(seeds.calls) != 3 {
		t.Fatalf("seed calls %v, want one per created file", seeds.calls)
	}
	if code, _ := call(t, r, http.MethodGet, "/api/publication/direct/batch/batch-unknown", ""); code != http.StatusNotFound {
		t.Fatalf("unknown job: %d", code)
	}
}

func TestBatchRouteErrors(t *testing.T) {
	r, runner := batchRouter(t, func(context.Context, int64, publicationrequest.DirectBatchRequest) (PreparedBatch, error) {
		return nil, publicationrequest.ErrNotAllowed
	}, nil)
	if code, body := call(t, r, http.MethodPost, "/api/publication/direct/batch", `{"all":true}`); code != http.StatusForbidden {
		t.Fatalf("no grant: %d %s", code, body)
	}
	if code, _ := call(t, r, http.MethodPost, "/api/publication/direct/batch", `{`); code != http.StatusBadRequest {
		t.Fatalf("bad json: %d", code)
	}
	huge := `{"fileIndices":[` + strings.Repeat("1,", maxBatchBody/2) + `1]}`
	if code, _ := call(t, r, http.MethodPost, "/api/publication/direct/batch", huge); code != http.StatusBadRequest {
		t.Fatalf("oversized body: %d", code)
	}
	runner.Wait()

	// A job that cannot fetch the metainfo is aborted with the route's text.
	r, runner = batchRouter(t, func(context.Context, int64, publicationrequest.DirectBatchRequest) (PreparedBatch, error) {
		return fakeBatch{key: "k", err: publicationrequest.ErrUnavailable}, nil
	}, nil)
	_, body := call(t, r, http.MethodPost, "/api/publication/direct/batch", `{"all":true}`)
	var job batchView
	_ = json.Unmarshal([]byte(body), &job)
	runner.Wait()
	_, body = call(t, r, http.MethodGet, "/api/publication/direct/batch/"+job.ID, "")
	if !strings.Contains(body, `"status":"aborted"`) || !strings.Contains(body, "metadata could not be fetched") {
		t.Fatalf("aborted job: %s", body)
	}

	// The node's limit is a 429.
	block := make(chan struct{})
	runner = publicationbatch.New(context.Background(), publicationbatch.Config{MaxPerOwner: 1})
	r = packsRouter(5, &fakePacks{}, PublicationBatches{Runner: runner, Validate: func(_ context.Context, _ int64, req publicationrequest.DirectBatchRequest) (PreparedBatch, error) {
		return blockingBatch{key: req.InfoHash, block: block}, nil
	}}, nil)
	if code, _ := call(t, r, http.MethodPost, "/api/publication/direct/batch", `{"infoHash":"a","all":true}`); code != http.StatusAccepted {
		t.Fatalf("first: %d", code)
	}
	if code, _ := call(t, r, http.MethodPost, "/api/publication/direct/batch", `{"infoHash":"b","all":true}`); code != http.StatusTooManyRequests {
		t.Fatalf("second: %d", code)
	}
	close(block)
	runner.Wait()
}

type blockingBatch struct {
	key   string
	block chan struct{}
}

func (b blockingBatch) Key() string { return b.key }

func (b blockingBatch) Run(ctx context.Context, _ func(publicationrequest.BatchProgress), _ func(publicationintent.Intent)) (publicationrequest.BatchProgress, error) {
	select {
	case <-b.block:
	case <-ctx.Done():
	}
	return publicationrequest.BatchProgress{}, nil
}

func TestBatchErrorTexts(t *testing.T) {
	ctx := context.Background()
	if got := batchErrorText(ctx, context.Canceled); !strings.Contains(got, "ask again") {
		t.Fatalf("cancelled: %q", got)
	}
	if got := batchErrorText(ctx, errors.New("pq: secret")); got != "publication unavailable" {
		t.Fatalf("internal: %q", got)
	}
	// A first error is turned into its text (and logged) once, however many
	// progress reports carry it.
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(prev)
	var texts errorTexts
	first := errors.New("pq: secret")
	for range 1000 {
		if got := texts.progressOf(ctx, publicationrequest.BatchProgress{Failed: 1, FirstError: first}); got.FirstError != "publication unavailable" {
			t.Fatalf("progress text %q", got.FirstError)
		}
	}
	if n := strings.Count(logs.String(), "publication batch failed"); n != 1 {
		t.Fatalf("logged %d times, want once", n)
	}
	if batchKey("k", true) == batchKey("k", false) {
		t.Fatal("the seed request is not part of the batch key")
	}
	seeds := &fakeSeeds{}
	requestSeedQuietly(ctx, seeds, 5, publicationintent.Intent{ID: "pub-x", SeedRequested: true})
	if len(seeds.calls) != 0 {
		t.Fatal("an already requested seed was asked again")
	}
}
