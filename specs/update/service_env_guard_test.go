package update_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"openclaw-e2e-go/internal/runner"

	. "github.com/onsi/gomega"
)

// TestUpdateServiceEnvGuard validates PR #75729:
// Package updates should check live gateway state, not just inherited env markers.
//
// Why this spec uses raw `docker run` instead of crabbox:
//   - The updater's decision logic ultimately reads `systemctl is-active`, so the
//     test container must run a real systemd instance. That requires
//     --privileged + --cgroupns=host + a writable /sys/fs/cgroup mount, plus a
//     bind mount of the openclaw checkout to avoid syncing GBs of node_modules.
//   - The crabbox docker provider (see crabbox/lane1/internal/providers/docker
//     /lifecycle.go) does not currently expose privileged / cgroup / host
//     bind-mount flags; it forces `sh` as PID 1 and copies workspace via
//     `docker cp`. Migrating this spec to crabbox would either lose the systemd
//     fidelity (regression of #75729 coverage) or require crabbox to grow new
//     surfaces. Both are out of scope here.
//   - All other specs default to crabbox (see AGENTS.md "Layer 3 transport"
//     section). Revisit when crabbox supports a privileged systemd mode.
func TestUpdateServiceEnvGuard(t *testing.T) {
	g := NewWithT(t)

	// Find repo root by looking for go.mod
	repoRoot, err := filepath.Abs(".")
	g.Expect(err).NotTo(HaveOccurred())
	for {
		if _, err := os.Stat(filepath.Join(repoRoot, "go.mod")); err == nil {
			break
		}
		parent := filepath.Dir(repoRoot)
		if parent == repoRoot {
			g.Fail("Could not find repo root (go.mod)")
		}
		repoRoot = parent
	}

	targetRepo := os.Getenv("OPENCLAW_E2E_TARGET_REPO")
	if targetRepo == "" {
		targetRepo = filepath.Join(repoRoot, "..", "openclaw")
		if _, err := os.Stat(targetRepo); os.IsNotExist(err) {
			targetRepo = filepath.Join(repoRoot, "..", "..", "openclaw-lane", "lane2")
		}
	}
	var absErr error
	targetRepo, absErr = filepath.Abs(targetRepo)
	g.Expect(absErr).NotTo(HaveOccurred())

	imageName := "openclaw-e2e-systemd-node"

	// Build image
	buildRes := runner.RunCommand(
		repoRoot, 5*time.Minute,
		"docker", "build", "-t", imageName,
		"-f", filepath.Join(repoRoot, "scripts", "docker", "Dockerfile"),
		".",
	)
	g.Expect(buildRes.ExitCode).To(Equal(0), "Docker build failed: %s", buildRes.Stderr)

	containerName := fmt.Sprintf("openclaw-e2e-update-guard-%d", time.Now().Unix())

	// Start systemd container in background
	runRes := runner.RunCommand(
		repoRoot, 30*time.Second,
		"docker", "run", "-d", "--privileged", "--cgroupns=host",
		"-v", "/sys/fs/cgroup:/sys/fs/cgroup:rw",
		"-v", fmt.Sprintf("%s:/workspace/openclaw", targetRepo),
		"-v", fmt.Sprintf("%s:/workspace/openclaw-e2e-go", repoRoot),
		"-e", "OPENCLAW_E2E_TARGET_REPO=/workspace/openclaw",
		"-e", "CI=true",
		"--name", containerName,
		imageName,
	)
	g.Expect(runRes.ExitCode).To(Equal(0), "Failed to start container: %s", runRes.Stderr)

	// Cleanup: always stop container
	defer func() {
		runner.RunCommand(repoRoot, 30*time.Second, "docker", "stop", "-t", "5", containerName)
		runner.RunCommand(repoRoot, 30*time.Second, "docker", "rm", containerName)
	}()

	// Wait for systemd to be ready
	fmt.Printf("DEBUG: waiting for systemd in container %s...\n", containerName)
	deadline := time.Now().Add(30 * time.Second)
	var systemdReady bool
	for time.Now().Before(deadline) {
		checkRes := runner.RunCommand(repoRoot, 5*time.Second,
			"docker", "exec", containerName, "systemctl", "is-system-running",
		)
		if strings.TrimSpace(checkRes.Stdout) == "running" {
			systemdReady = true
			break
		}
		time.Sleep(1 * time.Second)
	}
	g.Expect(systemdReady).To(BeTrue(), "systemd did not become ready in container")
	fmt.Printf("DEBUG: systemd is running\n")

	// Run the e2e test inside container
	execRes := runner.RunCommand(
		repoRoot, 10*time.Minute,
		"docker", "exec", containerName,
		"bash", "-lc", "/workspace/openclaw-e2e-go/scripts/docker/test-update-systemd.sh",
	)

	combined := execRes.Stdout + "\n" + execRes.Stderr

	// Assert all test phases passed
	g.Expect(combined).To(ContainSubstring("PASS: Update correctly refused when gateway running + --no-restart"))
	g.Expect(combined).To(ContainSubstring("PASS: Gateway was stopped before update proceeded"))
	g.Expect(combined).To(ContainSubstring("PASS: Update correctly allowed when gateway is stopped"))
	g.Expect(combined).To(ContainSubstring("All E2E tests passed"))

	// Must not have any FAIL markers
	g.Expect(strings.ToUpper(combined)).NotTo(ContainSubstring("FAIL:"))
}
