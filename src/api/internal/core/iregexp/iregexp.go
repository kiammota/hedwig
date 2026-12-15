// Package iregexp implements the RFC 9485 I-Regexp syntax for code generation.
// It parses I-Regexp itself and never delegates syntax acceptance to a host
// regular-expression dialect.
package iregexp

import (
	"context"
	crand "crypto/rand"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

const (
	// MaxPatternBytes bounds untrusted pattern input before parsing.
	MaxPatternBytes = 1024
	// MinOutputRunes and MaxOutputRunes are the allowed generated code lengths.
	MinOutputRunes = 1
	MaxOutputRunes = 256

	maxNesting        = 32
	maxNFAStates      = 2048
	maxDFAStates      = 512
	maxDFATransitions = 32768
	maxDFARanges      = 131072
	maxWorkUnits      = 10_000_000
)

var (
	ErrInvalidPattern = errors.New("invalid I-Regexp")
	ErrTooComplex     = errors.New("I-Regexp exceeds the processing limits")
	ErrNoOutput       = errors.New("I-Regexp cannot produce an allowed non-empty code")
	// ErrUnsafeOutput is also an ErrNoOutput: after intersecting the expression
	// with the safe output alphabet, no non-empty value remains.
	ErrUnsafeOutput = fmt.Errorf("%w: expression requires characters outside the safe output alphabet", ErrNoOutput)
)

// outputAlphabet is printable ASCII excluding whitespace and characters that
// can trigger HTML or WhatsApp formatting when copied into messages.
// Every generated code is intersected with this set during NFA construction.
var outputAlphabet = runeSet{
	{low: '!', high: '!'},
	{low: '#', high: '%'},
	{low: '(', high: ')'},
	{low: '+', high: ';'},
	{low: '=', high: '='},
	{low: '?', high: '^'},
	{low: 'a', high: '}'},
}

// Program is an immutable deterministic automaton compiled from an I-Regexp.
// Its methods are safe for concurrent use.
type Program struct {
	states           []dfaState
	start            int
	completionCounts [][]big.Int // [remaining rune count][state]
	feasibleLengths  []int
	spaceSize        big.Int
	filteredOutput   bool
}

// Generate compiles pattern and returns one string accepted by the complete
// I-Regexp. Every distinct output string has exactly the same probability.
func Generate(ctx context.Context, pattern string, random io.Reader) (string, error) {
	return GenerateWithMax(ctx, pattern, random, MaxOutputRunes)
}

// GenerateWithMax compiles pattern and generates a value no longer than maxRunes.
// It never truncates: only lengths accepted by the complete expression are eligible.
func GenerateWithMax(ctx context.Context, pattern string, random io.Reader, maxRunes int) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if random == nil {
		random = crand.Reader
	}
	program, err := CompileCachedContext(ctx, pattern)
	if err != nil {
		return "", err
	}
	return program.GenerateContextWithMax(ctx, random, maxRunes)
}

// Compile validates and compiles an I-Regexp. It does not use a regexp package
// and rejects syntax outside RFC 9485.
func Compile(pattern string) (*Program, error) {
	return CompileContext(context.Background(), pattern)
}

// CompileContext compiles pattern while honoring cancellation and an explicit
// work budget.
func CompileContext(ctx context.Context, pattern string) (*Program, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}
	if len(pattern) > MaxPatternBytes {
		return nil, fmt.Errorf("%w: expression exceeds %d UTF-8 bytes", ErrTooComplex, MaxPatternBytes)
	}
	if !utf8.ValidString(pattern) {
		return nil, fmt.Errorf("%w: expression is not valid UTF-8", ErrInvalidPattern)
	}

	budget := &workBudget{ctx: ctx}
	root, err := parse(pattern, budget)
	if err != nil {
		return nil, err
	}
	automaton, err := buildNFA(root, budget)
	if err != nil {
		return nil, err
	}
	states, start, err := determinize(automaton, budget)
	if err != nil {
		return nil, err
	}

	completionCounts := make([][]big.Int, MaxOutputRunes+1)
	completionCounts[0] = make([]big.Int, len(states))
	for i := range states {
		if states[i].accept {
			completionCounts[0][i].SetInt64(1)
		}
	}
	var multiplier, contribution big.Int
	for remaining := 1; remaining <= MaxOutputRunes; remaining++ {
		row := make([]big.Int, len(states))
		previous := completionCounts[remaining-1]
		for stateID := range states {
			for _, transition := range states[stateID].transitions {
				if err := budget.consume(1); err != nil {
					return nil, err
				}
				suffixes := &previous[transition.to]
				if suffixes.Sign() == 0 {
					continue
				}
				// big.Int multiplication and addition are linear in the number of
				// machine words. Charge their operand sizes rather than treating
				// every transition as a constant-cost operation.
				work := bigIntWordCost(suffixes) + bigIntWordCost(&row[stateID])
				if err := budget.consume(work); err != nil {
					return nil, err
				}
				multiplier.SetUint64(transition.chars.cardinality())
				contribution.Mul(&multiplier, suffixes)
				row[stateID].Add(&row[stateID], &contribution)
			}
		}
		completionCounts[remaining] = row
	}

	feasible := make([]int, 0, MaxOutputRunes)
	var spaceSize big.Int
	for length := MinOutputRunes; length <= MaxOutputRunes; length++ {
		count := &completionCounts[length][start]
		if count.Sign() > 0 {
			feasible = append(feasible, length)
			spaceSize.Add(&spaceSize, count)
		}
	}
	if spaceSize.Sign() == 0 {
		if automaton.filteredOutput {
			return nil, ErrUnsafeOutput
		}
		return nil, ErrNoOutput
	}
	return &Program{
		states:           states,
		start:            start,
		completionCounts: completionCounts,
		feasibleLengths:  feasible,
		spaceSize:        spaceSize,
		filteredOutput:   automaton.filteredOutput,
	}, nil
}

// GenerateContext samples an accepted string using the supplied random source.
// The Program remains immutable, so concurrent calls are safe when random is
// itself safe for concurrent use. The standard crypto/rand.Reader is safe.
func (p *Program) GenerateContext(ctx context.Context, random io.Reader) (string, error) {
	return p.GenerateContextWithMax(ctx, random, MaxOutputRunes)
}

// GenerateContextWithMax selects only accepted lengths at or below maxRunes.
func (p *Program) GenerateContextWithMax(ctx context.Context, random io.Reader, maxRunes int) (string, error) {
	if p == nil || len(p.feasibleLengths) == 0 {
		return "", ErrNoOutput
	}
	if random == nil {
		return "", errors.New("random source is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if maxRunes < MinOutputRunes {
		return "", ErrNoOutput
	}
	if maxRunes > MaxOutputRunes {
		maxRunes = MaxOutputRunes
	}

	spaceSize := p.CodeSpaceSizeUpTo(maxRunes)
	if spaceSize.Sign() == 0 {
		return "", fmt.Errorf("%w: expression has no non-empty result within %d characters", ErrNoOutput, maxRunes)
	}

	// A rank identifies exactly one string in the bounded language. Unranking
	// the rank through DFA transitions makes the distribution uniform across
	// every accepted string, including strings of different lengths.
	rank, err := crand.Int(random, spaceSize)
	if err != nil {
		return "", fmt.Errorf("secure random source: %w", err)
	}
	return p.unrankContext(ctx, rank, maxRunes)
}

// unrankContext returns the string at rank in the code-space ordering
// restricted to maxRunes. Strings are ordered first by increasing length,
// then by DFA transitions in destination-state-ID order; characters within
// each transition are ordered by ascending rune. This is a stable bijective
// rank order, but it is not lexicographic string order. The rank is not modified.
func (p *Program) unrankContext(ctx context.Context, rank *big.Int, maxRunes int) (string, error) {
	if p == nil || rank == nil {
		return "", errors.New("compiled I-Regexp rank is invalid")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if maxRunes < MinOutputRunes {
		return "", ErrNoOutput
	}
	if maxRunes > MaxOutputRunes {
		maxRunes = MaxOutputRunes
	}
	spaceSize := p.CodeSpaceSizeUpTo(maxRunes)
	if rank.Sign() < 0 || rank.Cmp(spaceSize) >= 0 {
		return "", errors.New("compiled I-Regexp code-space index is invalid")
	}
	rank = new(big.Int).Set(rank)
	length := 0
	for _, candidate := range p.feasibleLengths {
		if candidate > maxRunes {
			continue
		}
		count := &p.completionCounts[candidate][p.start]
		if rank.Cmp(count) < 0 {
			length = candidate
			break
		}
		rank.Sub(rank, count)
	}
	if length == 0 {
		return "", errors.New("compiled I-Regexp code-space index is invalid")
	}

	output := make([]rune, 0, length)
	stateID := p.start
	for remaining := length; remaining > 0; remaining-- {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		default:
		}

		selected := false
		for _, transition := range p.states[stateID].transitions {
			suffixCount := &p.completionCounts[remaining-1][transition.to]
			if suffixCount.Sign() == 0 {
				continue
			}
			branchCount := new(big.Int).Mul(new(big.Int).SetUint64(transition.chars.cardinality()), suffixCount)
			if rank.Cmp(branchCount) < 0 {
				characterIndex := new(big.Int).Quo(new(big.Int).Set(rank), suffixCount)
				rank.Mod(rank, suffixCount)
				output = append(output, transition.chars.at(characterIndex.Uint64()))
				stateID = transition.to
				selected = true
				break
			}
			rank.Sub(rank, branchCount)
		}
		if !selected {
			return "", errors.New("compiled I-Regexp transition selection failed")
		}
	}

	return string(output), nil
}

// CodeSpaceSize returns the exact number of non-empty strings that this
// program can generate under the default 256-rune output limit.
func (p *Program) CodeSpaceSize() *big.Int {
	if p == nil {
		return new(big.Int)
	}
	return new(big.Int).Set(&p.spaceSize)
}

// CodeSpaceSizeUpTo returns the exact number of generated strings whose length
// is no greater than maxRunes. The returned integer is an independent copy.
func (p *Program) CodeSpaceSizeUpTo(maxRunes int) *big.Int {
	result := new(big.Int)
	if p == nil || maxRunes < MinOutputRunes {
		return result
	}
	if maxRunes > MaxOutputRunes {
		maxRunes = MaxOutputRunes
	}
	for _, length := range p.feasibleLengths {
		if length > maxRunes {
			break
		}
		result.Add(result, &p.completionCounts[length][p.start])
	}
	return result
}

// EntropyBits returns log2 of the exact generated code-space size.
func (p *Program) EntropyBits() float64 {
	return EntropyBitsForCount(p.CodeSpaceSize())
}

// EntropyBitsUpTo returns log2 of the code-space size up to maxRunes.
func (p *Program) EntropyBitsUpTo(maxRunes int) float64 {
	return EntropyBitsForCount(p.CodeSpaceSizeUpTo(maxRunes))
}

// EntropyBitsForCount returns the base-2 logarithm of a non-negative integer.
// It retains the leading 53 bits for a stable float64 approximation even when
// the exact code-space count is much larger than a machine integer.
func EntropyBitsForCount(count *big.Int) float64 {
	if count == nil || count.Sign() <= 0 {
		return 0
	}
	bitLength := count.BitLen()
	shift := bitLength - 53
	if shift < 0 {
		shift = 0
	}
	leading := new(big.Int).Rsh(new(big.Int).Set(count), uint(shift))
	return float64(shift) + math.Log2(float64(leading.Uint64()))
}

// FilteredOutput reports whether compilation removed any characters from
// one or more expression character sets while intersecting them with the safe
// output alphabet. It is a conservative diagnostic: it can be true for broad
// constructs such as `.` or Unicode categories, and even when the removed
// characters do not eliminate every alternative in the final language. A
// true result means the supplied expression was narrowed, not that generation
// is impossible; a false result means no character set was narrowed.
func (p *Program) FilteredOutput() bool {
	return p != nil && p.filteredOutput
}

// OutputAlphabetDescription documents the enforced generated-character set.
func OutputAlphabetDescription() string {
	return "85 safe printable ASCII characters; excludes whitespace, non-ASCII, and HTML/WhatsApp formatting markers"
}

// Match reports whether value belongs to the compiled generation language.
// This is the original I-Regexp language intersected with the safe output
// alphabet and the 1..256-rune output-length range; it is not a raw regex
// match for values containing excluded characters.
func (p *Program) Match(value string) bool {
	if p == nil || !utf8.ValidString(value) {
		return false
	}
	stateID := p.start
	for _, character := range value {
		found := false
		for _, transition := range p.states[stateID].transitions {
			if transition.chars.contains(character) {
				stateID = transition.to
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return p.states[stateID].accept
}

type workBudget struct {
	ctx  context.Context
	used int
}

func bigIntWordCost(value *big.Int) int {
	if value == nil || value.BitLen() == 0 {
		return 1
	}
	return (value.BitLen() + 63) / 64
}

func (b *workBudget) consume(units int) error {
	b.used += units
	if b.used > maxWorkUnits {
		return ErrTooComplex
	}
	if b.used&1023 < units {
		select {
		case <-b.ctx.Done():
			return b.ctx.Err()
		default:
		}
	}
	return nil
}

type nodeKind uint8

const (
	nodeEmpty nodeKind = iota
	nodeCharacter
	nodeConcat
	nodeAlternate
	nodeRepeat
)

type syntaxNode struct {
	kind      nodeKind
	chars     runeSet
	children  []*syntaxNode
	minimum   int
	maximum   int
	unbounded bool
	nullable  bool
}

type parseFrame struct {
	branches []*syntaxNode
	sequence []*syntaxNode
}

func finishSequence(frame *parseFrame) *syntaxNode {
	if len(frame.sequence) == 0 {
		return &syntaxNode{kind: nodeEmpty, nullable: true}
	}
	if len(frame.sequence) == 1 {
		return frame.sequence[0]
	}
	children := append([]*syntaxNode(nil), frame.sequence...)
	nullable := true
	for _, child := range children {
		if !child.nullable {
			nullable = false
			break
		}
	}
	return &syntaxNode{kind: nodeConcat, children: children, nullable: nullable}
}

func finishExpression(frame *parseFrame) *syntaxNode {
	branch := finishSequence(frame)
	if len(frame.branches) == 0 {
		return branch
	}
	branches := append(append([]*syntaxNode(nil), frame.branches...), branch)
	nullable := false
	for _, child := range branches {
		if child.nullable {
			nullable = true
			break
		}
	}
	return &syntaxNode{kind: nodeAlternate, children: branches, nullable: nullable}
}

func parse(pattern string, budget *workBudget) (*syntaxNode, error) {
	input := []rune(pattern)
	frames := []parseFrame{{}}
	for index := 0; index < len(input); {
		if err := budget.consume(1); err != nil {
			return nil, err
		}
		current := input[index]
		switch current {
		case '(':
			if len(frames) > maxNesting {
				return nil, fmt.Errorf("%w: nesting exceeds %d groups", ErrTooComplex, maxNesting)
			}
			frames = append(frames, parseFrame{})
			index++
		case ')':
			if len(frames) == 1 {
				return nil, fmt.Errorf("%w: unmatched closing parenthesis", ErrInvalidPattern)
			}
			group := finishExpression(&frames[len(frames)-1])
			frames = frames[:len(frames)-1]
			index++
			quantified, next, err := parseQuantifier(input, index, group)
			if err != nil {
				return nil, err
			}
			frames[len(frames)-1].sequence = append(frames[len(frames)-1].sequence, quantified)
			index = next
		case '|':
			frame := &frames[len(frames)-1]
			frame.branches = append(frame.branches, finishSequence(frame))
			frame.sequence = nil
			index++
		case '[':
			set, next, err := parseCharacterClass(input, index)
			if err != nil {
				return nil, err
			}
			atom := &syntaxNode{kind: nodeCharacter, chars: set}
			quantified, after, err := parseQuantifier(input, next, atom)
			if err != nil {
				return nil, err
			}
			frames[len(frames)-1].sequence = append(frames[len(frames)-1].sequence, quantified)
			index = after
		case '.':
			set := runeSet{{low: 0, high: '\n' - 1}, {low: '\n' + 1, high: '\r' - 1}, {low: '\r' + 1, high: 0xD7FF}, {low: 0xE000, high: unicode.MaxRune}}
			atom := &syntaxNode{kind: nodeCharacter, chars: set}
			quantified, next, err := parseQuantifier(input, index+1, atom)
			if err != nil {
				return nil, err
			}
			frames[len(frames)-1].sequence = append(frames[len(frames)-1].sequence, quantified)
			index = next
		case '\\':
			set, next, err := parseEscape(input, index, false)
			if err != nil {
				return nil, err
			}
			atom := &syntaxNode{kind: nodeCharacter, chars: set}
			quantified, after, err := parseQuantifier(input, next, atom)
			if err != nil {
				return nil, err
			}
			frames[len(frames)-1].sequence = append(frames[len(frames)-1].sequence, quantified)
			index = after
		default:
			if !isNormalChar(current) {
				return nil, fmt.Errorf("%w: unexpected metacharacter %q", ErrInvalidPattern, current)
			}
			atom := &syntaxNode{kind: nodeCharacter, chars: runeSet{{low: current, high: current}}}
			quantified, next, err := parseQuantifier(input, index+1, atom)
			if err != nil {
				return nil, err
			}
			frames[len(frames)-1].sequence = append(frames[len(frames)-1].sequence, quantified)
			index = next
		}
	}
	if len(frames) != 1 {
		return nil, fmt.Errorf("%w: unclosed group", ErrInvalidPattern)
	}
	return finishExpression(&frames[0]), nil
}

func isNormalChar(character rune) bool {
	return character <= 0x27 || character == ',' || character == '-' || (character >= 0x2F && character <= 0x3E) ||
		(character >= 0x40 && character <= 0x5A) || (character >= 0x5E && character <= 0x7A) ||
		(character >= 0x7E && character <= 0xD7FF) || (character >= 0xE000 && character <= 0x10FFFF)
}

func parseQuantifier(input []rune, index int, atom *syntaxNode) (*syntaxNode, int, error) {
	if index >= len(input) {
		return atom, index, nil
	}
	minimum, maximum, unbounded := 1, 1, false
	switch input[index] {
	case '*':
		minimum, maximum, unbounded = 0, 0, true
		index++
	case '+':
		minimum, maximum, unbounded = 1, 0, true
		index++
	case '?':
		minimum, maximum = 0, 1
		index++
	case '{':
		start := index
		index++
		firstStart := index
		first, next, ok := parseBound(input, index)
		if !ok {
			return nil, start, fmt.Errorf("%w: range quantifier requires a lower bound", ErrInvalidPattern)
		}
		firstText := string(input[firstStart:next])
		index = next
		minimum, maximum = first, first
		if index < len(input) && input[index] == ',' {
			index++
			if index < len(input) && input[index] == '}' {
				unbounded = true
				maximum = 0
			} else {
				secondStart := index
				second, after, valid := parseBound(input, index)
				if !valid {
					return nil, start, fmt.Errorf("%w: invalid range quantifier", ErrInvalidPattern)
				}
				secondText := string(input[secondStart:after])
				if decimalGreater(firstText, secondText) {
					return nil, start, fmt.Errorf("%w: range quantifier upper bound is below its lower bound", ErrInvalidPattern)
				}
				maximum = second
				index = after
			}
		}
		if index >= len(input) || input[index] != '}' {
			return nil, start, fmt.Errorf("%w: unterminated range quantifier", ErrInvalidPattern)
		}
		index++
	default:
		return atom, index, nil
	}
	if !unbounded && maximum < minimum {
		return nil, index, fmt.Errorf("%w: range quantifier upper bound is below its lower bound", ErrInvalidPattern)
	}
	if minimum > MaxOutputRunes {
		if !atom.nullable {
			return nil, index, fmt.Errorf("%w: no result can satisfy the %d-character output limit", ErrNoOutput, MaxOutputRunes)
		}
		// When the repeated body is nullable, at most 256 repetitions can
		// contribute a non-empty rune to an output of at most 256 runes. Any
		// additional required repetitions can take their empty alternative.
		minimum = MaxOutputRunes
		maximum = MaxOutputRunes
		unbounded = false
	} else if unbounded || maximum > MaxOutputRunes {
		maximum = MaxOutputRunes
	}
	return &syntaxNode{
		kind:      nodeRepeat,
		children:  []*syntaxNode{atom},
		minimum:   minimum,
		maximum:   maximum,
		unbounded: unbounded,
		nullable:  minimum == 0 || atom.nullable,
	}, index, nil
}

// decimalGreater compares non-negative decimal integer tokens without parsing
// them into a machine integer. Leading zeroes are permitted by the RFC grammar.
func decimalGreater(left, right string) bool {
	left = strings.TrimLeft(left, "0")
	right = strings.TrimLeft(right, "0")
	if left == "" {
		left = "0"
	}
	if right == "" {
		right = "0"
	}
	if len(left) != len(right) {
		return len(left) > len(right)
	}
	return left > right
}

// parseBound consumes the complete RFC decimal integer while saturating values
// above the output ceiling. The syntax remains valid; generation later
// intersects its language with the printable-ASCII output alphabet and 1..256 length range.
func parseBound(input []rune, index int) (int, int, bool) {
	start := index
	value := 0
	const saturated = MaxOutputRunes + 1
	for index < len(input) && input[index] >= '0' && input[index] <= '9' {
		digit := int(input[index] - '0')
		if value < saturated {
			value = value*10 + digit
			if value > saturated {
				value = saturated
			}
		}
		index++
	}
	return value, index, index > start
}

func parseEscape(input []rune, index int, inClass bool) (runeSet, int, error) {
	if index+1 >= len(input) {
		return nil, index, fmt.Errorf("%w: trailing escape", ErrInvalidPattern)
	}
	next := input[index+1]
	if next == 'p' || next == 'P' {
		if index+2 >= len(input) || input[index+2] != '{' {
			return nil, index, fmt.Errorf("%w: Unicode category escape must use \\p{...} or \\P{...}", ErrInvalidPattern)
		}
		end := index + 3
		for end < len(input) && input[end] != '}' {
			end++
		}
		if end >= len(input) {
			return nil, index, fmt.Errorf("%w: unterminated Unicode category escape", ErrInvalidPattern)
		}
		name := string(input[index+3 : end])
		set, err := unicodeCategorySet(name)
		if err != nil {
			return nil, index, err
		}
		if next == 'P' {
			set = set.complement()
		}
		return set, end + 1, nil
	}
	var character rune
	switch next {
	case 'n':
		character = '\n'
	case 'r':
		character = '\r'
	case 't':
		character = '\t'
	case '(', ')', '*', '+', '-', '.', '?', '[', '\\', ']', '^', '{', '|', '}':
		character = next
	default:
		if next == 'd' {
			return nil, index, fmt.Errorf("%w: \\d is not part of RFC 9485 I-Regexp; use [0-9] for ASCII digits (Unicode categories are accepted, but generated output is restricted to the safe ASCII alphabet)", ErrInvalidPattern)
		}
		where := "outside a character class"
		if inClass {
			where = "inside a character class"
		}
		return nil, index, fmt.Errorf("%w: escape \\%c is not supported %s", ErrInvalidPattern, next, where)
	}
	return runeSet{{low: character, high: character}}, index + 2, nil
}

func parseCharacterClass(input []rune, index int) (runeSet, int, error) {
	start := index
	index++ // '['
	negated := false
	if index < len(input) && input[index] == '^' {
		negated = true
		index++
	}
	if index >= len(input) {
		return nil, start, fmt.Errorf("%w: unterminated character class", ErrInvalidPattern)
	}
	if negated && input[index] == ']' {
		return nil, start, fmt.Errorf("%w: [^] is not permitted by RFC 9485", ErrInvalidPattern)
	}

	members := make(runeSet, 0)
	count := 0
	if input[index] == '-' {
		members = append(members, runeRange{low: '-', high: '-'})
		count++
		index++
	}
	for index < len(input) && input[index] != ']' {
		if input[index] == '-' && index+1 < len(input) && input[index+1] == ']' {
			members = append(members, runeRange{low: '-', high: '-'})
			count++
			index++
			break
		}

		set, character, isSingle, next, err := parseClassMember(input, index)
		if err != nil {
			return nil, start, err
		}
		index = next
		if isSingle && index+1 < len(input) && input[index] == '-' && input[index+1] != ']' {
			endCharacter, after, endpointErr := parseClassCharacter(input, index+1)
			if endpointErr != nil {
				return nil, start, endpointErr
			}
			if character > endCharacter {
				return nil, start, fmt.Errorf("%w: character range is descending", ErrInvalidPattern)
			}
			members = append(members, runeRange{low: character, high: endCharacter})
			index = after
		} else {
			members = append(members, set...)
		}
		count++
	}
	if index >= len(input) || input[index] != ']' {
		return nil, start, fmt.Errorf("%w: unterminated character class", ErrInvalidPattern)
	}
	if count == 0 {
		return nil, start, fmt.Errorf("%w: empty character class", ErrInvalidPattern)
	}
	index++
	set := normalizeRuneSet(members)
	if negated {
		set = set.complement()
	}
	if len(set) == 0 {
		return nil, start, fmt.Errorf("%w: character class matches no Unicode scalar values", ErrInvalidPattern)
	}
	return set, index, nil
}

func parseClassMember(input []rune, index int) (runeSet, rune, bool, int, error) {
	if index >= len(input) || input[index] == ']' {
		return nil, 0, false, index, fmt.Errorf("%w: expected a character-class member", ErrInvalidPattern)
	}
	if input[index] == '\\' {
		set, next, err := parseEscape(input, index, true)
		if err != nil {
			return nil, 0, false, index, err
		}
		if len(set) == 1 && set[0].low == set[0].high {
			return set, set[0].low, true, next, nil
		}
		return set, 0, false, next, nil
	}
	character := input[index]
	if !isClassChar(character) {
		return nil, 0, false, index, fmt.Errorf("%w: character %q must be escaped in a character class", ErrInvalidPattern, character)
	}
	return runeSet{{low: character, high: character}}, character, true, index + 1, nil
}

func parseClassCharacter(input []rune, index int) (rune, int, error) {
	if index >= len(input) {
		return 0, index, fmt.Errorf("%w: missing range endpoint", ErrInvalidPattern)
	}
	if input[index] == '\\' {
		if index+1 < len(input) && (input[index+1] == 'p' || input[index+1] == 'P') {
			return 0, index, fmt.Errorf("%w: Unicode category escapes cannot be range endpoints", ErrInvalidPattern)
		}
		set, next, err := parseEscape(input, index, true)
		if err != nil {
			return 0, index, err
		}
		if len(set) != 1 || set[0].low != set[0].high {
			return 0, index, fmt.Errorf("%w: Unicode categories cannot be range endpoints", ErrInvalidPattern)
		}
		return set[0].low, next, nil
	}
	character := input[index]
	if !isClassChar(character) {
		return 0, index, fmt.Errorf("%w: invalid range endpoint %q", ErrInvalidPattern, character)
	}
	return character, index + 1, nil
}

func isClassChar(character rune) bool {
	return (character >= 0 && character <= 0x2C) || (character >= 0x2E && character <= 0x5A) ||
		(character >= 0x5E && character <= 0xD7FF) || (character >= 0xE000 && character <= 0x10FFFF)
}

var categoryCache sync.Map // map[string]runeSet; cached sets are immutable.

func validCategoryName(name string) bool {
	switch name {
	case "L", "Ll", "Lm", "Lo", "Lt", "Lu",
		"M", "Mc", "Me", "Mn",
		"N", "Nd", "Nl", "No",
		"P", "Pc", "Pd", "Pe", "Pf", "Pi", "Po", "Ps",
		"Z", "Zl", "Zp", "Zs",
		"S", "Sc", "Sk", "Sm", "So",
		"C", "Cc", "Cf", "Cn", "Co":
		return true
	default:
		return false
	}
}

func unicodeCategorySet(name string) (runeSet, error) {
	if !validCategoryName(name) {
		return nil, fmt.Errorf("%w: unsupported Unicode general category %q", ErrInvalidPattern, name)
	}
	if cached, ok := categoryCache.Load(name); ok {
		return cached.(runeSet), nil
	}
	if name == "Cn" {
		// Go's Unicode tables omit a direct Cn table because unassigned code
		// points are the complement of all assigned General Categories. Build
		// that complement over Unicode scalar values (surrogates are excluded).
		assignedNames := []string{
			"Cc", "Cf", "Co",
			"Ll", "Lm", "Lo", "Lt", "Lu",
			"Mc", "Me", "Mn",
			"Nd", "Nl", "No",
			"Pc", "Pd", "Pe", "Pf", "Pi", "Po", "Ps",
			"Zl", "Zp", "Zs",
			"Sc", "Sk", "Sm", "So",
		}
		assigned := make(runeSet, 0)
		for _, category := range assignedNames {
			assigned = append(assigned, unicodeCategoryTableSet(category)...)
		}
		set := normalizeRuneSet(assigned).complement()
		actual, _ := categoryCache.LoadOrStore(name, set)
		return actual.(runeSet), nil
	}
	if name == "C" {
		// The aggregate Other category includes Cc, Cf, Cn, and Co; the
		// scalar domain does not include Cs surrogate code points.
		combined := make(runeSet, 0)
		for _, category := range []string{"Cc", "Cf", "Cn", "Co"} {
			set, err := unicodeCategorySet(category)
			if err != nil {
				return nil, err
			}
			combined = append(combined, set...)
		}
		set := normalizeRuneSet(combined)
		actual, _ := categoryCache.LoadOrStore(name, set)
		return actual.(runeSet), nil
	}
	set := unicodeCategoryTableSet(name)
	if set == nil {
		return nil, fmt.Errorf("%w: Unicode category %q is unavailable", ErrInvalidPattern, name)
	}
	actual, _ := categoryCache.LoadOrStore(name, set)
	return actual.(runeSet), nil
}

func unicodeCategoryTableSet(name string) runeSet {
	table, ok := unicode.Categories[name]
	if !ok {
		return nil
	}
	set := runeSet{}
	appendTableRanges := func(low, high, stride uint32) {
		if stride == 1 {
			appendScalarRange(&set, rune(low), rune(high))
			return
		}
		for value := low; value <= high; value += stride {
			appendScalarRange(&set, rune(value), rune(value))
			if high-value < stride {
				break
			}
		}
	}
	for _, value := range table.R16 {
		appendTableRanges(uint32(value.Lo), uint32(value.Hi), uint32(value.Stride))
	}
	for _, value := range table.R32 {
		appendTableRanges(value.Lo, value.Hi, value.Stride)
	}
	return normalizeRuneSet(set)
}

func appendScalarRange(destination *runeSet, low, high rune) {
	if low < 0 {
		low = 0
	}
	if high > unicode.MaxRune {
		high = unicode.MaxRune
	}
	if low > high || low > 0x10FFFF || high < 0 {
		return
	}
	if low < 0xD800 {
		end := high
		if end >= 0xD800 {
			end = 0xD7FF
		}
		if low <= end {
			*destination = append(*destination, runeRange{low: low, high: end})
		}
	}
	if high > 0xDFFF {
		start := low
		if start <= 0xDFFF {
			start = 0xE000
		}
		if start <= high {
			*destination = append(*destination, runeRange{low: start, high: high})
		}
	}
}

// runeRange is inclusive at both ends. Surrogate code points never appear.
type runeRange struct {
	low  rune
	high rune
}

type runeSet []runeRange

// heapSort sorts values in ascending order without recursion. It is used on
// user-influenced interval collections so the compilation path never relies on
// call-stack growth for sorting either.
func heapSort[T any](values []T, less func(T, T) bool) {
	siftDown := func(start, end int) {
		root := start
		for {
			child := root*2 + 1
			if child >= end {
				return
			}
			if child+1 < end && less(values[child], values[child+1]) {
				child++
			}
			if !less(values[root], values[child]) {
				return
			}
			values[root], values[child] = values[child], values[root]
			root = child
		}
	}

	for start := len(values)/2 - 1; start >= 0; start-- {
		siftDown(start, len(values))
	}
	for end := len(values) - 1; end > 0; end-- {
		values[0], values[end] = values[end], values[0]
		siftDown(0, end)
	}
}

func normalizeRuneSet(input runeSet) runeSet {
	if len(input) == 0 {
		return nil
	}
	ranges := append(runeSet(nil), input...)
	heapSort(ranges, func(left, right runeRange) bool {
		if left.low == right.low {
			return left.high < right.high
		}
		return left.low < right.low
	})
	out := make(runeSet, 0, len(ranges))
	for _, current := range ranges {
		if current.low > current.high {
			continue
		}
		if len(out) == 0 {
			out = append(out, current)
			continue
		}
		last := &out[len(out)-1]
		if int64(current.low) <= int64(last.high)+1 {
			if current.high > last.high {
				last.high = current.high
			}
		} else {
			out = append(out, current)
		}
	}
	return out
}

func (set runeSet) complement() runeSet {
	full := runeSet{{low: 0, high: 0xD7FF}, {low: 0xE000, high: unicode.MaxRune}}
	set = normalizeRuneSet(set)
	out := make(runeSet, 0, len(set)+2)
	for _, domain := range full {
		cursor := domain.low
		for _, current := range set {
			if current.high < cursor || current.low > domain.high {
				continue
			}
			if current.low > cursor {
				out = append(out, runeRange{low: cursor, high: current.low - 1})
			}
			if current.high >= domain.high {
				cursor = domain.high + 1
				break
			}
			if current.high >= cursor {
				cursor = current.high + 1
			}
		}
		if cursor <= domain.high {
			out = append(out, runeRange{low: cursor, high: domain.high})
		}
	}
	return out
}

func (set runeSet) intersect(other runeSet) runeSet {
	left := normalizeRuneSet(set)
	right := normalizeRuneSet(other)
	result := make(runeSet, 0)
	for leftIndex, rightIndex := 0, 0; leftIndex < len(left) && rightIndex < len(right); {
		a, b := left[leftIndex], right[rightIndex]
		low := a.low
		if b.low > low {
			low = b.low
		}
		high := a.high
		if b.high < high {
			high = b.high
		}
		if low <= high {
			result = append(result, runeRange{low: low, high: high})
		}
		if a.high < b.high {
			leftIndex++
		} else {
			rightIndex++
		}
	}
	return result
}

func (set runeSet) cardinality() uint64 {
	var count uint64
	for _, current := range set {
		count += uint64(current.high-current.low) + 1
	}
	return count
}

func (set runeSet) at(index uint64) rune {
	for _, current := range set {
		count := uint64(current.high-current.low) + 1
		if index < count {
			return current.low + rune(index)
		}
		index -= count
	}
	return utf8.RuneError
}

func (set runeSet) contains(character rune) bool {
	index := sort.Search(len(set), func(i int) bool { return set[i].high >= character })
	return index < len(set) && set[index].low <= character
}

type nfaEdge struct {
	chars runeSet
	to    int
}

type nfaState struct {
	epsilon []int
	edges   []nfaEdge
}

type nfa struct {
	states         []nfaState
	start          int
	accept         int
	filteredOutput bool
}

type fragment struct {
	start int
	end   int
}

type taskKind uint8

const (
	taskBuild taskKind = iota
	taskConcat
	taskAlternate
	taskOptional
	taskStar
)

type compileTask struct {
	kind  taskKind
	node  *syntaxNode
	count int
}

func sameRuneSet(left, right runeSet) bool {
	// Parser-produced sets and intersections are already normalized. Compare
	// them directly so the diagnostic adds no second sort on the compile path.
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

func buildNFA(root *syntaxNode, budget *workBudget) (*nfa, error) {
	machine := &nfa{}
	newState := func() (int, error) {
		if len(machine.states) >= maxNFAStates {
			return 0, ErrTooComplex
		}
		if err := budget.consume(1); err != nil {
			return 0, err
		}
		machine.states = append(machine.states, nfaState{})
		return len(machine.states) - 1, nil
	}
	addEpsilon := func(from, to int) {
		machine.states[from].epsilon = append(machine.states[from].epsilon, to)
	}

	tasks := []compileTask{{kind: taskBuild, node: root}}
	results := make([]fragment, 0)
	for len(tasks) > 0 {
		task := tasks[len(tasks)-1]
		tasks = tasks[:len(tasks)-1]
		if err := budget.consume(1); err != nil {
			return nil, err
		}
		switch task.kind {
		case taskBuild:
			node := task.node
			switch node.kind {
			case nodeEmpty:
				start, err := newState()
				if err != nil {
					return nil, err
				}
				end, err := newState()
				if err != nil {
					return nil, err
				}
				addEpsilon(start, end)
				results = append(results, fragment{start: start, end: end})
			case nodeCharacter:
				start, err := newState()
				if err != nil {
					return nil, err
				}
				end, err := newState()
				if err != nil {
					return nil, err
				}
				// The expression is parsed as I-Regexp, then its language is
				// intersected with the explicit output alphabet. This prevents
				// controls, whitespace, bidi marks, and zero-width characters from
				// ever reaching downstream delivery providers.
				allowed := node.chars.intersect(outputAlphabet)
				if !sameRuneSet(node.chars, allowed) {
					machine.filteredOutput = true
				}
				if len(allowed) > 0 {
					machine.states[start].edges = append(machine.states[start].edges, nfaEdge{chars: allowed, to: end})
				}
				results = append(results, fragment{start: start, end: end})
			case nodeConcat:
				tasks = append(tasks, compileTask{kind: taskConcat, count: len(node.children)})
				for index := len(node.children) - 1; index >= 0; index-- {
					tasks = append(tasks, compileTask{kind: taskBuild, node: node.children[index]})
				}
			case nodeAlternate:
				tasks = append(tasks, compileTask{kind: taskAlternate, count: len(node.children)})
				for index := len(node.children) - 1; index >= 0; index-- {
					tasks = append(tasks, compileTask{kind: taskBuild, node: node.children[index]})
				}
			case nodeRepeat:
				specifications := make([]compileTask, 0, node.minimum+node.maximum-node.minimum+1)
				for index := 0; index < node.minimum; index++ {
					specifications = append(specifications, compileTask{kind: taskBuild, node: node.children[0]})
				}
				if node.unbounded {
					specifications = append(specifications, compileTask{kind: taskStar, node: node.children[0]})
				} else {
					for index := node.minimum; index < node.maximum; index++ {
						specifications = append(specifications, compileTask{kind: taskOptional, node: node.children[0]})
					}
				}
				tasks = append(tasks, compileTask{kind: taskConcat, count: len(specifications)})
				for index := len(specifications) - 1; index >= 0; index-- {
					specification := specifications[index]
					if specification.kind == taskOptional || specification.kind == taskStar {
						tasks = append(tasks, specification)
						tasks = append(tasks, compileTask{kind: taskBuild, node: specification.node})
					} else {
						tasks = append(tasks, specification)
					}
				}
			default:
				return nil, errors.New("unknown I-Regexp syntax node")
			}
		case taskOptional, taskStar:
			if len(results) == 0 {
				return nil, errors.New("invalid I-Regexp compiler stack")
			}
			body := results[len(results)-1]
			results = results[:len(results)-1]
			start, err := newState()
			if err != nil {
				return nil, err
			}
			end, err := newState()
			if err != nil {
				return nil, err
			}
			addEpsilon(start, body.start)
			addEpsilon(body.end, end)
			if task.kind == taskOptional {
				addEpsilon(start, end)
			} else {
				addEpsilon(start, end)
				addEpsilon(body.end, body.start)
			}
			results = append(results, fragment{start: start, end: end})
		case taskConcat:
			if len(results) < task.count {
				return nil, errors.New("invalid I-Regexp compiler stack")
			}
			fragments := make([]fragment, task.count)
			for index := task.count - 1; index >= 0; index-- {
				fragments[index] = results[len(results)-1]
				results = results[:len(results)-1]
			}
			if task.count == 0 {
				start, err := newState()
				if err != nil {
					return nil, err
				}
				end, err := newState()
				if err != nil {
					return nil, err
				}
				addEpsilon(start, end)
				results = append(results, fragment{start: start, end: end})
			} else {
				for index := 0; index+1 < len(fragments); index++ {
					addEpsilon(fragments[index].end, fragments[index+1].start)
				}
				results = append(results, fragment{start: fragments[0].start, end: fragments[len(fragments)-1].end})
			}
		case taskAlternate:
			if len(results) < task.count {
				return nil, errors.New("invalid I-Regexp compiler stack")
			}
			branches := make([]fragment, task.count)
			for index := task.count - 1; index >= 0; index-- {
				branches[index] = results[len(results)-1]
				results = results[:len(results)-1]
			}
			start, err := newState()
			if err != nil {
				return nil, err
			}
			end, err := newState()
			if err != nil {
				return nil, err
			}
			for _, branch := range branches {
				addEpsilon(start, branch.start)
				addEpsilon(branch.end, end)
			}
			results = append(results, fragment{start: start, end: end})
		}
	}
	if len(results) != 1 {
		return nil, errors.New("invalid I-Regexp compiler result")
	}
	machine.start = results[0].start
	machine.accept = results[0].end
	return machine, nil
}

type dfaTransition struct {
	chars runeSet
	to    int
}

type dfaState struct {
	subset      []int
	accept      bool
	transitions []dfaTransition
}

type intervalEvent struct {
	position int64
	dest     int
	delta    int
}

func determinize(machine *nfa, budget *workBudget) ([]dfaState, int, error) {
	visited := make([]uint32, len(machine.states))
	var visitEpoch uint32
	var closureStack, closureOutput []int
	closure := func(seed []int) ([]int, error) {
		visitEpoch++
		if visitEpoch == 0 {
			clear(visited)
			visitEpoch = 1
		}
		closureStack = append(closureStack[:0], seed...)
		for len(closureStack) > 0 {
			if err := budget.consume(1); err != nil {
				return nil, err
			}
			stateID := closureStack[len(closureStack)-1]
			closureStack = closureStack[:len(closureStack)-1]
			if stateID < 0 || stateID >= len(machine.states) || visited[stateID] == visitEpoch {
				continue
			}
			visited[stateID] = visitEpoch
			closureStack = append(closureStack, machine.states[stateID].epsilon...)
		}
		if err := budget.consume(len(visited)); err != nil {
			return nil, err
		}
		closureOutput = closureOutput[:0]
		for index, epoch := range visited {
			if epoch == visitEpoch {
				closureOutput = append(closureOutput, index)
			}
		}
		return closureOutput, nil
	}

	states := make([]dfaState, 0)
	stateKeys := make(map[string]int)
	addState := func(subset []int) (int, error) {
		key := subsetKey(subset)
		if existing, ok := stateKeys[key]; ok {
			return existing, nil
		}
		if len(states) >= maxDFAStates {
			return 0, ErrTooComplex
		}
		accept := false
		for _, stateID := range subset {
			if stateID == machine.accept {
				accept = true
				break
			}
		}
		id := len(states)
		states = append(states, dfaState{subset: append([]int(nil), subset...), accept: accept})
		stateKeys[key] = id
		return id, nil
	}

	initial, err := closure([]int{machine.start})
	if err != nil {
		return nil, 0, err
	}
	startID, err := addState(initial)
	if err != nil {
		return nil, 0, err
	}
	totalTransitions := 0
	totalRanges := 0
	// Reuse per-state scratch buffers. The determinizer processes one DFA state
	// at a time, and addState copies each closure subset before the next call.
	events := make([]intervalEvent, 0)
	active := make([]int, len(machine.states))
	byTarget := make(map[int]runeSet)
	var seeds []int
	for currentID := 0; currentID < len(states); currentID++ {
		if err := budget.consume(1); err != nil {
			return nil, 0, err
		}
		events = events[:0]
		clear(active)
		for target, ranges := range byTarget {
			byTarget[target] = ranges[:0]
		}
		for _, nfaID := range states[currentID].subset {
			for _, edge := range machine.states[nfaID].edges {
				for _, interval := range edge.chars {
					if len(events)+2 > maxDFATransitions*4 {
						return nil, 0, ErrTooComplex
					}
					if err := budget.consume(1); err != nil {
						return nil, 0, err
					}
					events = append(events,
						intervalEvent{position: int64(interval.low), dest: edge.to, delta: 1},
						intervalEvent{position: int64(interval.high) + 1, dest: edge.to, delta: -1},
					)
				}
			}
		}
		if len(events) > maxDFATransitions*4 {
			return nil, 0, ErrTooComplex
		}
		if len(events) == 0 {
			continue
		}
		heapSort(events, func(left, right intervalEvent) bool { return left.position < right.position })
		previous := events[0].position
		for eventIndex := 0; eventIndex < len(events); {
			position := events[eventIndex].position
			if previous < position {
				if err := budget.consume(len(active)); err != nil {
					return nil, 0, err
				}
				seeds = seeds[:0]
				for target, count := range active {
					if count > 0 {
						seeds = append(seeds, target)
					}
				}
				if len(seeds) > 0 {
					low := rune(previous)
					high := rune(position - 1)
					nextSubset, closureErr := closure(seeds)
					if closureErr != nil {
						return nil, 0, closureErr
					}
					nextID, addErr := addState(nextSubset)
					if addErr != nil {
						return nil, 0, addErr
					}
					ranges := byTarget[nextID]
					appendScalarRange(&ranges, low, high)
					byTarget[nextID] = ranges
					totalRanges++
					if totalRanges > maxDFARanges {
						return nil, 0, ErrTooComplex
					}
				}
			}
			for eventIndex < len(events) && events[eventIndex].position == position {
				event := events[eventIndex]
				active[event.dest] += event.delta
				if active[event.dest] < 0 {
					return nil, 0, errors.New("invalid I-Regexp interval sweep")
				}
				eventIndex++
			}
			previous = position
		}

		transitions := make([]dfaTransition, 0, len(byTarget))
		for target, ranges := range byTarget {
			if len(ranges) == 0 {
				continue
			}
			ranges = normalizeRuneSet(ranges)
			if len(ranges) > 0 {
				transitions = append(transitions, dfaTransition{chars: ranges, to: target})
			}
		}
		heapSort(transitions, func(left, right dfaTransition) bool { return left.to < right.to })
		states[currentID].transitions = transitions
		totalTransitions += len(transitions)
		if totalTransitions > maxDFATransitions {
			return nil, 0, ErrTooComplex
		}
	}
	return states, startID, nil
}

func subsetKey(subset []int) string {
	buffer := make([]byte, len(subset)*2)
	for index, stateID := range subset {
		buffer[index*2] = byte(stateID)
		buffer[index*2+1] = byte(stateID >> 8)
	}
	return string(buffer)
}

// DebugString is intentionally small and is used by tests and diagnostics.
func (p *Program) DebugString() string {
	if p == nil {
		return "<nil>"
	}
	return fmt.Sprintf("I-Regexp DFA: %d states, %d feasible lengths", len(p.states), len(p.feasibleLengths))
}

// SyntaxReference returns the normative syntax source used by this package.
func SyntaxReference() string {
	return "RFC 9485 (I-Regexp), Section 3"
}
