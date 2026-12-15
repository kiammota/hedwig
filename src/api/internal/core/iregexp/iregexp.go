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
	ErrCapacity       = errors.New("code generation capacity is temporarily exhausted")
)

// Generation is deliberately bounded. Pattern compilation and dynamic
// feasibility analysis can allocate memory, so only a small number of
// untrusted expressions are processed at once.
var generationSlots = make(chan struct{}, 4)

// Program is an immutable deterministic automaton compiled from an I-Regexp.
// Its methods are safe for concurrent use.
type Program struct {
	states          []dfaState
	start           int
	canFinish       [][]bool // [remaining rune count][state]
	feasibleLengths []int
}

// Generate compiles pattern and returns one string accepted by the complete
// I-Regexp. Length is selected uniformly from feasible lengths. At each step,
// the next Unicode scalar is selected uniformly from all characters that keep
// the remaining suffix feasible. crypto/rand.Int uses rejection sampling, so
// interval cardinalities do not introduce modulo bias.
func Generate(ctx context.Context, pattern string, random io.Reader) (string, error) {
	return GenerateWithMax(ctx, pattern, random, MaxOutputRunes)
}

// GenerateWithMax compiles pattern and generates a value no longer than maxRunes.
// It never truncates: only lengths accepted by the complete expression are eligible.
func GenerateWithMax(ctx context.Context, pattern string, random io.Reader, maxRunes int) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case generationSlots <- struct{}{}:
		defer func() { <-generationSlots }()
	default:
		return "", ErrCapacity
	}

	if random == nil {
		random = crand.Reader
	}
	program, err := CompileContext(ctx, pattern)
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

	canFinish := make([][]bool, MaxOutputRunes+1)
	canFinish[0] = make([]bool, len(states))
	for i := range states {
		canFinish[0][i] = states[i].accept
	}
	for remaining := 1; remaining <= MaxOutputRunes; remaining++ {
		if err := budget.consume(1); err != nil {
			return nil, err
		}
		row := make([]bool, len(states))
		previous := canFinish[remaining-1]
		for stateID := range states {
			for _, transition := range states[stateID].transitions {
				if err := budget.consume(1); err != nil {
					return nil, err
				}
				if previous[transition.to] {
					row[stateID] = true
					break
				}
			}
		}
		canFinish[remaining] = row
	}

	feasible := make([]int, 0, MaxOutputRunes)
	for length := MinOutputRunes; length <= MaxOutputRunes; length++ {
		if canFinish[length][start] {
			feasible = append(feasible, length)
		}
	}
	if len(feasible) == 0 {
		return nil, ErrNoOutput
	}
	return &Program{states: states, start: start, canFinish: canFinish, feasibleLengths: feasible}, nil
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
	eligible := 0
	for _, length := range p.feasibleLengths {
		if length <= maxRunes {
			eligible++
		}
	}
	if eligible == 0 {
		return "", fmt.Errorf("%w: expression has no non-empty result within %d characters", ErrNoOutput, maxRunes)
	}
	lengthIndex, err := crand.Int(random, big.NewInt(int64(eligible)))
	if err != nil {
		return "", fmt.Errorf("secure random source: %w", err)
	}
	length := 0
	for _, candidate := range p.feasibleLengths {
		if candidate > maxRunes {
			continue
		}
		if lengthIndex.Sign() == 0 {
			length = candidate
			break
		}
		lengthIndex.Sub(lengthIndex, big.NewInt(1))
	}
	output := make([]rune, 0, length)
	stateID := p.start

	for remaining := length; remaining > 0; remaining-- {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		default:
		}

		var total uint64
		for _, transition := range p.states[stateID].transitions {
			if p.canFinish[remaining-1][transition.to] {
				total += transition.chars.cardinality()
			}
		}
		if total == 0 {
			return "", errors.New("compiled I-Regexp has no feasible transition")
		}
		choice, err := crand.Int(random, new(big.Int).SetUint64(total))
		if err != nil {
			return "", fmt.Errorf("secure random source: %w", err)
		}
		index := choice.Uint64()
		selected := false
		for _, transition := range p.states[stateID].transitions {
			if !p.canFinish[remaining-1][transition.to] {
				continue
			}
			count := transition.chars.cardinality()
			if index < count {
				output = append(output, transition.chars.at(index))
				stateID = transition.to
				selected = true
				break
			}
			index -= count
		}
		if !selected {
			return "", errors.New("compiled I-Regexp transition selection failed")
		}
	}

	return string(output), nil
}

// Match reports whether value is matched by the complete expression.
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
}

type parseFrame struct {
	branches []*syntaxNode
	sequence []*syntaxNode
}

func finishSequence(frame *parseFrame) *syntaxNode {
	if len(frame.sequence) == 0 {
		return &syntaxNode{kind: nodeEmpty}
	}
	if len(frame.sequence) == 1 {
		return frame.sequence[0]
	}
	children := append([]*syntaxNode(nil), frame.sequence...)
	return &syntaxNode{kind: nodeConcat, children: children}
}

func finishExpression(frame *parseFrame) *syntaxNode {
	branch := finishSequence(frame)
	if len(frame.branches) == 0 {
		return branch
	}
	branches := append(append([]*syntaxNode(nil), frame.branches...), branch)
	return &syntaxNode{kind: nodeAlternate, children: branches}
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
		return nil, index, fmt.Errorf("%w: no result can satisfy the %d-character output limit", ErrNoOutput, MaxOutputRunes)
	}
	if unbounded || maximum > MaxOutputRunes {
		maximum = MaxOutputRunes
	}
	return &syntaxNode{kind: nodeRepeat, children: []*syntaxNode{atom}, minimum: minimum, maximum: maximum, unbounded: unbounded}, index, nil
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
// intersects its language with the 1..256 scalar-value output range.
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
	states []nfaState
	start  int
	accept int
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
				machine.states[start].edges = append(machine.states[start].edges, nfaEdge{chars: node.chars, to: end})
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
	closure := func(seed []int) ([]int, error) {
		visitEpoch++
		if visitEpoch == 0 {
			clear(visited)
			visitEpoch = 1
		}
		stack := append([]int(nil), seed...)
		for len(stack) > 0 {
			if err := budget.consume(1); err != nil {
				return nil, err
			}
			stateID := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if stateID < 0 || stateID >= len(machine.states) || visited[stateID] == visitEpoch {
				continue
			}
			visited[stateID] = visitEpoch
			stack = append(stack, machine.states[stateID].epsilon...)
		}
		if err := budget.consume(len(visited)); err != nil {
			return nil, err
		}
		out := make([]int, 0)
		for index, epoch := range visited {
			if epoch == visitEpoch {
				out = append(out, index)
			}
		}
		return out, nil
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
	for currentID := 0; currentID < len(states); currentID++ {
		if err := budget.consume(1); err != nil {
			return nil, 0, err
		}
		events := make([]intervalEvent, 0)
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
		active := make([]int, len(machine.states))
		byTarget := make(map[int]runeSet)
		previous := events[0].position
		for eventIndex := 0; eventIndex < len(events); {
			position := events[eventIndex].position
			if previous < position {
				if err := budget.consume(len(active)); err != nil {
					return nil, 0, err
				}
				seeds := make([]int, 0)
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
