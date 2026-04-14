package browser_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"openclaw-e2e-go/internal/runner"

	. "github.com/onsi/gomega"
)

func getFreePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to allocate free port: %v", err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func ensureMainBranch(t *testing.T, repo string) {
	t.Helper()
	res := runner.RunCommand(repo, 5*time.Second, "git", "rev-parse", "--abbrev-ref", "HEAD")
	branch := string(bytes.TrimSpace([]byte(res.Stdout)))
	if branch != "main" {
		t.Fatalf("target repo must be on main branch, got %q (set OPENCLAW_E2E_TARGET_REPO to a main checkout)", branch)
	}
}

func waitGatewayHealthy(port int, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	url := "http://127.0.0.1:" + strconv.Itoa(port) + "/healthz"

	for time.Now().Before(deadline) {
		resp, err := http.Get(url)
		if err == nil {
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			var payload struct {
				OK bool `json:"ok"`
			}
			if json.Unmarshal(body, &payload) == nil && payload.OK {
				return nil
			}
		}
		time.Sleep(500 * time.Millisecond)
	}

	return fmt.Errorf("gateway did not become healthy on %s within %s", url, timeout)
}

func ensureBuiltOpenClaw(t *testing.T, repo string) {
	t.Helper()
	entryMjs := filepath.Join(repo, "dist", "entry.mjs")
	entryJs := filepath.Join(repo, "dist", "entry.js")
	if _, err := os.Stat(entryMjs); err == nil {
		return
	}
	if _, err := os.Stat(entryJs); err == nil {
		return
	}

	buildRes := runner.RunCommand(repo, 20*time.Minute, "pnpm", "build")
	combined := buildRes.Stdout + "\n" + buildRes.Stderr
	if buildRes.ExitCode != 0 {
		t.Fatalf("pnpm build failed while preparing browser e2e target:\n%s", combined)
	}
}

func TestBrowserCdpLoopbackRegression(t *testing.T) {
	g := NewWithT(t)
	if os.Getenv("OPENCLAW_E2E_ENABLE_BROWSER_CDP") != "1" {
		t.Skip("set OPENCLAW_E2E_ENABLE_BROWSER_CDP=1 to run browser CDP e2e")
	}

	targetRepo := os.Getenv("OPENCLAW_E2E_TARGET_REPO")
	if targetRepo == "" {
		targetRepo = filepath.Clean("../openclaw/.worktrees/openclaw-main-e2e-cdp")
	}
	ensureMainBranch(t, targetRepo)
	ensureBuiltOpenClaw(t, targetRepo)

	checkChrome := runner.RunCommand(
		targetRepo,
		10*time.Second,
		"bash",
		"-lc",
		`command -v google-chrome >/dev/null 2>&1 || command -v google-chrome-stable >/dev/null 2>&1 || command -v chromium-browser >/dev/null 2>&1 || command -v chromium >/dev/null 2>&1`,
	)
	if checkChrome.ExitCode != 0 {
		t.Skip("chrome/chromium not found in PATH; skipping CDP regression")
	}
	expectStartFailure := os.Getenv("OPENCLAW_E2E_EXPECT_CDP_START_FAILURE") == "1"

	stateRoot, err := os.MkdirTemp("", "openclaw-e2e-go-cdp-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(stateRoot)

	configPath := filepath.Join(stateRoot, "openclaw.json")
	gwPort := getFreePort(t)
	cdpPort := getFreePort(t)
	configContent := fmt.Sprintf(`{
  "gateway": { "mode": "local", "port": %d },
  "browser": { "headless": true, "noSandbox": true, "cdpPortRangeStart": %d }
}`, gwPort, cdpPort)
	if err := os.WriteFile(configPath, []byte(configContent), 0o600); err != nil {
		t.Fatalf("failed to write config: %v", err)
	}

	gatewayCtx, cancelGateway := context.WithCancel(context.Background())
	defer cancelGateway()

	gatewayCmd := exec.CommandContext(
		gatewayCtx,
		"node",
		"openclaw.mjs",
		"gateway",
		"--allow-unconfigured",
		"--port",
		strconv.Itoa(gwPort),
		"--auth",
		"none",
		"--bind",
		"loopback",
		"--ws-log",
		"compact",
	)
	gatewayCmd.Dir = targetRepo
	gatewayCmd.Env = append(
		os.Environ(),
		"OPENCLAW_DISABLE_BONJOUR=1",
		"OPENCLAW_STATE_DIR="+stateRoot,
		"OPENCLAW_CONFIG_PATH="+configPath,
	)
	var gatewayOut bytes.Buffer
	gatewayCmd.Stdout = &gatewayOut
	gatewayCmd.Stderr = &gatewayOut
	if err := gatewayCmd.Start(); err != nil {
		t.Fatalf("failed to start gateway: %v", err)
	}
	defer func() {
		cancelGateway()
		done := make(chan struct{})
		go func() {
			_ = gatewayCmd.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			if gatewayCmd.Process != nil {
				_ = gatewayCmd.Process.Kill()
			}
			<-done
		}
	}()

	if err := waitGatewayHealthy(gwPort, 120*time.Second); err != nil {
		t.Fatalf("%v\ngateway output:\n%s", err, gatewayOut.String())
	}

	startCmd := fmt.Sprintf(
		`OPENCLAW_DISABLE_BONJOUR=1 OPENCLAW_STATE_DIR="%s" OPENCLAW_CONFIG_PATH="%s" node openclaw.mjs browser --browser-profile openclaw start`,
		stateRoot,
		configPath,
	)
	startRes := runner.RunCommand(
		targetRepo,
		3*time.Minute,
		"bash",
		"-lc",
		startCmd,
	)

	startCombined := startRes.Stdout + "\n" + startRes.Stderr
	// Browser CDP readiness can be jittery on loaded CI/VM hosts.
	// Retry once when the only failure signal is "not reachable after start".
	if startRes.ExitCode != 0 &&
		strings.Contains(startCombined, "not reachable after start") &&
		!expectStartFailure {
		time.Sleep(5 * time.Second)
		startRes = runner.RunCommand(
			targetRepo,
			3*time.Minute,
			"bash",
			"-lc",
			startCmd,
		)
		startCombined = startRes.Stdout + "\n" + startRes.Stderr
	}

	if expectStartFailure {
		g.Expect(startCombined).To(ContainSubstring("not reachable after start"))
		return
	}
	g.Expect(startRes.ExitCode).To(Equal(0), "browser start output:\n"+startCombined+"\ngateway output:\n"+gatewayOut.String())
	g.Expect(startCombined).NotTo(ContainSubstring("not reachable after start"))
	g.Expect(startCombined).NotTo(ContainSubstring("failed to start"))

	statusCmd := fmt.Sprintf(
		`OPENCLAW_DISABLE_BONJOUR=1 OPENCLAW_STATE_DIR="%s" OPENCLAW_CONFIG_PATH="%s" node openclaw.mjs browser --browser-profile openclaw status`,
		stateRoot,
		configPath,
	)
	statusRes := runner.RunCommand(
		targetRepo,
		90*time.Second,
		"bash",
		"-lc",
		statusCmd,
	)
	statusCombined := statusRes.Stdout + "\n" + statusRes.Stderr
	g.Expect(statusRes.ExitCode).To(Equal(0), "browser status output:\n"+statusCombined+"\ngateway output:\n"+gatewayOut.String())
	g.Expect(statusCombined).NotTo(ContainSubstring("not reachable"))

	stopCmd := fmt.Sprintf(
		`OPENCLAW_DISABLE_BONJOUR=1 OPENCLAW_STATE_DIR="%s" OPENCLAW_CONFIG_PATH="%s" node openclaw.mjs browser --browser-profile openclaw stop`,
		stateRoot,
		configPath,
	)
	_ = runner.RunCommand(targetRepo, 60*time.Second, "bash", "-lc", stopCmd)
}
