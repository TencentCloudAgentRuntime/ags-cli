// Package config loads and validates AGR configuration from defaults, config
// files, environment variables, and command-line overrides.
package config

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/pelletier/go-toml/v2"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/output"
)

// Config is the resolved AGR configuration from defaults, config file, env, and flags.
type Config struct {
	Output        string        `toml:"output"`
	Region        string        `toml:"region"`
	Domain        string        `toml:"domain"`
	CloudEndpoint string        `toml:"cloud_endpoint"`
	Auth          AuthConfig    `toml:"auth"`
	Sandbox       SandboxConfig `toml:"sandbox"`
}

// AuthConfig holds TencentCloud credentials.
type AuthConfig struct {
	SecretID  string `toml:"secret_id"`
	SecretKey string `toml:"secret_key"`
	Token     string `toml:"token"`
}

// SandboxConfig holds sandbox command defaults.
type SandboxConfig struct {
	DefaultUser       string `toml:"default_user"`
	defaultUserInFile bool
}

// HasDefaultUser preserves an explicit empty setting across config snapshots.
func (s SandboxConfig) HasDefaultUser() bool {
	return s.DefaultUser != "" || s.defaultUserInFile
}

const (
	defaultRegion        = "ap-guangzhou"
	defaultDomain        = "tencentags.com"
	defaultCloudEndpoint = "ags.tencentcloudapi.com"
)

// ControlPlaneEndpoint returns the configured TencentCloud API endpoint.
func (c *Config) ControlPlaneEndpoint() string {
	if c.CloudEndpoint != "" {
		return c.CloudEndpoint
	}
	return defaultCloudEndpoint
}

// DataPlaneDomain returns the base data-plane domain.
func (c *Config) DataPlaneDomain() string { return cmp.Or(c.Domain, defaultDomain) }

// DataPlaneRegionDomain returns the regional data-plane domain.
func (c *Config) DataPlaneRegionDomain() string {
	return cmp.Or(c.Region, defaultRegion) + "." + c.DataPlaneDomain()
}

var (
	cfgMu          sync.RWMutex
	cfg            *Config
	cfgFile        string
	sources        map[string]string
	configFileUsed string
	configFileSeen bool
	// configFileKeys holds the config file keys that were present, so an
	// explicitly empty value still reports its provenance like viper.InConfig.
	configFileKeys map[string]bool
)

// configField describes one recognized config file key, the environment
// variable that overrides it, and where its value lands in Config.
type configField struct {
	table  string
	name   string
	env    string
	target func(*Config) *string
}

// key is the dotted config file key, which is also the configFileKeys entry.
func (f configField) key() string {
	if f.table == "" {
		return f.name
	}
	return f.table + "." + f.name
}

func (f configField) fileValue(normalized map[string]any) (any, bool) {
	if f.table != "" {
		table, _ := normalized[f.table].(map[string]any)
		if value, ok := table[f.name]; ok {
			return value, true
		}
	}
	value, ok := normalized[f.key()]
	return value, ok
}

// configFields lists the recognized config file keys in decode order. Any other
// key is ignored, matching viper's behavior with unknown keys.
var configFields = []configField{
	{table: "", name: "output", env: "AGR_OUTPUT", target: func(c *Config) *string { return &c.Output }},
	{table: "", name: "region", env: "AGR_REGION", target: func(c *Config) *string { return &c.Region }},
	{table: "", name: "domain", env: "AGR_DOMAIN", target: func(c *Config) *string { return &c.Domain }},
	{table: "", name: "cloud_endpoint", env: "AGR_CLOUD_ENDPOINT", target: func(c *Config) *string { return &c.CloudEndpoint }},
	{table: "auth", name: "secret_id", env: "TENCENTCLOUD_SECRET_ID", target: func(c *Config) *string { return &c.Auth.SecretID }},
	{table: "auth", name: "secret_key", env: "TENCENTCLOUD_SECRET_KEY", target: func(c *Config) *string { return &c.Auth.SecretKey }},
	{table: "auth", name: "token", env: "TENCENTCLOUD_TOKEN", target: func(c *Config) *string { return &c.Auth.Token }},
	{table: "sandbox", name: "default_user", env: "AGR_SANDBOX_DEFAULT_USER", target: func(c *Config) *string { return &c.Sandbox.DefaultUser }},
}

var regionPattern = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

// SetConfigFile overrides the config file path used by Init.
func SetConfigFile(path string) {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	cfgFile = path
}

// Init loads configuration from defaults, file, and environment variables.
func Init() error {
	cfgMu.RLock()
	path := cfgFile
	cfgMu.RUnlock()

	// Read without blocking other callers. Publish the file metadata even on
	// decode failure, but keep the previous configuration until a load succeeds.
	var used string
	var fileKeys map[string]bool
	var resolved *Config
	defer func() {
		cfgMu.Lock()
		defer cfgMu.Unlock()
		configFileUsed, configFileSeen, configFileKeys = used, used != "", fileKeys
		if resolved != nil {
			cfg = resolved
			initSources()
		}
	}()

	var data []byte
	var err error
	if path == "" {
		home, homeErr := os.UserHomeDir()
		if homeErr != nil {
			return fmt.Errorf("failed to get home directory: %w", homeErr)
		}
		path = filepath.Join(home, ".agr", "config.toml")
		data, err = readDefaultConfigFile(path)
	} else {
		data, err = os.ReadFile(path)
	}
	if err != nil {
		return output.WithContext(fmt.Errorf("failed to read config file: %w", err), map[string]any{"Stage": "config_read"})
	}

	var normalized map[string]any
	if data != nil {
		normalized, err = ParseTOML(data)
		if err != nil {
			return configParseError("config_parse", path, err)
		}
		fileKeys = make(map[string]bool, len(configFields))
		for _, field := range configFields {
			if _, ok := field.fileValue(normalized); ok {
				fileKeys[field.key()] = true
			}
		}
		used = path
	}

	nextCfg := &Config{}
	for _, field := range configFields {
		if value := os.Getenv(field.env); value != "" {
			*field.target(nextCfg) = value
			continue
		}
		value, ok := field.fileValue(normalized)
		if !ok {
			if table, present := normalized[field.table]; field.table != "" && present {
				if _, isTable := table.(map[string]any); !isTable {
					return configParseError("config_decode", path, &configFieldError{field: field.table, expected: "table", gotType: fmt.Sprintf("%T", table)})
				}
			}
			continue
		}
		text, ok := stringifyConfigValue(value)
		if !ok {
			return configParseError("config_decode", path, &configFieldError{field: field.key(), expected: "string", gotType: fmt.Sprintf("%T", value)})
		}
		*field.target(nextCfg) = text
	}

	nextCfg.Sandbox.defaultUserInFile = fileKeys["sandbox.default_user"]
	applyDefaults(nextCfg)
	resolved = nextCfg
	return nil
}

func readDefaultConfigFile(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return data, err
}

// ParseTOML reads AGR configuration into a map with case-insensitive keys.
func ParseTOML(data []byte) (map[string]any, error) {
	var raw map[string]any
	if err := toml.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	return normalizeTOMLMap(raw), nil
}

func normalizeTOMLMap(raw map[string]any) map[string]any {
	normalized := make(map[string]any, len(raw))
	keys := slices.Sorted(maps.Keys(raw))
	// Process exact lowercase spellings last so they win scalar collisions.
	for _, exact := range [...]bool{false, true} {
		for _, key := range keys {
			lower := strings.ToLower(key)
			if (key == lower) == exact {
				mergeTOMLEntry(normalized, lower, raw[key])
			}
		}
	}
	for key, value := range normalized {
		if table, ok := value.(map[string]any); ok {
			normalized[key] = normalizeTOMLMap(table)
		}
	}
	return normalized
}

// Merge tables before folding their child keys so lowercase child keys keep priority.
func mergeTOMLEntry(dst map[string]any, key string, value any) {
	if previous, ok := dst[key].(map[string]any); ok {
		if table, ok := value.(map[string]any); ok {
			merged := maps.Clone(previous)
			for name, entry := range table {
				mergeTOMLEntry(merged, name, entry)
			}
			value = merged
		}
	}
	dst[key] = value
}

func stringifyConfigValue(value any) (string, bool) {
	switch v := value.(type) {
	case string:
		return v, true
	case int64:
		return strconv.FormatInt(v, 10), true
	case uint64:
		return strconv.FormatUint(v, 10), true
	case bool:
		return strconv.FormatBool(v), true
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64), true
	default:
		return "", false
	}
}

// configFieldError reports a decoded field of the wrong type. Its message is
// built from the field path and Go types alone, so it never quotes a value.
type configFieldError struct {
	field    string
	expected string
	gotType  string
}

func (e *configFieldError) Error() string {
	return fmt.Sprintf("field %q expected type '%s', got unconvertible type '%s'", e.field, e.expected, e.gotType)
}

// A failed load has not registered its secrets with the output redactor. Parser
// and decoder messages can quote those values, so retain locations, field names
// and value-free reasons, not input.
func configParseError(stage, path string, err error) error {
	if path == "" {
		path = ConfigFilePath()
	}
	details := map[string]any{"Stage": stage, "Path": path}
	var positioned interface{ Position() (int, int) }
	if errors.As(err, &positioned) {
		row, column := positioned.Position()
		details["Line"], details["Column"] = row, column
	}
	message := "failed to parse config file; check TOML syntax and field types"
	if reason := configErrorReason(err); reason != "" {
		message = "failed to parse config file: " + reason
	}
	return output.WithContext(errors.New(message), details)
}

// The parser renders an offending input character as U+XXXX 'c'.
var tomlInputCharacter = regexp.MustCompile(`U\+[0-9A-F]{4,6}( '[^']*')?`)

func configErrorReason(err error) string {
	var tomlErr *toml.DecodeError
	if errors.As(err, &tomlErr) {
		// Causes wrapped after ": ", such as strconv errors, quote the input.
		reason, _, _ := strings.Cut(strings.TrimPrefix(tomlErr.Error(), "toml: "), ": ")
		return tomlInputCharacter.ReplaceAllString(reason, "[REDACTED]")
	}
	var fieldErr *configFieldError
	if !errors.As(err, &fieldErr) {
		return ""
	}
	return fieldErr.Error()
}

func initSources() {
	sources = map[string]string{
		"output":         "default",
		"region":         "default",
		"domain":         "default",
		"cloud_endpoint": "default",
		"secret_id":      "",
		"secret_key":     "",
		"token":          "",
		"default_user":   "default",
	}
	for _, field := range configFields {
		assignSource(field.name, field.env, field.key())
	}
}

func assignSource(key, envVar, configKey string) {
	if os.Getenv(envVar) != "" {
		sources[key] = envVar
		return
	}
	if configFileKeys[configKey] {
		sources[key] = "config " + configKey
	}
}

func applyDefaults(c *Config) {
	if c.Output == "" {
		c.Output = "text"
	}
	if c.Region == "" {
		c.Region = defaultRegion
	}
	if c.Domain == "" {
		c.Domain = defaultDomain
	}
}

// CheckConfigFilePermissions returns a warning when a credential-bearing config file is too permissive.
func CheckConfigFilePermissions() string {
	cfgMu.RLock()
	path := configFileUsed
	hasCredentials := configFileKeys["auth.secret_id"] || configFileKeys["auth.secret_key"] || configFileKeys["auth.token"]
	cfgMu.RUnlock()
	if path == "" || !hasCredentials {
		return ""
	}
	info, err := os.Stat(path)
	if err != nil {
		return ""
	}
	if info.Mode().Perm()&0o077 != 0 {
		return fmt.Sprintf("config file %q contains credentials and is readable by group or others; consider chmod 600", path)
	}
	return ""
}

// ConfigFilePath returns the active or default config file path.
func ConfigFilePath() string {
	cfgMu.RLock()
	path := configFileUsed
	if path == "" {
		path = cfgFile
	}
	cfgMu.RUnlock()
	if path != "" {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".agr", "config.toml")
}

// ConfigFileLoaded reports whether Init loaded a config file.
func ConfigFileLoaded() bool {
	cfgMu.RLock()
	defer cfgMu.RUnlock()
	return configFileUsed != ""
}

// ConfigFileFound reports whether Init found a config file.
func ConfigFileFound() bool {
	cfgMu.RLock()
	defer cfgMu.RUnlock()
	return configFileSeen
}

// Get returns the current process configuration. Treat it as read-only.
// Setters publish a new value so existing readers can keep using this one.
func Get() *Config {
	cfgMu.RLock()
	c := cfg
	cfgMu.RUnlock()
	if c != nil {
		return c
	}
	cfgMu.Lock()
	defer cfgMu.Unlock()
	cfg = currentOrDefaultLocked()
	return cfg
}

// currentOrDefaultLocked requires a read or write lock on cfgMu.
func currentOrDefaultLocked() *Config {
	if cfg != nil {
		return cfg
	}
	c := &Config{}
	applyDefaults(c)
	return c
}

// Publish the override and its source together. Copy the stored configuration
// before resolving environment overrides, which belong only to snapshots.
func setFlag(key string, update func(*Config)) {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	next := *currentOrDefaultLocked()
	update(&next)
	cfg = &next
	setSourceLocked(key, "flag")
}

// GetBackend returns the active backend name.
func GetBackend() string { return "cloud" }

// SetBackend is retained for compatibility with older callers.
func SetBackend(_ string) {}

// GetOutput returns the configured output format.
func GetOutput() string { return Get().Output }

// SetOutput sets the configured output format.
func SetOutput(o string) { setFlag("output", func(c *Config) { c.Output = o }) }

// GetRegion returns the configured TencentCloud region.
func GetRegion() string { return Get().Region }

// SetRegion sets the configured TencentCloud region.
func SetRegion(r string) { setFlag("region", func(c *Config) { c.Region = r }) }

// GetDomain returns the configured data-plane domain.
func GetDomain() string { return Get().Domain }

// GetCloudEndpoint returns the resolved control-plane endpoint.
func GetCloudEndpoint() string { return Get().ControlPlaneEndpoint() }

// GetCloudEndpointRaw returns the explicitly configured control-plane endpoint.
func GetCloudEndpointRaw() string { return Get().CloudEndpoint }

// SetCloudEndpoint sets the control-plane endpoint override.
func SetCloudEndpoint(endpoint string) {
	setFlag("cloud_endpoint", func(c *Config) { c.CloudEndpoint = endpoint })
}

// GetAPIKey returns the legacy API key value, which is no longer configured.
func GetAPIKey() string { return "" }

// SetAPIKey is retained for compatibility with older callers.
func SetAPIKey(_ string) {}

// GetSecretID returns the TencentCloud secret ID.
func GetSecretID() string { return Get().Auth.SecretID }

// SetSecretID sets the TencentCloud secret ID.
func SetSecretID(id string) { setFlag("secret_id", func(c *Config) { c.Auth.SecretID = id }) }

// GetSecretKey returns the TencentCloud secret key.
func GetSecretKey() string { return Get().Auth.SecretKey }

// SetSecretKey sets the TencentCloud secret key.
func SetSecretKey(k string) { setFlag("secret_key", func(c *Config) { c.Auth.SecretKey = k }) }

// GetToken returns the optional TencentCloud STS session token.
func GetToken() string { return Snapshot().Auth.Token }

// SetToken sets the optional TencentCloud STS session token.
func SetToken(token string) { setFlag("token", func(c *Config) { c.Auth.Token = token }) }

// GetSandboxUser returns the default sandbox user.
func GetSandboxUser() string { return Get().Sandbox.DefaultUser }

// SetSandboxUser sets the default sandbox user.
func SetSandboxUser(u string) {
	setFlag("default_user", func(c *Config) { c.Sandbox.DefaultUser = u })
}

// GetSource returns where a config key's current value came from.
func GetSource(key string) string {
	cfgMu.RLock()
	defer cfgMu.RUnlock()
	return sources[key]
}

// SetSource records where a config key's current value came from. It is the
// counterpart of GetSource, so a caller that overrides a value can restore both
// the value and its provenance instead of leaving it reported as a flag.
func SetSource(key, source string) {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	setSourceLocked(key, source)
}

func setSourceLocked(key, source string) {
	if source == "" {
		delete(sources, key)
		return
	}
	if sources == nil {
		sources = map[string]string{}
	}
	sources[key] = source
}

// SetDomain sets the data-plane domain.
func SetDomain(domain string) {
	setFlag("domain", func(c *Config) { c.Domain = domain })
}

// Validate checks that the current process configuration is usable.
func Validate() error { return Get().Validate() }

// Snapshot uses the resolved session token. The CLI ignores an empty --token
// flag, so it does not clear a token supplied by the environment or config.
func Snapshot() *Config {
	cfgMu.RLock()
	c := *currentOrDefaultLocked()
	tokenFromFlag := sources["token"] == "flag"
	cfgMu.RUnlock()
	if !tokenFromFlag {
		if token := os.Getenv("TENCENTCLOUD_TOKEN"); token != "" {
			c.Auth.Token = token
		}
	}
	return &c
}

// Resolve fills defaults on a private copy. Only a nil input inherits process
// configuration and credentials.
func Resolve(c *Config) *Config {
	if c == nil {
		return Snapshot()
	}
	resolved := *c
	applyDefaults(&resolved)
	return &resolved
}

// Validate checks a snapshot without consulting environment overrides.
func (c *Config) Validate() error {
	c = Resolve(c)
	if err := ValidateCandidate(*c); err != nil {
		return err
	}
	if c.Auth.SecretID == "" || c.Auth.SecretKey == "" {
		return output.NewAuthError("MISSING_CLOUD_CREDENTIALS",
			"cloud API credentials are required",
			"Run: agr init --secret-id <id> --secret-key <key>, or set TENCENTCLOUD_SECRET_ID and TENCENTCLOUD_SECRET_KEY.")
	}
	return nil
}

// ValidateBasics checks non-secret configuration values.
func ValidateBasics() error {
	return ValidateCandidate(*Get())
}

// ValidateCandidate checks a candidate config without making it process-global.
func ValidateCandidate(c Config) error {
	applyDefaults(&c)
	return validateBasics(&c)
}

func validateBasics(c *Config) error {
	if c.Output != "text" && c.Output != "json" && c.Output != "ndjson" {
		return fmt.Errorf("invalid output format: %s (must be 'text', 'json', or 'ndjson')", c.Output)
	}
	if !regionPattern.MatchString(c.Region) {
		return fmt.Errorf("invalid region: %s", c.Region)
	}
	if err := validateDomain(c.Domain); err != nil {
		return err
	}
	if c.CloudEndpoint != "" {
		if err := validateCloudEndpoint(c.CloudEndpoint); err != nil {
			return err
		}
	}
	return nil
}

func validateCloudEndpoint(endpoint string) error {
	if endpoint == "" {
		return fmt.Errorf("invalid cloud endpoint: empty (must be a complete hostname like ags.tencentcloudapi.com)")
	}
	if strings.Contains(endpoint, "://") {
		return fmt.Errorf("invalid cloud endpoint: %s (must be a hostname without scheme; use ags.tencentcloudapi.com)", endpoint)
	}
	if strings.Contains(endpoint, "/") {
		return fmt.Errorf("invalid cloud endpoint: %s (must be a hostname without path)", endpoint)
	}
	if strings.ContainsAny(endpoint, " \t\r\n") {
		return fmt.Errorf("invalid cloud endpoint: %s (must not contain whitespace)", endpoint)
	}
	if u, err := url.Parse("https://" + endpoint); err != nil || u.Hostname() == "" || u.Host != endpoint {
		return fmt.Errorf("invalid cloud endpoint: %s (must be a hostname)", endpoint)
	}
	return nil
}

func validateDomain(domain string) error {
	if domain == "" {
		return fmt.Errorf("invalid domain: empty")
	}
	if strings.Contains(domain, "/") || strings.Contains(domain, "://") {
		return fmt.Errorf("invalid domain: %s (must be a hostname without scheme or path)", domain)
	}
	if strings.ContainsAny(domain, " \t\r\n") {
		return fmt.Errorf("invalid domain: %s (must not contain whitespace)", domain)
	}
	if u, err := url.Parse("https://" + domain); err != nil || u.Hostname() == "" || u.Host != domain {
		return fmt.Errorf("invalid domain: %s (must be a hostname)", domain)
	}
	return nil
}
