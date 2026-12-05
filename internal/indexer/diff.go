package indexer

import (
	"context"
	"database/sql/driver"
	json "encoding/json/v2"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/synt4xer/proxer/database"
	"github.com/synt4xer/proxer/internal/config"
	"github.com/synt4xer/proxer/internal/domain"
	"github.com/synt4xer/proxer/internal/filelock"
	"github.com/synt4xer/proxer/internal/filesystem"
)

// Refreshed counts what a delta build changed. It is reported by search so the
// caller can see the index move instead of guessing whether it is current.
// Skipped counts skipped files only; IgnoredDirs counts pruned directory roots
// separately.
type Refreshed struct {
	Added           int                   `json:"added"`
	Changed         int                   `json:"changed"`
	Removed         int                   `json:"removed"`
	Skipped         int                   `json:"skipped"`
	IgnoredDirs     int                   `json:"ignored_dirs,omitempty,omitzero"`
	SkippedByReason *domain.SkippedCounts `json:"skipped_by_reason,omitempty"`
}

func (r Refreshed) Empty() bool {
	return r.Added == 0 && r.Changed == 0 && r.Removed == 0 && r.Skipped == 0 && r.IgnoredDirs == 0
}

func (r Refreshed) ToSummary() domain.RefreshSummary {
	return domain.RefreshSummary{
		Added:           r.Added,
		Changed:         r.Changed,
		Removed:         r.Removed,
		Skipped:         r.Skipped,
		IgnoredDirs:     r.IgnoredDirs,
		SkippedByReason: r.SkippedByReason,
	}
}

func (r *Refreshed) recordSkip(reason filesystem.SkipReason) {
	if reason == filesystem.SkipNone {
		return
	}
	if r.SkippedByReason == nil {
		r.SkippedByReason = &domain.SkippedCounts{}
	}
	r.Skipped++
	switch reason {
	case filesystem.SkipIgnoredFile:
		r.SkippedByReason.IgnoredFiles++
	case filesystem.SkipExtension:
		r.SkippedByReason.Extension++
	case filesystem.SkipSensitive:
		r.SkippedByReason.Sensitive++
	case filesystem.SkipMinified:
		r.SkippedByReason.Minified++
	case filesystem.SkipSize:
		r.SkippedByReason.Size++
	}
}

// ChangedFile pairs a changed manifest record with its already-read bytes so
// applying the diff avoids re-reading and re-hashing the file.
type ChangedFile struct {
	Record  database.FileRecord
	Content []byte
	Removed bool
}

// Diff is the work one delta build has to apply. The four buckets are disjoint:
// a file whose size and mtime are unchanged is in none of them, a file whose
// bytes are provably identical is Touched and only its manifest row is
// refreshed, and a file whose hash moved is Changed and gets re-chunked.
type Diff struct {
	Added           []database.FileRecord
	Changed         []ChangedFile
	Touched         []database.FileRecord
	Removed         []string
	Skipped         int
	IgnoredDirs     int
	SkippedByReason *domain.SkippedCounts
}

func (d *Diff) Empty() bool {
	return len(d.Added) == 0 && len(d.Changed) == 0 && len(d.Touched) == 0 && len(d.Removed) == 0
}

func (d *Diff) recordSkip(reason filesystem.SkipReason) {
	if reason == filesystem.SkipNone {
		return
	}
	if d.SkippedByReason == nil {
		d.SkippedByReason = &domain.SkippedCounts{}
	}
	d.Skipped++
	switch reason {
	case filesystem.SkipIgnoredFile:
		d.SkippedByReason.IgnoredFiles++
	case filesystem.SkipExtension:
		d.SkippedByReason.Extension++
	case filesystem.SkipSensitive:
		d.SkippedByReason.Sensitive++
	case filesystem.SkipMinified:
		d.SkippedByReason.Minified++
	case filesystem.SkipSize:
		d.SkippedByReason.Size++
	}
}

func (d *Diff) refreshedBase() Refreshed {
	var counts *domain.SkippedCounts
	if d.SkippedByReason != nil {
		copied := *d.SkippedByReason
		counts = &copied
	}
	return Refreshed{
		Skipped:         d.Skipped,
		IgnoredDirs:     d.IgnoredDirs,
		SkippedByReason: counts,
	}
}

func isInternalDBFile(rel string) bool {
	switch rel {
	case config.DBFile, config.DBFile + "-wal", config.DBFile + "-shm", config.DBFile + "-journal", filelock.LockFilename:
		return true
	}
	return false
}

type walkedFile struct {
	rel     string
	size    int64
	mtimeNS int64
}

type dirTask struct {
	absPath string
	relPath string
	ignore  filesystem.IgnoreState
}

type walkWorkerResult struct {
	files           []walkedFile
	ignoredDirs     int
	skipped         int
	skippedByReason *domain.SkippedCounts
}

func (w *walkWorkerResult) recordSkip(reason filesystem.SkipReason) {
	if reason == filesystem.SkipNone {
		return
	}
	if w.skippedByReason == nil {
		w.skippedByReason = &domain.SkippedCounts{}
	}
	w.skipped++
	switch reason {
	case filesystem.SkipIgnoredFile:
		w.skippedByReason.IgnoredFiles++
	case filesystem.SkipExtension:
		w.skippedByReason.Extension++
	case filesystem.SkipSensitive:
		w.skippedByReason.Sensitive++
	case filesystem.SkipMinified:
		w.skippedByReason.Minified++
	case filesystem.SkipSize:
		w.skippedByReason.Size++
	}
}

func isWithinRealRoot(realRoot, target string) bool {
	rel, err := filepath.Rel(realRoot, target)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func walkProjectTree(rootPath string, opts IndexOptions) ([]walkWorkerResult, error) {
	realRoot, err := filepath.EvalSymlinks(rootPath)
	if err != nil {
		realRoot = ""
	}

	matcher := filesystem.NewIgnoreMatcher(rootPath, opts.IgnoredDirs)

	workers := runtime.GOMAXPROCS(0)
	if workers < 2 {
		workers = 2
	} else if workers > 8 {
		workers = 8
	}

	var (
		mu      sync.Mutex
		cond    = sync.NewCond(&mu)
		queue   = []dirTask{{absPath: rootPath, relPath: "", ignore: matcher.RootState()}}
		pending = 1
		rootErr error
		aborted bool
	)

	results := make([]walkWorkerResult, workers)
	var wg sync.WaitGroup
	wg.Add(workers)

	for i := 0; i < workers; i++ {
		go func(workerID int) {
			defer wg.Done()
			local := &results[workerID]
			var subTasks []dirTask

			for {
				mu.Lock()
				for len(queue) == 0 && pending > 0 && !aborted {
					cond.Wait()
				}
				if aborted || (len(queue) == 0 && pending == 0) {
					mu.Unlock()
					return
				}
				if opts.Ctx != nil && opts.Ctx.Err() != nil {
					aborted = true
					rootErr = opts.Ctx.Err()
					cond.Broadcast()
					mu.Unlock()
					return
				}
				task := queue[len(queue)-1]
				queue = queue[:len(queue)-1]
				mu.Unlock()

				entries, err := os.ReadDir(task.absPath)
				if err != nil {
					if task.relPath == "" {
						mu.Lock()
						rootErr = fmt.Errorf("failed to walk the project root %s: %w", rootPath, err)
						aborted = true
						pending--
						cond.Broadcast()
						mu.Unlock()
						return
					}
					mu.Lock()
					pending--
					if pending == 0 {
						cond.Broadcast()
					}
					mu.Unlock()
					continue
				}

				subTasks = subTasks[:0]
				for _, entry := range entries {
					name := entry.Name()
					rel := name
					if task.relPath != "" {
						rel = task.relPath + "/" + name
					}
					fullPath := filepath.Join(task.absPath, name)

					if entry.IsDir() {
						if task.ignore.IsDirIgnored(rel, name) {
							local.ignoredDirs++
							continue
						}
						subTasks = append(subTasks, dirTask{
							absPath: fullPath,
							relPath: rel,
							ignore:  task.ignore.EnterDir(rel),
						})
						continue
					}

					if isInternalDBFile(rel) {
						continue
					}

					if task.ignore.IsFileIgnored(rel) {
						local.recordSkip(filesystem.SkipIgnoredFile)
						continue
					}

					if ok, reason := filesystem.IsIndexableFileNameWithRules(name, opts.IndexSensitive, opts.CustomExtensions, opts.CustomExactNames); !ok {
						local.recordSkip(reason)
						continue
					}

					var info fs.FileInfo
					if entry.Type()&fs.ModeSymlink != 0 {
						target, lerr := filepath.EvalSymlinks(fullPath)
						if lerr != nil {
							continue
						}
						if realRoot != "" && !isWithinRealRoot(realRoot, target) {
							continue
						}
						info, err = os.Stat(target)
						if err != nil || info.IsDir() {
							continue
						}
					} else {
						info, err = entry.Info()
						if err != nil {
							continue
						}
					}

					if info.Size() > config.MaxFileSize {
						local.recordSkip(filesystem.SkipSize)
						continue
					}

					local.files = append(local.files, walkedFile{
						rel:     rel,
						size:    info.Size(),
						mtimeNS: info.ModTime().UnixNano(),
					})
				}

				mu.Lock()
				pending += len(subTasks) - 1
				if len(subTasks) > 0 {
					queue = append(queue, subTasks...)
					cond.Broadcast()
				} else if pending == 0 {
					cond.Broadcast()
				}
				mu.Unlock()
			}
		}(i)
	}

	wg.Wait()
	if rootErr != nil {
		return nil, rootErr
	}
	return results, nil
}

func mergeSkippedCounts(dst **domain.SkippedCounts, src *domain.SkippedCounts) {
	if src == nil {
		return
	}
	if *dst == nil {
		copied := *src
		*dst = &copied
		return
	}
	(*dst).IgnoredFiles += src.IgnoredFiles
	(*dst).Extension += src.Extension
	(*dst).Sensitive += src.Sensitive
	(*dst).Minified += src.Minified
	(*dst).Size += src.Size
}

// computeDiff walks the tree without opening a write transaction and compares
// what it finds with the manifest. Reading and hashing happen here, before the
// lock is taken, so a file that turns out to be unchanged costs a stat and
// nothing else.
func computeDiff(db *sqlx.DB, rootPath string, opts IndexOptions) (*Diff, error) {
	type manifestResult struct {
		manifest map[string]database.FileRecord
		err      error
	}
	manifestCh := make(chan manifestResult, 1)
	go func() {
		m, err := database.Files(db)
		manifestCh <- manifestResult{manifest: m, err: err}
	}()

	workerResults, walkErr := walkProjectTree(rootPath, opts)
	mres := <-manifestCh
	if walkErr != nil {
		return nil, walkErr
	}
	if mres.err != nil {
		return nil, mres.err
	}

	manifest := mres.manifest
	diff := &Diff{}

	for i := range workerResults {
		wr := &workerResults[i]
		diff.IgnoredDirs += wr.ignoredDirs
		diff.Skipped += wr.skipped
		mergeSkippedCounts(&diff.SkippedByReason, wr.skippedByReason)

		for _, f := range wr.files {
			current := database.FileRecord{Path: f.rel, Size: f.size, MTimeNS: f.mtimeNS}

			stored, known := manifest[f.rel]
			delete(manifest, f.rel)

			if known && stored.Size == current.Size && stored.MTimeNS == current.MTimeNS {
				// The cheap gate says the file has not moved since it was indexed.
				continue
			}

			if !known {
				// A new file needs no hash here: the delta reads it once, when it
				// stores it.
				diff.Added = append(diff.Added, current)
				continue
			}

			fullPath := filepath.Join(rootPath, filepath.FromSlash(f.rel))
			content, err := os.ReadFile(fullPath)
			if err != nil {
				if os.IsNotExist(err) {
					// The file disappeared mid-walk; treating it as a change lets
					// the delta drop rows that describe something no longer there.
					current.Hash = stored.Hash
					diff.Changed = append(diff.Changed, ChangedFile{Record: current, Removed: true})
					continue
				}
				// Any other read failure is reported instead of silently keeping a
				// stale row that the caller would read as current.
				return nil, fmt.Errorf("failed to read %s: %w", f.rel, err)
			}

			current.Hash = ContentHash(content)
			if current.Hash == stored.Hash {
				// Same bytes, new timestamp: only the manifest needs updating.
				diff.Touched = append(diff.Touched, current)
				continue
			}

			diff.Changed = append(diff.Changed, ChangedFile{Record: current, Content: content})
		}
	}

	for rel := range manifest {
		diff.Removed = append(diff.Removed, rel)
	}

	sort.Slice(diff.Added, func(i, j int) bool { return diff.Added[i].Path < diff.Added[j].Path })
	sort.Slice(diff.Changed, func(i, j int) bool { return diff.Changed[i].Record.Path < diff.Changed[j].Record.Path })
	sort.Slice(diff.Touched, func(i, j int) bool { return diff.Touched[i].Path < diff.Touched[j].Path })
	sort.Strings(diff.Removed)

	return diff, nil
}

// applyDiff writes a computed diff in one transaction. An empty diff never
// reaches this function, which is what keeps a no-change refresh free of the
// write lock a concurrent reader would have to queue behind.
func applyDiff(db *sqlx.DB, rootPath string, diff *Diff, opts IndexOptions) (Refreshed, error) {
	var tx *sqlx.Tx
	var err error
	if opts.BusyTimeoutMS > 0 {
		ctx := opts.Ctx
		if ctx == nil {
			ctx = context.Background()
		}
		conn, cerr := db.Connx(ctx)
		if cerr != nil {
			return Refreshed{}, cerr
		}
		defer conn.Close()

		if _, cerr := conn.ExecContext(ctx, fmt.Sprintf("PRAGMA busy_timeout = %d", opts.BusyTimeoutMS)); cerr != nil {
			return Refreshed{}, cerr
		}
		defer func() {
			restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
			defer cancel()
			if _, rerr := conn.ExecContext(restoreCtx, fmt.Sprintf("PRAGMA busy_timeout = %d", database.DefaultBusyTimeoutMS)); rerr != nil {
				_ = conn.Raw(func(any) error { return driver.ErrBadConn })
			}
		}()

		tx, err = conn.BeginTxx(ctx, nil)
	} else {
		tx, err = db.Beginx()
	}
	if err != nil {
		return Refreshed{}, err
	}
	defer tx.Rollback()

	writer, err := database.NewWriter(tx, Chunking())
	if err != nil {
		return Refreshed{}, err
	}

	refreshed := diff.refreshedBase()
	resetPurgeSentinel := opts.IndexSensitive

	for _, rel := range diff.Removed {
		if err := database.Remove(tx, rel); err != nil {
			writer.Close()
			return Refreshed{}, err
		}
		refreshed.Removed++
	}

	for _, entry := range diff.Touched {
		if filesystem.IsSensitivePath(entry.Path) {
			resetPurgeSentinel = true
		}
		if err := writer.StoreManifest(entry); err != nil {
			writer.Close()
			return Refreshed{}, err
		}
	}

	for _, entry := range diff.Added {
		if filesystem.IsSensitivePath(entry.Path) {
			resetPurgeSentinel = true
		}
		stored, skipReason, err := storeCurrentFile(tx, writer, rootPath, entry, nil, true)
		if err != nil {
			writer.Close()
			return Refreshed{}, err
		}
		if stored {
			refreshed.Added++
		} else if skipReason != filesystem.SkipNone {
			refreshed.recordSkip(skipReason)
		}
	}

	for _, changed := range diff.Changed {
		if changed.Removed {
			if err := database.Remove(tx, changed.Record.Path); err != nil {
				writer.Close()
				return Refreshed{}, err
			}
			continue
		}
		if filesystem.IsSensitivePath(changed.Record.Path) {
			resetPurgeSentinel = true
		}
		stored, skipReason, err := storeCurrentFile(tx, writer, rootPath, changed.Record, changed.Content, true)
		if err != nil {
			writer.Close()
			return Refreshed{}, err
		}
		if stored {
			refreshed.Changed++
		} else if skipReason != filesystem.SkipNone {
			refreshed.recordSkip(skipReason)
		}
	}

	if resetPurgeSentinel {
		if err := database.ResetSensitivePurge(tx); err != nil {
			writer.Close()
			return Refreshed{}, err
		}
	}

	if refreshed.Added > 0 || refreshed.Changed > 0 || refreshed.Removed > 0 {
		if err := database.IncrementWritesSinceOptimize(tx); err != nil {
			writer.Close()
			return Refreshed{}, err
		}
	}

	if err := database.SetRootPath(tx, rootPath); err != nil {
		writer.Close()
		return Refreshed{}, err
	}
	skippedJSON := "{}"
	if refreshed.SkippedByReason != nil {
		if b, jerr := json.Marshal(refreshed.SkippedByReason); jerr == nil {
			skippedJSON = string(b)
		}
	}
	if err := database.SetWalkStats(tx, refreshed.IgnoredDirs, skippedJSON); err != nil {
		writer.Close()
		return Refreshed{}, err
	}

	if err := database.StampIndexedAt(tx); err != nil {
		writer.Close()
		return Refreshed{}, err
	}

	if err := writer.Close(); err != nil {
		return Refreshed{}, err
	}

	return refreshed, tx.Commit()
}

// storeCurrentFile reads the file as it is now and stores its chunks plus its
// manifest row. Reading inside the transaction rather than carrying the bytes
// from the walk keeps depth bounded: only the files in the diff are ever in
// memory, and the hash that is stored describes exactly the bytes that were
// chunked. Files whose lines exceed config.MaxLineWidth are recorded in the
// manifest but skipped from chunk storage, returning stored = false.
//
// The size and timestamp come from the walk rather than a second stat. A write
// that lands between the walk and this read leaves the row slightly behind, so
// the next build re-reads the file and finds the same hash; that costs one read
// and never produces a wrong answer.
func storeCurrentFile(tx *sqlx.Tx, writer *database.Writer, rootPath string, entry database.FileRecord, content []byte, replace bool) (bool, filesystem.SkipReason, error) {
	if content == nil {
		path := filepath.Join(rootPath, filepath.FromSlash(entry.Path))

		var err error
		content, err = os.ReadFile(path)
		if err != nil {
			if os.IsNotExist(err) {
				// Removed between the walk and the write: dropping it is the
				// truthful outcome, and it keeps the manifest and chunks aligned.
				return false, filesystem.SkipNone, database.Remove(tx, entry.Path)
			}
			return false, filesystem.SkipNone, fmt.Errorf("failed to read %s: %w", entry.Path, err)
		}

		if int64(len(content)) > config.MaxFileSize {
			return false, filesystem.SkipSize, database.Remove(tx, entry.Path)
		}

		entry.Size = int64(len(content))
		entry.Hash = ContentHash(content)
	}

	lines, ok := PrepareContentForIndex(content, config.MaxLineWidth)
	if !ok {
		if replace {
			if err := database.DeleteChunks(tx, entry.Path); err != nil {
				return false, filesystem.SkipNone, err
			}
		}
		if err := writer.StoreManifest(entry); err != nil {
			return false, filesystem.SkipNone, err
		}
		return false, filesystem.SkipMinified, nil
	}

	if err := writer.StoreLines(entry, lines, replace); err != nil {
		return false, filesystem.SkipNone, err
	}
	return true, filesystem.SkipNone, nil
}
