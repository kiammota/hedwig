package iregexp

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	defaultProgramCacheEntries    = 256
	defaultProgramCacheBytes      = 32 << 20
	defaultProgramCacheEntryBytes = 2 << 20
	defaultNegativeCacheEntries   = 64
	defaultNegativeCacheTTL       = 3 * time.Second
	maxConcurrentCompilations     = 2
)

var ErrCompilationBusy = errors.New("I-Regexp compilation capacity is temporarily exhausted")

type cacheEntry struct {
	pattern string
	ready   chan struct{}
	program *Program
	err     error
	weight  int64
	element *list.Element
	waiters int
}

type negativeCacheEntry struct {
	pattern   string
	err       error
	expiresAt time.Time
	element   *list.Element
}

// ProgramCache is a bounded, concurrency-safe LRU cache of immutable compiled
// I-Regexp programs. Concurrent requests for the same uncached expression
// share one compilation. Deterministic failures are retained briefly in a
// separate, much smaller negative cache.
type ProgramCache struct {
	mu             sync.Mutex
	maxEntries     int
	maxBytes       int64
	maxEntryBytes  int64
	usedBytes      int64
	entries        map[string]*cacheEntry
	lru            *list.List
	negativeMax    int
	negativeTTL    time.Duration
	negative       map[string]*negativeCacheEntry
	negativeLRU    *list.List
	compileSlots   chan struct{}
	compileProgram func(context.Context, string) (*Program, error)
}

// NewProgramCache creates a compiled-program cache with at most maxEntries
// retained expressions. Values below one are normalized to one entry.
func NewProgramCache(maxEntries int) *ProgramCache {
	if maxEntries < 1 {
		maxEntries = 1
	}
	return &ProgramCache{
		maxEntries:     maxEntries,
		maxBytes:       defaultProgramCacheBytes,
		maxEntryBytes:  defaultProgramCacheEntryBytes,
		entries:        make(map[string]*cacheEntry, maxEntries),
		lru:            list.New(),
		negativeMax:    defaultNegativeCacheEntries,
		negativeTTL:    defaultNegativeCacheTTL,
		negative:       make(map[string]*negativeCacheEntry, defaultNegativeCacheEntries),
		negativeLRU:    list.New(),
		compileSlots:   make(chan struct{}, maxConcurrentCompilations),
		compileProgram: CompileContext,
	}
}

var defaultProgramCache = NewProgramCache(defaultProgramCacheEntries)

// CompileCachedContext returns the process-wide cached program for pattern.
// The cache is bounded and safe for concurrent use.
func CompileCachedContext(ctx context.Context, pattern string) (*Program, error) {
	return defaultProgramCache.CompileContext(ctx, pattern)
}

// CompileContext returns the cached program or compiles the expression once.
// If all cache entries are currently compiling, a new expression is compiled
// without being retained rather than growing the cache beyond its hard limit.
func (c *ProgramCache) CompileContext(ctx context.Context, pattern string) (*Program, error) {
	// Reject oversized or malformed input before using it as a cache key. This
	// also keeps large attacker-controlled strings out of the negative cache.
	if len(pattern) > MaxPatternBytes {
		return nil, fmt.Errorf("%w: expression exceeds %d UTF-8 bytes", ErrTooComplex, MaxPatternBytes)
	}
	if !utf8.ValidString(pattern) {
		return nil, fmt.Errorf("%w: expression is not valid UTF-8", ErrInvalidPattern)
	}
	if c == nil {
		return CompileContext(ctx, pattern)
	}
	if ctx == nil {
		ctx = context.Background()
	}

	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		c.mu.Lock()
		if entry, ok := c.entries[pattern]; ok {
			if entry.element != nil {
				c.lru.MoveToFront(entry.element)
			}
			entry.waiters++
			ready := entry.ready
			c.mu.Unlock()

			select {
			case <-ctx.Done():
				c.mu.Lock()
				entry.waiters--
				c.mu.Unlock()
				return nil, ctx.Err()
			case <-ready:
				c.mu.Lock()
				entry.waiters--
				c.mu.Unlock()
				if isContextErr(entry.err) {
					if err := ctx.Err(); err != nil {
						return nil, err
					}
					// The owner canceled its compilation. That failure belongs to
					// the owner, not to this live waiter; retry as a new owner.
					continue
				}
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				return entry.program, entry.err
			}
		}

		if err := c.negativeErrorLocked(pattern, time.Now()); err != nil {
			c.mu.Unlock()
			if contextErr := ctx.Err(); contextErr != nil {
				return nil, contextErr
			}
			return nil, err
		}

		for len(c.entries) >= c.maxEntries && c.evictOldestReadyLocked(nil) {
		}
		if len(c.entries) >= c.maxEntries {
			// All retained entries are still compiling. Avoid evicting an
			// in-flight singleflight entry; compile this distinct pattern
			// without caching it instead.
			c.mu.Unlock()
			return c.compileWithAdmission(ctx, pattern)
		}

		entry := &cacheEntry{pattern: pattern, ready: make(chan struct{})}
		entry.element = c.lru.PushFront(entry)
		c.entries[pattern] = entry
		c.mu.Unlock()

		program, err := c.compileWithAdmission(ctx, pattern)

		c.mu.Lock()
		entry.program = program
		entry.err = err
		if err != nil {
			if c.entries[pattern] == entry {
				delete(c.entries, pattern)
			}
			c.removeEntryLocked(entry)
			if isDeterministicCompileError(err) {
				c.addNegativeLocked(pattern, err, time.Now())
			}
		} else {
			entry.weight = estimateProgramBytes(program)
			if entry.weight > c.maxEntryBytes || entry.weight > c.maxBytes {
				// An uncacheable large program must not evict useful smaller entries.
				if c.entries[pattern] == entry {
					delete(c.entries, pattern)
				}
				c.removeEntryLocked(entry)
			} else {
				for (len(c.entries) > c.maxEntries || c.usedBytes+entry.weight > c.maxBytes) && c.evictOldestReadyLocked(entry) {
				}
				if len(c.entries) > c.maxEntries || c.usedBytes+entry.weight > c.maxBytes {
					if c.entries[pattern] == entry {
						delete(c.entries, pattern)
					}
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
}

// compileWithAdmission bounds simultaneous cold-cache compilations. Admission
// is deliberately non-blocking: saturated callers receive a retryable 503
// instead of accumulating an unbounded queue of goroutines.
func (c *ProgramCache) compileWithAdmission(ctx context.Context, pattern string) (*Program, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case c.compileSlots <- struct{}{}:
		defer func() { <-c.compileSlots }()
	default:
		return nil, ErrCompilationBusy
	}
	compile := c.compileProgram
	if compile == nil {
		compile = CompileContext
	}
	return compile(ctx, pattern)
}

func isContextErr(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func isDeterministicCompileError(err error) bool {
	return errors.Is(err, ErrTooComplex) || errors.Is(err, ErrInvalidPattern) ||
		errors.Is(err, ErrNoOutput) || errors.Is(err, ErrUnsafeOutput)
}

func (c *ProgramCache) negativeErrorLocked(pattern string, now time.Time) error {
	entry, ok := c.negative[pattern]
	if !ok {
		return nil
	}
	if !now.Before(entry.expiresAt) {
		c.removeNegativeLocked(entry)
		return nil
	}
	if entry.element != nil {
		c.negativeLRU.MoveToFront(entry.element)
	}
	return entry.err
}

func (c *ProgramCache) addNegativeLocked(pattern string, err error, now time.Time) {
	if c.negativeMax < 1 || c.negativeTTL <= 0 {
		return
	}
	if existing := c.negative[pattern]; existing != nil {
		existing.err = err
		existing.expiresAt = now.Add(c.negativeTTL)
		if existing.element != nil {
			c.negativeLRU.MoveToFront(existing.element)
		}
		return
	}
	for len(c.negative) >= c.negativeMax {
		oldest := c.negativeLRU.Back()
		if oldest == nil {
			break
		}
		c.removeNegativeLocked(oldest.Value.(*negativeCacheEntry))
	}
	entry := &negativeCacheEntry{pattern: pattern, err: err, expiresAt: now.Add(c.negativeTTL)}
	entry.element = c.negativeLRU.PushFront(entry)
	c.negative[pattern] = entry
}

func (c *ProgramCache) removeNegativeLocked(entry *negativeCacheEntry) {
	if entry == nil {
		return
	}
	if c.negative[entry.pattern] == entry {
		delete(c.negative, entry.pattern)
	}
	if entry.element != nil {
		c.negativeLRU.Remove(entry.element)
		entry.element = nil
	}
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

func (c *ProgramCache) removeEntryLocked(entry *cacheEntry) {
	if entry == nil || entry.element == nil {
		return
	}
	c.lru.Remove(entry.element)
	entry.element = nil
}

func (c *ProgramCache) evictOldestReadyLocked(exclude *cacheEntry) bool {
	for element := c.lru.Back(); element != nil; element = element.Prev() {
		entry := element.Value.(*cacheEntry)
		if entry == exclude {
			continue
		}
		select {
		case <-entry.ready:
			if c.entries[entry.pattern] == entry {
				delete(c.entries, entry.pattern)
			}
			c.usedBytes -= entry.weight
			if c.usedBytes < 0 {
				c.usedBytes = 0
			}
			c.removeEntryLocked(entry)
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
