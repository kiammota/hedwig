package core_test

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"hedwig/internal/core"
	"hedwig/internal/store/memory"
)

func TestCodeGenerationProducesRegexMatch(t *testing.T) {
	code, err := core.GenerateCode(context.Background(), `[0-9]{128}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(code) != 128 || !core.ValidCode(code) || !regexp.MustCompile(`^[0-9]{128}$`).MatchString(code) {
		t.Fatalf("invalid code: %q", code)
	}
}

func TestUnsafeRegexOutputIsReportedAsValidationError(t *testing.T) {
	_, err := core.GenerateCode(context.Background(), `HW_[0-9]{4}`)
	var validationErr *core.ValidationError
	if !errors.As(err, &validationErr) {
		t.Fatalf("GenerateCode error = %v, want ValidationError", err)
	}
	if !strings.Contains(validationErr.Message, "safe output alphabet") {
		t.Fatalf("validation message = %q, want safe-output explanation", validationErr.Message)
	}
}

func TestAnalyzeCodeSpaceReturnsExactCountAndChannelLimit(t *testing.T) {
	full, err := core.AnalyzeCodeSpace(context.Background(), `[0-9]{1,2}`, 0)
	if err != nil {
		t.Fatal(err)
	}
	if full.Size != "110" {
		t.Fatalf("full code space = %s, want 110", full.Size)
	}
	limited, err := core.AnalyzeCodeSpace(context.Background(), `[0-9]{1,2}`, 1)
	if err != nil {
		t.Fatal(err)
	}
	if limited.Size != "10" {
		t.Fatalf("one-character code space = %s, want 10", limited.Size)
	}
	if limited.EntropyBits <= 0 {
		t.Fatalf("entropy should be positive, got %f", limited.EntropyBits)
	}
	if _, err := core.AnalyzeCodeSpace(context.Background(), `A{16}`, 15); err == nil {
		t.Fatal("expected no-output error when channel maximum is below the minimum length")
	}
}

func TestValidCodeRequiresASCIIAlphanumericAndLengthBounds(t *testing.T) {
	for _, code := range []string{"A", "aZ09", strings.Repeat("Z", 256)} {
		if !core.ValidCode(code) {
			t.Errorf("ValidCode(%q) = false, want true", code)
		}
	}
	for _, code := range []string{"", "é", "A-B", "A B", strings.Repeat("x", 257), string([]byte{0xff})} {
		if core.ValidCode(code) {
			t.Errorf("ValidCode(%q) = true, want false", code)
		}
	}
}

func TestVerificationCodeHMACIsScopedAndNonReversibleLooking(t *testing.T) {
	t.Setenv("HEDWIG_HASH_KEY", strings.Repeat("hash-key-test-", 4))
	first := core.HashVerificationCode("alpha", "owner-1", "123456")
	if len(first) != 64 || first == "123456" {
		t.Fatalf("unexpected verification code digest %q", first)
	}
	if got := core.HashVerificationCode("alpha", "owner-1", "123456"); got != first {
		t.Fatalf("same inputs produced different hashes: %q != %q", got, first)
	}
	if got := core.HashVerificationCode("beta", "owner-1", "123456"); got == first {
		t.Fatal("verification code digest must be bound to service")
	}
	if got := core.HashVerificationCode("alpha", "owner-2", "123456"); got == first {
		t.Fatal("verification code digest must be bound to owner")
	}
}

func TestCodesRateLimitsCreationsAndValidationFailuresAcrossGenerations(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	st := memory.New()
	limits := core.DefaultLimits()
	limits.MaxCodeCreationsPerOwnerPerHour = 10
	limits.MaxValidationFailuresPerOwnerPerHour = 2
	codes := core.NewCodes(st, limits, func() time.Time { return now })

	first, err := codes.Create(context.Background(), "alpha", "same-owner", `[0-9]{6}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	wrongFirst := "000000"
	if wrongFirst == first.Code {
		wrongFirst = "000001"
	}
	if _, valid, err := codes.Validate(context.Background(), "alpha", "same-owner", wrongFirst); err != nil || valid {
		t.Fatalf("first failed validation = %v, %v", valid, err)
	}
	second, err := codes.Create(context.Background(), "alpha", "same-owner", `[0-9]{6}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	wrongSecond := "000000"
	for wrongSecond == second.Code {
		wrongSecond += "0"
	}
	if _, valid, err := codes.Validate(context.Background(), "alpha", "same-owner", wrongSecond); err != nil || valid {
		t.Fatalf("second failed validation = %v, %v", valid, err)
	}
	if _, _, err := codes.Validate(context.Background(), "alpha", "same-owner", wrongSecond); err == nil {
		t.Fatal("third failed validation should be rate limited across code generations")
	} else {
		var rateErr *core.RateLimitedError
		if !errors.As(err, &rateErr) {
			t.Fatalf("third validation error = %v, want RateLimitedError", err)
		}
	}

	// A successful validation reserves a slot before checking, then releases
	// it so only failures consume the hourly failure budget.
	validLimits := core.DefaultLimits()
	validLimits.MaxValidationFailuresPerOwnerPerHour = 1
	validCodes := core.NewCodes(memory.New(), validLimits, func() time.Time { return now })
	validCode, err := validCodes.Create(context.Background(), "alpha", "valid-owner", `[0-9]{6}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, valid, err := validCodes.Validate(context.Background(), "alpha", "valid-owner", validCode.Code); err != nil || !valid {
		t.Fatalf("valid code attempt = %v, %v", valid, err)
	}
	newCode, err := validCodes.Create(context.Background(), "alpha", "valid-owner", `[0-9]{6}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	wrongAfterSuccess := "000000"
	for wrongAfterSuccess == newCode.Code {
		wrongAfterSuccess += "0"
	}
	if _, valid, err := validCodes.Validate(context.Background(), "alpha", "valid-owner", wrongAfterSuccess); err != nil || valid {
		t.Fatalf("first failure after successful validation = %v, %v", valid, err)
	}
	if _, _, err := validCodes.Validate(context.Background(), "alpha", "valid-owner", wrongAfterSuccess); err == nil {
		t.Fatal("second attempt after one failure should be rate limited")
	}

	createLimits := core.DefaultLimits()
	createLimits.MaxCodeCreationsPerOwnerPerHour = 1
	createCodes := core.NewCodes(memory.New(), createLimits, func() time.Time { return now })
	if _, err := createCodes.Create(context.Background(), "alpha", "create-owner", `[0-9]{6}`, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := createCodes.Create(context.Background(), "alpha", "create-owner", `[0-9]{6}`, nil); err == nil {
		t.Fatal("second creation should be rate limited")
	} else {
		var rateErr *core.RateLimitedError
		if !errors.As(err, &rateErr) {
			t.Fatalf("second creation error = %v, want RateLimitedError", err)
		}
	}
}

func TestMaskPhoneAndValidateE164(t *testing.T) {
	if _, err := core.ValidateE164Phone("+5574999999999"); err != nil {
		t.Fatalf("valid E.164 failed: %v", err)
	}
	for _, bad := range []string{"5574999999999", "+057499999999", "+12345", "+557499999999999999", "abc"} {
		if _, err := core.ValidateE164Phone(bad); err == nil {
			t.Fatalf("expected error for %q", bad)
		}
	}
	if got := core.MaskPhone("+5574999999999"); got != "+55*********99" {
		t.Fatalf("MaskPhone = %q, want +55*********99", got)
	}
}

func TestDeliveryIDFormat(t *testing.T) {
	id, err := core.GenerateDeliveryID()
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^dl_[0-9a-f]{32}$`).MatchString(id) {
		t.Fatalf("invalid delivery id %q", id)
	}
}

func TestStatusTransitions(t *testing.T) {
	if !core.CanTransitionStatus(core.StatusPending, core.StatusAccepted) {
		t.Fatal("pending -> accepted should be allowed")
	}
	if !core.CanTransitionStatus(core.StatusAccepted, core.StatusSent) {
		t.Fatal("accepted -> sent should be allowed")
	}
	if !core.CanTransitionStatus(core.StatusSent, core.StatusDelivered) {
		t.Fatal("sent -> delivered should be allowed")
	}
	if !core.CanTransitionStatus(core.StatusDelivered, core.StatusRead) {
		t.Fatal("delivered -> read should be allowed")
	}
	if core.CanTransitionStatus(core.StatusDelivered, core.StatusSent) {
		t.Fatal("delivered -> sent must not be allowed")
	}
	if core.CanTransitionStatus(core.StatusDelivered, core.StatusFailed) {
		t.Fatal("delivered -> failed must not be allowed")
	}
	if core.CanTransitionStatus(core.StatusRead, core.StatusFailed) {
		t.Fatal("read -> failed must not be allowed")
	}
	if !core.CanTransitionStatus(core.StatusSent, core.StatusFailed) {
		t.Fatal("sent -> failed should be allowed")
	}
	if !core.CanTransitionStatus(core.StatusDelivered, core.StatusReported) {
		t.Fatal("delivered -> reported should be allowed")
	}
	if core.CanTransitionStatus(core.StatusReported, core.StatusRead) {
		t.Fatal("reported -> read must not be allowed")
	}
}

func TestCodesUseCasesCreateValidateDelete(t *testing.T) {
	ctx := context.Background()
	st := memory.New()
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	uc := core.NewCodes(st, core.DefaultLimits(), func() time.Time { return now })

	raw, err := uc.Raw(ctx, `[0-9]{6}`)
	if err != nil || len(raw) != 6 {
		t.Fatalf("Raw = %q, %v", raw, err)
	}

	created, err := uc.Create(ctx, "alpha", " user-1 ", `[0-9]{6}`, nil)
	if err != nil || created.Owner != "user-1" || len(created.Code) != 6 {
		t.Fatalf("Create = %+v, %v", created, err)
	}

	owner, valid, err := uc.Validate(ctx, "alpha", "user-1", created.Code)
	if err != nil || !valid || owner != "user-1" {
		t.Fatalf("Validate = %q, %v, %v", owner, valid, err)
	}

	found, err := uc.Delete(ctx, "alpha", "user-1")
	if err != nil || found {
		t.Fatalf("Delete consumed = %v, %v", found, err)
	}
}

func TestServicesUseCasesLifecycleAndSlugValidation(t *testing.T) {
	ctx := context.Background()
	st := memory.New()
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	uc := core.NewServices(st, func() time.Time { return now })

	if _, _, err := uc.Create(ctx, "Invalid_Slug!", ""); err == nil {
		t.Fatal("expected error for invalid service slug")
	}

	svc, key, err := uc.Create(ctx, "gavion", "Identity")
	if err != nil || svc.Name != "gavion" || len(key) == 0 {
		t.Fatalf("Create = %+v, %q, %v", svc, key, err)
	}

	authName, ok, err := uc.Authenticate(ctx, key)
	if err != nil || !ok || authName != "gavion" {
		t.Fatalf("Authenticate = %q, %v, %v", authName, ok, err)
	}

	newKey, rotated, err := uc.RotateKey(ctx, "gavion")
	if err != nil || !rotated || newKey == key {
		t.Fatalf("RotateKey = %q, %v, %v", newKey, rotated, err)
	}
	if _, ok, _ := uc.Authenticate(ctx, key); ok {
		t.Fatal("old key must not authenticate after rotation")
	}

	revoked, err := uc.Revoke(ctx, "gavion")
	if err != nil || !revoked {
		t.Fatalf("Revoke = %v, %v", revoked, err)
	}
	if _, ok, _ := uc.Authenticate(ctx, newKey); ok {
		t.Fatal("revoked service must not authenticate")
	}
}

type stubTemplateResolver struct {
	wa    core.WhatsAppTemplate
	loc   string
	waErr error
}

func (s stubTemplateResolver) ResolveEmail(string, string, string) (core.EmailTemplate, string, error) {
	return nil, "", core.ErrTemplateNotFound
}

func (s stubTemplateResolver) ResolveWhatsApp(string, string, string) (core.WhatsAppTemplate, string, error) {
	return s.wa, s.loc, s.waErr
}

type stubSender struct {
	channel  core.Channel
	provider string
	res      core.SendResult
	err      error
}

func (s stubSender) Channel() core.Channel {
	if s.channel != "" {
		return s.channel
	}
	return core.ChannelWhatsApp
}

func (s stubSender) Provider() string {
	if s.provider != "" {
		return s.provider
	}
	return "meta"
}

func (s stubSender) Send(context.Context, core.SendRequest) (core.SendResult, error) {
	return s.res, s.err
}

func TestDeliveriesWhatsAppUseCases(t *testing.T) {
	ctx := context.Background()
	st := memory.New()
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	res := stubTemplateResolver{
		wa:  core.WhatsAppTemplate{Provider: "meta", TemplateName: "auth_en", Language: "en_US", CodeExpirationMinutes: 5},
		loc: "en-US",
	}
	uc := core.NewDeliveries(st, st, st, res, nil, stubSender{res: core.SendResult{ProviderMessageID: "wamid.core.1"}}, core.DefaultLimits(), func() time.Time { return now })

	// Expiration exceeding template code_expiration_minutes (5 * 60 = 300s) must fail with ValidationError.
	tooLongPattern := `[0-9]{16}`
	_, patternErr := uc.SendWhatsApp(ctx, core.SendWhatsAppInput{
		Service:  "alpha",
		Owner:    "u-pattern",
		To:       "+5511999990001",
		Regex:    tooLongPattern,
		Template: "login",
	})
	var patternValErr *core.ValidationError
	if !errors.As(patternErr, &patternValErr) {
		t.Fatalf("expected ValidationError for a WhatsApp pattern without an eligible length, got %v", patternErr)
	}

	tooLong := 301
	_, err := uc.SendWhatsApp(ctx, core.SendWhatsAppInput{
		Service:           "alpha",
		Owner:             "u1",
		To:                "+5511999990001",
		Regex:             `[0-9]{6}`,
		ExpirationSeconds: &tooLong,
		Template:          "login",
	})
	var valErr *core.ValidationError
	if !errors.As(err, &valErr) {
		t.Fatalf("expected ValidationError for expiration exceeding template max, got %v", err)
	}

	out, err := uc.SendWhatsApp(ctx, core.SendWhatsAppInput{
		Service:  "alpha",
		Owner:    "u1",
		To:       "+5511999990001",
		Regex:    `[0-9]{6}`,
		Template: "login",
	})
	if err != nil || out.Status != core.StatusAccepted || out.DeliveryID == "" {
		t.Fatalf("SendWhatsApp = %+v, %v", out, err)
	}

	deliv, updated, err := uc.ApplyStatusUpdate(ctx, "wamid.core.1", core.StatusDelivered, nil)
	if err != nil || !updated || deliv.Status != core.StatusDelivered {
		t.Fatalf("ApplyStatusUpdate = %+v, %v, %v", deliv, updated, err)
	}

	deliv, reported, err := uc.ReportButton(ctx, "wamid.core.1")
	if err != nil || !reported || deliv.Status != core.StatusReported {
		t.Fatalf("ReportButton = %+v, %v, %v", deliv, reported, err)
	}
	if st.HasCode("alpha", "u1") {
		t.Fatal("ReportButton must delete matching code generation")
	}
}
