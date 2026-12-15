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
| `.` | Any Unicode scalar except CR and LF | `.{8}` |
| `\p{Lu}` | Unicode general category | `\p{Lu}{2}\p{Nd}{4}` |
| `\P{Nd}` | Complement of a Unicode category | `\P{Nd}{3}` |

Supported Unicode General Category names are `L`, `Ll`, `Lm`, `Lo`, `Lt`, `Lu`; `M`, `Mc`, `Me`, `Mn`; `N`, `Nd`, `Nl`, `No`; `P`, `Pc`, `Pd`, `Pe`, `Pf`, `Pi`, `Po`, `Ps`; `Z`, `Zl`, `Zp`, `Zs`; `S`, `Sc`, `Sk`, `Sm`, `So`; and `C`, `Cc`, `Cf`, `Cn`, `Co`. Unicode scalar values are supported; surrogate code points are excluded. The character-property tables are those provided by the Go toolchain used to build Hedwig.

The allowed single-character escapes are `\(`, `\)`, `\*`, `\+`, `\-`, `\.`, `\?`, `\[`, `\\`, `\]`, `\^`, `\{`, `\|`, `\}`, `\n`, `\r`, and `\t`. Category escapes are `\p{...}` and `\P{...}`. In a character class, `-` may be literal at the start or end; otherwise use `\-`. Parentheses are grouping only; I-Regexp has no capture semantics. `^` and `$` are not anchors outside a character class; they are ordinary characters where allowed by the grammar. Hedwig always generates a complete string from the expression.

## Not supported

I-Regexp intentionally does not include:

- `\d`, `\w`, `\s` or other multi-character shorthand escapes. Use `[0-9]` for ASCII digits or `\p{Nd}` for Unicode decimal digits.
- Lookahead, lookbehind, inline flags, backreferences, or capture-group semantics.
- Character-class subtraction or Unicode block names such as `\p{IsBasicLatin}`.
- PCRE, .NET, JavaScript, or other dialect-specific extensions.

For example, `\d{6}` is invalid. Use `[0-9]{6}` instead.

## Length rules

Every stored or returned generated code contains between **1 and 256 Unicode scalar values**. The expression input is limited to **1,024 UTF-8 bytes**. Empty-only expressions such as `()` are rejected because they cannot produce a non-empty code.

The quantifiers `*`, `+`, `?`, and `{m,}` are interpreted as language operators. Hedwig does not expand every possible result and does not truncate an overlong result. It calculates which accepted lengths fit the applicable limit, then generates only a complete match of one of those lengths. Quantifier bounds follow the RFC decimal syntax. A lower bound above 256 cannot produce an allowed result and is rejected. Upper bounds above 256 are intersected with the global output ceiling; only complete matches of at most 256 characters can be generated.

WhatsApp delivery has an additional provider-compatible limit of **15 characters**. For that endpoint, at least one accepted non-empty result of 15 characters or fewer must exist. Hedwig chooses only from eligible lengths; a result is never cut down to fit.

## Generation core and safety

The implementation parses the RFC grammar with explicit stacks, builds a Thompson NFA, and determinizes it into an immutable DFA. It uses no recursive parser or generator and no match-time backtracking. It does not enumerate all possible output strings.

Each request compiles its expression. The generator uses `crypto/rand` and rejection sampling to select an eligible length and then a valid next Unicode scalar. Selection is uniform over eligible lengths, then uniform over the available next characters that still permit an accepted suffix. This is not a promise of uniform probability across all accepted strings.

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
| Concurrent compile-and-generate requests | 4 |
| Generated code length | 1–256 Unicode scalar values |
| WhatsApp generated code length | 1–15 Unicode scalar values |

A request that exceeds the compile capacity receives `503 Service Unavailable` (with `Retry-After` on delivery endpoints). Invalid syntax, unsupported syntax, impossible non-empty output, and expressions over complexity limits are rejected with `400 Bad Request`.

Let `P` be the UTF-8 pattern byte count, `N` the NFA state count, `D` the reachable DFA state count, `Eᵢ` the interval-event count for DFA state `i`, `T` the DFA transition count, and `R` the number of interval segments accumulated during determinization. When a Unicode category is first used, Hedwig converts the corresponding Go Unicode property tables into scalar intervals and normalizes them. If `U` is the number of scalar intervals emitted while building that category (including expansion of strided table entries, or the combined tables for `C` and `Cn`), this cold-cache step costs `O(U log U)` and is cached for later compilations. Parsing and Thompson construction are `O(P + N)`, excluding that one-time property-table preparation. For each DFA state, interval processing costs `O(Eᵢ log Eᵢ + N × Eᵢ)`: events are sorted, and each interval boundary scans an `N`-entry active-target vector and computes an epsilon closure. Subset construction can require exponentially many DFA states in the worst case, so `D`, `T`, the per-state event count, and total `R` are capped. Feasibility analysis is `O(256 × (D + T))`. Generation is bounded by 256 output steps and inspects at most the outgoing transitions of the current DFA state per step. The global work budget, state caps, event caps, and interval cap bound accepted workloads; the implementation does not claim strictly linear complexity in pattern size.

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
