package testutil

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
)

// LiveConfig is the live-test configuration loaded from environment variables
// and the user's AGR config file.
type LiveConfig struct {
	SecretID          string
	SecretKey         string
	Region            string
	Domain            string
	CloudEndpoint     string
	ToolID            string
	ToolName          string
	KeepResources     bool
	KeepBinary        bool
	CommandTimeout    time.Duration
	EventuallyTimeout time.Duration
}

// LoadConfig resolves live-test configuration from environment variables first,
// then ~/.agr/config.toml, then test defaults.
func LoadConfig() LiveConfig {
	fileCfg := loadUserAGRConfig()
	return LiveConfig{
		SecretID:          firstNonEmpty(os.Getenv("TENCENTCLOUD_SECRET_ID"), fileCfg.SecretID),
		SecretKey:         firstNonEmpty(os.Getenv("TENCENTCLOUD_SECRET_KEY"), fileCfg.SecretKey),
		Region:            resolveRegion(fileCfg, "ap-guangzhou"),
		Domain:            firstNonEmpty(os.Getenv("AGR_DOMAIN"), fileCfg.Domain),
		CloudEndpoint:     firstNonEmpty(os.Getenv("AGR_CLOUD_ENDPOINT"), fileCfg.CloudEndpoint),
		ToolID:            os.Getenv("AGR_TEST_TOOL_ID"),
		ToolName:          os.Getenv("AGR_TEST_TOOL_NAME"),
		KeepResources:     parseBoolEnv("AGR_TEST_KEEP_RESOURCES"),
		KeepBinary:        parseBoolEnv("AGR_TEST_KEEP_BINARY"),
		CommandTimeout:    getenvDuration("AGR_TEST_COMMAND_TIMEOUT", 2*time.Minute),
		EventuallyTimeout: getenvDuration("AGR_TEST_EVENTUALLY_TIMEOUT", 8*time.Minute),
	}
}

// ResolveRegion applies the live-test region precedence with the supplied
// fallback when neither AGR_REGION nor the user's AGR config selects a region.
func ResolveRegion(fallback string) string {
	return resolveRegion(loadUserAGRConfig(), fallback)
}

func resolveRegion(fileCfg userAGRConfig, fallback string) string {
	return firstNonEmpty(os.Getenv("AGR_REGION"), fileCfg.Region, fallback)
}

// Missing returns required live-test settings that were not provided.
func (c LiveConfig) Missing() []string {
	var missing []string
	if c.SecretID == "" {
		missing = append(missing, "TENCENTCLOUD_SECRET_ID")
	}
	if c.SecretKey == "" {
		missing = append(missing, "TENCENTCLOUD_SECRET_KEY")
	}
	return missing
}

type userAGRConfig struct {
	SecretID      string
	SecretKey     string
	Region        string
	Domain        string
	CloudEndpoint string
}

func loadUserAGRConfig() userAGRConfig {
	home, err := os.UserHomeDir()
	if err != nil {
		return userAGRConfig{}
	}
	data, err := os.ReadFile(filepath.Join(home, ".agr", "config.toml"))
	if err != nil {
		return userAGRConfig{}
	}
	parsed, err := config.ParseTOML(data)
	if err != nil {
		return userAGRConfig{}
	}
	auth, _ := parsed["auth"].(map[string]any)
	credential := func(name string) string {
		value, ok := auth[name]
		if !ok {
			value = parsed["auth."+name]
		}
		return userAGRValue(value)
	}
	return userAGRConfig{
		SecretID:      credential("secret_id"),
		SecretKey:     credential("secret_key"),
		Region:        userAGRValue(parsed["region"]),
		Domain:        userAGRValue(parsed["domain"]),
		CloudEndpoint: userAGRValue(parsed["cloud_endpoint"]),
	}
}

func userAGRValue(value any) string {
	switch v := value.(type) {
	case string:
		return strings.TrimSpace(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case uint64:
		return strconv.FormatUint(v, 10)
	case bool:
		return strconv.FormatBool(v)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case fmt.Stringer: // time.Time and TOML local date/time values.
		return strings.TrimSpace(v.String())
	default:
		return ""
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func parseBoolEnv(key string) bool {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return false
	}
	parsed, err := strconv.ParseBool(value)
	return err == nil && parsed
}

func getenvDuration(key string, fallback time.Duration) time.Duration {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	parsed, err := time.ParseDuration(value)
	if err != nil {
		return fallback
	}
	return parsed
}
