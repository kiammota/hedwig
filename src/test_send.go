package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"codegen/internal/config"
	"codegen/internal/core"
	"codegen/internal/delivery/whatsapp/evolution"
	"codegen/internal/delivery/whatsapp/meta"
)

func runTestSend(args []string, in io.Reader, out io.Writer) error {
	fs := flag.NewFlagSet("test-send", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	toFlag := fs.String("to", "", "recipient phone number in E.164 format (e.g. +5511999999999)")
	providerFlag := fs.String("provider", "", "WhatsApp provider to use (meta or evolution)")
	yesFlag := fs.Bool("yes", false, "skip interactive confirmation prompt")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}

	to, err := core.ValidateE164Phone(*toFlag)
	if err != nil {
		return fmt.Errorf("invalid --to phone number: %w (expected E.164, e.g. +5511999999999)", err)
	}
	masked := core.MaskPhone(to)

	waCfg, err := config.LoadWhatsAppFromEnv()
	if err != nil {
		return fmt.Errorf("load Meta WhatsApp config: %w", err)
	}
	evoCfg, err := config.LoadEvolutionFromEnv()
	if err != nil {
		return fmt.Errorf("load Evolution WhatsApp config: %w", err)
	}

	provider := strings.ToLower(strings.TrimSpace(*providerFlag))
	if provider == "" {
		resolved, _, err := config.ResolveWhatsAppProvider(waCfg, evoCfg)
		if err != nil {
			return err
		}
		provider = resolved
		if provider == "" {
			return errors.New("no WhatsApp provider configured (set HEDWIG_EVOLUTION_* or HEDWIG_WHATSAPP_*)")
		}
	} else if provider != "meta" && provider != "evolution" {
		return fmt.Errorf("invalid --provider %q (must be meta or evolution)", provider)
	}

	switch provider {
	case "evolution":
		if !evoCfg.Enabled() {
			return errors.New("evolution provider is not configured (set HEDWIG_EVOLUTION_URL, HEDWIG_EVOLUTION_API_KEY, and HEDWIG_EVOLUTION_INSTANCE)")
		}
		_, _ = fmt.Fprintln(out, "Notice: Evolution API uses the WhatsApp Web protocol (unofficial connection; carries account restriction risk).")
		if !*yesFlag {
			_, _ = fmt.Fprintf(out, "Send test code 000000 via evolution to %s? [y/N]: ", masked)
			if !confirmPrompt(in) {
				_, _ = fmt.Fprintln(out, "Aborted.")
				return nil
			}
		}

		sender, err := evolution.NewSender(&evolution.Config{
			URL:           evoCfg.URL,
			APIKey:        evoCfg.APIKey,
			Instance:      evoCfg.Instance,
			WebhookSecret: evoCfg.WebhookSecret,
			Timeout:       evoCfg.Timeout,
			DelayMS:       evoCfg.DelayMS,
		}, nil)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		res, err := sender.Send(ctx, core.SendRequest{
			To:   to,
			Code: "000000",
			Text: "Your Hedwig test verification code is 000000. It expires in 5 minutes.",
		})
		if err != nil {
			return formatTestSendError("evolution", err)
		}
		_, _ = fmt.Fprintf(out, "Test message accepted via evolution (to=%s, message_id=%s).\n", masked, res.ProviderMessageID)
		return nil

	case "meta":
		if !waCfg.SendingEnabled() {
			return errors.New("meta provider is not configured (set HEDWIG_WHATSAPP_ACCESS_TOKEN and HEDWIG_WHATSAPP_PHONE_NUMBER_ID)")
		}
		if waCfg.MetaDefaultTemplate == "" {
			return errors.New("HEDWIG_WHATSAPP_META_DEFAULT_TEMPLATE is required for test-send with meta (set HEDWIG_WHATSAPP_META_DEFAULT_TEMPLATE and HEDWIG_WHATSAPP_META_DEFAULT_LANGUAGE)")
		}
		if !*yesFlag {
			_, _ = fmt.Fprintf(out, "Send test code 000000 via meta (template=%s, language=%s) to %s? [y/N]: ", waCfg.MetaDefaultTemplate, waCfg.MetaDefaultLanguage, masked)
			if !confirmPrompt(in) {
				_, _ = fmt.Fprintln(out, "Aborted.")
				return nil
			}
		}

		sender, err := meta.NewSender(&meta.Config{
			AccessToken:   waCfg.AccessToken,
			PhoneNumberID: waCfg.PhoneNumberID,
			AppSecret:     waCfg.AppSecret,
			VerifyToken:   waCfg.VerifyToken,
			WABAID:        waCfg.WABAID,
			APIVersion:    waCfg.APIVersion,
			APIBaseURL:    waCfg.APIBaseURL,
			Timeout:       waCfg.Timeout,
		})
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		res, err := sender.Send(ctx, core.SendRequest{
			To:                 to,
			Code:               "000000",
			TemplateName:       waCfg.MetaDefaultTemplate,
			Language:           waCfg.MetaDefaultLanguage,
			CodeExpirationMins: waCfg.MetaDefaultCodeExpirationMins,
		})
		if err != nil {
			return formatTestSendError("meta", err)
		}
		_, _ = fmt.Fprintf(out, "Test message accepted via meta (to=%s, message_id=%s).\n", masked, res.ProviderMessageID)
		return nil
	}

	return nil
}

func confirmPrompt(in io.Reader) bool {
	if in == nil {
		return false
	}
	reader := bufio.NewReader(in)
	line, err := reader.ReadString('\n')
	if err != nil && len(line) == 0 {
		return false
	}
	ans := strings.ToLower(strings.TrimSpace(line))
	return ans == "y" || ans == "yes"
}

func formatTestSendError(provider string, err error) error {
	var dErr *core.DeliveryError
	if errors.As(err, &dErr) {
		switch provider {
		case "evolution":
			switch dErr.Kind {
			case core.ErrorKindRecipient:
				return fmt.Errorf("evolution rejected recipient (%s): verify the number has WhatsApp and is in E.164 format", dErr.Detail)
			case core.ErrorKindConfig:
				return fmt.Errorf("evolution authentication failed (%s): verify HEDWIG_EVOLUTION_API_KEY is the instance key and HEDWIG_EVOLUTION_INSTANCE matches", dErr.Detail)
			case core.ErrorKindTransient:
				return fmt.Errorf("evolution unavailable (%s): check HEDWIG_EVOLUTION_URL and run 'hedwig check --online' to verify the WhatsApp connection state", dErr.Detail)
			}
		case "meta":
			switch dErr.Kind {
			case core.ErrorKindRecipient:
				return fmt.Errorf("meta rejected recipient (%s): verify the number has WhatsApp (or is in your Meta test allowlist)", dErr.Detail)
			case core.ErrorKindConfig:
				return fmt.Errorf("meta authentication failed (%s): verify HEDWIG_WHATSAPP_ACCESS_TOKEN and HEDWIG_WHATSAPP_PHONE_NUMBER_ID", dErr.Detail)
			case core.ErrorKindRejected:
				return fmt.Errorf("meta rejected template/message (%s): verify HEDWIG_WHATSAPP_META_DEFAULT_TEMPLATE is approved for %s", dErr.Detail, "AUTHENTICATION")
			}
		}
	}
	return fmt.Errorf("%s test send failed: %w", provider, err)
}
