package cache

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"drivebrowser/internal/gdrive"
	"github.com/bmatcuk/doublestar/v4"
	"google.golang.org/api/googleapi"
)

const (
	numShards            = 64
	baseFailureBackoff   = 5 * time.Second
	baseRateLimitBackoff = 60 * time.Second
	maxFailureBackoff    = 300 * time.Second
	minCooldownRetainTTL = 2 * time.Minute
	minClientRetryAfter  = 60
	fileFreshWindow      = 5 * time.Second
	upstreamTimeout      = 30 * time.Second
	minRetainTTL         = 24 * time.Hour
)

type Upstream interface {
	Root() gdrive.Item
	Children(ctx context.Context, parentID, exactName string) ([]gdrive.Item, error)
	Get(ctx context.Context, id string) (gdrive.Item, error)
	Download(ctx context.Context, id, byteRange string) (*http.Response, error)
	Export(ctx context.Context, id, format string) (*http.Response, error)
}

type Options struct {
	TTL             time.Duration
	ScanInterval    time.Duration
	ScanConcurrency int
	Mask            []string
	Disallow        []string
	OfficeExport    bool
	StartScan       *bool
	Now             func() time.Time
	Jitter          func(time.Duration) time.Duration
}

type CachedChild struct {
	Item      gdrive.Item `json:"item"`
	TotalSize *int64      `json:"totalSize,omitempty"`
}

type CachedDir struct {
	FolderID      string        `json:"folderId"`
	RelPath       string        `json:"relPath"`
	HasRelPath    bool          `json:"hasRelPath"`
	Children      []CachedChild `json:"children"`
	TotalSize     *int64        `json:"totalSize,omitempty"`
	FetchedAt     time.Time     `json:"fetchedAt"`
	SoftExpiresAt time.Time     `json:"softExpiresAt"`
}

type cachedChecksum struct {
	Valid   bool   `json:"valid"`
	Content string `json:"content,omitempty"`
}

type cooldownState struct {
	BlockedUntil  time.Time     `json:"blockedUntil"`
	LastDuration  time.Duration `json:"lastDuration"`
	BlockDownload bool          `json:"blockDownload,omitempty"`
}

type fetchedList struct {
	items     []gdrive.Item
	fetchedAt time.Time
}

type RefreshOutcome int

const (
	RefreshOK RefreshOutcome = iota
	RefreshNotFound
	RefreshUnavailable
)

type FileRefreshResult struct {
	Outcome    RefreshOutcome
	Item       gdrive.Item
	RetryAfter int
}

type recentFileEntry struct {
	item      gdrive.Item
	fetchedAt time.Time
}

type FileRefresh struct {
	done   chan struct{}
	result FileRefreshResult
}

func newResolvedRefresh(res FileRefreshResult) *FileRefresh {
	ch := make(chan struct{})
	close(ch)
	return &FileRefresh{done: ch, result: res}
}

func (r *FileRefresh) Wait(ctx context.Context, timeout time.Duration) (FileRefreshResult, bool) {
	if r == nil {
		return FileRefreshResult{}, false
	}
	select {
	case <-r.done:
		return r.result, true
	default:
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-r.done:
		return r.result, true
	case <-ctx.Done():
		return FileRefreshResult{}, false
	case <-timer.C:
		return FileRefreshResult{}, false
	}
}

type Tree struct {
	upstream  Upstream
	store     Store
	opts      Options
	retainTTL time.Duration

	baseCtx context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup

	shards [numShards]sync.Mutex

	dirFlights      flightGroup[fetchedList]
	fileFlights     flightGroup[FileRefreshResult]
	checksumFlights flightGroup[cachedChecksum]

	scanMu   sync.Mutex
	scanning atomic.Bool

	cooldownMu    sync.Mutex
	dirRefreshing map[string]bool
	recentFiles   map[string]recentFileEntry
}

func NewTree(parentCtx context.Context, upstream Upstream, store Store, opts Options) *Tree {
	if opts.TTL <= 0 {
		opts.TTL = 10 * time.Minute
	}
	if opts.ScanConcurrency < 1 {
		opts.ScanConcurrency = 4
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Jitter == nil {
		opts.Jitter = defaultJitter
	}
	retain := max(minRetainTTL, 6*opts.TTL, 3*opts.ScanInterval)
	baseCtx, cancel := context.WithCancel(parentCtx)
	t := &Tree{
		upstream:      upstream,
		store:         store,
		opts:          opts,
		retainTTL:     retain,
		baseCtx:       baseCtx,
		cancel:        cancel,
		dirRefreshing: make(map[string]bool),
		recentFiles:   make(map[string]recentFileEntry),
	}
	startScan := true
	if opts.StartScan != nil {
		startScan = *opts.StartScan
	}
	if startScan {
		t.startBackgroundScanner()
	}
	return t
}

func defaultJitter(d time.Duration) time.Duration {
	if d <= 0 {
		return 0
	}
	factor := 0.9 + rand.Float64()*0.2
	return time.Duration(float64(d) * factor)
}

func (t *Tree) Close() error {
	t.cancel()
	t.wg.Wait()
	return t.store.Close()
}

func (t *Tree) Root() gdrive.Item {
	return t.upstream.Root()
}

func (t *Tree) Download(ctx context.Context, id, byteRange string) (*http.Response, error) {
	return t.upstream.Download(ctx, id, byteRange)
}

func (t *Tree) Export(ctx context.Context, id, format string) (*http.Response, error) {
	return t.upstream.Export(ctx, id, format)
}

func (t *Tree) Children(ctx context.Context, parentID, exactName string) ([]gdrive.Item, error) {
	dir, err := t.getOrLoadDirectory(ctx, parentID, "", false)
	if err != nil {
		return nil, err
	}
	items := make([]gdrive.Item, 0, len(dir.Children))
	for _, child := range dir.Children {
		if !child.Item.Trashed && (exactName == "" || child.Item.Name == exactName) {
			items = append(items, child.Item)
		}
	}
	return items, nil
}

func (t *Tree) Directory(ctx context.Context, folderID, relPath string) (CachedDir, error) {
	return t.getOrLoadDirectory(ctx, folderID, relPath, true)
}

// CachedDirectory reads a directory entry strictly from the KV store without
// triggering upstream Google Drive requests.
func (t *Tree) CachedDirectory(ctx context.Context, folderID string) (CachedDir, bool, error) {
	return t.getCachedDir(ctx, folderID)
}

func (t *Tree) getOrLoadDirectory(ctx context.Context, folderID, relPath string, hasRelPath bool) (CachedDir, error) {
	cached, ok, err := t.getCachedDir(ctx, folderID)
	if err != nil {
		return CachedDir{}, err
	}
	now := t.opts.Now()
	if ok {
		if !cached.HasRelPath && hasRelPath {
			cached = t.upgradeRelPath(ctx, folderID, relPath)
		}
		if !now.Before(cached.SoftExpiresAt) {
			t.triggerAsyncDirRefresh(folderID, relPath, hasRelPath)
		}
		return cached, nil
	}

	fetched, err := t.fetchChildren(ctx, folderID)
	if err != nil {
		return CachedDir{}, err
	}
	return t.upsertSingleLayer(ctx, folderID, relPath, hasRelPath, fetched.items, fetched.fetchedAt), nil
}

func (t *Tree) ReadChecksum(ctx context.Context, fileID string, modifiedTime time.Time, loader func(context.Context) (string, bool, error)) (string, bool) {
	key := checksumKey(fileID, modifiedTime)
	if raw, ok, err := t.store.Get(ctx, key); err == nil && ok {
		var cached cachedChecksum
		if json.Unmarshal(raw, &cached) == nil {
			return cached.Content, cached.Valid
		}
	}

	runCtx, cancel := context.WithTimeout(t.baseCtx, upstreamTimeout)
	defer cancel()

	res, err := t.checksumFlights.Do(ctx, runCtx, key, func(c context.Context) (cachedChecksum, error) {
		if raw, ok, err := t.store.Get(c, key); err == nil && ok {
			var cached cachedChecksum
			if json.Unmarshal(raw, &cached) == nil {
				return cached, nil
			}
		}
		content, valid, err := loader(c)
		if err != nil {
			return cachedChecksum{}, err
		}
		entry := cachedChecksum{Valid: valid, Content: content}
		if encoded, err := json.Marshal(entry); err == nil {
			_ = t.store.Set(c, key, encoded, t.retainTTL)
		}
		return entry, nil
	})
	if err != nil {
		return "", false
	}
	return res.Content, res.Valid
}

// CheckFileDownloadBlock reports whether downloads for fileID are currently
// short-circuited due to an active missing-size metadata backoff window.
func (t *Tree) CheckFileDownloadBlock(ctx context.Context, fileID string) (bool, int) {
	state, ok := t.getCooldown(ctx, fileCooldownKey(fileID))
	if !ok || !state.BlockDownload {
		return false, 0
	}
	now := t.opts.Now()
	if !now.Before(state.BlockedUntil) {
		return false, 0
	}
	return true, retryAfterSeconds(now, state.BlockedUntil)
}

// MarkFileDownloadBlocked promotes an existing file metadata backoff (or starts
// a new ordinary failure backoff) so subsequent downloads short-circuit with 503
// before opening upstream media streams until the cooldown expires.
func (t *Tree) MarkFileDownloadBlocked(ctx context.Context, fileID string) int {
	key := fileCooldownKey(fileID)
	mu := t.shard(key)
	mu.Lock()
	defer mu.Unlock()

	now := t.opts.Now()
	state, ok := t.getCooldown(ctx, key)
	if ok && now.Before(state.BlockedUntil) {
		if !state.BlockDownload {
			state.BlockDownload = true
			t.putCooldown(ctx, key, state)
		}
		return retryAfterSeconds(now, state.BlockedUntil)
	}
	state = applyNextBackoff(state, now, false, true)
	t.putCooldown(ctx, key, state)
	return retryAfterSeconds(now, state.BlockedUntil)
}

func (t *Tree) StartFileRefresh(parentID, parentRelPath, fileID string) *FileRefresh {
	now := t.opts.Now()
	if recent, ok := t.getRecentFile(fileID, now); ok {
		return newResolvedRefresh(FileRefreshResult{Outcome: RefreshOK, Item: recent})
	}
	if state, ok := t.getCooldown(t.baseCtx, fileCooldownKey(fileID)); ok && now.Before(state.BlockedUntil) {
		return newResolvedRefresh(FileRefreshResult{
			Outcome:    RefreshUnavailable,
			RetryAfter: retryAfterSeconds(now, state.BlockedUntil),
		})
	}
	if t.baseCtx.Err() != nil {
		return newResolvedRefresh(FileRefreshResult{
			Outcome:    RefreshUnavailable,
			RetryAfter: minClientRetryAfter,
		})
	}

	refresh := &FileRefresh{done: make(chan struct{})}
	t.wg.Add(1)
	go func() {
		defer t.wg.Done()
		defer close(refresh.done)

		runCtx, cancel := context.WithTimeout(t.baseCtx, upstreamTimeout)
		defer cancel()

		res, _ := t.fileFlights.Do(runCtx, runCtx, fileID, func(c context.Context) (FileRefreshResult, error) {
			checkNow := t.opts.Now()
			if recent, ok := t.getRecentFile(fileID, checkNow); ok {
				return FileRefreshResult{Outcome: RefreshOK, Item: recent}, nil
			}
			cKey := fileCooldownKey(fileID)
			if state, ok := t.getCooldown(c, cKey); ok && checkNow.Before(state.BlockedUntil) {
				return FileRefreshResult{
					Outcome:    RefreshUnavailable,
					RetryAfter: retryAfterSeconds(checkNow, state.BlockedUntil),
				}, nil
			}

			item, err := t.upstream.Get(c, fileID)
			fetchedAt := t.opts.Now()
			if err != nil {
				if isNotFoundError(err) {
					t.clearCooldown(c, cKey)
					t.removeChild(c, parentID, parentRelPath, fileID)
					return FileRefreshResult{Outcome: RefreshNotFound}, nil
				}
				state := t.recordCooldownFailure(c, cKey, isFileGetRateLimited(err), false)
				return FileRefreshResult{
					Outcome:    RefreshUnavailable,
					RetryAfter: retryAfterSeconds(fetchedAt, state.BlockedUntil),
				}, nil
			}

			t.clearCooldown(c, cKey)
			t.patchChild(c, parentID, parentRelPath, true, item, fetchedAt)
			if item.Trashed {
				return FileRefreshResult{Outcome: RefreshNotFound}, nil
			}
			t.recordRecentFile(fileID, recentFileEntry{item: item, fetchedAt: fetchedAt})
			return FileRefreshResult{Outcome: RefreshOK, Item: item}, nil
		})
		refresh.result = res
	}()
	return refresh
}

// isFileGetRateLimited treats HTTP 429 and HTTP 403 on single-item refreshes
// for already-listed items as upstream rate/quota limits.
func isFileGetRateLimited(err error) bool {
	if gdrive.IsRateLimitError(err) {
		return true
	}
	var apiErr *googleapi.Error
	return errors.As(err, &apiErr) && apiErr.Code == http.StatusForbidden
}

func nextBackoffDuration(last time.Duration, rateLimited bool) time.Duration {
	var next time.Duration
	if last <= 0 {
		if rateLimited {
			next = baseRateLimitBackoff
		} else {
			next = baseFailureBackoff
		}
	} else {
		next = last * 2
		if rateLimited && next < baseRateLimitBackoff {
			next = baseRateLimitBackoff
		}
	}
	if next > maxFailureBackoff {
		next = maxFailureBackoff
	}
	return next
}

func applyNextBackoff(prev cooldownState, now time.Time, rateLimited, blockDownload bool) cooldownState {
	d := nextBackoffDuration(prev.LastDuration, rateLimited)
	return cooldownState{
		BlockedUntil:  now.Add(d),
		LastDuration:  d,
		BlockDownload: prev.BlockDownload || blockDownload,
	}
}

func retryAfterSeconds(now, blockedUntil time.Time) int {
	rem := 0
	if blockedUntil.After(now) {
		rem = int((blockedUntil.Sub(now) + time.Second - 1) / time.Second)
	}
	return max(minClientRetryAfter, rem)
}

func (t *Tree) getCooldown(ctx context.Context, key string) (cooldownState, bool) {
	raw, ok, err := t.store.Get(ctx, key)
	if err != nil || !ok {
		return cooldownState{}, false
	}
	var state cooldownState
	if json.Unmarshal(raw, &state) != nil {
		return cooldownState{}, false
	}
	return state, true
}

func (t *Tree) putCooldown(ctx context.Context, key string, state cooldownState) {
	raw, err := json.Marshal(state)
	if err != nil {
		return
	}
	retain := max(2*state.LastDuration, minCooldownRetainTTL)
	_ = t.store.Set(ctx, key, raw, retain)
}

func (t *Tree) recordCooldownFailure(ctx context.Context, key string, rateLimited, blockDownload bool) cooldownState {
	mu := t.shard(key)
	mu.Lock()
	defer mu.Unlock()

	now := t.opts.Now()
	prev, _ := t.getCooldown(ctx, key)
	if now.Before(prev.BlockedUntil) {
		if blockDownload && !prev.BlockDownload {
			prev.BlockDownload = true
			t.putCooldown(ctx, key, prev)
		}
		return prev
	}
	next := applyNextBackoff(prev, now, rateLimited, blockDownload)
	t.putCooldown(ctx, key, next)
	return next
}

func (t *Tree) clearCooldown(ctx context.Context, key string) {
	mu := t.shard(key)
	mu.Lock()
	defer mu.Unlock()
	_ = t.store.Delete(ctx, key)
}

func (t *Tree) startBackgroundScanner() {
	t.wg.Add(1)
	go func() {
		defer t.wg.Done()
		t.tryScan(t.baseCtx)
		if t.opts.ScanInterval <= 0 {
			return
		}
		ticker := time.NewTicker(t.opts.ScanInterval)
		defer ticker.Stop()
		for {
			select {
			case <-t.baseCtx.Done():
				return
			case <-ticker.C:
				t.tryScan(t.baseCtx)
			}
		}
	}()
}

func (t *Tree) tryScan(ctx context.Context) {
	if !t.scanning.CompareAndSwap(false, true) {
		return
	}
	defer t.scanning.Store(false)
	_ = t.ScanOnce(ctx)
}

type folderTarget struct {
	id      string
	relPath string
}

type scannedNode struct {
	id        string
	relPath   string
	children  []gdrive.Item
	fetchedAt time.Time
	fromOld   *CachedDir
	failed    bool
}

// ScanOnce traverses reachable visible directories from the root folder using
// bounded concurrency and aggregates bottom-up folder sizes.
func (t *Tree) ScanOnce(ctx context.Context) error {
	t.scanMu.Lock()
	defer t.scanMu.Unlock()

	root := t.upstream.Root()
	frontier := []folderTarget{{id: root.ID, relPath: ""}}
	visited := map[string]bool{root.ID: true}
	nodes := make(map[string]*scannedNode, 64)
	order := make([]*scannedNode, 0, 64)
	sem := make(chan struct{}, t.opts.ScanConcurrency)

	for len(frontier) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		levelResults := make([]scannedNode, len(frontier))
		var levelWG sync.WaitGroup
		for i, target := range frontier {
			levelWG.Add(1)
			go func(idx int, tgt folderTarget) {
				defer levelWG.Done()
				select {
				case sem <- struct{}{}:
					defer func() { <-sem }()
				case <-ctx.Done():
					levelResults[idx] = scannedNode{id: tgt.id, relPath: tgt.relPath, failed: true}
					return
				}
				fetched, err := t.fetchChildren(ctx, tgt.id)
				if err != nil {
					if ctx.Err() == nil {
						slog.Warn("Could not scan Google Drive folder", "folder_id", tgt.id, "error", err)
					}
					node := scannedNode{id: tgt.id, relPath: tgt.relPath, failed: true}
					if old, ok, _ := t.getCachedDir(ctx, tgt.id); ok {
						node.fromOld = &old
					}
					levelResults[idx] = node
					return
				}
				levelResults[idx] = scannedNode{
					id:        tgt.id,
					relPath:   tgt.relPath,
					children:  fetched.items,
					fetchedAt: fetched.fetchedAt,
				}
			}(i, target)
		}
		levelWG.Wait()
		if err := ctx.Err(); err != nil {
			return err
		}

		var nextFrontier []folderTarget
		for i := range levelResults {
			node := &levelResults[i]
			nodes[node.id] = node
			order = append(order, node)
			if node.failed {
				continue
			}
			for _, child := range node.children {
				if child.Trashed || !isAddressable(child.Name) || child.MIMEType != gdrive.FolderMIME {
					continue
				}
				childPath := joinRelPath(node.relPath, child.Name)
				if matchesGlob(t.opts.Disallow, childPath) || matchesGlob(t.opts.Mask, childPath) {
					continue
				}
				if !visited[child.ID] {
					visited[child.ID] = true
					nextFrontier = append(nextFrontier, folderTarget{id: child.ID, relPath: childPath})
				}
			}
		}
		frontier = nextFrontier
	}

	sizes := make(map[string]*int64, len(nodes))
	computed := make(map[string]bool, len(nodes))
	visiting := make(map[string]bool, len(nodes))

	var compute func(id, relPath string) *int64
	compute = func(id, relPath string) *int64 {
		if computed[id] {
			return sizes[id]
		}
		if visiting[id] {
			return nil
		}
		node, ok := nodes[id]
		if !ok {
			return nil
		}
		if node.failed {
			var fallback *int64
			if node.fromOld != nil {
				fallback = cloneSize(node.fromOld.TotalSize)
			}
			sizes[id] = fallback
			computed[id] = true
			return fallback
		}

		visiting[id] = true
		var total int64
		complete := true
		for _, item := range node.children {
			if item.Trashed || !isAddressable(item.Name) {
				continue
			}
			childPath := joinRelPath(relPath, item.Name)
			if matchesGlob(t.opts.Disallow, childPath) || matchesGlob(t.opts.Mask, childPath) {
				continue
			}
			if item.MIMEType == gdrive.FolderMIME {
				sub := compute(item.ID, childPath)
				if sub == nil {
					complete = false
				} else {
					total += *sub
				}
				continue
			}
			if !t.isCountedFile(item) {
				continue
			}
			if item.Size != nil && *item.Size > 0 {
				total += *item.Size
			}
		}
		delete(visiting, id)

		var res *int64
		if complete {
			res = cloneSize(&total)
		}
		sizes[id] = res
		computed[id] = true
		return res
	}

	for _, node := range order {
		compute(node.id, node.relPath)
	}

	for i := len(order) - 1; i >= 0; i-- {
		node := order[i]
		if err := ctx.Err(); err != nil {
			return err
		}
		if node.failed {
			continue
		}
		merged := t.upsertScannedDir(ctx, node.id, node.relPath, node.children, node.fetchedAt, sizes)
		sizes[node.id] = cloneSize(merged.TotalSize)
	}
	return nil
}

func (t *Tree) fetchChildren(ctx context.Context, folderID string) (fetchedList, error) {
	runCtx, cancel := context.WithTimeout(t.baseCtx, upstreamTimeout)
	defer cancel()
	return t.dirFlights.Do(ctx, runCtx, folderID, func(c context.Context) (fetchedList, error) {
		items, err := t.upstream.Children(c, folderID, "")
		if err != nil {
			return fetchedList{}, err
		}
		return fetchedList{items: items, fetchedAt: t.opts.Now()}, nil
	})
}

func (t *Tree) triggerAsyncDirRefresh(folderID, relPath string, hasRelPath bool) {
	if t.baseCtx.Err() != nil {
		return
	}
	now := t.opts.Now()
	cKey := dirCooldownKey(folderID)
	if state, ok := t.getCooldown(t.baseCtx, cKey); ok && now.Before(state.BlockedUntil) {
		return
	}
	if !t.tryBeginDirRefresh(folderID) {
		return
	}
	t.wg.Add(1)
	go func() {
		defer t.wg.Done()
		defer t.endDirRefresh(folderID)

		runCtx, cancel := context.WithTimeout(t.baseCtx, upstreamTimeout)
		defer cancel()

		fetched, err := t.fetchChildren(runCtx, folderID)
		if err != nil {
			if isNotFoundError(err) {
				t.clearCooldown(runCtx, cKey)
				mu := t.shard(folderID)
				mu.Lock()
				_ = t.store.Delete(runCtx, dirKey(folderID))
				mu.Unlock()
				return
			}
			t.recordCooldownFailure(runCtx, cKey, gdrive.IsRateLimitError(err), false)
			return
		}
		t.clearCooldown(runCtx, cKey)
		t.upsertSingleLayer(runCtx, folderID, relPath, hasRelPath, fetched.items, fetched.fetchedAt)
	}()
}

func (t *Tree) tryBeginDirRefresh(folderID string) bool {
	t.cooldownMu.Lock()
	defer t.cooldownMu.Unlock()
	if t.dirRefreshing[folderID] {
		return false
	}
	t.dirRefreshing[folderID] = true
	return true
}

func (t *Tree) endDirRefresh(folderID string) {
	t.cooldownMu.Lock()
	defer t.cooldownMu.Unlock()
	delete(t.dirRefreshing, folderID)
}

func (t *Tree) getRecentFile(fileID string, now time.Time) (gdrive.Item, bool) {
	t.cooldownMu.Lock()
	defer t.cooldownMu.Unlock()
	entry, ok := t.recentFiles[fileID]
	if !ok || !now.Before(entry.fetchedAt.Add(fileFreshWindow)) || entry.item.Trashed {
		return gdrive.Item{}, false
	}
	return entry.item, true
}

func (t *Tree) recordRecentFile(fileID string, entry recentFileEntry) {
	t.cooldownMu.Lock()
	defer t.cooldownMu.Unlock()
	if len(t.recentFiles) > 1024 {
		cutoff := entry.fetchedAt.Add(-fileFreshWindow * 2)
		for k, v := range t.recentFiles {
			if v.fetchedAt.Before(cutoff) {
				delete(t.recentFiles, k)
			}
		}
	}
	t.recentFiles[fileID] = entry
}

func (t *Tree) upgradeRelPath(ctx context.Context, folderID, relPath string) CachedDir {
	mu := t.shard(folderID)
	mu.Lock()
	defer mu.Unlock()

	existing, ok, err := t.getCachedDir(ctx, folderID)
	if err != nil || !ok {
		return existing
	}
	if existing.HasRelPath {
		return existing
	}
	existing.RelPath = relPath
	existing.HasRelPath = true
	existing.TotalSize = t.recomputeDirTotalSize(existing.RelPath, true, existing.Children)
	_ = t.putCachedDir(ctx, existing)
	return existing
}

func (t *Tree) upsertSingleLayer(ctx context.Context, folderID, relPath string, hasRelPath bool, items []gdrive.Item, fetchedAt time.Time) CachedDir {
	t.clearCooldown(ctx, dirCooldownKey(folderID))

	mu := t.shard(folderID)
	mu.Lock()
	defer mu.Unlock()

	existing, hasExisting, _ := t.getCachedDir(ctx, folderID)
	if hasExisting && existing.FetchedAt.After(fetchedAt) {
		if !existing.HasRelPath && hasRelPath {
			existing.RelPath = relPath
			existing.HasRelPath = true
			existing.TotalSize = t.recomputeDirTotalSize(existing.RelPath, true, existing.Children)
			_ = t.putCachedDir(ctx, existing)
		}
		return existing
	}

	var oldSizes map[string]*int64
	if hasExisting {
		oldSizes = childFolderSizes(existing.Children)
		if !hasRelPath && existing.HasRelPath {
			relPath = existing.RelPath
			hasRelPath = true
		}
	}

	children := make([]CachedChild, 0, len(items))
	for _, item := range items {
		if item.Trashed {
			continue
		}
		var childSize *int64
		if item.MIMEType == gdrive.FolderMIME && oldSizes != nil {
			childSize = cloneSize(oldSizes[item.ID])
		}
		children = append(children, CachedChild{Item: item, TotalSize: childSize})
	}

	updated := CachedDir{
		FolderID:      folderID,
		RelPath:       relPath,
		HasRelPath:    hasRelPath,
		Children:      children,
		TotalSize:     t.recomputeDirTotalSize(relPath, hasRelPath, children),
		FetchedAt:     fetchedAt,
		SoftExpiresAt: t.nextSoftExpiry(),
	}
	_ = t.putCachedDir(ctx, updated)
	return updated
}

func (t *Tree) upsertScannedDir(ctx context.Context, folderID, relPath string, items []gdrive.Item, fetchedAt time.Time, scannedSizes map[string]*int64) CachedDir {
	t.clearCooldown(ctx, dirCooldownKey(folderID))

	mu := t.shard(folderID)
	mu.Lock()
	defer mu.Unlock()

	existing, hasExisting, _ := t.getCachedDir(ctx, folderID)
	if hasExisting && existing.FetchedAt.After(fetchedAt) {
		for i := range existing.Children {
			if existing.Children[i].Item.MIMEType == gdrive.FolderMIME {
				if sz, ok := scannedSizes[existing.Children[i].Item.ID]; ok && sz != nil {
					existing.Children[i].TotalSize = cloneSize(sz)
				}
			}
		}
		existing.RelPath = relPath
		existing.HasRelPath = true
		existing.TotalSize = t.recomputeDirTotalSize(relPath, true, existing.Children)
		_ = t.putCachedDir(ctx, existing)
		return existing
	}

	var oldSizes map[string]*int64
	if hasExisting {
		oldSizes = childFolderSizes(existing.Children)
	}

	children := make([]CachedChild, 0, len(items))
	for _, item := range items {
		if item.Trashed {
			continue
		}
		var childSize *int64
		if item.MIMEType == gdrive.FolderMIME {
			if sz, ok := scannedSizes[item.ID]; ok && sz != nil {
				childSize = cloneSize(sz)
			} else if oldSizes != nil {
				childSize = cloneSize(oldSizes[item.ID])
			}
		}
		children = append(children, CachedChild{Item: item, TotalSize: childSize})
	}

	updated := CachedDir{
		FolderID:      folderID,
		RelPath:       relPath,
		HasRelPath:    true,
		Children:      children,
		TotalSize:     t.recomputeDirTotalSize(relPath, true, children),
		FetchedAt:     fetchedAt,
		SoftExpiresAt: t.nextSoftExpiry(),
	}
	_ = t.putCachedDir(ctx, updated)
	return updated
}

func (t *Tree) patchChild(ctx context.Context, parentID, parentRelPath string, hasRelPath bool, fresh gdrive.Item, fetchedAt time.Time) {
	if parentID == "" {
		return
	}
	mu := t.shard(parentID)
	mu.Lock()
	defer mu.Unlock()

	existing, ok, err := t.getCachedDir(ctx, parentID)
	if err != nil || !ok {
		return
	}
	if !existing.HasRelPath && hasRelPath {
		existing.RelPath = parentRelPath
		existing.HasRelPath = true
	}
	if existing.FetchedAt.After(fetchedAt) {
		return
	}

	changed := false
	if fresh.Trashed {
		filtered := existing.Children[:0]
		for _, child := range existing.Children {
			if child.Item.ID == fresh.ID {
				changed = true
				continue
			}
			filtered = append(filtered, child)
		}
		existing.Children = filtered
	} else {
		for i := range existing.Children {
			if existing.Children[i].Item.ID == fresh.ID {
				existing.Children[i].Item = fresh
				changed = true
				break
			}
		}
	}
	if !changed {
		return
	}
	existing.TotalSize = t.recomputeDirTotalSize(existing.RelPath, existing.HasRelPath, existing.Children)
	_ = t.putCachedDir(ctx, existing)
}

func (t *Tree) removeChild(ctx context.Context, parentID, parentRelPath, fileID string) {
	t.patchChild(ctx, parentID, parentRelPath, true, gdrive.Item{ID: fileID, Trashed: true}, t.opts.Now())
}

// recomputeDirTotalSize aggregates visible non-masked, non-disallowed file sizes.
// Google Workspace native documents contribute 0 bytes because their exported
// Office streams have no fixed byte size. If any visible child folder lacks a
// known TotalSize, nil is returned rather than reporting an incomplete total.
func (t *Tree) recomputeDirTotalSize(relPath string, hasRelPath bool, children []CachedChild) *int64 {
	if !hasRelPath {
		return nil
	}
	var sum int64
	for _, child := range children {
		item := child.Item
		if item.Trashed || !isAddressable(item.Name) {
			continue
		}
		childPath := joinRelPath(relPath, item.Name)
		if matchesGlob(t.opts.Disallow, childPath) || matchesGlob(t.opts.Mask, childPath) {
			continue
		}
		if item.MIMEType == gdrive.FolderMIME {
			if child.TotalSize == nil {
				return nil
			}
			sum += *child.TotalSize
			continue
		}
		if !t.isCountedFile(item) {
			continue
		}
		if item.Size != nil && *item.Size > 0 {
			sum += *item.Size
		}
	}
	return &sum
}

func (t *Tree) isCountedFile(item gdrive.Item) bool {
	if canDownload := item.Capabilities.CanDownload; canDownload != nil && !*canDownload {
		return false
	}
	if strings.HasPrefix(item.MIMEType, "application/vnd.google-apps.") {
		return false
	}
	return true
}

func (t *Tree) nextSoftExpiry() time.Time {
	d := t.opts.Jitter(t.opts.TTL)
	if d <= 0 {
		d = t.opts.TTL
	}
	return t.opts.Now().Add(d)
}

func (t *Tree) getCachedDir(ctx context.Context, folderID string) (CachedDir, bool, error) {
	raw, ok, err := t.store.Get(ctx, dirKey(folderID))
	if err != nil || !ok {
		return CachedDir{}, false, err
	}
	var dir CachedDir
	if err := json.Unmarshal(raw, &dir); err != nil {
		return CachedDir{}, false, nil
	}
	return dir, true, nil
}

func (t *Tree) putCachedDir(ctx context.Context, dir CachedDir) error {
	raw, err := json.Marshal(dir)
	if err != nil {
		return err
	}
	return t.store.Set(ctx, dirKey(dir.FolderID), raw, t.retainTTL)
}

func (t *Tree) shard(key string) *sync.Mutex {
	var h uint64 = 14695981039346656037
	for i := 0; i < len(key); i++ {
		h ^= uint64(key[i])
		h *= 1099511628211
	}
	return &t.shards[h%numShards]
}

func childFolderSizes(children []CachedChild) map[string]*int64 {
	sizes := make(map[string]*int64)
	for _, c := range children {
		if c.Item.MIMEType == gdrive.FolderMIME && c.TotalSize != nil {
			sizes[c.Item.ID] = cloneSize(c.TotalSize)
		}
	}
	return sizes
}

func cloneSize(v *int64) *int64 {
	if v == nil {
		return nil
	}
	n := *v
	return &n
}

func dirKey(folderID string) string {
	return "dir:" + folderID
}

func dirCooldownKey(folderID string) string {
	return "cooldown:dir:" + folderID
}

func fileCooldownKey(fileID string) string {
	return "cooldown:file:" + fileID
}

func checksumKey(fileID string, modifiedTime time.Time) string {
	return fmt.Sprintf("checksum:%s:%d", fileID, modifiedTime.UTC().UnixNano())
}

func joinRelPath(parent, name string) string {
	if parent == "" {
		return name
	}
	return parent + "/" + name
}

func isAddressable(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsRune(name, 0)
}

func matchesGlob(patterns []string, relPath string) bool {
	for _, pattern := range patterns {
		if doublestar.MatchUnvalidated(pattern, relPath) {
			return true
		}
	}
	return false
}

func isNotFoundError(err error) bool {
	var apiErr *googleapi.Error
	return errors.As(err, &apiErr) && apiErr.Code == http.StatusNotFound
}
