package config

import (
	"errors"
	"os"
	"strings"
)

// ResolveWhatsAppProvider resolves the installation-default WhatsApp provider ("meta", "evolution", or "")
// and its source ("env", "auto", or "none").
func ResolveWhatsAppProvider(waCfg *WhatsAppSettings, evoCfg *EvolutionSettings) (provider, source string, err error) {
	explicit := strings.ToLower(strings.TrimSpace(os.Getenv("HEDWIG_WHATSAPP_PROVIDER")))
	metaOK := waCfg != nil && waCfg.SendingEnabled()
	evoOK := evoCfg != nil && evoCfg.Enabled()

	if explicit != "" {
		switch explicit {
		case "meta":
			if !metaOK {
				return "", "env", errors.New("HEDWIG_WHATSAPP_PROVIDER=meta requires HEDWIG_WHATSAPP_ACCESS_TOKEN and HEDWIG_WHATSAPP_PHONE_NUMBER_ID")
			}
			return "meta", "env", nil
		case "evolution":
			if !evoOK {
				return "", "env", errors.New("HEDWIG_WHATSAPP_PROVIDER=evolution requires HEDWIG_EVOLUTION_URL, HEDWIG_EVOLUTION_API_KEY, and HEDWIG_EVOLUTION_INSTANCE")
			}
			return "evolution", "env", nil
		default:
			return "", "env", errors.New("HEDWIG_WHATSAPP_PROVIDER must be meta or evolution")
		}
	}

	switch {
	case metaOK && evoOK:
		return "", "", errors.New("both meta and evolution WhatsApp providers are configured; set HEDWIG_WHATSAPP_PROVIDER to meta or evolution")
	case metaOK:
		return "meta", "auto", nil
	case evoOK:
		return "evolution", "auto", nil
	default:
		return "", "none", nil
	}
}

// LoadBuildTypeFromEnv reads HEDWIG_BUILD_TYPE ("dev" or "release", defaulting to "release").
func LoadBuildTypeFromEnv() (string, error) {
	bt := strings.ToLower(strings.TrimSpace(os.Getenv("HEDWIG_BUILD_TYPE")))
	if bt == "" {
		return "release", nil
	}
	switch bt {
	case "dev", "release":
		return bt, nil
	default:
		return "", errors.New("HEDWIG_BUILD_TYPE must be dev or release")
	}
}
