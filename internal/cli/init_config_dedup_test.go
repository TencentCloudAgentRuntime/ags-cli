package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/TencentCloudAgentRuntime/ags-cli/internal/config"
)

// configTestState snapshots every global initConfig() reads or writes, plus the
// injectable loader, so a test can drive repeated calls without leaking into
// the rest of the package.
type configTestState struct {
	cfgFile, outputFmt, region, domain, cloudEndpoint string
	cloudEndpointExplicit                             bool
	secretID, secretKey, tokenFlag, debugLogFlag      string
	debugFlag, debugFlagExplicit, noColor             bool
	nonInteractive                                    bool
	scopeActive, scopeLoaded, skipDiskRead            bool
	snapshot                                          globalFlagSnapshot
	loader                                            func() error
	initErr, basicsErr, commandErr                    error
	configuredOutput                                  string
	configOutput, configOutputSource                  string
	configCloudEndpoint, configCloudEndpointSource    string
}

func snapshotConfigTestState() configTestState {
	return configTestState{
		cfgFile:                   cfgFile,
		outputFmt:                 outputFmt,
		region:                    region,
		domain:                    domain,
		cloudEndpoint:             cloudEndpoint,
		cloudEndpointExplicit:     cloudEndpointExplicit,
		secretID:                  secretID,
		secretKey:                 secretKey,
		tokenFlag:                 tokenFlag,
		debugLogFlag:              debugLogFlag,
		debugFlag:                 debugFlag,
		debugFlagExplicit:         debugFlagExplicit,
		noColor:                   noColor,
		nonInteractive:            nonInteractive,
		scopeActive:               execConfigScopeActive,
		scopeLoaded:               execConfigLoaded,
		skipDiskRead:              execConfigSkipDiskRead,
		snapshot:                  execConfigSnapshot,
		loader:                    configInitLoader,
		initErr:                   configInitErr,
		basicsErr:                 configBasicsErr,
		commandErr:                configCommandErr,
		configuredOutput:          configuredOutput,
		configOutput:              config.GetOutput(),
		configOutputSource:        config.GetSource("output"),
		configCloudEndpoint:       config.GetCloudEndpointRaw(),
		configCloudEndpointSource: config.GetSource("cloud_endpoint"),
	}
}

func restoreConfigTestState(s configTestState) {
	cfgFile, outputFmt, region, domain, cloudEndpoint = s.cfgFile, s.outputFmt, s.region, s.domain, s.cloudEndpoint
	cloudEndpointExplicit = s.cloudEndpointExplicit
	secretID, secretKey, tokenFlag, debugLogFlag = s.secretID, s.secretKey, s.tokenFlag, s.debugLogFlag
	debugFlag, debugFlagExplicit, noColor = s.debugFlag, s.debugFlagExplicit, s.noColor
	nonInteractive = s.nonInteractive
	execConfigScopeActive, execConfigLoaded, execConfigSkipDiskRead = s.scopeActive, s.scopeLoaded, s.skipDiskRead
	execConfigSnapshot = s.snapshot
	configInitLoader = s.loader
	configInitErr, configBasicsErr, configCommandErr = s.initErr, s.basicsErr, s.commandErr
	configuredOutput = s.configuredOutput
	config.SetOutput(s.configOutput)
	config.SetSource("output", s.configOutputSource)
	config.SetCloudEndpoint(s.configCloudEndpoint)
	config.SetSource("cloud_endpoint", s.configCloudEndpointSource)
}

// useStubConfigLoader replaces the config loader with a counter, so a test
// observes how often a command run reaches the filesystem without touching it.
func useStubConfigLoader(t *testing.T, err error) *int {
	t.Helper()
	calls := 0
	configInitLoader = func() error {
		calls++
		return err
	}
	return &calls
}

func resetExecConfigScope(loaded bool) {
	execConfigScopeActive = true
	execConfigLoaded = loaded
	execConfigSkipDiskRead = false
	execConfigSnapshot = globalFlagSnapshot{}
}

func TestInitConfigDeduplicatesRepeatedCallsInExecuteScope(t *testing.T) {
	state := snapshotConfigTestState()
	t.Cleanup(func() { restoreConfigTestState(state) })
	cfgFile, outputFmt, region, domain, cloudEndpoint = "", "", "", "", ""
	cloudEndpointExplicit, debugFlagExplicit, debugLogFlag = false, false, ""
	secretID, secretKey, tokenFlag = "", "", ""

	calls := useStubConfigLoader(t, nil)
	resetExecConfigScope(false)

	// The pre-parse call, cobra.OnInitialize, and the help callback.
	initConfig()
	initConfig()
	initConfig()

	if *calls != 1 {
		t.Fatalf("config loaded %d times for one command run, want 1", *calls)
	}
	if !execConfigLoaded || execConfigSnapshot != currentGlobalFlagSnapshot() {
		t.Fatal("scope did not record the snapshot it loaded")
	}
}

func TestInitConfigReloadsWhenGlobalInputChanges(t *testing.T) {
	state := snapshotConfigTestState()
	t.Cleanup(func() { restoreConfigTestState(state) })
	outputFmt, region, domain, cloudEndpoint = "", "", "", ""
	cloudEndpointExplicit, debugFlagExplicit, debugLogFlag = false, false, ""
	secretID, secretKey, tokenFlag = "", "", ""

	calls := useStubConfigLoader(t, nil)
	for _, mutate := range []func(){
		func() {},
		func() { cfgFile = "/tmp/first.toml" },
		func() { cfgFile = "/tmp/second.toml" },
		func() { outputFmt = "json" },
		func() { region = "ap-beijing" },
		func() { cloudEndpoint, cloudEndpointExplicit = "", true },
		func() { secretID = "other-id" },
	} {
		resetExecConfigScope(false)
		mutate()
		initConfig()
		initConfig()
		if *calls != 1 {
			t.Fatalf("identical repeated call reloaded config: %d loads", *calls)
		}
		*calls = 0
		// A different input must be resolved again, not answered from cache.
		cfgFile += ".changed"
		initConfig()
		if *calls != 1 {
			t.Fatalf("changed input did not reload config: %d loads", *calls)
		}
		*calls = 0
	}

	// Inputs that differ only in the raw-vs-parsed explicit bit must reload too.
	resetExecConfigScope(false)
	cloudEndpointExplicit = false
	initConfig()
	cloudEndpointExplicit = true
	initConfig()
	if *calls != 2 {
		t.Fatalf("explicit-endpoint change loaded config %d times, want 2", *calls)
	}
}

func TestInitConfigReloadsOutsideExecuteScope(t *testing.T) {
	state := snapshotConfigTestState()
	t.Cleanup(func() { restoreConfigTestState(state) })
	cfgFile, outputFmt = "", ""

	calls := useStubConfigLoader(t, nil)
	// In-process tests call rootCmd.ExecuteC() without Execute(), so each call
	// must still see the config file or environment the test just changed.
	execConfigScopeActive = false
	initConfig()
	cfgFile = "/tmp/later.toml"
	initConfig()

	if *calls != 2 {
		t.Fatalf("outside Execute scope config loaded %d times, want 2", *calls)
	}
	if execConfigLoaded {
		t.Fatal("deduplication state was recorded outside Execute scope")
	}
}

func TestInitConfigSkipsDiskReadButStillValidates(t *testing.T) {
	state := snapshotConfigTestState()
	t.Cleanup(func() { restoreConfigTestState(state) })
	cfgFile, outputFmt, region, domain, cloudEndpoint = "", "bogus", "", "", ""
	cloudEndpointExplicit, debugFlagExplicit, debugLogFlag = false, false, ""
	secretID, secretKey, tokenFlag = "", "", ""

	calls := useStubConfigLoader(t, nil)
	resetExecConfigScope(false)
	execConfigSkipDiskRead = true

	initConfig()

	if *calls != 0 {
		t.Fatalf("offline path read the config file %d times, want 0", *calls)
	}
	if configInitErr != nil || configBasicsErr == nil {
		t.Fatalf("skipped load did not keep flag validation: initErr=%v basicsErr=%v", configInitErr, configBasicsErr)
	}
}

func TestCanSkipConfigDiskRead(t *testing.T) {
	state := snapshotConfigTestState()
	t.Cleanup(func() { restoreConfigTestState(state) })
	t.Setenv("AGR_DEBUG", "0")
	debugFlag, debugFlagExplicit, debugLogFlag = false, false, ""

	for _, tc := range []struct {
		name string
		args []string
		want bool
	}{
		{name: "version json", args: []string{"version", "-o", "json"}, want: true},
		{name: "root version flag", args: []string{"--version", "-o", "text"}, want: true},
		{name: "schema json", args: []string{"schema", "-o", "json"}, want: true},
		{name: "explain json", args: []string{"explain", "TIMEOUT", "-o", "json"}, want: true},
		{name: "completion json", args: []string{"completion", "bash", "-o", "json"}, want: true},
		{name: "help flag json", args: []string{"explain", "--help", "-o", "json"}, want: true},
		{name: "help subcommand text", args: []string{"help", "version", "-o", "text"}, want: true},
		{name: "help subcommand json", args: []string{"help", "version", "-o", "json"}, want: true},
		{name: "help subcommand without output", args: []string{"help", "version"}, want: false},
		{name: "no explicit output", args: []string{"version"}, want: false},
		{name: "with config file", args: []string{"version", "-o", "json", "--config", "/tmp/x.toml"}, want: false},
		{name: "with explicit empty config file", args: []string{"version", "-o", "json", "--config", ""}, want: false},
		{name: "non-offline command", args: []string{"status", "-o", "json"}, want: false},
		{name: "root without version", args: []string{"-o", "json"}, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfgFile, outputFmt = "", ""
			raw := parseRawArgs(tc.args, true)
			applyRawGlobalArgs(raw)
			if got := canSkipConfigDiskRead(raw); got != tc.want {
				t.Fatalf("canSkipConfigDiskRead(%q) = %t, want %t", tc.args, got, tc.want)
			}
		})
	}
}

func TestExecuteLoadsConfigOnceWithBehaviorFlags(t *testing.T) {
	// Run Execute in a clean process because Cobra's flag state is global.
	if os.Getenv("AGR_TEST_CONFIG_EXECUTE") == "1" {
		os.Args = append([]string{"agr"}, os.Args[slices.Index(os.Args, "--")+1:]...)
		loads := 0
		configInitLoader = func() error {
			loads++
			return config.Init()
		}
		Execute()
		if loads != 1 || !config.ConfigFileLoaded() || config.GetRegion() != "ap-beijing" {
			t.Fatalf("loads=%d loaded=%t region=%s; want one load of ap-beijing", loads, config.ConfigFileLoaded(), config.GetRegion())
		}
		if !noColor && os.Getenv("NO_COLOR") != "" || !nonInteractive && os.Getenv("TERM") == "dumb" {
			t.Fatalf("environment flags were lost: noColor=%t nonInteractive=%t", noColor, nonInteractive)
		}
		return
	}

	home := testHome(t)
	dir := filepath.Join(home, ".agr")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte("region = \"ap-beijing\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, env string
		flags     []string
	}{
		{name: "debug environment", env: "AGR_DEBUG=1", flags: []string{"-o", "json"}},
		{name: "color environment", env: "NO_COLOR=1", flags: []string{"--no-color=false"}},
		{name: "terminal environment", env: "TERM=dumb", flags: []string{"--non-interactive=false"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), os.Args[0],
				append([]string{"-test.run=^TestExecuteLoadsConfigOnceWithBehaviorFlags$", "--", "--version"}, tc.flags...)...)
			cmd.Env = append(os.Environ(), "AGR_TEST_CONFIG_EXECUTE=1", "AGR_REGION=", "AGR_OUTPUT=", "AGR_DEBUG=0", "NO_COLOR=", "TERM=xterm", "AGR_NON_INTERACTIVE=0", tc.env)
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			if err := cmd.Run(); err != nil {
				t.Fatalf("Execute subprocess: %v\nstdout: %s\nstderr: %s", err, &stdout, &stderr)
			}
			if tc.env == "AGR_DEBUG=1" {
				var version map[string]any
				if err := json.NewDecoder(&stdout).Decode(&version); err != nil || version == nil {
					t.Fatalf("version stdout is not a JSON object: %v", err)
				}
				if !strings.Contains(stderr.String(), "region=ap-beijing") || !strings.Contains(stderr.String(), "loaded=true") {
					t.Fatalf("expected the loaded config in debug diagnostics, got %s", &stderr)
				}
			}
		})
	}
}

func TestRawCloudEndpointEmptyValueIsApplied(t *testing.T) {
	state := snapshotConfigTestState()
	t.Cleanup(func() { restoreConfigTestState(state) })
	cfgFile, outputFmt, region, domain, cloudEndpoint = "", "", "", "", ""
	cloudEndpointExplicit, debugFlagExplicit, debugLogFlag = false, false, ""
	secretID, secretKey, tokenFlag = "", "", ""
	config.SetCloudEndpoint("ags.tencentcloudapi.com")

	useStubConfigLoader(t, nil)
	resetExecConfigScope(false)

	// Cobra has not parsed the persistent flags in this path, so only the raw
	// pass can know the endpoint was set explicitly.
	if rootCmd.PersistentFlags().Changed("cloud-endpoint") {
		t.Fatal("test requires an unparsed --cloud-endpoint flag")
	}
	applyRawGlobalArgs(parseRawArgs([]string{"status", "--cloud-endpoint="}, true))
	if cloudEndpoint != "" || !cloudEndpointExplicit {
		t.Fatalf("empty --cloud-endpoint not recorded as explicit: value=%q explicit=%t", cloudEndpoint, cloudEndpointExplicit)
	}

	initConfig()

	if got := config.GetCloudEndpointRaw(); got != "" {
		t.Fatalf("explicit empty endpoint not applied: %q", got)
	}
	if got := config.GetSource("cloud_endpoint"); got != "flag" {
		t.Fatalf("endpoint source = %q, want flag", got)
	}
}

func TestInitConfigReportsLoaderFailureOnce(t *testing.T) {
	state := snapshotConfigTestState()
	t.Cleanup(func() { restoreConfigTestState(state) })
	cfgFile, outputFmt, region, domain, cloudEndpoint = "", "", "", "", ""
	cloudEndpointExplicit, debugFlagExplicit, debugLogFlag = false, false, ""
	secretID, secretKey, tokenFlag = "", "", ""

	calls := useStubConfigLoader(t, errors.New("bad toml"))
	resetExecConfigScope(false)

	initConfig()
	initConfig()

	if *calls != 1 {
		t.Fatalf("failed load repeated %d times, want 1", *calls)
	}
	if configInitErr == nil {
		t.Fatal("loader failure was not surfaced")
	}
}

func TestOfflineSkipRedactsSecretsOnErrorPath(t *testing.T) {
	home := t.TempDir()
	agrDir := filepath.Join(home, ".agr")
	if err := os.MkdirAll(agrDir, 0o700); err != nil {
		t.Fatalf("mkdir .agr: %v", err)
	}
	const cfgValue = "test-cfg-credential"
	const envValue = "test-env-credential"
	cfgBody := "[auth]\nsecret_id = \"" + cfgValue + "\"\n"
	if err := os.WriteFile(filepath.Join(agrDir, "config.toml"), []byte(cfgBody), 0o600); err != nil {
		t.Fatalf("write config.toml: %v", err)
	}

	// Verify in-process lazy secret loading when offline skip is active.
	t.Run("in-process lazy load", func(t *testing.T) {
		state := snapshotConfigTestState()
		t.Cleanup(func() { restoreConfigTestState(state) })
		for _, kv := range os.Environ() {
			k, v, ok := strings.Cut(kv, "=")
			if !ok {
				continue
			}
			upper := strings.ToUpper(k)
			if strings.HasPrefix(upper, "AGR_") || strings.HasPrefix(upper, "TENCENTCLOUD_") {
				key, val := k, v
				_ = os.Unsetenv(key)
				t.Cleanup(func() { _ = os.Setenv(key, val) })
			}
		}
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		cfgFile, outputFmt, region, domain, cloudEndpoint = "", "json", "", "", ""
		cloudEndpointExplicit, debugFlagExplicit, debugLogFlag = false, false, ""
		secretID, secretKey, tokenFlag = "", "", ""
		config.SetSecretID("")
		config.SetSecretKey("")
		config.SetToken("")

		resetExecConfigScope(false)
		execConfigSkipDiskRead = true
		initConfig()
		if got := config.GetSecretID(); got != "" {
			t.Fatalf("config secret should not be loaded on offline success path, got %q", got)
		}
		if masked := redactSensitive("unknown command: " + cfgValue); masked != "unknown command: [REDACTED]" {
			t.Fatalf("redactSensitive = %q, want [REDACTED]", masked)
		}
	})

	// Subprocess black-box check for both config.toml and env secrets across JSON and text errors.
	bin := filepath.Join(t.TempDir(), "agr-test")
	build := exec.Command("go", "build", "-o", bin, "../../cmd/agr")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}

	isolatedEnv := func(homeDir string, extra ...string) []string {
		env := make([]string, 0, len(os.Environ())+len(extra)+2)
		for _, kv := range os.Environ() {
			k, _, ok := strings.Cut(kv, "=")
			if !ok {
				continue
			}
			upper := strings.ToUpper(k)
			if upper == "HOME" || upper == "USERPROFILE" ||
				strings.HasPrefix(upper, "AGR_") || strings.HasPrefix(upper, "TENCENTCLOUD_") {
				continue
			}
			env = append(env, kv)
		}
		env = append(env, "HOME="+homeDir, "USERPROFILE="+homeDir)
		return append(env, extra...)
	}

	for _, tc := range []struct {
		name   string
		secret string
		env    []string
		args   []string
	}{
		{
			name:   "config secret json",
			secret: cfgValue,
			env:    isolatedEnv(home),
			args:   []string{"schema", cfgValue, "-o", "json"},
		},
		{
			name:   "config secret text",
			secret: cfgValue,
			env:    isolatedEnv(home),
			args:   []string{"schema", cfgValue, "-o", "text"},
		},
		{
			name:   "config secret help subcommand",
			secret: cfgValue,
			env:    isolatedEnv(home),
			args:   []string{"help", cfgValue, "-o", "json"},
		},
		{
			name:   "env secret json",
			secret: envValue,
			env:    isolatedEnv(t.TempDir(), "TENCENTCLOUD_SECRET_ID="+envValue),
			args:   []string{"schema", envValue, "-o", "json"},
		},
		{
			name:   "env secret text",
			secret: envValue,
			env:    isolatedEnv(t.TempDir(), "TENCENTCLOUD_SECRET_ID="+envValue),
			args:   []string{"schema", envValue, "-o", "text"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command(bin, tc.args...)
			cmd.Env = tc.env
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			err := cmd.Run()
			if err == nil {
				t.Fatalf("expected non-zero exit for unknown schema command")
			}
			combined := stdout.String() + "\n" + stderr.String()
			if strings.Contains(combined, tc.secret) {
				t.Fatalf("secret leaked in output:\nstdout=%s\nstderr=%s", stdout.String(), stderr.String())
			}
			if !strings.Contains(combined, "[REDACTED]") {
				t.Fatalf("expected [REDACTED] in output:\nstdout=%s\nstderr=%s", stdout.String(), stderr.String())
			}
		})
	}
}
