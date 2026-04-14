package whatsapp_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"openclaw-e2e-go/internal/runner"

	. "github.com/onsi/gomega"
)

func TestResolveDoesNotEmitLegacyLoaderError(t *testing.T) {
	g := NewWithT(t)

	targetRepo := os.Getenv("OPENCLAW_E2E_TARGET_REPO")
	if targetRepo == "" {
		targetRepo = filepath.Clean("../openclaw")
	}

	expectLegacyError := os.Getenv("OPENCLAW_E2E_EXPECT_LEGACY_LOADER_ERROR") == "1"

	res := runner.RunCommand(
		targetRepo,
		150*time.Second,
		"bash",
		"-lc",
		`tmp_home="$(mktemp -d)" && OPENCLAW_HOME="$tmp_home" timeout 90s pnpm openclaw channels resolve --channel whatsapp foo --json`,
	)

	combined := res.Stdout + "\n" + res.Stderr
	// Guard against false-green from timing out during initial build.
	g.Expect(combined).To(ContainSubstring("Install WhatsApp plugin?"))

	if expectLegacyError {
		g.Expect(combined).To(ContainSubstring("missing register/activate export"))
		return
	}
	g.Expect(combined).NotTo(ContainSubstring("missing register/activate export"))
}
