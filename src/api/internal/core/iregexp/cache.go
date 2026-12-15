package iregexp

import (
	"container/list"
	"context"
	"sync"
)

const defaultProgramCacheEntries = 256
const defaultProgramCacheBytes = 32 << 20
const maxConcurrentCompilations = 8

type cacheEntry struct {
	pattern string
	ready   chan struct{}
	program *Program
	err     error
	weight  int64
}

// ProgramCache is a bounded, concurrency-safe LRU cache of immutable compiled
// I-Regexp programs. Concurrent requests for the same uncached expression
// share one compilation. Failed or canceled compilations are not retained.
type ProgramCache struct {
	mu           sync.Mutex
	maxEntries   int
	maxBytes     int64
	usedBytes    int64
	entries      map[string]*cacheEntry
	lru          *list.List
	compileSlots chan struct{}
}

// NewProgramCache creates a compiled-program cache with at most maxEntries
// retained expressions. Values below one are normalized to one entry.
func NewProgramCache(maxEntries int) *ProgramCache {
	if maxEntries < 1 {
		maxEntries = 1
	}
	return &ProgramCache{
		maxEntries:   maxEntries,
		maxBytes:     defaultProgramCacheBytes,
		entries:      make(map[string]*cacheEntry, maxEntries),
		lru:          list.New(),
		compileSlots: make(chan struct{}, maxConcurrentCompilations),
	}
}

var defaultProgramCache = NewProgramCache(defaultProgramCacheEntries)

// CompileCachedContext returns the process-wide cached program for pattern.
// The cache is bounded and safe for concurrent use.
func CompileCachedContext(ctx context.Context, pattern string) (*Program, error) {
	return defaultProgramCache.CompileContext(ctx, pattern)
}

// CompileContext returns the cached program or compiles the expression once.
// If all cache entries are currently compiling, the new expression is compiled
// without being retained rather than growing the cache beyond its hard limit.
func (c *ProgramCache) CompileContext(ctx context.Context, pattern string) (*Program, error) {
	if c == nil {
		return CompileContext(ctx, pattern)
	}
	if ctx == nil {
		ctx = context.Background()
	}

	c.mu.Lock()
	if entry, ok := c.entries[pattern]; ok {
		if element := c.findElementLocked(entry); element != nil {
			c.lru.MoveToFront(element)
		}
		ready := entry.ready
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ready:
			return entry.program, entry.err
		}
	}

	for len(c.entries) >= c.maxEntries && c.evictOldestReadyLocked(nil) {
	}
	if len(c.entries) >= c.maxEntries {
		c.mu.Unlock()
		return c.compileWithAdmission(ctx, pattern)
	}

	entry := &cacheEntry{pattern: pattern, ready: make(chan struct{})}
	c.entries[pattern] = entry
	c.lru.PushFront(entry)
	c.mu.Unlock()

	program, err := c.compileWithAdmission(ctx, pattern)

	c.mu.Lock()
	entry.program = program
	entry.err = err
	if err != nil {
		delete(c.entries, pattern)
		c.removeEntryLocked(entry)
	} else {
		entry.weight = estimateProgramBytes(program)
		if entry.weight > c.maxBytes {
			// An uncacheable large program must not evict useful smaller entries.
			delete(c.entries, pattern)
			c.removeEntryLocked(entry)
		} else {
			for (len(c.entries) > c.maxEntries || c.usedBytes+entry.weight > c.maxBytes) && c.evictOldestReadyLocked(entry) {
			}
			if len(c.entries) > c.maxEntries || c.usedBytes+entry.weight > c.maxBytes {
				delete(c.entries, pattern)
				c.removeEntryLocked(entry)
			} else {
				c.usedBytes += entry.weight
			}
		}
	}
	close(entry.ready)
	c.mu.Unlock()
	return program, err
}

// compileWithAdmission bounds simultaneous cold-cache compilations. Cached
// programs are returned before this gate and remain freely reusable. Waiting
// callers honor their own context instead of receiving a capacity error.
func (c *ProgramCache) compileWithAdmission(ctx context.Context, pattern string) (*Program, error) {
	select {
	case c.compileSlots <- struct{}{}:
		defer func() { <-c.compileSlots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return CompileContext(ctx, pattern)
}

// Len returns the number of retained or currently compiling expressions.
func (c *ProgramCache) Len() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

func (c *ProgramCache) findElementLocked(entry *cacheEntry) *list.Element {
	for element := c.lru.Front(); element != nil; element = element.Next() {
		if element.Value.(*cacheEntry) == entry {
			return element
		}
	}
	return nil
}

func (c *ProgramCache) removeEntryLocked(entry *cacheEntry) {
	if element := c.findElementLocked(entry); element != nil {
		c.lru.Remove(element)
	}
}

func (c *ProgramCache) evictOldestReadyLocked(exclude *cacheEntry) bool {
	for element := c.lru.Back(); element != nil; element = element.Prev() {
		entry := element.Value.(*cacheEntry)
		if entry == exclude {
			continue
		}
		select {
		case <-entry.ready:
			delete(c.entries, entry.pattern)
			c.usedBytes -= entry.weight
			c.lru.Remove(element)
			return true
		default:
		}
	}
	return false
}

func estimateProgramBytes(program *Program) int64 {
	if program == nil {
		return 0
	}
	// This deliberately overestimates storage to keep the retained cache under
	// a conservative process-wide budget. It includes DFA slices, subsets,
	// transitions, interval ranges, big.Int headers, and magnitude words.
	var total int64
	total += int64(len(program.states)) * 64
	for _, state := range program.states {
		total += int64(len(state.subset)) * 8
		total += int64(len(state.transitions)) * 32
		for _, transition := range state.transitions {
			total += int64(len(transition.chars)) * 16
		}
	}
	for _, row := range program.completionCounts {
		total += int64(len(row)) * 32
		for index := range row {
			total += int64(len(row[index].Bits())) * 8
		}
	}
	return total
}
