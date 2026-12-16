package iregexp

import (
	"bytes"
	"context"
	crand "crypto/rand"
	"errors"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

func TestAlphanumericGenerationAndMatching(t *testing.T) {
	cases := []struct {
		name    string
		pattern string
		valid   func(string) bool
	}{
		{name: "numeric", pattern: "[0-9]{6}", valid: func(value string) bool { return len(value) == 6 && allIn(value, "0123456789") }},
		{name: "alphanumeric", pattern: "[A-Z0-9]{8}", valid: func(value string) bool {
			return len(value) == 8 && allIn(value, "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789")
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
		`[A-Z0-9]{8}`,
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
		_, err := Compile(`\p{` + category + `}`)
		if err != nil && !errors.Is(err, ErrNoOutput) && !errors.Is(err, ErrUnsafeOutput) {
			t.Errorf("RFC Unicode category %q was rejected as invalid syntax: %v", category, err)
		}
	}
}

func TestRFCNormalCharacterCommaIsFilteredFromOutput(t *testing.T) {
	if !isNormalChar(',') {
		t.Fatal("comma must remain a valid RFC 9485 NormalChar")
	}
	if _, err := parse("A,B", &workBudget{ctx: context.Background()}); err != nil {
		t.Fatalf("comma literal is invalid I-Regexp syntax: %v", err)
	}
	if _, err := Compile("A,B"); !errors.Is(err, ErrUnsafeOutput) {
		t.Fatalf("Compile(A,B) = %v, want ErrUnsafeOutput because comma is outside the code alphabet", err)
	}
}

func TestUnicodeClassesAndEscapes(t *testing.T) {
	cases := []struct {
		pattern string
		valid   func(string) bool
	}{
		{pattern: `[A-F0-5]{8}`, valid: func(s string) bool { return len(s) == 8 && allIn(s, "ABCDEF012345") }},
		{pattern: `\p{L}{3}`, valid: func(s string) bool {
			return utf8.RuneCountInString(s) == 3 && allIn(s, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz")
		}},
		{pattern: `[\p{Lu}0-9]{4}`, valid: func(s string) bool { return utf8.RuneCountInString(s) == 4 }},
		{pattern: `[^0-9]{2}`, valid: func(s string) bool { return utf8.RuneCountInString(s) == 2 && !strings.ContainsAny(s, "0123456789") }},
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

func TestRFC9485EscapedPunctuationParsesButIsNotGenerated(t *testing.T) {
	pattern := `\(\)\+\-\.\?\[\\\]\^\{\|\}`
	if _, err := parse(pattern, &workBudget{ctx: context.Background()}); err != nil {
		t.Fatalf("escaped punctuation is valid I-Regexp syntax: %v", err)
	}
	if _, err := Compile(pattern); !errors.Is(err, ErrUnsafeOutput) {
		t.Fatalf("Compile(%q) = %v, want ErrUnsafeOutput", pattern, err)
	}
	if _, err := Compile(`\-\+\?`); !errors.Is(err, ErrUnsafeOutput) {
		t.Fatalf("Compile(escaped punctuation) = %v, want ErrUnsafeOutput", err)
	}
}

func TestUnicodeGeneralCategoryIsFilteredToSafeOutputAlphabet(t *testing.T) {
	for _, pattern := range []string{`\p{Cn}`, `\p{C}`, `\p{Cf}`, `\p{Zs}`} {
		if _, err := Compile(pattern); !errors.Is(err, ErrUnsafeOutput) {
			t.Errorf("Compile(%q) = %v, want ErrUnsafeOutput after safe-alphabet filtering", pattern, err)
		}
	}
	program, err := Compile(`\P{Lu}`)
	if err != nil {
		t.Fatal(err)
	}
	if !program.Match("0") || program.Match("A") || program.Match(" ") || program.Match("é") {
		t.Fatal(`\P{Lu} did not intersect its language with ASCII alphanumeric characters`)
	}
	program, err = Compile(`\P{Cn}`)
	if err != nil {
		t.Fatal(err)
	}
	if !program.Match("A") || program.Match("\u202E") || program.Match("\u200B") {
		t.Fatal(`\P{Cn} produced a value outside the safe output alphabet`)
	}
}

func TestUnsafeMarkupCharactersCannotBeGenerated(t *testing.T) {
	for _, pattern := range []string{`"`, `'`, `&`, `<`, `>`, `\*`, `_`, `~`, "`", `HW_[0-9]{4}`, `12 34`} {
		if _, err := Compile(pattern); !errors.Is(err, ErrUnsafeOutput) {
			t.Errorf("Compile(%q) = %v, want ErrUnsafeOutput for a required character outside the safe alphabet", pattern, err)
		}
	}

	// Optional members outside the alphabet are filtered out, not generated.
	class, err := Compile(`[A-Z_]{6}`)
	if err != nil {
		t.Fatalf("Compile([A-Z_]{6}): %v", err)
	}
	if got, want := class.CodeSpaceSize().String(), "308915776"; got != want {
		t.Fatalf("filtered character-class space = %s, want 26^6 = %s", got, want)
	}

	program, err := Compile(`[!-~]{1}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, character := range []rune("\"'&<>*_~`") {
		if program.Match(string(character)) {
			t.Errorf("printable range accepted unsafe message character %q", character)
		}
	}
	for _, character := range []rune("0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz") {
		if !program.Match(string(character)) {
			t.Errorf("printable range rejected allowed ASCII alphanumeric %q", character)
		}
	}
	for _, character := range []rune("!#$%()+,-./:;=?@[\\]^_`{|}~") {
		if program.Match(string(character)) {
			t.Errorf("printable range accepted disallowed punctuation %q", character)
		}
	}
}

func TestUnsafeOutputErrorAlsoMatchesNoOutput(t *testing.T) {
	for _, pattern := range []string{`[ ]`, `HW_[0-9]{4}`} {
		_, err := Compile(pattern)
		if !errors.Is(err, ErrUnsafeOutput) {
			t.Errorf("Compile(%q) = %v, want ErrUnsafeOutput", pattern, err)
		}
		if !errors.Is(err, ErrNoOutput) {
			t.Errorf("Compile(%q) error %v should also match ErrNoOutput", pattern, err)
		}
	}

	// `a?` is an optional repetition, not a literal `a?`: its non-empty
	// generation language contains exactly "a". The empty-only form is a{0}.
	optional, err := Compile(`a?`)
	if err != nil {
		t.Fatalf("Compile(a?): %v", err)
	}
	if got := optional.CodeSpaceSize().String(); got != "1" || !optional.Match("a") {
		t.Fatalf("a? code-space size = %s, Match(a)=%v, want one non-empty result", got, optional.Match("a"))
	}
	if _, err := Compile(`a{0}`); !errors.Is(err, ErrNoOutput) {
		t.Fatalf("Compile(a{0}) = %v, want ErrNoOutput for empty-only language", err)
	}
}

func TestProgramReportsFilteredOutputConservatively(t *testing.T) {
	cases := []struct {
		pattern string
		want    bool
	}{
		{pattern: `[A-Z]{6}`, want: false},
		{pattern: `[A-Z_]{6}`, want: true},
		{pattern: `.{1}`, want: true},
		{pattern: `\p{L}{2}`, want: true},
		// The removed branch does not prevent the remaining branch from
		// generating output; FilteredOutput is intentionally conservative.
		{pattern: `A|é`, want: true},
	}
	for _, test := range cases {
		program, err := Compile(test.pattern)
		if err != nil {
			t.Fatalf("Compile(%q): %v", test.pattern, err)
		}
		if got := program.FilteredOutput(); got != test.want {
			t.Errorf("FilteredOutput(%q) = %v, want %v", test.pattern, got, test.want)
		}
	}
	var nilProgram *Program
	if nilProgram.FilteredOutput() {
		t.Fatal("nil Program.FilteredOutput() = true, want false")
	}
}

func TestExactCodeSpaceSizes(t *testing.T) {
	cases := []struct {
		pattern string
		want    string
	}{
		{pattern: `.{1}`, want: "62"},
		{pattern: `[0-9]{6}`, want: "1000000"},
		{pattern: `(a?){300}`, want: "256"},
	}
	for _, test := range cases {
		program, err := Compile(test.pattern)
		if err != nil {
			t.Fatalf("Compile(%q): %v", test.pattern, err)
		}
		if got := program.CodeSpaceSize().String(); got != test.want {
			t.Errorf("CodeSpaceSize(%q) = %s, want %s", test.pattern, got, test.want)
		}
	}
}

func TestCaretAndDollarAreLiteralButOutsideOutputAlphabet(t *testing.T) {
	if _, err := parse("^$", &workBudget{ctx: context.Background()}); err != nil {
		t.Fatalf("I-Regexp treats ^ and $ as literals: %v", err)
	}
	if _, err := Compile("^$"); !errors.Is(err, ErrUnsafeOutput) {
		t.Fatalf("Compile(^$) = %v, want ErrUnsafeOutput", err)
	}
}

func TestNonASCIIOutputIsRejected(t *testing.T) {
	for _, pattern := range []string{"é", `[😀-🙏]{1}`} {
		if _, err := Compile(pattern); !errors.Is(err, ErrUnsafeOutput) {
			t.Errorf("Compile(%q) = %v, want ErrUnsafeOutput for non-ASCII-only language", pattern, err)
		}
	}
	program, err := Compile(`\p{Nd}{1}`)
	if err != nil {
		t.Fatal(err)
	}
	value, generateErr := program.GenerateContext(context.Background(), crand.Reader)
	if generateErr != nil || !allIn(value, "0123456789") {
		t.Fatalf("Unicode decimal category generated unsafe value %q, err=%v", value, generateErr)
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
	if !program.Match("A") || !program.Match("9") || program.Match("}") || program.Match("~") || program.Match("*") || program.Match(" ") || program.Match("é") {
		t.Fatal("dot must be intersected with the ASCII alphanumeric output alphabet")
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
	if _, err := Compile(`\d{6}`); err == nil || !strings.Contains(err.Error(), "use [0-9]") {
		t.Fatalf(`\d error should recommend [0-9], got %v`, err)
	}
	if _, err := Compile("()"); err != ErrNoOutput {
		t.Fatalf("empty-only expression error = %v, want ErrNoOutput", err)
	}
	if _, err := Compile("A{257}"); !errors.Is(err, ErrNoOutput) {
		t.Fatalf("expression with minimum length above 256 returned %v, want ErrNoOutput", err)
	}
	nullable, err := Compile(`(a?){300}`)
	if err != nil {
		t.Fatalf("nullable body with a large repeat bound should retain short non-empty outputs: %v", err)
	}
	if got := nullable.CodeSpaceSize().String(); got != "256" {
		t.Fatalf("(a?){300} code-space size = %s, want 256 non-empty strings", got)
	}
	for index := 0; index < 20; index++ {
		value, generateErr := nullable.GenerateContext(context.Background(), crand.Reader)
		if generateErr != nil || value == "" || len(value) > MaxOutputRunes || !nullable.Match(value) {
			t.Fatalf("nullable large-repeat output %q, err=%v", value, generateErr)
		}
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
	program, err := Compile(`[A-Z0-9]{8}`)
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

func TestUniformDistributionAcrossDifferentLengths(t *testing.T) {
	const samples = 5000
	counts := map[int]int{}
	for index := 0; index < samples; index++ {
		value, err := Generate(context.Background(), `A|[0-1]{2}`, crand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		counts[utf8.RuneCountInString(value)]++
	}
	if counts[1] < 800 || counts[1] > 1200 || counts[2] < 3800 || counts[2] > 4200 {
		t.Fatalf("length distribution was %v; expected approximately 20%% one-rune and 80%% two-rune strings", counts)
	}
}

func TestExactCodeSpaceAndEntropy(t *testing.T) {
	program, err := Compile(`A|[0-1]{2}`)
	if err != nil {
		t.Fatal(err)
	}
	if got := program.CodeSpaceSize().String(); got != "5" {
		t.Fatalf("code-space size = %s, want 5", got)
	}
	if got, want := program.EntropyBits(), math.Log2(5); math.Abs(got-want) > 1e-12 {
		t.Fatalf("entropy = %.12f, want %.12f", got, want)
	}
	if got := program.CodeSpaceSizeUpTo(1).String(); got != "1" {
		t.Fatalf("one-character code-space size = %s, want 1", got)
	}
	digits, err := Compile(`[0-9]{4}`)
	if err != nil {
		t.Fatal(err)
	}
	if got := digits.CodeSpaceSize().String(); got != "10000" {
		t.Fatalf("four-digit code-space size = %s, want 10000", got)
	}
	for _, test := range []struct {
		pattern string
		want    string
	}{
		{pattern: `.{1}`, want: "62"},
		{pattern: `[0-9]{6}`, want: "1000000"},
	} {
		program, compileErr := Compile(test.pattern)
		if compileErr != nil {
			t.Fatalf("Compile(%q): %v", test.pattern, compileErr)
		}
		if got := program.CodeSpaceSize().String(); got != test.want {
			t.Errorf("CodeSpaceSize(%q) = %s, want %s", test.pattern, got, test.want)
		}
	}
}

func TestOpenQuantifierSupportsExplicitLengthAndEntropyCeiling(t *testing.T) {
	program, err := Compile(`[0-9]+`)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := program.CodeSpaceSizeUpTo(15).String(), "1111111111111110"; got != want {
		t.Fatalf("15-character bounded code-space = %s, want %s", got, want)
	}
	if entropy := program.EntropyBitsUpTo(15); entropy < 49.9 || entropy > 50.1 {
		t.Fatalf("15-character bounded entropy = %.4f bits, want approximately 50", entropy)
	}
	for index := 0; index < 50; index++ {
		value, generateErr := program.GenerateContextWithMax(context.Background(), crand.Reader, 15)
		if generateErr != nil {
			t.Fatal(generateErr)
		}
		if length := utf8.RuneCountInString(value); length < 1 || length > 15 {
			t.Fatalf("[0-9]+ generated %d characters with a 15-character ceiling", length)
		}
	}
}

func TestUnrankingIsBijectiveOverSmallCodeSpaces(t *testing.T) {
	for _, pattern := range []string{`[0-9]{1,2}`, `a|bc|d{2}`, `.{1}`, `[A-B]{1,2}`, `(A|B)[0-1]?`} {
		program, err := Compile(pattern)
		if err != nil {
			t.Fatalf("Compile(%q): %v", pattern, err)
		}
		spaceSize := program.CodeSpaceSize()
		seen := make(map[string]struct{}, int(spaceSize.Int64()))
		for rank := new(big.Int); rank.Cmp(spaceSize) < 0; rank.Add(rank, big.NewInt(1)) {
			value, unrankErr := program.unrankContext(context.Background(), rank, MaxOutputRunes)
			if unrankErr != nil {
				t.Fatalf("unrank %s for %q: %v", rank, pattern, unrankErr)
			}
			if !program.Match(value) {
				t.Fatalf("rank %s produced %q, which Match rejected for %q", rank, value, pattern)
			}
			if _, duplicate := seen[value]; duplicate {
				t.Fatalf("rank %s produced duplicate value %q for %q", rank, value, pattern)
			}
			seen[value] = struct{}{}
		}
		if got := len(seen); int64(got) != spaceSize.Int64() {
			t.Fatalf("%q produced %d unique values, code-space size is %s", pattern, got, spaceSize)
		}
	}
}

func TestProgramCacheValidatesPatternBeforeUsingCache(t *testing.T) {
	cache := NewProgramCache(4)
	var calls atomic.Int32
	cache.compileProgram = func(ctx context.Context, pattern string) (*Program, error) {
		calls.Add(1)
		return CompileContext(ctx, pattern)
	}

	invalidUTF8 := string([]byte{'A', 0xff})
	for _, test := range []struct {
		pattern string
		want    error
	}{
		{pattern: strings.Repeat("A", 1<<20), want: ErrTooComplex},
		{pattern: invalidUTF8, want: ErrInvalidPattern},
	} {
		if _, err := cache.CompileContext(context.Background(), test.pattern); !errors.Is(err, test.want) {
			t.Errorf("CompileContext(pattern length %d) = %v, want %v", len(test.pattern), err, test.want)
		}
	}
	cache.mu.Lock()
	entries, negative := len(cache.entries), len(cache.negative)
	cache.mu.Unlock()
	if entries != 0 || negative != 0 {
		t.Fatalf("early validation created cache entries: positive=%d negative=%d", entries, negative)
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("early validation invoked compiler %d times, want zero", got)
	}
}

func TestProgramCacheDoesNotRetainAnOversizedSingleProgram(t *testing.T) {
	cache := NewProgramCache(4)
	cache.maxEntryBytes = 1
	first, err := cache.CompileContext(context.Background(), `A`)
	if err != nil {
		t.Fatal(err)
	}
	if cache.Len() != 0 || cache.usedBytes != 0 {
		t.Fatalf("oversized one-byte-budget entry was retained: len=%d bytes=%d", cache.Len(), cache.usedBytes)
	}
	second, err := cache.CompileContext(context.Background(), `A`)
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatal("oversized program unexpectedly came from the cache")
	}
}

func TestProgramCacheDeduplicatesAndBoundsEntries(t *testing.T) {
	cache := NewProgramCache(2)
	first, err := cache.CompileContext(context.Background(), `[0-9]{6}`)
	if err != nil {
		t.Fatal(err)
	}
	again, err := cache.CompileContext(context.Background(), `[0-9]{6}`)
	if err != nil {
		t.Fatal(err)
	}
	if first != again {
		t.Fatal("same expression returned different compiled programs")
	}
	if _, err := cache.CompileContext(context.Background(), `A{2}`); err != nil {
		t.Fatal(err)
	}
	if _, err := cache.CompileContext(context.Background(), `B{2}`); err != nil {
		t.Fatal(err)
	}
	if cache.Len() > 2 {
		t.Fatalf("cache retained %d entries, maximum is 2", cache.Len())
	}
}

func TestOversizedProgramDoesNotEvictCachedPrograms(t *testing.T) {
	cache := NewProgramCache(4)
	first, err := cache.CompileContext(context.Background(), `A`)
	if err != nil {
		t.Fatal(err)
	}
	large, err := Compile(`A{1,256}`)
	if err != nil {
		t.Fatal(err)
	}
	largeWeight := estimateProgramBytes(large)
	if largeWeight <= cache.usedBytes {
		t.Fatalf("expected large program weight %d to exceed cached weight %d", largeWeight, cache.usedBytes)
	}
	cache.maxBytes = largeWeight - 1

	if _, err := cache.CompileContext(context.Background(), `A{1,256}`); err != nil {
		t.Fatal(err)
	}
	again, err := cache.CompileContext(context.Background(), `A`)
	if err != nil {
		t.Fatal(err)
	}
	if again != first {
		t.Fatal("an uncacheable large program evicted a smaller cached program")
	}
}

func TestProgramCacheRejectsColdCompilationWhenAdmissionIsFull(t *testing.T) {
	cache := NewProgramCache(2)
	for index := 0; index < cap(cache.compileSlots); index++ {
		cache.compileSlots <- struct{}{}
	}

	program, err := cache.CompileContext(context.Background(), `A{2}`)
	if program != nil || !errors.Is(err, ErrCompilationBusy) {
		t.Fatalf("CompileContext() = (%v, %v), want ErrCompilationBusy", program, err)
	}
	for index := 0; index < cap(cache.compileSlots); index++ {
		<-cache.compileSlots
	}
	if cache.Len() != 0 {
		t.Fatalf("rejected compilation left %d cache entries", cache.Len())
	}
}

func TestProgramCacheOwnerCancellationDoesNotContaminateWaiter(t *testing.T) {
	cache := NewProgramCache(4)
	started := make(chan struct{})
	var startOnce sync.Once
	var calls atomic.Int32
	cache.compileProgram = func(ctx context.Context, pattern string) (*Program, error) {
		if calls.Add(1) == 1 {
			startOnce.Do(func() { close(started) })
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return CompileContext(ctx, pattern)
	}

	ownerCtx, cancelOwner := context.WithCancel(context.Background())
	ownerResult := make(chan error, 1)
	go func() {
		_, err := cache.CompileContext(ownerCtx, `[A-Z0-9]{8}`)
		ownerResult <- err
	}()
	<-started

	waiterResult := make(chan error, 1)
	go func() {
		program, err := cache.CompileContext(context.Background(), `[A-Z0-9]{8}`)
		if err == nil && (program == nil || !program.Match("ABCD1234")) {
			err = errors.New("waiter received an invalid compiled program")
		}
		waiterResult <- err
	}()

	deadline := time.Now().Add(time.Second)
	for {
		cache.mu.Lock()
		waiters := 0
		if entry := cache.entries[`[A-Z0-9]{8}`]; entry != nil {
			waiters = entry.waiters
		}
		cache.mu.Unlock()
		if waiters == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("waiter did not join the owner's in-flight compilation")
		}
		time.Sleep(time.Millisecond)
	}

	cancelOwner()
	if err := <-ownerResult; !errors.Is(err, context.Canceled) {
		t.Fatalf("owner error = %v, want context.Canceled", err)
	}
	select {
	case err := <-waiterResult:
		if err != nil {
			t.Fatalf("live waiter inherited owner's cancellation: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("waiter did not retry compilation after owner cancellation")
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("compile calls = %d, want owner attempt plus waiter retry", got)
	}
}

func TestProgramCacheNegativeEntriesAreBoundedAndReused(t *testing.T) {
	cache := NewProgramCache(4)
	cache.negativeMax = 8
	cache.negativeTTL = time.Second
	var calls atomic.Int32
	cache.compileProgram = func(ctx context.Context, pattern string) (*Program, error) {
		calls.Add(1)
		return CompileContext(ctx, pattern)
	}

	negativeCases := []struct {
		pattern string
		want    error
	}{
		{pattern: `\d`, want: ErrInvalidPattern},
		{pattern: "é", want: ErrUnsafeOutput},
		{pattern: strings.Repeat("A", MaxPatternBytes+1), want: ErrTooComplex},
	}
	for _, test := range negativeCases {
		for index := 0; index < 2; index++ {
			if _, err := cache.CompileContext(context.Background(), test.pattern); !errors.Is(err, test.want) {
				t.Fatalf("CompileContext(%q) error = %v, want %v", test.pattern, err, test.want)
			}
		}
	}
	if got := calls.Load(); got != int32(len(negativeCases)-1) {
		t.Fatalf("deterministic failures compiled %d times, want %d (oversized input is rejected before compilation)", got, len(negativeCases)-1)
	}

	for index := 0; index < 40; index++ {
		pattern := fmt.Sprintf(`\q{%d}`, index)
		_, _ = cache.CompileContext(context.Background(), pattern)
	}
	cache.mu.Lock()
	negativeLen := len(cache.negative)
	cache.mu.Unlock()
	if negativeLen > cache.negativeMax {
		t.Fatalf("negative cache retained %d entries, maximum is %d", negativeLen, cache.negativeMax)
	}
}

func TestProgramCacheNegativeEntriesExpire(t *testing.T) {
	cache := NewProgramCache(2)
	cache.negativeTTL = time.Millisecond
	var calls atomic.Int32
	cache.compileProgram = func(ctx context.Context, pattern string) (*Program, error) {
		calls.Add(1)
		return CompileContext(ctx, pattern)
	}
	for attempt := 0; attempt < 2; attempt++ {
		if _, err := cache.CompileContext(context.Background(), `\d`); !errors.Is(err, ErrInvalidPattern) {
			t.Fatalf("CompileContext error = %v, want ErrInvalidPattern", err)
		}
		if attempt == 0 {
			time.Sleep(3 * time.Millisecond)
		}
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("compile calls after negative-cache expiry = %d, want 2", got)
	}
}

func TestProgramCacheRetainedMemoryAndEntriesStayWithinLimits(t *testing.T) {
	cache := NewProgramCache(8)
	cache.maxBytes = 2 << 20
	for index := 0; index < 80; index++ {
		pattern := "A" + strings.Repeat("B", index%48+1)
		if _, err := cache.CompileContext(context.Background(), pattern); err != nil {
			t.Fatalf("CompileContext(%q): %v", pattern, err)
		}
		cache.mu.Lock()
		entries, used, maximumEntries, maximumBytes := len(cache.entries), cache.usedBytes, cache.maxEntries, cache.maxBytes
		cache.mu.Unlock()
		if entries > maximumEntries {
			t.Fatalf("cache retained %d entries, maximum is %d", entries, maximumEntries)
		}
		if used > maximumBytes {
			t.Fatalf("cache retained %d bytes, maximum is %d", used, maximumBytes)
		}
	}
}

func TestConcurrentCacheCompilationSharesProgram(t *testing.T) {
	cache := NewProgramCache(4)
	const workers = 24
	programs := make([]*Program, workers)
	errorsFound := make(chan error, workers)
	var calls atomic.Int32
	started := make(chan struct{})
	var startOnce sync.Once
	release := make(chan struct{})
	cache.compileProgram = func(ctx context.Context, pattern string) (*Program, error) {
		calls.Add(1)
		startOnce.Do(func() { close(started) })
		select {
		case <-release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return CompileContext(ctx, pattern)
	}

	var wait sync.WaitGroup
	for index := range programs {
		wait.Add(1)
		go func(index int) {
			defer wait.Done()
			program, err := cache.CompileContext(context.Background(), `[A-Z0-9]{8}`)
			if err != nil {
				errorsFound <- err
				return
			}
			programs[index] = program
		}(index)
	}
	<-started

	deadline := time.Now().Add(time.Second)
	for {
		cache.mu.Lock()
		waiters := 0
		if entry := cache.entries[`[A-Z0-9]{8}`]; entry != nil {
			waiters = entry.waiters
		}
		cache.mu.Unlock()
		if waiters == workers-1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("only %d of %d callers joined singleflight", waiters, workers-1)
		}
		time.Sleep(time.Millisecond)
	}
	close(release)
	wait.Wait()
	close(errorsFound)
	for err := range errorsFound {
		t.Fatal(err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("compile calls = %d, want 1", got)
	}
	for index := 1; index < len(programs); index++ {
		if programs[index] != programs[0] {
			t.Fatal("concurrent cache misses did not share one compiled program")
		}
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
		`[A-Z0-9]{8}`,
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

func TestGeneratedOutputAlwaysUsesSafeAlphabet(t *testing.T) {
	patterns := []string{
		`[A-Z0-9]{8}`,
		`.{12}`,
		`\P{Lu}{8}`,
		`\p{L}{4}\p{Nd}{4}`,
	}
	for _, pattern := range patterns {
		program, err := Compile(pattern)
		if err != nil {
			t.Fatalf("Compile(%q): %v", pattern, err)
		}
		for sample := 0; sample < 100; sample++ {
			value, err := program.GenerateContext(context.Background(), crand.Reader)
			if err != nil {
				t.Fatalf("Generate(%q): %v", pattern, err)
			}
			if !program.Match(value) {
				t.Fatalf("generated value %q does not match %q", value, pattern)
			}
			if !allIn(value, "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz") {
				t.Fatalf("generated non-alphanumeric output %q for %q", value, pattern)
			}
		}
	}
}

func FuzzGeneratedOutputMatchesCompiledProgram(f *testing.F) {
	for _, seed := range []string{`[0-9]{6}`, `[A-Z0-9]{8}`, `(A|B){1,4}`, `\p{Nd}{2}`} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, pattern string) {
		if len(pattern) > MaxPatternBytes {
			return
		}
		program, err := Compile(pattern)
		if err != nil {
			return
		}
		value, err := program.GenerateContext(context.Background(), crand.Reader)
		if err != nil {
			t.Fatalf("compiled program failed to generate: %v", err)
		}
		if !program.Match(value) {
			t.Fatalf("generated value %q does not match expression %q", value, pattern)
		}
		if len(value) == 0 || len(value) > MaxOutputRunes || !allIn(value, "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz") {
			t.Fatalf("generated output %q violates output constraints", value)
		}
	})
}
