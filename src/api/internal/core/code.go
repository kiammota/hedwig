package core

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/mail"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"hedwig/internal/core/iregexp"
)

// Channel identifies a code delivery channel.
type Channel string

const (
	ChannelEmail    Channel = "email"
	ChannelWhatsApp Channel = "whatsapp"
)

// DeliveryStatus represents the lifecycle state of a code delivery.
type DeliveryStatus string

const (
	StatusPending   DeliveryStatus = "pending"
	StatusAccepted  DeliveryStatus = "accepted"
	StatusSent      DeliveryStatus = "sent"
	StatusDelivered DeliveryStatus = "delivered"
	StatusRead      DeliveryStatus = "read"
	StatusFailed    DeliveryStatus = "failed"
	StatusReported  DeliveryStatus = "reported"
)

// DeliveryErrorKind classifies a delivery provider failure.
type DeliveryErrorKind string

const (
	ErrorKindConfig    DeliveryErrorKind = "Config"
	ErrorKindRecipient DeliveryErrorKind = "Recipient"
	ErrorKindThrottled DeliveryErrorKind = "Throttled"
	ErrorKindTransient DeliveryErrorKind = "Transient"
	ErrorKindRejected  DeliveryErrorKind = "Rejected"
)

var (
	ErrTemplateNotFound   = errors.New("template not found")
	ErrLocaleNotAvailable = errors.New("locale not available")
	ErrNotConfigured      = errors.New("delivery channel not configured")
	ErrDuplicateService   = errors.New("service already exists")
	ErrDeliveryNotFound   = errors.New("delivery not found")
	ErrStorageUnavailable = errors.New("storage unavailable")
)

// ValidationError represents invalid caller input (HTTP 400).
type ValidationError struct {
	Message string
}

func (e *ValidationError) Error() string { return e.Message }

// RateLimitedError indicates cooldown or per-recipient rate limit exceeded (HTTP 429).
type RateLimitedError struct {
	RetryAfter time.Duration
	Message    string
}

func (e *RateLimitedError) Error() string { return e.Message }

// ServiceBusyError indicates an installation-wide capacity ceiling or down provider (HTTP 503).
type ServiceBusyError struct {
	RetryAfter time.Duration
	Message    string
}

func (e *ServiceBusyError) Error() string { return e.Message }

// DeliveryError describes a classified provider failure.
type DeliveryError struct {
	Kind         DeliveryErrorKind
	Retryable    bool
	ProviderCode int
	Detail       string
	RetryAfter   time.Duration
}

func (e *DeliveryError) Error() string {
	if e.ProviderCode != 0 {
		return fmt.Sprintf("%s delivery error (code %d): %s", e.Kind, e.ProviderCode, e.Detail)
	}
	return fmt.Sprintf("%s delivery error: %s", e.Kind, e.Detail)
}

var (
	ServiceNamePattern  = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,62}[a-z0-9])?$`)
	TemplateNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
	VariableNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
	LocaleTagPattern    = regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z0-9]{2,8})*$`)
	E164PhonePattern    = regexp.MustCompile(`^\+[1-9][0-9]{7,14}$`)
	DeliveryIDPattern   = regexp.MustCompile(`^dl_[0-9a-f]{32}$`)
)

// Limits holds all configurable validation and payload limits.
type Limits struct {
	MaxOwnerLength                       int
	MaxAttempts                          int
	DefaultExpirationSeconds             int
	MaxExpirationSeconds                 int
	MaxBodyBytes                         int64
	SendCooldownSeconds                  int
	SendMaxPerRecipientPerHour           int
	MaxCodeCreationsPerOwnerPerHour      int
	MaxValidationFailuresPerOwnerPerHour int
	EvolutionMaxPerMinute                int
}

// DefaultLimits returns the default operational limits.
func DefaultLimits() Limits {
	return Limits{
		MaxOwnerLength:                       4096,
		MaxAttempts:                          5,
		DefaultExpirationSeconds:             300,
		MaxExpirationSeconds:                 24 * 3600, // Verification codes must not live longer than 24 hours
		MaxBodyBytes:                         1 << 20,   // 1048576 (1 MiB)
		SendCooldownSeconds:                  60,
		SendMaxPerRecipientPerHour:           5,
		MaxCodeCreationsPerOwnerPerHour:      10,
		MaxValidationFailuresPerOwnerPerHour: 10,
		EvolutionMaxPerMinute:                30,
	}
}

// Code belongs to exactly one service and one owner inside that service.
type Code struct {
	Service    string    `bson:"service" json:"service"`
	Owner      string    `bson:"owner" json:"owner"`
	Code       string    `bson:"code_hash" json:"code"`
	ExpiresAt  time.Time `bson:"expires_at" json:"expires_at"`
	Attempts   int       `bson:"attempts" json:"attempts"`
	Generation string    `bson:"generation" json:"-"`
	Consumed   bool      `bson:"consumed" json:"-"`
}

// Service stores only a SHA-256 digest of the consumer's API key.
type Service struct {
	Name        string    `bson:"_id" json:"service"`
	Description string    `bson:"description,omitempty" json:"description,omitempty"`
	KeyHash     string    `bson:"key_hash" json:"-"`
	Active      bool      `bson:"active" json:"active"`
	CreatedAt   time.Time `bson:"created_at" json:"created_at"`
	UpdatedAt   time.Time `bson:"updated_at" json:"updated_at"`
}

// Delivery tracks a code delivery attempt and its asynchronous status updates.
type Delivery struct {
	ID                string         `bson:"_id" json:"delivery_id"`
	Service           string         `bson:"service" json:"-"`
	Owner             string         `bson:"owner" json:"owner"`
	Channel           Channel        `bson:"channel" json:"channel"`
	Provider          string         `bson:"provider,omitempty" json:"provider,omitempty"`
	Template          string         `bson:"template" json:"-"`
	Locale            string         `bson:"locale" json:"-"`
	Generation        string         `bson:"generation" json:"-"`
	ProviderMessageID string         `bson:"provider_message_id,omitempty" json:"-"`
	Status            DeliveryStatus `bson:"status" json:"status"`
	ErrorCode         *int           `bson:"error_code" json:"error_code"`
	RecipientHash     string         `bson:"recipient_hash" json:"-"`
	RecipientMasked   string         `bson:"recipient_masked" json:"-"`
	CreatedAt         time.Time      `bson:"created_at" json:"created_at"`
	UpdatedAt         time.Time      `bson:"updated_at" json:"updated_at"`
	ExpiresAt         time.Time      `bson:"expires_at" json:"-"`
}

var (
	secureRandomMu sync.RWMutex
	secureRandom   io.Reader = rand.Reader
)

// secureRandomReader returns the currently configured random source. The
// production default is crypto/rand.Reader, which is safe for concurrent use.
func secureRandomReader() io.Reader {
	secureRandomMu.RLock()
	defer secureRandomMu.RUnlock()
	return secureRandom
}

// SetSecureRandom overrides the CSPRNG reader for tests and returns a restore function.
// Tests must not change the source while unrelated test goroutines are generating values.
func SetSecureRandom(r io.Reader) func() {
	secureRandomMu.Lock()
	old := secureRandom
	secureRandom = r
	secureRandomMu.Unlock()
	return func() {
		secureRandomMu.Lock()
		secureRandom = old
		secureRandomMu.Unlock()
	}
}

const (
	MinCodeLength = iregexp.MinOutputRunes
	MaxCodeLength = iregexp.MaxOutputRunes
	MaxRegexBytes = iregexp.MaxPatternBytes
)

// CodeSpaceInfo describes the exact number of strings available to a code
// generator and the corresponding entropy in bits.
type CodeSpaceInfo struct {
	Size        string  `json:"size"`
	EntropyBits float64 `json:"entropy_bits"`
}

// GenerateCode generates one complete string from an RFC 9485 I-Regexp.
func GenerateCode(ctx context.Context, expression string) (string, error) {
	return GenerateCodeWithMaxCharacters(ctx, expression, MaxCodeLength)
}

// GenerateCodeWithMaxCharacters generates from the same I-Regexp language while
// restricting eligible output lengths for channels with stricter provider limits.
func GenerateCodeWithMaxCharacters(ctx context.Context, expression string, maxCharacters int) (string, error) {
	code, err := iregexp.GenerateWithMax(ctx, expression, secureRandomReader(), maxCharacters)
	if err == nil {
		return code, nil
	}
	if errors.Is(err, iregexp.ErrInvalidPattern) || errors.Is(err, iregexp.ErrTooComplex) || errors.Is(err, iregexp.ErrNoOutput) || errors.Is(err, iregexp.ErrUnsafeOutput) {
		return "", &ValidationError{Message: err.Error()}
	}
	if errors.Is(err, iregexp.ErrCompilationBusy) {
		return "", &ServiceBusyError{RetryAfter: time.Second, Message: "code generation is temporarily busy; retry shortly"}
	}
	return "", err
}

// AnalyzeCodeSpace compiles or reuses an expression and reports its exact
// output-space size plus the base-2 entropy. A maxCharacters value of zero or
// greater than 256 uses the full code-length limit.
func AnalyzeCodeSpace(ctx context.Context, expression string, maxCharacters int) (CodeSpaceInfo, error) {
	if maxCharacters == 0 || maxCharacters > MaxCodeLength {
		maxCharacters = MaxCodeLength
	}
	program, err := iregexp.CompileCachedContext(ctx, expression)
	if err != nil {
		if errors.Is(err, iregexp.ErrInvalidPattern) || errors.Is(err, iregexp.ErrTooComplex) || errors.Is(err, iregexp.ErrNoOutput) || errors.Is(err, iregexp.ErrUnsafeOutput) {
			return CodeSpaceInfo{}, &ValidationError{Message: err.Error()}
		}
		if errors.Is(err, iregexp.ErrCompilationBusy) {
			return CodeSpaceInfo{}, &ServiceBusyError{RetryAfter: time.Second, Message: "code generation is temporarily busy; retry shortly"}
		}
		return CodeSpaceInfo{}, err
	}
	count := program.CodeSpaceSizeUpTo(maxCharacters)
	if count.Sign() == 0 {
		return CodeSpaceInfo{}, &ValidationError{Message: fmt.Sprintf("%v: expression has no non-empty result within %d characters", iregexp.ErrNoOutput, maxCharacters)}
	}
	return CodeSpaceInfo{Size: count.String(), EntropyBits: iregexp.EntropyBitsForCount(count)}, nil
}

// GenerateServiceKey generates a new hw_live_ API key and its SHA-256 base64url digest.
func GenerateServiceKey() (plain, hash string, err error) {
	buf := make([]byte, 32)
	if _, err = io.ReadFull(secureRandomReader(), buf); err != nil {
		return "", "", err
	}
	plain = "hw_live_" + base64.RawURLEncoding.EncodeToString(buf)
	digest := sha256.Sum256([]byte(plain))
	return plain, base64.RawURLEncoding.EncodeToString(digest[:]), nil
}

// HashServiceKey returns the SHA-256 base64url digest of an API key.
func HashServiceKey(key string) string {
	digest := sha256.Sum256([]byte(key))
	return base64.RawURLEncoding.EncodeToString(digest[:])
}

// GenerateDeliveryID generates a unique delivery ID matching ^dl_[0-9a-f]{32}$.
func GenerateDeliveryID() (string, error) {
	buf := make([]byte, 16)
	if _, err := io.ReadFull(secureRandomReader(), buf); err != nil {
		return "", err
	}
	return "dl_" + hex.EncodeToString(buf), nil
}

// ValidateOwner trims and validates an owner identifier.
func ValidateOwner(raw string, maxLen int) (string, error) {
	owner := strings.TrimSpace(raw)
	if owner == "" || len(owner) > maxLen || HasControlChar(owner) {
		return "", &ValidationError{Message: fmt.Sprintf("owner is required (max %d characters)", maxLen)}
	}
	return owner, nil
}

// ValidateExpiration resolves and validates the expiration in seconds.
func ValidateExpiration(raw *int, defaultExp, maxExp int) (int, error) {
	expiration := defaultExp
	if raw != nil {
		expiration = *raw
		if expiration < 1 || expiration > maxExp {
			return 0, &ValidationError{Message: fmt.Sprintf("expiration_seconds must be between 1 and %d", maxExp)}
		}
	}
	return expiration, nil
}

// ValidCode reports whether code is a non-empty UTF-8 string of at most 256
// Unicode scalar values.
func ValidCode(code string) bool {
	if !utf8.ValidString(code) {
		return false
	}
	length := utf8.RuneCountInString(code)
	if length < MinCodeLength || length > MaxCodeLength {
		return false
	}
	for i := 0; i < len(code); i++ {
		c := code[i]
		if !((c >= '0' && c <= '9') || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')) {
			return false
		}
	}
	return true
}

// HasControlChar reports whether s contains any ASCII control character.
func HasControlChar(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// ValidateEmailAddress validates a plain email address without display name.
func ValidateEmailAddress(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 254 || HasControlChar(trimmed) {
		return "", &ValidationError{Message: "invalid email address"}
	}
	addr, err := mail.ParseAddress(trimmed)
	if err != nil {
		return "", &ValidationError{Message: "invalid email address"}
	}
	if addr.Name != "" || addr.Address != trimmed {
		return "", &ValidationError{Message: "email address must not include a display name or extra formatting"}
	}
	_, domain, ok := strings.Cut(addr.Address, "@")
	if !ok || domain == "" || !strings.Contains(domain, ".") || strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") {
		return "", &ValidationError{Message: "email domain must contain a dot"}
	}
	return strings.ToLower(addr.Address), nil
}

// ValidateE164Phone validates an E.164 phone number with leading +.
func ValidateE164Phone(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if !E164PhonePattern.MatchString(trimmed) {
		return "", &ValidationError{Message: "to must be a valid E.164 phone number"}
	}
	return trimmed, nil
}

// MaskEmail masks an email address for logging.
func MaskEmail(addr string) string {
	local, domain, ok := strings.Cut(addr, "@")
	if !ok || local == "" || domain == "" {
		return "***"
	}
	r, _ := utf8.DecodeRuneInString(local)
	if r == utf8.RuneError {
		return "***@" + domain
	}
	return string(r) + "***@" + domain
}

// MaskPhone masks an E.164 phone number keeping +, first two digits, and last two digits.
func MaskPhone(e164 string) string {
	if len(e164) < 5 || e164[0] != '+' {
		return "***"
	}
	digits := e164[1:]
	if len(digits) <= 4 {
		return "+" + strings.Repeat("*", len(digits))
	}
	return "+" + digits[:2] + strings.Repeat("*", len(digits)-4) + digits[len(digits)-2:]
}

// hashScopedValues returns a keyed digest over NUL-separated values. Callers
// must ensure the individual values cannot contain NUL bytes.
func hashScopedValues(values ...string) string {
	mac := hmac.New(sha256.New, []byte(os.Getenv("HEDWIG_HASH_KEY")))
	for i, value := range values {
		if i > 0 {
			_, _ = mac.Write([]byte{0})
		}
		_, _ = mac.Write([]byte(value))
	}
	return hex.EncodeToString(mac.Sum(nil))
}

// HashRecipient returns an HMAC-SHA256 digest. HEDWIG_HASH_KEY must be a
// random, installation-specific secret of at least 32 bytes.
func HashRecipient(service, recipient string) string {
	return hashScopedValues(service, recipient)
}

// HashVerificationCode returns an HMAC-SHA256 digest bound to the service and
// owner, so a database read cannot reveal active verification codes.
func HashVerificationCode(service, owner, code string) string {
	return hashScopedValues(service, owner, code)
}

// StatusRank returns the progression rank for forward-only status updates.
func StatusRank(s DeliveryStatus) int {
	switch s {
	case StatusPending:
		return 0
	case StatusAccepted:
		return 1
	case StatusSent:
		return 2
	case StatusDelivered:
		return 3
	case StatusRead:
		return 4
	default:
		return -1
	}
}

// CanTransitionStatus checks whether a delivery status can move from current to next.
func CanTransitionStatus(current, next DeliveryStatus) bool {
	if current == next {
		return false
	}
	if next == StatusReported {
		return current != StatusReported
	}
	if current == StatusReported || current == StatusFailed {
		return false
	}
	if next == StatusFailed {
		return current != StatusDelivered && current != StatusRead
	}
	curRank := StatusRank(current)
	nextRank := StatusRank(next)
	return curRank >= 0 && nextRank > curRank
}

// FormatExpiresInText formats a minute count for built-in or custom text templates.
func FormatExpiresInText(minutes int, locale string) string {
	if minutes < 1 {
		minutes = 1
	}
	lower := strings.ToLower(strings.TrimSpace(locale))
	switch {
	case lower == "pt" || strings.HasPrefix(lower, "pt-"):
		if minutes == 1 {
			return "1 minuto"
		}
		return fmt.Sprintf("%d minutos", minutes)
	case lower == "en" || strings.HasPrefix(lower, "en-"):
		if minutes == 1 {
			return "1 minute"
		}
		return fmt.Sprintf("%d minutes", minutes)
	default:
		return fmt.Sprintf("%d min", minutes)
	}
}

// TitleCaseSlug converts a service slug (e.g. "acme-auth") into a human-friendly label ("Acme Auth").
func TitleCaseSlug(slug string) string {
	parts := strings.FieldsFunc(slug, func(r rune) bool {
		return r == '-' || r == '_'
	})
	if len(parts) == 0 {
		return slug
	}
	for i, part := range parts {
		if part == "" {
			continue
		}
		parts[i] = strings.ToUpper(part[:1]) + strings.ToLower(part[1:])
	}
	return strings.Join(parts, " ")
}
