# Code generation

Hedwig requires a `regex` field for every code-generation request. The value is an RFC 9485 I-Regexp expression. It describes the complete code, not a search pattern or a formatting hint.

## Request example

```json
{
  "regex": "[A-Z0-9]{4}-[A-Z0-9]{4}"
}
```

This can generate values such as `A4Q9-Z7M2`. The expression determines the format and length. There is no separate digit or character-count parameter.

The same field is required by:

- `POST /hedwig/raw`
- `POST /hedwig`
- `POST /hedwig/send/email`
- `POST /hedwig/send/whatsapp`

## Supported I-Regexp syntax

Hedwig checks expressions against the grammar in [RFC 9485, Section 3](https://www.rfc-editor.org/rfc/rfc9485.html#section-3). It does not pass input to PCRE, .NET Regex, or Go `regexp` as a syntax parser.

| Form | Meaning | Example |
|---|---|---|
| `A` | Literal character | `CODE` |
| `[ABC]` | Character class | `[A-F]` |
| `[^0-9]` | Complemented character class | `[^ ]` |
| `[0-9]` | Character range | `[A-Z0-9]` |
| `(AB|CD)` | Group and alternation | `(AB|CD)[0-9]{2}` |
| `*` | Zero or more | `A*B` |
| `+` | One or more | `[A-Z]+` |
| `?` | Zero or one | `A?B` |
| `{m}` | Exactly `m` | `[0-9]{6}` |
| `{m,n}` | Between `m` and `n` | `[A-Z]{3,8}` |
| `{m,}` | At least `m` | `[A-Z]{2,}` |
| `.` | Any Unicode scalar except CR and LF (then restricted by the output alphabet) | `.{8}` |
| `\p{Lu}` | Unicode general category | `\p{Lu}{2}\p{Nd}{4}` |
| `\P{Nd}` | Complement of a Unicode category | `\P{Nd}{3}` |

Supported Unicode General Category names are `L`, `Ll`, `Lm`, `Lo`, `Lt`, `Lu`; `M`, `Mc`, `Me`, `Mn`; `N`, `Nd`, `Nl`, `No`; `P`, `Pc`, `Pd`, `Pe`, `Pf`, `Pi`, `Po`, `Ps`; `Z`, `Zl`, `Zp`, `Zs`; `S`, `Sc`, `Sk`, `Sm`, `So`; and `C`, `Cc`, `Cf`, `Cn`, `Co`. The parser understands Unicode scalar values and excludes surrogate code points. The character-property tables are those provided by the Go toolchain used to build Hedwig. The final generated alphabet is deliberately narrower (see [Safe output alphabet](#safe-output-alphabet)).

The allowed single-character escapes are `\(`, `\)`, `\*`, `\+`, `\-`, `\.`, `\?`, `\[`, `\\`, `\]`, `\^`, `\{`, `\|`, `\}`, `\n`, `\r`, and `\t`. Category escapes are `\p{...}` and `\P{...}`. In a character class, `-` may be literal at the start or end; otherwise use `\-`. Parentheses are grouping only; I-Regexp has no capture semantics. `^` and `$` are not anchors outside a character class; they are ordinary characters where allowed by the grammar. Hedwig always generates a complete string from the expression.

## Not supported

I-Regexp intentionally does not include:

- `\d`, `\w`, `\s` or other multi-character shorthand escapes. `\d` errors explicitly recommend `[0-9]` for ASCII digits. Although `\p{Nd}` is accepted as a Unicode category expression, the safe output alphabet means it can emit only `0`–`9`, so it offers no wider digit set.
- Lookahead, lookbehind, inline flags, backreferences, or capture-group semantics.
- Character-class subtraction or Unicode block names such as `\p{IsBasicLatin}`.
- PCRE, .NET, JavaScript, or other dialect-specific extensions.

For example, `\d{6}` is invalid. Use `[0-9]{6}` instead.

## Safe output alphabet

Every generated code uses this exact 85-character subset of printable ASCII (shown literally):

```text
!#$%()+,-./0123456789:;=?@ABCDEFGHIJKLMNOPQRSTUVWXYZ[\]^abcdefghijklmnopqrstuvwxyz{|}
```

Space, controls, all non-ASCII characters, and the formatting-sensitive characters `&`, `<`, `>`, `"`, `'`, `*`, `_`, `~`, and the backtick are excluded. This prevents HTML-sensitive text from being emitted into e-mail templates and prevents WhatsApp bold, italic, strikethrough, and monospace markers from being formed by generated codes.

The parser first validates the full I-Regexp expression. During NFA construction, each character set is intersected with the safe output alphabet. This is an explicit generation policy, not a rewrite of the submitted expression: `.` and broad Unicode categories can describe larger sets, but only ASCII alphanumeric members (`A`–`Z`, `a`–`z`, `0`–`9`) can be emitted. An expression whose language has no non-empty string after this intersection is rejected with `ErrUnsafeOutput` when characters were removed by the policy. For example, `HW_[0-9]{4}`, `12 34`, `\n`, `\p{Cn}`, a literal `é`, and a range such as `[à-ú]` cannot produce a code because they require excluded characters. `\p{L}` can produce ASCII letters only; `\p{Nd}` can produce ASCII digits `0`–`9`, but never Arabic-Indic digits.

Character classes are intersected as well. For example, `[A-Z_]{6}` remains valid but generates only uppercase ASCII letters; `_` is removed from the class, and the code-space size is therefore `26^6`, not `27^6`. `Program.FilteredOutput()` reports whether compilation removed any characters from one or more expression character sets, so a service loading a configured pattern can surface a warning. This diagnostic is intentionally conservative: it also returns true for broad constructs such as `.` and Unicode categories, and can return true when a removed alternative does not change the fact that other alternatives remain generatable. A true result means the expression was narrowed, not that it is unusable. Prefer writing the intended safe class explicitly (`[A-Z]{6}`) to avoid surprises. `Program.Match` tests membership in this filtered generation language, not whether an arbitrary value matches the unfiltered I-Regexp expression.

Avoid using `.` or `[!-~]` as a general-purpose code alphabet unless punctuation is intentional. Both include characters such as `\`, `|`, `{`, and `}`, which may need escaping or encoding when inserted into URLs, JSON fragments, shell commands, or other syntactic contexts. Prefer narrowly scoped classes such as `[A-Z0-9]{6}` or `[A-Z0-9-]{4,8}`. The safe output alphabet prevents HTML/WhatsApp formatting markers, but it does not make every generated character suitable for every downstream context.

## Length rules

Every generated code contains between **1 and 256 characters**. The expression input is limited to **1,024 UTF-8 bytes**. Open-ended quantifiers such as `[0-9]+` are intersected with the applicable maximum, so their eligible language includes every length up to that ceiling and uniform sampling is over all those strings (not uniform by length). Service callers should choose an explicit maximum length with `GenerateWithMax` / `GenerateCodeWithMaxCharacters` and evaluate `CodeSpaceSizeUpTo` / `EntropyBitsUpTo` for that same ceiling. The HTTP service currently uses 256 for general code creation and 15 for WhatsApp; a configurable per-service `max_length` and minimum-entropy policy are not yet part of its schema and are not inferred by the I-Regexp engine.


The quantifiers `*`, `+`, `?`, and `{m,}` are interpreted as language operators. Hedwig does not enumerate every possible result and does not truncate an overlong result. It computes exact completion counts for lengths up to the applicable limit, then generates only complete matches. A lower bound above 256 is rejected when the repeated body cannot match the empty string. If the body is nullable, required repetitions beyond 256 can be satisfied by empty matches; at most 256 repetitions can contribute a character to an allowed output. For example, `(a?){300}` can still produce non-empty strings up to the global output ceiling. Upper bounds above 256 are intersected with that ceiling.

WhatsApp delivery has an additional provider-compatible limit of **15 characters**. For that endpoint, at least one accepted non-empty result of 15 characters or fewer must exist. Hedwig counts only strings within that limit; a result is never cut down to fit.

## Generation core, uniformity, and code-space entropy

The implementation parses the RFC grammar with explicit stacks, builds a Thompson NFA, intersects character edges with the safe output alphabet, and determinizes the result into an immutable DFA. It uses no recursive parser or generator and no match-time backtracking. It does not enumerate all possible output strings.

For every remaining length and DFA state, the compiler stores the exact number of accepted suffixes as a `math/big.Int`. A transition contributes `number of characters on the edge × number of valid suffixes at the destination`. Generation samples one rank from the exact total code space and un-ranks it through the DFA. Consequently, every distinct valid string has the same probability, regardless of its length. `crypto/rand` and rejection sampling avoid modulo bias.

The compiled program exposes the exact code-space size (`CodeSpaceSize` / `CodeSpaceSizeUpTo`) and its entropy in bits (`EntropyBits` / `EntropyBitsUpTo`). `core.AnalyzeCodeSpace` provides the same information to internal Go callers as a decimal string plus a `float64` bit estimate. The size is kept as a string so large counts are not rounded by JSON number consumers. This information is currently an internal core capability; the HTTP response contract is unchanged.

Because the `regex` expression remains a per-request field, Hedwig compiles it on first use and reuses the immutable program from a bounded LRU cache keyed by the exact expression. A request pattern is checked for its 1,024-byte limit and valid UTF-8 before it is used as a cache key, so malformed or oversized values do not occupy positive or negative cache entries. A retained entry is capped at 2 MiB; larger programs are returned to the current callers but are not retained and do not evict smaller entries. Concurrent requests for the same uncached expression share one compilation. The process-wide cache retains at most 256 expressions and approximately 32 MiB of estimated compiled-program memory. The negative cache retains at most 64 deterministic compilation failures (`ErrInvalidPattern`, `ErrTooComplex`, `ErrNoOutput`, and `ErrUnsafeOutput`) for three seconds. Canceled compilations are never negatively cached. At most two cold compilations run simultaneously; further distinct cache misses are rejected immediately with `503 Service Unavailable` and `Retry-After`, rather than accumulating an unbounded queue. Requests for an expression already being compiled continue to share that compilation. The admission bound applies only to cold misses: generation from an already compiled program has no global generation semaphore. The current service/template schema does not declare pinned regex presets, per-service compilation quotas, or a switch that disables caller-supplied `regex`; therefore this cache is a process-wide resource bound, not tenant isolation. Those controls need an explicit service-policy schema and defaults before they can be safely enabled without changing existing service behavior.

The current implementation applies these limits:

| Resource | Limit |
|---|---:|
| Expression size | 1,024 UTF-8 bytes |
| Nested groups | 32 |
| NFA states | 2,048 |
| DFA states | 512 |
| DFA transitions | 32,768 |
| DFA interval segments accumulated during determinization | 131,072 |
| Interval events per DFA state | 131,072 |
| Work budget per compilation | 10,000,000 charged work units |
| Retained compiled-program cache | 256 entries / 32 MiB estimated memory / 2 MiB per entry |
| Negative compilation cache | 64 entries / 3-second TTL |
| Simultaneous cold compilations | 2 (additional cold misses fail fast with 503) |
| Go runtime memory target in the Docker image | `GOMEMLIMIT=192MiB` |
| Generated code alphabet | 85-character safe printable-ASCII subset |
| Generated code length | 1–256 characters |
| WhatsApp generated code length | 1–15 characters |

Invalid syntax, unsupported syntax, impossible non-empty output after alphabet filtering, and expressions over complexity limits are rejected with `400 Bad Request`. When both cold-compilation slots are occupied, a new distinct pattern is rejected with `503 Service Unavailable`; callers should retry after the supplied `Retry-After` interval.

Let `P` be the UTF-8 pattern byte count, `N` the NFA state count, `D` the reachable DFA state count, `Eᵢ` the interval-event count for DFA state `i`, `T` the DFA transition count, and `R` the number of interval segments accumulated during determinization. When a Unicode category is first used, Hedwig converts the corresponding Go Unicode property tables into scalar intervals and normalizes them. If `U` is the number of scalar intervals emitted while building that category (including expansion of strided table entries, or the combined tables for `C` and `Cn`), this cold-cache step costs `O(U log U)` and is cached for later compilations. Parsing and Thompson construction are `O(P + N)`, excluding that one-time property-table preparation. For each DFA state, interval processing costs `O(Eᵢ log Eᵢ + N × Eᵢ)`: events are sorted, and each interval boundary scans an `N`-entry active-target vector and computes an epsilon closure. Subset construction can require exponentially many DFA states in the worst case, so `D`, `T`, the per-state event count, and total `R` are capped. Completion counting performs at most `256 × T` transition visits and uses integers bounded by the maximum language size of `85^256` strings (under 1,648 bits). The work budget charges big-integer multiplication and addition in proportion to their operand word counts. Generation is bounded by 256 DFA steps and performs big-integer rank arithmetic. The state caps, interval caps, work budget, output ceiling, and cache memory budget bound the retained and per-expression work; the implementation does not claim strictly linear complexity in pattern size.

## Examples

Numeric six-character code:

```json
{"regex":"[0-9]{6}"}
```

Alphanumeric code with separator:

```json
{"regex":"[A-Z0-9]{4}-[A-Z0-9]{4}"}
```

Either `AB` or `CD`, followed by two digits:

```json
{"regex":"(AB|CD)[0-9]{2}"}
```

Unicode uppercase letters followed by Unicode decimal digits:

```json
{"regex":"\\p{Lu}{2}\\p{Nd}{4}"}
```
