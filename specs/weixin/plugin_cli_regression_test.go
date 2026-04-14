package weixin_test

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"openclaw-e2e-go/internal/runner"

	. "github.com/onsi/gomega"
)

const commonBadPattern = `Maximum call stack size exceeded|Failed to read config.*RangeError|failed to load .*Maximum call stack size exceeded`

type probeCase struct {
	name           string
	timeoutSeconds int
	expectedStatus string
	required       *regexp.Regexp
	fallback       *regexp.Regexp
	command        string
}

func requireCommand(t *testing.T, name string) {
	t.Helper()
	if _, err := exec.LookPath(name); err != nil {
		t.Skipf("required command %q not found in PATH", name)
	}
}

func copyTarGzContents(t *testing.T, tgzPath, dstDir string) {
	t.Helper()

	file, err := os.Open(tgzPath)
	if err != nil {
		t.Fatalf("open tarball: %v", err)
	}
	defer file.Close()

	gzr, err := gzip.NewReader(file)
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	defer gzr.Close()

	tr := tar.NewReader(gzr)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("read tar entry: %v", err)
		}

		name := strings.TrimPrefix(hdr.Name, "package/")
		if name == "" {
			continue
		}
		target := filepath.Join(dstDir, name)

		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				t.Fatalf("mkdir %s: %v", target, err)
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				t.Fatalf("mkdir parent %s: %v", filepath.Dir(target), err)
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(hdr.Mode))
			if err != nil {
				t.Fatalf("create file %s: %v", target, err)
			}
			if _, err := io.Copy(out, tr); err != nil {
				_ = out.Close()
				t.Fatalf("copy file %s: %v", target, err)
			}
			if err := out.Close(); err != nil {
				t.Fatalf("close file %s: %v", target, err)
			}
		}
	}
}

func runTTYProbe(t *testing.T, repoRoot, stateDir, renderedCommand string, timeout time.Duration) runner.Result {
	t.Helper()
	command := fmt.Sprintf(
		`cd %q && env OPENCLAW_STATE_DIR=%q OPENCLAW_DISABLE_PLUGIN_DISCOVERY_CACHE=1 OPENCLAW_DISABLE_PLUGIN_MANIFEST_CACHE=1 script -q -e -c %q /dev/null`,
		repoRoot,
		stateDir,
		renderedCommand,
	)
	return runner.RunCommand(repoRoot, timeout, "bash", "-lc", command)
}

func assertProbeResult(t *testing.T, res runner.Result, required, fallback *regexp.Regexp, expectedStatus string) {
	t.Helper()
	g := NewWithT(t)
	combined := res.Stdout + "\n" + res.Stderr

	g.Expect(regexp.MustCompile(commonBadPattern).MatchString(combined)).To(BeFalse(), combined)

	if required != nil && !required.MatchString(combined) {
		if fallback == nil || !fallback.MatchString(combined) {
			t.Fatalf("probe output missing required/fallback markers\n%s", combined)
		}
	}

	switch expectedStatus {
	case "zero-or-timeout":
		g.Expect([]int{0, 124, 143}).To(ContainElement(res.ExitCode), combined)
	case "one":
		g.Expect(res.ExitCode).To(Equal(1), combined)
	case "one-or-timeout":
		g.Expect([]int{1, 124, 143}).To(ContainElement(res.ExitCode), combined)
	default:
		t.Fatalf("unknown expected status policy: %s", expectedStatus)
	}
}

func TestWeixinPluginCliRegression(t *testing.T) {
	if os.Getenv("OPENCLAW_E2E_ENABLE_WEIXIN") != "1" {
		t.Skip("set OPENCLAW_E2E_ENABLE_WEIXIN=1 to run weixin plugin cli e2e")
	}

	requireCommand(t, "npm")
	requireCommand(t, "pnpm")
	requireCommand(t, "rg")
	requireCommand(t, "script")
	requireCommand(t, "tar")
	requireCommand(t, "timeout")

	g := NewWithT(t)

	repoRoot := os.Getenv("OPENCLAW_E2E_TARGET_REPO")
	if repoRoot == "" {
		repoRoot = filepath.Clean("../openclaw")
	}

	pluginSpec := os.Getenv("OPENCLAW_E2E_WEIXIN_PLUGIN_SPEC")
	if pluginSpec == "" {
		pluginSpec = "@tencent-weixin/openclaw-weixin@2.1.7"
	}
	pairingChannel := "feishu"
	if v := os.Getenv("OPENCLAW_E2E_WEIXIN_PAIRING_CHANNEL"); v != "" {
		pairingChannel = v
	}
	pairingCode := "BAH8YVB3"
	if v := os.Getenv("OPENCLAW_E2E_WEIXIN_PAIRING_CODE"); v != "" {
		pairingCode = v
	}
	channelID := "openclaw-weixin"
	if v := os.Getenv("OPENCLAW_E2E_WEIXIN_CHANNEL_ID"); v != "" {
		channelID = v
	}

	runRoot, err := os.MkdirTemp("", "openclaw-weixin-cli-repro-*")
	if err != nil {
		t.Fatalf("mktemp run root: %v", err)
	}
	defer os.RemoveAll(runRoot)

	stateDir := filepath.Join(runRoot, "state")
	pkgDir := filepath.Join(runRoot, "pkg")
	pluginDir := filepath.Join(stateDir, "extensions", "openclaw-weixin")
	configPath := filepath.Join(stateDir, "openclaw.json")
	for _, dir := range []string{stateDir, pkgDir, pluginDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}

	if _, err := os.Stat(filepath.Join(repoRoot, "node_modules")); err != nil {
		installRes := runner.RunCommand(repoRoot, 20*time.Minute, "pnpm", "install")
		g.Expect(installRes.ExitCode).To(Equal(0), installRes.Stdout+"\n"+installRes.Stderr)
	}

	packCmd := fmt.Sprintf(`cd %q && npm pack %q >/dev/null`, pkgDir, pluginSpec)
	packRes := runner.RunCommand(repoRoot, 5*time.Minute, "bash", "-lc", packCmd)
	g.Expect(packRes.ExitCode).To(Equal(0), packRes.Stdout+"\n"+packRes.Stderr)

	matches, err := filepath.Glob(filepath.Join(pkgDir, "*.tgz"))
	if err != nil || len(matches) == 0 {
		t.Fatalf("npm pack did not produce a tarball in %s", pkgDir)
	}
	tgzPath := matches[len(matches)-1]
	copyTarGzContents(t, tgzPath, pluginDir)

	depsRes := runner.RunCommand(pluginDir, 10*time.Minute, "npm", "install", "--omit=dev")
	g.Expect(depsRes.ExitCode).To(Equal(0), depsRes.Stdout+"\n"+depsRes.Stderr)

	importCheck := runner.RunCommand(repoRoot, 30*time.Second, "rg", "-n", "openclaw/plugin-sdk/command-auth", pluginDir)
	g.Expect(importCheck.ExitCode).To(Equal(0), importCheck.Stdout+"\n"+importCheck.Stderr)

	config := fmt.Sprintf("{\n  \"plugins\": {\n    \"load\": {\n      \"paths\": [%q]\n    }\n  }\n}\n", pluginDir)
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	probes := []probeCase{
		{
			name:           "onboard",
			timeoutSeconds: 30,
			expectedStatus: "zero-or-timeout",
			required: regexp.MustCompile(
				`OpenClaw setup|Security warning|I understand this is personal-by-default`,
			),
			fallback: regexp.MustCompile(`node scripts/run-node\.mjs onboard|OpenClaw`),
			command:  `timeout 30s pnpm openclaw onboard`,
		},
		{
			name:           "pairing_approve",
			timeoutSeconds: 30,
			expectedStatus: "one-or-timeout",
			required: regexp.MustCompile(
				fmt.Sprintf(`No pending pairing request found for code: %s`, regexp.QuoteMeta(pairingCode)),
			),
			fallback: regexp.MustCompile(`node scripts/run-node\.mjs pairing approve|OpenClaw`),
			command:  fmt.Sprintf(`timeout 30s pnpm openclaw pairing approve %s %s`, pairingChannel, pairingCode),
		},
		{
			name:           "channels_login",
			timeoutSeconds: 30,
			expectedStatus: "zero-or-timeout",
			required: regexp.MustCompile(
				`正在启动微信扫码登录|使用微信扫描以下二维码|如果二维码未能成功展示|等待连接结果|Gateway online`,
			),
			fallback: regexp.MustCompile(`node scripts/run-node\.mjs channels login --channel|OpenClaw`),
			command:  fmt.Sprintf(`timeout 30s pnpm openclaw channels login --channel %s`, channelID),
		},
	}

	for _, probe := range probes {
		t.Run(probe.name, func(t *testing.T) {
			res := runTTYProbe(
				t,
				repoRoot,
				stateDir,
				probe.command,
				time.Duration(probe.timeoutSeconds+45)*time.Second,
			)
			assertProbeResult(t, res, probe.required, probe.fallback, probe.expectedStatus)
		})
	}
}
