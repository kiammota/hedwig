package iregexp

import (
	"bytes"
	"context"
	crand "crypto/rand"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

func TestRFC9485GenerationAndMatching(t *testing.T) {
	cases := []struct {
		name    string
		pattern string
		valid   func(string) bool
	}{
		{name: "comma literal", pattern: "A,B", valid: func(value string) bool { return value == "A,B" }},
		{name: "all RFC single-character escapes", pattern: `\(\)\*\+\-\.\?\[\\\]\^\{\|\}`, valid: func(value string) bool { return value == "()*+-.?[\\]^{|}" }},
		{name: "numeric", pattern: "[0-9]{6}", valid: func(value string) bool { return len(value) == 6 && allIn(value, "0123456789") }},
		{name: "alphanumeric", pattern: "[A-Z0-9]{4}-[A-Z0-9]{4}", valid: func(value string) bool {
			return len(value) == 9 && value[4] == '-' && allIn(value[:4]+value[5:], "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789")
		}},
		{name: "groups and alternation", pattern: "(AB|CD)[0-9]{2}", valid: func(value string) bool {
			return (strings.HasPrefix(value, "AB") || strings.HasPrefix(value, "CD")) && len(value) == 4 && allIn(value[2:], "0123456789")
		}},
		{name: "unicode category", pattern: `\p{Lu}{2}\p{Nd}{2}`, valid: func(value string) bool {
			return utf8.RuneCountInString(value) == 4
		}},
		{name: "quantifiers", pattern: `A+B?C*`, valid: func(value string) bool {
			return strings.HasPrefix(value, "A")
		}},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			program, err := Compile(test.pattern)
			if err != nil {
				t.Fatalf("Compile(%q): %v", test.pattern, err)
			}
			for index := 0; index < 50; index++ {
				value, err := program.GenerateContext(context.Background(), bytes.NewReader(bytes.Repeat([]byte{byte(index + 1)}, 4096)))
				if err != nil {
					// A deterministic byte reader may be too biased for rejection sampling.
					// Use crypto/rand through Generate in this case.
					value, err = Generate(context.Background(), test.pattern, nil)
				}
				if err != nil {
					t.Fatal(err)
				}
				if !program.Match(value) || !test.valid(value) {
					t.Fatalf("generated %q does not satisfy %q", value, test.pattern)
				}
			}
		})
	}
}

func TestGeneratedValuesMatchIndependentRegexpOracle(t *testing.T) {
	cases := []string{
		`[0-9]{6}`,
		`[A-Z0-9]{4}-[A-Z0-9]{4}`,
		`(AB|CD)[0-9]{2}`,
		`A+B?C*`,
		`[^0-9]{2}`,
		`[\p{Lu}0-9]{4}`,
	}
	for _, pattern := range cases {
		oracle, err := regexp.Compile(`^(?:` + pattern + `)$`)
		if err != nil {
			t.Fatalf("test oracle could not compile %q: %v", pattern, err)
		}
		program, err := Compile(pattern)
		if err != nil {
			t.Fatalf("Compile(%q): %v", pattern, err)
		}
		for index := 0; index < 40; index++ {
			value, err := Generate(context.Background(), pattern, crand.Reader)
			if err != nil {
				t.Fatalf("Generate(%q): %v", pattern, err)
			}
			if !oracle.MatchString(value) || !program.Match(value) {
				t.Fatalf("generated %q does not match independent oracle for %q", value, pattern)
			}
		}
	}
}

func TestASCIICharacterClassesMatchRFC9485Ranges(t *testing.T) {
	for character := rune(0); character < 0x80; character++ {
		wantNormal := character <= 0x27 || character == ',' || character == '-' ||
			(character >= 0x2F && character <= 0x3E) ||
			(character >= 0x40 && character <= 0x5A) ||
			(character >= 0x5E && character <= 0x7A) || character >= 0x7E
		if got := isNormalChar(character); got != wantNormal {
			t.Errorf("isNormalChar(%U) = %v, want %v", character, got, wantNormal)
		}

		wantClass := character <= 0x2C ||
			(character >= 0x2E && character <= 0x5A) || character >= 0x5E
		if got := isClassChar(character); got != wantClass {
			t.Errorf("isClassChar(%U) = %v, want %v", character, got, wantClass)
		}
	}
}

func TestAllRFCUnicodeGeneralCategoryNamesCompile(t *testing.T) {
	categories := []string{
		"L", "Ll", "Lm", "Lo", "Lt", "Lu",
		"M", "Mc", "Me", "Mn",
		"N", "Nd", "Nl", "No",
		"P", "Pc", "Pd", "Pe", "Pf", "Pi", "Po", "Ps",
		"Z", "Zl", "Zp", "Zs",
		"S", "Sc", "Sk", "Sm", "So",
		"C", "Cc", "Cf", "Cn", "Co",
	}
	for _, category := range categories {
		if _, err := Compile(`\p{` + category + `}`); err != nil {
			t.Errorf("RFC Unicode category %q did not compile: %v", category, err)
		}
	}
}

func TestRFCNormalCharacterComma(t *testing.T) {
	program, err := Compile("A,B")
	if err != nil {
		t.Fatalf("comma is a valid RFC 9485 NormalChar: %v", err)
	}
	value, err := program.GenerateContext(context.Background(), crand.Reader)
	if err != nil || value != "A,B" || !program.Match("A,B") {
		t.Fatalf("comma literal generated %q, err=%v", value, err)
	}
}

func TestUnicodeClassesAndEscapes(t *testing.T) {
	cases := []struct {
		pattern string
		valid   func(string) bool
	}{
		{pattern: `[A-F0-5]{8}`, valid: func(s string) bool { return len(s) == 8 && allIn(s, "ABCDEF012345") }},
		{pattern: `\p{L}{3}`, valid: func(s string) bool { return utf8.RuneCountInString(s) == 3 }},
		{pattern: `[\p{Lu}0-9]{4}`, valid: func(s string) bool { return utf8.RuneCountInString(s) == 4 }},
		{pattern: `[^0-9]{2}`, valid: func(s string) bool { return utf8.RuneCountInString(s) == 2 && !strings.ContainsAny(s, "0123456789") }},
		{pattern: `\-\+\?\n`, valid: func(s string) bool { return s == "-+?\n" }},
	}
	for _, test := range cases {
		program, err := Compile(test.pattern)
		if err != nil {
			t.Fatalf("Compile(%q): %v", test.pattern, err)
		}
		value, err := program.GenerateContext(context.Background(), bytes.NewReader(bytes.Repeat([]byte{0x7f}, 4096)))
		if err != nil {
			value, err = Generate(context.Background(), test.pattern, nil)
		}
		if err != nil {
			t.Fatalf("Generate(%q): %v", test.pattern, err)
		}
		if !program.Match(value) || !test.valid(value) {
			t.Fatalf("generated %q does not satisfy %q", value, test.pattern)
		}
	}
}

func TestUnicodeGeneralCategoryCompleteness(t *testing.T) {
	// U+10FFFF is a Unicode noncharacter and has General Category Cn.
	for _, pattern := range []string{`\p{Cn}`, `\p{C}`, `\P{Lu}`} {
		program, err := Compile(pattern)
		if err != nil {
			t.Fatalf("Compile(%q): %v", pattern, err)
		}
		if !program.Match("\U0010FFFF") {
			t.Errorf("%q should match U+10FFFF", pattern)
		}
	}
	program, err := Compile(`\P{Cn}`)
	if err != nil {
		t.Fatal(err)
	}
	if program.Match("\U0010FFFF") || !program.Match("A") {
		t.Fatal(`\P{Cn} complement is incorrect`)
	}
}

func TestCaretAndDollarAreLiteralIRegexpCharacters(t *testing.T) {
	program, err := Compile("^$")
	if err != nil {
		t.Fatal(err)
	}
	value, err := program.GenerateContext(context.Background(), crand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if value != "^$" || !program.Match("^$") || program.Match("anything") {
		t.Fatalf("I-Regexp treats ^ and $ as literals, generated %q", value)
	}
}

func TestNonBMPUnicodeRangeGeneratesScalarValues(t *testing.T) {
	program, err := Compile(`[😀-🙏]{1}`)
	if err != nil {
		t.Fatal(err)
	}
	for index := 0; index < 100; index++ {
		value, generateErr := program.GenerateContext(context.Background(), crand.Reader)
		if generateErr != nil {
			t.Fatal(generateErr)
		}
		characters := []rune(value)
		if len(characters) != 1 || characters[0] < '😀' || characters[0] > '🙏' || !program.Match(value) {
			t.Fatalf("generated non-BMP value %q outside requested range", value)
		}
	}
}

func TestDotExcludesLineTerminators(t *testing.T) {
	program, err := Compile(`.`)
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"\n", "\r"} {
		if program.Match(value) {
			t.Errorf("dot unexpectedly matched %q", value)
		}
	}
	if !program.Match("A") || !program.Match("é") {
		t.Fatal("dot must match non-line-terminating Unicode scalar values")
	}
}

func TestCompileHonorsCancellationAndComplexityLimits(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := CompileContext(ctx, strings.Repeat("a", MaxPatternBytes)); err == nil {
		t.Fatal("expected canceled compile")
	}
	// Many nested alternations force determinization to respect its state cap.
	pattern := strings.Repeat("(", 33) + "A" + strings.Repeat(")", 33)
	if _, err := Compile(pattern); err == nil {
		t.Fatal("expected excessive nesting to be rejected")
	}
}

func TestOutputLengthBoundaries(t *testing.T) {
	one, err := Compile("A")
	if err != nil {
		t.Fatal(err)
	}
	value, err := one.GenerateContext(context.Background(), bytes.NewReader([]byte{0, 0, 0, 0}))
	if err != nil || value != "A" {
		t.Fatalf("one-character output = %q, %v", value, err)
	}

	maximum, err := Compile(`[A-Z0-9]{256}`)
	if err != nil {
		t.Fatalf("Compile max-length expression: %v", err)
	}
	value, err = maximum.GenerateContext(context.Background(), bytes.NewReader(bytes.Repeat([]byte{0x91}, 4096)))
	if err != nil {
		value, err = Generate(context.Background(), `[A-Z0-9]{256}`, nil)
	}
	if err != nil {
		t.Fatal(err)
	}
	if utf8.RuneCountInString(value) != 256 || !maximum.Match(value) {
		t.Fatalf("maximum output has %d runes or does not match", utf8.RuneCountInString(value))
	}
}

func TestInvalidAndUnsupportedExpressions(t *testing.T) {
	for _, pattern := range []string{
		`\d+`, `\w+`, `\s+`, `\S+`, `\W+`, `\D+`, `(?=a)a`, `a\1`, `[^]`, `[]`, `[z-a]`, `[A-\p{Lu}]`, `a{,3}`, `a{4,2}`, `a{2`, `(`, `a)`, `a**`, `\p{IsBasicLatin}`, `\p{LC}`, `\x41`, `A{257,x}`, `A{257,256}`, `A{999999999999999999,100000000000000000}`,
	} {
		if _, err := Compile(pattern); err == nil {
			t.Errorf("Compile(%q) unexpectedly succeeded", pattern)
		}
	}
	if _, err := Compile(strings.Repeat("a", MaxPatternBytes+1)); err == nil {
		t.Fatal("oversized pattern unexpectedly succeeded")
	}
	if _, err := Compile("()"); err != ErrNoOutput {
		t.Fatalf("empty-only expression error = %v, want ErrNoOutput", err)
	}
	if _, err := Compile("A{257}"); !errors.Is(err, ErrNoOutput) {
		t.Fatalf("expression with minimum length above 256 returned %v, want ErrNoOutput", err)
	}
}

func TestBoundedUnlimitedQuantifiersNeverTruncate(t *testing.T) {
	program, err := Compile(`A*B`)
	if err != nil {
		t.Fatal(err)
	}
	for length := 1; length <= MaxOutputRunes; length++ {
		value, err := program.GenerateContext(context.Background(), bytes.NewReader(bytes.Repeat([]byte{byte(length)}, 4096)))
		if err != nil {
			value, err = Generate(context.Background(), `A*B`, nil)
		}
		if err != nil {
			t.Fatal(err)
		}
		if utf8.RuneCountInString(value) < 1 || utf8.RuneCountInString(value) > MaxOutputRunes || !program.Match(value) {
			t.Fatalf("invalid bounded output %q", value)
		}
	}
}

func TestConcurrentProgramGeneration(t *testing.T) {
	program, err := Compile(`[A-Z0-9]{4}-[A-Z0-9]{4}`)
	if err != nil {
		t.Fatal(err)
	}
	const workers = 24
	var wait sync.WaitGroup
	errors := make(chan error, workers)
	for worker := 0; worker < workers; worker++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			for index := 0; index < 20; index++ {
				value, generateErr := program.GenerateContext(context.Background(), crand.Reader)
				if generateErr != nil {
					errors <- generateErr
					return
				}
				if !program.Match(value) {
					errors <- fmt.Errorf("generated value %q did not match", value)
					return
				}
			}
		}()
	}
	wait.Wait()
	close(errors)
	for err := range errors {
		t.Error(err)
	}
}

func TestSingleCharacterDistribution(t *testing.T) {
	const samples = 5000
	counts := make([]int, 10)
	for index := 0; index < samples; index++ {
		value, err := Generate(context.Background(), `[0-9]`, nil)
		if err != nil {
			t.Fatal(err)
		}
		counts[value[0]-'0']++
	}
	for digit, count := range counts {
		if count < 400 || count > 600 {
			t.Errorf("digit %d appeared %d times; expected a broadly uniform distribution", digit, count)
		}
	}
}

func TestChannelLengthLimitSelectsOnlyCompleteEligibleMatches(t *testing.T) {
	value, err := GenerateWithMax(context.Background(), `(A{6}|B{16})`, crand.Reader, 15)
	if err != nil {
		t.Fatal(err)
	}
	if value != "AAAAAA" {
		t.Fatalf("generated %q, want the complete six-character alternative", value)
	}
	if _, err := GenerateWithMax(context.Background(), `B{16}`, crand.Reader, 15); !errors.Is(err, ErrNoOutput) {
		t.Fatalf("16-character-only expression returned %v, want ErrNoOutput", err)
	}
}

func TestLargeRFCQuantifierBoundsAreIntersectedWithOutputLimit(t *testing.T) {
	for _, pattern := range []string{"A{1,257}", "A{1,999999999999999999999999999999999}", "A{0,999999999999999999999999999999999}"} {
		program, err := Compile(pattern)
		if err != nil {
			t.Fatalf("Compile(%q): %v", pattern, err)
		}
		value, err := program.GenerateContext(context.Background(), crand.Reader)
		if err != nil {
			t.Fatalf("Generate(%q): %v", pattern, err)
		}
		length := utf8.RuneCountInString(value)
		if length < 1 || length > MaxOutputRunes || !program.Match(value) {
			t.Fatalf("generated length %d is outside the permitted language for %q", length, pattern)
		}
	}
}

func TestAcceptedLengthDistribution(t *testing.T) {
	const samples = 5000
	counts := map[int]int{}
	for index := 0; index < samples; index++ {
		value, err := Generate(context.Background(), `A|BB`, crand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		counts[utf8.RuneCountInString(value)]++
	}
	for _, length := range []int{1, 2} {
		if counts[length] < 2200 || counts[length] > 2800 {
			t.Errorf("length %d selected %d times; expected approximately uniform selection", length, counts[length])
		}
	}
}

func TestGenerationCapacityIsBounded(t *testing.T) {
	for index := 0; index < cap(generationSlots); index++ {
		generationSlots <- struct{}{}
	}
	defer func() {
		for index := 0; index < cap(generationSlots); index++ {
			<-generationSlots
		}
	}()
	if _, err := GenerateWithMax(context.Background(), "A", crand.Reader, MaxOutputRunes); err != ErrCapacity {
		t.Fatalf("GenerateWithMax under saturated capacity returned %v, want ErrCapacity", err)
	}
}

func TestComplexUnicodePatternStopsAtWorkBudget(t *testing.T) {
	pattern := strings.Repeat(`\p{L}`, 100)
	if _, err := Compile(pattern); err != ErrTooComplex {
		t.Fatalf("expected Unicode-heavy expression to exceed the work budget, got %v", err)
	}
}

func allIn(value, allowed string) bool {
	for _, character := range value {
		if !strings.ContainsRune(allowed, character) {
			return false
		}
	}
	return true
}

func FuzzCompileNeverPanics(f *testing.F) {
	for _, seed := range []string{
		`[0-9]{6}`,
		`[A-Z0-9]{4}-[A-Z0-9]{4}`,
		`(AB|CD)[0-9]{2}`,
		`[^]`,
		`\p{Lu}{2}\p{Nd}{4}`,
		`A*B`,
		`[A-\p{Lu}]`,
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, pattern string) {
		if len(pattern) > MaxPatternBytes {
			pattern = pattern[:MaxPatternBytes]
		}
		_, _ = Compile(pattern)
	})
}
