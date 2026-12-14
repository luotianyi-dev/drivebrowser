package cache

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"drivebrowser/internal/gdrive"
	"google.golang.org/api/googleapi"
)

type mockUpstream struct {
	mu           sync.Mutex
	root         gdrive.Item
	children     map[string][]gdrive.Item
	items        map[string]gdrive.Item
	childrenErr  map[string]error
	itemErr      map[string]error
	listCalls    map[string]int
	getCalls     map[string]int
	onChildren   func(parentID string)
	downloadFunc func(ctx context.Context, id, byteRange string) (*http.Response, error)
}

func newMockUpstream() *mockUpstream {
	return &mockUpstream{
		root: gdrive.Item{
			ID:       "root",
			Name:     "Root",
			MIMEType: gdrive.FolderMIME,
		},
		children:    make(map[string][]gdrive.Item),
		items:       make(map[string]gdrive.Item),
		childrenErr: make(map[string]error),
		itemErr:     make(map[string]error),
		listCalls:   make(map[string]int),
		getCalls:    make(map[string]int),
	}
}

func (m *mockUpstream) Root() gdrive.Item { return m.root }

func (m *mockUpstream) Children(_ context.Context, parentID, exactName string) ([]gdrive.Item, error) {
	if m.onChildren != nil {
		m.onChildren(parentID)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.listCalls[parentID]++
	if err := m.childrenErr[parentID]; err != nil {
		return nil, err
	}
	var out []gdrive.Item
	for _, it := range m.children[parentID] {
		if !it.Trashed && (exactName == "" || it.Name == exactName) {
			out = append(out, it)
		}
	}
	return out, nil
}

func (m *mockUpstream) Get(_ context.Context, id string) (gdrive.Item, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.getCalls[id]++
	if err := m.itemErr[id]; err != nil {
		return gdrive.Item{}, err
	}
	if it, ok := m.items[id]; ok {
		return it, nil
	}
	return gdrive.Item{}, &googleapi.Error{Code: http.StatusNotFound}
}

func (m *mockUpstream) Download(ctx context.Context, id, byteRange string) (*http.Response, error) {
	if m.downloadFunc != nil {
		return m.downloadFunc(ctx, id, byteRange)
	}
	return nil, errors.New("Unexpected download")
}

func (m *mockUpstream) Export(_ context.Context, _, _ string) (*http.Response, error) {
	return nil, errors.New("Unexpected export")
}

func (m *mockUpstream) listCount(parentID string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.listCalls[parentID]
}

func (m *mockUpstream) getCount(id string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.getCalls[id]
}

func fileItem(id, name string, size int64) gdrive.Item {
	return gdrive.Item{
		ID:           id,
		Name:         name,
		MIMEType:     "application/octet-stream",
		Size:         new(size),
		ModifiedTime: time.Unix(1700000000, 0).UTC(),
	}
}

func folderItem(id, name string) gdrive.Item {
	return gdrive.Item{
		ID:           id,
		Name:         name,
		MIMEType:     gdrive.FolderMIME,
		ModifiedTime: time.Unix(1700000000, 0).UTC(),
	}
}

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Unix(1700000000, 0).UTC()}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func TestMemoryStoreLifecycleAndDefensiveCopies(t *testing.T) {
	clock := newFakeClock()
	store := NewMemoryStoreWithClock(clock.Now)

	buf := []byte("alpha")
	if err := store.Set(t.Context(), "k1", buf, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	buf[0] = 'X'

	got, ok, err := store.Get(t.Context(), "k1")
	if err != nil || !ok || string(got) != "alpha" {
		t.Fatalf("Unexpected Get result: %q, ok=%v, err=%v", got, ok, err)
	}
	got[0] = 'Z'
	got2, ok, _ := store.Get(t.Context(), "k1")
	if !ok || string(got2) != "alpha" {
		t.Fatalf("Mutating returned buffer corrupted store: %q", got2)
	}

	clock.Advance(10 * time.Second)
	if _, ok, err := store.Get(t.Context(), "k1"); err != nil || ok {
		t.Fatalf("Expected key to expire at TTL boundary, ok=%v, err=%v", ok, err)
	}

	if err := store.Set(t.Context(), "k2", []byte("beta"), 0); err != nil {
		t.Fatal(err)
	}
	if err := store.Delete(t.Context(), "k2"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := store.Get(t.Context(), "k2"); ok {
		t.Fatal("Deleted key remained visible")
	}

	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Get(t.Context(), "k2"); !errors.Is(err, ErrClosed) {
		t.Fatalf("Expected ErrClosed after Close, got %v", err)
	}
}

func TestTreeScanAggregationAndRulePruning(t *testing.T) {
	clock := newFakeClock()
	up := newMockUpstream()

	restricted := fileItem("restricted", "nope.bin", 999)
	restricted.Capabilities.CanDownload = new(false)
	nativeDoc := gdrive.Item{
		ID:           "doc1",
		Name:         "Spec",
		MIMEType:     "application/vnd.google-apps.document",
		Size:         new(int64(4096)),
		ModifiedTime: clock.Now(),
	}

	up.children["root"] = []gdrive.Item{
		folderItem("pub", "public"),
		folderItem("empty", "empty"),
		folderItem("masked-dir", "masked"),
		folderItem("priv-dir", "private"),
		fileItem("root-file", "readme.txt", 100),
		fileItem("masked-file", "temp.tmp", 5000),
		restricted,
		nativeDoc,
	}
	up.children["pub"] = []gdrive.Item{
		folderItem("sub", "sub"),
		fileItem("pub-a", "a.bin", 250),
	}
	up.children["sub"] = []gdrive.Item{
		fileItem("sub-b", "b.bin", 650),
		fileItem("sub-priv", "secret.key", 8000),
	}
	up.children["empty"] = nil
	up.children["masked-dir"] = []gdrive.Item{fileItem("m1", "inside.bin", 7777)}
	up.children["priv-dir"] = []gdrive.Item{fileItem("p1", "inside.bin", 8888)}

	noAutoScan := false
	tree := NewTree(t.Context(), up, NewMemoryStoreWithClock(clock.Now), Options{
		TTL:             10 * time.Minute,
		ScanConcurrency: 3,
		Mask:            []string{"masked", "**/*.tmp"},
		Disallow:        []string{"private", "**/*.key"},
		OfficeExport:    true,
		StartScan:       &noAutoScan,
		Now:             clock.Now,
		Jitter:          func(d time.Duration) time.Duration { return d },
	})
	defer tree.Close()

	// Cold miss before scan: root has unscanned visible subfolders, so TotalSize is nil;
	// leaf folder "empty" has no visible subfolders, so its TotalSize is 0 immediately.
	rootBefore, err := tree.Directory(t.Context(), "root", "")
	if err != nil {
		t.Fatal(err)
	}
	if rootBefore.TotalSize != nil {
		t.Fatalf("Expected nil root TotalSize before scan, got %d", *rootBefore.TotalSize)
	}
	emptyBefore, err := tree.Directory(t.Context(), "empty", "empty")
	if err != nil || emptyBefore.TotalSize == nil || *emptyBefore.TotalSize != 0 {
		t.Fatalf("Expected leaf empty folder TotalSize=0 on cold miss, got %v, err=%v", emptyBefore.TotalSize, err)
	}

	if err := tree.ScanOnce(t.Context()); err != nil {
		t.Fatal(err)
	}

	// Masked and disallowed folders must be pruned during background scan.
	if up.listCount("masked-dir") != 0 || up.listCount("priv-dir") != 0 {
		t.Fatalf("Expected masked/disallowed folders to be pruned, got calls masked=%d priv=%d",
			up.listCount("masked-dir"), up.listCount("priv-dir"))
	}

	// Expected visible sizes:
	// sub = 650 (secret.key is disallowed)
	// pub = 250 + 650 = 900
	// empty = 0
	// root = 100 (readme.txt) + 900 (pub) + 0 (empty) + 0 (nativeDoc) = 1000
	rootAfter, err := tree.Directory(t.Context(), "root", "")
	if err != nil {
		t.Fatal(err)
	}
	if rootAfter.TotalSize == nil || *rootAfter.TotalSize != 1000 {
		t.Fatalf("Root TotalSize = %v, want 1000", rootAfter.TotalSize)
	}
	childSizes := make(map[string]*int64)
	for _, c := range rootAfter.Children {
		childSizes[c.Item.ID] = c.TotalSize
	}
	if childSizes["pub"] == nil || *childSizes["pub"] != 900 {
		t.Fatalf("pub child TotalSize = %v, want 900", childSizes["pub"])
	}
	if childSizes["empty"] == nil || *childSizes["empty"] != 0 {
		t.Fatalf("empty child TotalSize = %v, want 0", childSizes["empty"])
	}
	if childSizes["masked-dir"] != nil || childSizes["priv-dir"] != nil {
		t.Fatalf("Pruned folders should not carry aggregated sizes: masked=%v priv=%v",
			childSizes["masked-dir"], childSizes["priv-dir"])
	}

	// Direct access to a masked directory still works via on-demand single-layer fetch.
	maskedDir, err := tree.Directory(t.Context(), "masked-dir", "masked")
	if err != nil || len(maskedDir.Children) != 1 || maskedDir.Children[0].Item.Name != "inside.bin" {
		t.Fatalf("Direct lookup on masked folder failed: %+v, %v", maskedDir, err)
	}
}

func TestTreeIncompleteSubtreeNeverReportsPartialSize(t *testing.T) {
	clock := newFakeClock()
	up := newMockUpstream()
	up.children["root"] = []gdrive.Item{
		folderItem("ok-sub", "ok"),
		folderItem("bad-sub", "bad"),
		fileItem("f1", "top.bin", 100),
	}
	up.children["ok-sub"] = []gdrive.Item{fileItem("f2", "ok.bin", 200)}
	up.childrenErr["bad-sub"] = &googleapi.Error{Code: http.StatusBadGateway}

	noAutoScan := false
	tree := NewTree(t.Context(), up, NewMemoryStoreWithClock(clock.Now), Options{
		TTL:       10 * time.Minute,
		StartScan: &noAutoScan,
		Now:       clock.Now,
		Jitter:    func(d time.Duration) time.Duration { return d },
	})
	defer tree.Close()

	if err := tree.ScanOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	rootDir, err := tree.Directory(t.Context(), "root", "")
	if err != nil {
		t.Fatal(err)
	}
	if rootDir.TotalSize != nil {
		t.Fatalf("Expected root TotalSize to remain nil when visible subfolder failed, got %d", *rootDir.TotalSize)
	}

	// Once bad-sub recovers and is scanned, both root and bad-sub get full sizes;
	// if bad-sub subsequently fails on a later scan, its previous cached size is preserved.
	up.mu.Lock()
	delete(up.childrenErr, "bad-sub")
	up.children["bad-sub"] = []gdrive.Item{fileItem("f3", "bad.bin", 300)}
	up.mu.Unlock()
	clock.Advance(time.Minute)

	if err := tree.ScanOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	rootDir, _ = tree.Directory(t.Context(), "root", "")
	if rootDir.TotalSize == nil || *rootDir.TotalSize != 600 {
		t.Fatalf("Expected root TotalSize=600 after recovery, got %v", rootDir.TotalSize)
	}

	up.mu.Lock()
	up.childrenErr["bad-sub"] = &googleapi.Error{Code: http.StatusServiceUnavailable}
	up.mu.Unlock()
	clock.Advance(time.Minute)

	if err := tree.ScanOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	rootDir, _ = tree.Directory(t.Context(), "root", "")
	if rootDir.TotalSize == nil || *rootDir.TotalSize != 600 {
		t.Fatalf("Expected transient rescan failure to preserve previous TotalSize=600, got %v", rootDir.TotalSize)
	}
}

func TestTreeMergePreventsStaleScanOverwriteAndSizeLoss(t *testing.T) {
	clock := newFakeClock()
	up := newMockUpstream()
	up.children["root"] = []gdrive.Item{
		folderItem("sub", "sub"),
		fileItem("f1", "one.bin", 100),
	}
	up.children["sub"] = []gdrive.Item{
		fileItem("f2", "two.bin", 400),
	}

	noAutoScan := false
	tree := NewTree(t.Context(), up, NewMemoryStoreWithClock(clock.Now), Options{
		TTL:       10 * time.Minute,
		StartScan: &noAutoScan,
		Now:       clock.Now,
		Jitter:    func(d time.Duration) time.Duration { return d },
	})
	defer tree.Close()

	// Race A: Scan samples "sub" at T=0 (400 B), then an on-demand refresh updates "sub" at T=10s
	// adding a 50 B file (450 B), and scan writes back "sub" + "root" afterwards.
	t0 := clock.Now()
	clock.Advance(10 * time.Second)
	t10 := clock.Now()

	tree.upsertSingleLayer(t.Context(), "sub", "sub", true, []gdrive.Item{
		fileItem("f2", "two.bin", 400),
		fileItem("f3", "three.bin", 50),
	}, t10)

	scannedSizes := map[string]*int64{"sub": new(int64(400))}
	mergedSub := tree.upsertScannedDir(t.Context(), "sub", "sub", []gdrive.Item{
		fileItem("f2", "two.bin", 400),
	}, t0, scannedSizes)

	if len(mergedSub.Children) != 2 || mergedSub.TotalSize == nil || *mergedSub.TotalSize != 450 {
		t.Fatalf("Stale scan overwrote fresher single-layer refresh: %+v", mergedSub)
	}

	// Race B: After full scan sets child folder sizes on root, a newer single-layer refresh on root
	// carries over known child folder TotalSize and recomputes root TotalSize.
	scannedSizes["sub"] = mergedSub.TotalSize
	tree.upsertScannedDir(t.Context(), "root", "", up.children["root"], t10, scannedSizes)

	clock.Advance(10 * time.Second)
	t20 := clock.Now()
	updatedRoot := tree.upsertSingleLayer(t.Context(), "root", "", true, []gdrive.Item{
		folderItem("sub", "sub"),
		fileItem("f1", "one.bin", 100),
		fileItem("f4", "four.bin", 25),
	}, t20)
	if updatedRoot.TotalSize == nil || *updatedRoot.TotalSize != 575 {
		t.Fatalf("Single-layer refresh lost child folder TotalSize: got %v, want 575", updatedRoot.TotalSize)
	}
}

func TestTreeStaleWhileRevalidateAndFileRefresh(t *testing.T) {
	clock := newFakeClock()
	up := newMockUpstream()
	up.children["root"] = []gdrive.Item{fileItem("f1", "movie.mkv", 1000)}
	up.items["f1"] = fileItem("f1", "movie.mkv", 2048)

	refreshed := make(chan struct{}, 1)
	var watchRefresh atomic.Bool
	up.onChildren = func(parentID string) {
		if parentID == "root" && watchRefresh.Load() {
			select {
			case refreshed <- struct{}{}:
			default:
			}
		}
	}

	noAutoScan := false
	tree := NewTree(t.Context(), up, NewMemoryStoreWithClock(clock.Now), Options{
		TTL:       5 * time.Minute,
		StartScan: &noAutoScan,
		Now:       clock.Now,
		Jitter:    func(d time.Duration) time.Duration { return d },
	})
	defer tree.Close()

	// Initial cold load.
	dir, err := tree.Directory(t.Context(), "root", "")
	if err != nil || len(dir.Children) != 1 || *dir.TotalSize != 1000 {
		t.Fatalf("Initial load failed: %+v, %v", dir, err)
	}

	// File download metadata refresh updates cached child size and bursts within 5s are deduplicated.
	clock.Advance(time.Second)
	r1 := tree.StartFileRefresh("root", "", "f1")
	res1, ok := r1.Wait(t.Context(), 2*time.Second)
	if !ok || res1.Outcome != RefreshOK || res1.Item.Size == nil || *res1.Item.Size != 2048 {
		t.Fatalf("Expected live file size 2048, got %+v, ok=%v", res1, ok)
	}
	clock.Advance(4 * time.Second)
	r2 := tree.StartFileRefresh("root", "", "f1")
	if res2, ok2 := r2.Wait(t.Context(), 2*time.Second); !ok2 || res2.Outcome != RefreshOK || *res2.Item.Size != 2048 || up.getCount("f1") != 1 {
		t.Fatalf("Expected 5s fresh window to reuse recent metadata at +4s, getCalls=%d", up.getCount("f1"))
	}
	clock.Advance(time.Second)
	r3 := tree.StartFileRefresh("root", "", "f1")
	if res3, ok3 := r3.Wait(t.Context(), 2*time.Second); !ok3 || res3.Outcome != RefreshOK || up.getCount("f1") != 2 {
		t.Fatalf("Expected metadata refresh after 5s window expires, getCalls=%d", up.getCount("f1"))
	}
	dirAfterPatch, _ := tree.Directory(t.Context(), "root", "")
	if dirAfterPatch.TotalSize == nil || *dirAfterPatch.TotalSize != 2048 {
		t.Fatalf("Parent directory TotalSize was not updated by file refresh: %v", dirAfterPatch.TotalSize)
	}

	// Advance past Soft TTL: Directory immediately returns cached data and refreshes asynchronously.
	up.mu.Lock()
	up.children["root"] = []gdrive.Item{
		fileItem("f1", "movie.mkv", 2048),
		fileItem("f2", "extra.srt", 12),
	}
	up.mu.Unlock()
	watchRefresh.Store(true)
	clock.Advance(6 * time.Minute)

	staleDir, err := tree.Directory(t.Context(), "root", "")
	if err != nil || len(staleDir.Children) != 1 {
		t.Fatalf("Expected immediate stale response with 1 child, got %+v, %v", staleDir, err)
	}
	select {
	case <-refreshed:
	case <-time.After(2 * time.Second):
		t.Fatal("Timed out waiting for background SWR refresh")
	}
	// Wait briefly for the in-memory upsert after fetchChildren returns.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		current, _, _ := tree.CachedDirectory(t.Context(), "root")
		if len(current.Children) == 2 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	revalidated, _ := tree.Directory(t.Context(), "root", "")
	if len(revalidated.Children) != 2 || *revalidated.TotalSize != 2060 {
		t.Fatalf("Expected revalidated directory with 2 children and size 2060, got %+v", revalidated)
	}
}

func TestTreeChecksumCachingSkipsTransientErrors(t *testing.T) {
	clock := newFakeClock()
	noAutoScan := false
	tree := NewTree(t.Context(), newMockUpstream(), NewMemoryStoreWithClock(clock.Now), Options{
		TTL:       10 * time.Minute,
		StartScan: &noAutoScan,
		Now:       clock.Now,
	})
	defer tree.Close()

	mtime := time.Unix(1700000100, 500).UTC()
	var calls int
	// First call fails transiently -> must not be cached.
	content, ok := tree.ReadChecksum(t.Context(), "sum1", mtime, func(context.Context) (string, bool, error) {
		calls++
		return "", false, errors.New("Upstream network failure")
	})
	if ok || content != "" || calls != 1 {
		t.Fatalf("Expected transient failure, got ok=%v content=%q calls=%d", ok, content, calls)
	}

	// Second call succeeds -> cached for subsequent reads at same mtime.
	for range 3 {
		content, ok = tree.ReadChecksum(t.Context(), "sum1", mtime, func(context.Context) (string, bool, error) {
			calls++
			return "deadbeef  release.tar.gz", true, nil
		})
		if !ok || content != "deadbeef  release.tar.gz" {
			t.Fatalf("Unexpected checksum read: ok=%v content=%q", ok, content)
		}
	}
	if calls != 2 {
		t.Fatalf("Expected cached checksum to prevent extra loads, got %d calls", calls)
	}

	// Updating mtime invalidates automatically via key rotation.
	newMtime := mtime.Add(time.Second)
	content, ok = tree.ReadChecksum(t.Context(), "sum1", newMtime, func(context.Context) (string, bool, error) {
		calls++
		return "cafebabe  release.tar.gz", true, nil
	})
	if !ok || content != "cafebabe  release.tar.gz" || calls != 3 {
		t.Fatalf("Expected new mtime to fetch fresh checksum, ok=%v content=%q calls=%d", ok, content, calls)
	}
}

func TestExponentialBackoffForFileAndDirectorySWR(t *testing.T) {
	clock := newFakeClock()
	up := newMockUpstream()
	up.children["root"] = []gdrive.Item{fileItem("net-f", "net.bin", 100), fileItem("rl-f", "rl.bin", 100)}

	noAutoScan := false
	tree := NewTree(t.Context(), up, NewMemoryStoreWithClock(clock.Now), Options{
		TTL:       10 * time.Minute,
		StartScan: &noAutoScan,
		Now:       clock.Now,
		Jitter:    func(d time.Duration) time.Duration { return d },
	})
	defer tree.Close()

	if _, err := tree.Directory(t.Context(), "root", ""); err != nil {
		t.Fatal(err)
	}

	// 1. Ordinary network failure curve on file metadata: 5s -> 10s -> 20s -> 40s -> 80s -> 160s -> 300s (capped).
	up.itemErr["net-f"] = errors.New("Upstream connection reset")
	wantNetSteps := []struct {
		dur        time.Duration
		retryAfter int
	}{
		{5 * time.Second, 60},
		{10 * time.Second, 60},
		{20 * time.Second, 60},
		{40 * time.Second, 60},
		{80 * time.Second, 80},
		{160 * time.Second, 160},
		{300 * time.Second, 300},
		{300 * time.Second, 300},
	}
	expectedGets := 0
	for i, step := range wantNetSteps {
		res, ok := tree.StartFileRefresh("root", "", "net-f").Wait(t.Context(), time.Second)
		expectedGets++
		if !ok || res.Outcome != RefreshUnavailable || res.RetryAfter != step.retryAfter || up.getCount("net-f") != expectedGets {
			t.Fatalf("Step %d: got (%+v, calls=%d), want RetryAfter=%d calls=%d",
				i, res, up.getCount("net-f"), step.retryAfter, expectedGets)
		}
		retryAfter := tree.MarkFileDownloadBlocked(t.Context(), "net-f")
		if retryAfter != step.retryAfter {
			t.Fatalf("Step %d MarkFileDownloadBlocked RetryAfter=%d, want %d", i, retryAfter, step.retryAfter)
		}
		// Still blocked 1s before expiry without hitting upstream.
		clock.Advance(step.dur - time.Second)
		if blocked, _ := tree.CheckFileDownloadBlock(t.Context(), "net-f"); !blocked {
			t.Fatalf("Step %d: expected download block to remain active before %v", i, step.dur)
		}
		resMid, _ := tree.StartFileRefresh("root", "", "net-f").Wait(t.Context(), time.Second)
		if resMid.Outcome != RefreshUnavailable || up.getCount("net-f") != expectedGets {
			t.Fatalf("Step %d: expected cooldown to suppress upstream Get", i)
		}
		// Advance past BlockedUntil to allow next probe.
		clock.Advance(time.Second)
		if blocked, _ := tree.CheckFileDownloadBlock(t.Context(), "net-f"); blocked {
			t.Fatalf("Step %d: expected download block to expire at %v", i, step.dur)
		}
	}

	// Recovery immediately resets the backoff state.
	up.mu.Lock()
	delete(up.itemErr, "net-f")
	up.items["net-f"] = fileItem("net-f", "net.bin", 512)
	up.mu.Unlock()
	resOK, ok := tree.StartFileRefresh("root", "", "net-f").Wait(t.Context(), time.Second)
	if !ok || resOK.Outcome != RefreshOK || *resOK.Item.Size != 512 {
		t.Fatalf("Expected probe after cooldown to succeed, got %+v", resOK)
	}
	clock.Advance(6 * time.Second)
	up.mu.Lock()
	up.itemErr["net-f"] = errors.New("Transient failure after reset")
	up.mu.Unlock()
	resReset, _ := tree.StartFileRefresh("root", "", "net-f").Wait(t.Context(), time.Second)
	if resReset.Outcome != RefreshUnavailable {
		t.Fatalf("Expected failure after reset, got %+v", resReset)
	}
	clock.Advance(5 * time.Second)
	if state, exists := tree.getCooldown(t.Context(), fileCooldownKey("net-f")); !exists || clock.Now().Before(state.BlockedUntil) {
		t.Fatalf("Expected reset failure backoff to start back at 5s, got %+v", state)
	}

	// 2. Rate-limit failure curve (403/429): 60s -> 120s -> 240s -> 300s (capped).
	up.mu.Lock()
	up.itemErr["rl-f"] = &googleapi.Error{
		Code:   http.StatusForbidden,
		Errors: []googleapi.ErrorItem{{Reason: "userRateLimitExceeded"}},
	}
	up.mu.Unlock()
	for i, step := range []struct {
		dur        time.Duration
		retryAfter int
	}{
		{60 * time.Second, 60},
		{120 * time.Second, 120},
		{240 * time.Second, 240},
		{300 * time.Second, 300},
	} {
		res, _ := tree.StartFileRefresh("root", "", "rl-f").Wait(t.Context(), time.Second)
		if res.Outcome != RefreshUnavailable || res.RetryAfter != step.retryAfter {
			t.Fatalf("Rate-limit step %d: got %+v, want RetryAfter=%d", i, res, step.retryAfter)
		}
		clock.Advance(step.dur)
	}

	// 3. Background directory SWR refresh also backs off exponentially (60s -> 120s on rate limit)
	// while foreground Directory reads continue serving cached items with zero errors.
	clock.Advance(11 * time.Minute)
	up.mu.Lock()
	up.childrenErr["root"] = &googleapi.Error{Code: http.StatusTooManyRequests}
	beforeDirCalls := up.listCalls["root"]
	up.mu.Unlock()

	if dir, err := tree.Directory(t.Context(), "root", ""); err != nil || len(dir.Children) != 2 {
		t.Fatalf("Expected stale directory to remain available, got %+v, %v", dir, err)
	}
	waitForCondition(t, func() bool {
		state, ok := tree.getCooldown(t.Context(), dirCooldownKey("root"))
		return ok && state.LastDuration == 60*time.Second
	})
	if up.listCount("root") != beforeDirCalls+1 {
		t.Fatalf("Expected 1 SWR attempt, got +%d", up.listCount("root")-beforeDirCalls)
	}

	// Reading again at +30s does not fire another upstream Children call.
	clock.Advance(30 * time.Second)
	_, _ = tree.Directory(t.Context(), "root", "")
	if up.listCount("root") != beforeDirCalls+1 {
		t.Fatalf("Expected SWR backoff to suppress upstream poll during 60s window")
	}

	// At +60s, next stale read triggers a probe that backs off to 120s.
	clock.Advance(30 * time.Second)
	_, _ = tree.Directory(t.Context(), "root", "")
	waitForCondition(t, func() bool {
		state, ok := tree.getCooldown(t.Context(), dirCooldownKey("root"))
		return ok && state.LastDuration == 120*time.Second
	})
}

func waitForCondition(t *testing.T, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("Timed out waiting for async condition")
}
