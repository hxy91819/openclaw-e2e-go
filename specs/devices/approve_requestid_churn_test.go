package devices_test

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

type devicePairingList struct {
	Pending []pendingDevice `json:"pending"`
	Paired  []pairedDevice  `json:"paired"`
}

type pendingDevice struct {
	RequestID  string   `json:"requestId"`
	DeviceID   string   `json:"deviceId"`
	ClientID   string   `json:"clientId"`
	ClientMode string   `json:"clientMode"`
	Role       string   `json:"role"`
	Roles      []string `json:"roles"`
	Scopes     []string `json:"scopes"`
	IsRepair   bool     `json:"isRepair"`
}

type pairedDevice struct {
	DeviceID       string        `json:"deviceId"`
	ClientID       string        `json:"clientId"`
	ClientMode     string        `json:"clientMode"`
	Role           string        `json:"role"`
	Roles          []string      `json:"roles"`
	Scopes         []string      `json:"scopes"`
	ApprovedScopes []string      `json:"approvedScopes"`
	Tokens         []deviceToken `json:"tokens"`
}

type deviceToken struct {
	Role   string   `json:"role"`
	Scopes []string `json:"scopes"`
}

type approveResult struct {
	RequestID string `json:"requestId"`
	Resolved  *struct {
		Kind               string `json:"kind"`
		RequestedRequestID string `json:"requestedRequestId"`
		ApprovedRequestID  string `json:"approvedRequestId"`
	} `json:"resolved"`
	Device struct {
		DeviceID       string        `json:"deviceId"`
		Scopes         []string      `json:"scopes"`
		ApprovedScopes []string      `json:"approvedScopes"`
		Tokens         []deviceToken `json:"tokens"`
	} `json:"device"`
}

func getFreePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to allocate free port: %v", err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func resolveTargetRepo(t *testing.T) string {
	t.Helper()
	targetRepo := os.Getenv("OPENCLAW_E2E_TARGET_REPO")
	if targetRepo == "" {
		targetRepo = filepath.Clean("../openclaw")
		if _, err := os.Stat(targetRepo); os.IsNotExist(err) {
			targetRepo = filepath.Join("..", "openclaw-lane", "lane2")
		}
	}
	abs, err := filepath.Abs(targetRepo)
	if err != nil {
		t.Fatalf("failed to resolve target repo: %v", err)
	}
	return abs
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
		t.Fatalf("pnpm build failed while preparing target:\n%s", combined)
	}
}

func waitGatewayHealthy(port int, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	url := "http://127.0.0.1:" + strconv.Itoa(port) + "/healthz"

	for time.Now().Before(deadline) {
		resp, err := http.Get(url)
		if err == nil {
			var payload struct {
				OK bool `json:"ok"`
			}
			decodeErr := json.NewDecoder(resp.Body).Decode(&payload)
			_ = resp.Body.Close()
			if decodeErr == nil && payload.OK {
				return nil
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	return fmt.Errorf("gateway did not become healthy on %s within %s", url, timeout)
}

func runOpenClaw(repo string, timeout time.Duration, env []string, args ...string) runner.Result {
	cmdArgs := append([]string{"./scripts/run-node.mjs"}, args...)
	command := strings.Join(append([]string{"node"}, shellQuoteArgs(cmdArgs)...), " ")
	return runner.RunCommand(repo, timeout, "bash", "-lc", strings.Join(env, " ")+" "+command)
}

func shellQuoteArgs(args []string) []string {
	out := make([]string, 0, len(args))
	for _, arg := range args {
		out = append(out, "'"+strings.ReplaceAll(arg, "'", "'\\''")+"'")
	}
	return out
}

func parseDeviceList(t *testing.T, stdout string) devicePairingList {
	t.Helper()
	var list devicePairingList
	if err := json.Unmarshal([]byte(stdout), &list); err != nil {
		t.Fatalf("failed to parse devices list JSON: %v\nstdout:\n%s", err, stdout)
	}
	return list
}

func parseApproveResult(t *testing.T, stdout string) approveResult {
	t.Helper()
	var result approveResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("failed to parse approve JSON: %v\nstdout:\n%s", err, stdout)
	}
	return result
}

func containsAll(values []string, expected ...string) bool {
	set := map[string]bool{}
	for _, value := range values {
		set[value] = true
	}
	for _, value := range expected {
		if !set[value] {
			return false
		}
	}
	return true
}

func findPendingSelfRepair(list devicePairingList, scopes ...string) (pendingDevice, bool) {
	for _, pending := range list.Pending {
		if pending.ClientID == "cli" && pending.ClientMode == "cli" && pending.Role == "operator" && pending.IsRepair && containsAll(pending.Scopes, scopes...) {
			return pending, true
		}
	}
	return pendingDevice{}, false
}

func TestDevicesApproveRecoversRequestIdChurn(t *testing.T) {
	g := NewWithT(t)
	if os.Getenv("OPENCLAW_E2E_ENABLE_DEVICES") != "1" {
		t.Skip("set OPENCLAW_E2E_ENABLE_DEVICES=1 to run device pairing command-path e2e")
	}

	targetRepo := resolveTargetRepo(t)
	ensureBuiltOpenClaw(t, targetRepo)

	stateRoot, err := os.MkdirTemp("", "openclaw-e2e-go-devices-*")
	g.Expect(err).NotTo(HaveOccurred())
	defer os.RemoveAll(stateRoot)

	workspaceDir := filepath.Join(stateRoot, "openclaw-workspace")
	configPath := filepath.Join(stateRoot, "openclaw.json")
	gatewayLogPath := filepath.Join(stateRoot, "gateway.log")
	gwPort := getFreePort(t)
	env := []string{
		"HOME=" + stateRoot,
		"OPENCLAW_HOME=" + stateRoot,
		"OPENCLAW_STATE_DIR=" + stateRoot,
		"OPENCLAW_CONFIG_PATH=" + configPath,
		"OPENCLAW_DISABLE_BONJOUR=1",
	}

	onboard := runOpenClaw(
		targetRepo,
		3*time.Minute,
		env,
		"onboard",
		"--non-interactive",
		"--accept-risk",
		"--mode",
		"local",
		"--auth-choice",
		"skip",
		"--skip-channels",
		"--skip-health",
		"--skip-ui",
		"--skip-skills",
		"--skip-hooks",
		"--skip-search",
		"--no-install-daemon",
		"--workspace",
		workspaceDir,
		"--json",
	)
	g.Expect(onboard.ExitCode).To(Equal(0), "onboard output:\n%s\n%s", onboard.Stdout, onboard.Stderr)

	gatewayCtx, cancelGateway := context.WithCancel(context.Background())
	defer cancelGateway()
	gatewayCmd := exec.CommandContext(gatewayCtx, "node", "./scripts/run-node.mjs", "gateway", "run", "--force", "--port", strconv.Itoa(gwPort))
	gatewayCmd.Dir = targetRepo
	gatewayCmd.Env = append(os.Environ(), env...)
	var gatewayOut bytes.Buffer
	gatewayCmd.Stdout = &gatewayOut
	gatewayCmd.Stderr = &gatewayOut
	gatewayLogFile, err := os.Create(gatewayLogPath)
	g.Expect(err).NotTo(HaveOccurred())
	defer gatewayLogFile.Close()
	gatewayCmd.Stdout = io.MultiWriter(&gatewayOut, gatewayLogFile)
	gatewayCmd.Stderr = io.MultiWriter(&gatewayOut, gatewayLogFile)
	g.Expect(gatewayCmd.Start()).To(Succeed())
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
	g.Expect(waitGatewayHealthy(gwPort, 120*time.Second)).To(Succeed(), "gateway output:\n%s", gatewayOut.String())

	devicesFirst := runOpenClaw(targetRepo, 90*time.Second, env, "devices", "list", "--json")
	g.Expect(devicesFirst.ExitCode).To(Equal(0), "devices-first output:\n%s\n%s", devicesFirst.Stdout, devicesFirst.Stderr)
	devicesFirstList := parseDeviceList(t, devicesFirst.Stdout)
	g.Expect(devicesFirstList.Paired).To(HaveLen(1))
	g.Expect(devicesFirstList.Paired[0].Scopes).To(ContainElement("operator.pairing"))

	cronList := runOpenClaw(targetRepo, 90*time.Second, env, "cron", "list", "--json")
	if cronList.ExitCode == 0 {
		t.Logf("cron list succeeded; stderr=%s", cronList.Stderr)
	} else {
		g.Expect(cronList.Stderr).To(ContainSubstring("scope upgrade pending approval"), "cron output:\n%s\n%s", cronList.Stdout, cronList.Stderr)
	}

	beforeApprove := runOpenClaw(targetRepo, 90*time.Second, env, "devices", "list", "--json")
	g.Expect(beforeApprove.ExitCode).To(Equal(0), "devices before approve output:\n%s\n%s", beforeApprove.Stdout, beforeApprove.Stderr)
	beforeList := parseDeviceList(t, beforeApprove.Stdout)
	pending, ok := findPendingSelfRepair(beforeList, "operator.read")
	if !ok {
		pending, ok = findPendingSelfRepair(beforeList, "operator.pairing")
	}
	g.Expect(ok).To(BeTrue(), "expected pending self-repair request, got: %s", beforeApprove.Stdout)

	approve := runOpenClaw(targetRepo, 90*time.Second, env, "devices", "approve", pending.RequestID, "--json")
	g.Expect(approve.ExitCode).To(Equal(0), "approve output:\nstdout=%s\nstderr=%s", approve.Stdout, approve.Stderr)
	g.Expect(approve.Stdout).NotTo(ContainSubstring("unknown requestId"))
	approvePayload := parseApproveResult(t, approve.Stdout)
	g.Expect(approvePayload.RequestID).NotTo(BeEmpty())
	if approvePayload.Resolved != nil {
		g.Expect(approvePayload.Resolved.Kind).To(Equal("same-device-replacement"))
		g.Expect(approvePayload.Resolved.RequestedRequestID).To(Equal(pending.RequestID))
		g.Expect(approvePayload.Resolved.ApprovedRequestID).To(Equal(approvePayload.RequestID))
	}

	finalDevices := runOpenClaw(targetRepo, 90*time.Second, env, "devices", "list", "--json")
	g.Expect(finalDevices.ExitCode).To(Equal(0), "final devices output:\n%s\n%s", finalDevices.Stdout, finalDevices.Stderr)
	finalList := parseDeviceList(t, finalDevices.Stdout)
	g.Expect(finalList.Pending).To(BeEmpty())
	g.Expect(finalList.Paired).To(HaveLen(1))
	finalScopes := finalList.Paired[0].Scopes
	g.Expect(finalScopes).To(ContainElement("operator.read"))
	g.Expect(finalScopes).To(ContainElement("operator.pairing"))
}
