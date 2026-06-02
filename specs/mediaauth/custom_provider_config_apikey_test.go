package mediaauth_test

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"openclaw-e2e-go/internal/runner"

	. "github.com/onsi/gomega"
)

func TestCustomProviderConfigApiKeyImageDescribeCLI(t *testing.T) {
	g := NewWithT(t)

	targetRepo := os.Getenv("OPENCLAW_E2E_TARGET_REPO")
	if targetRepo == "" {
		targetRepo = filepath.Clean("../openclaw")
	}
	ensureBuiltOpenClaw(t, targetRepo)

	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"role\":\"assistant\",\"content\":\"screenshot summary\"},\"finish_reason\":null}]}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer mockServer.Close()

	stateRoot, err := os.MkdirTemp("", "openclaw-e2e-mediaauth-config-key-*")
	if err != nil {
		t.Fatalf("mktemp state root: %v", err)
	}
	defer os.RemoveAll(stateRoot)

	imagePath := filepath.Join(stateRoot, "sample.png")
	writeFile(t, imagePath, decodeBase64PNG(t,
		"iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+X2ZkAAAAASUVORK5CYII=",
	))

	configPath := filepath.Join(stateRoot, "openclaw.json")
	writeFile(t, configPath, fmt.Sprintf(`{
  "agents": {
    "defaults": {
      "model": { "primary": "hatchery-qwen3.6-plus/qwen3.6-plus" }
    }
  },
  "models": {
    "providers": {
      "hatchery-qwen3.6-plus": {
        "baseUrl": %q,
        "api": "openai-completions",
        "apiKey": "sk-e2e-config-key",
        "models": [
          {
            "id": "qwen3.6-plus",
            "name": "Qwen Vision",
            "reasoning": false,
            "input": ["text", "image"],
            "cost": { "input": 0, "output": 0, "cacheRead": 0, "cacheWrite": 0 },
            "contextWindow": 128000,
            "maxTokens": 8192
          }
        ]
      }
    }
  }
}`, mockServer.URL+"/v1"))

	cmd := fmt.Sprintf(
		`OPENCLAW_DISABLE_BONJOUR=1 OPENCLAW_STATE_DIR=%q OPENCLAW_CONFIG_PATH=%q timeout 120s pnpm openclaw capability image describe --file %q --json`,
		stateRoot,
		configPath,
		imagePath,
	)
	res := runner.RunCommand(targetRepo, 3*time.Minute, "bash", "-lc", cmd)
	if res.ExitCode != 0 {
		t.Fatalf("capability image describe failed: exit %d\noutput:\n%s%s", res.ExitCode, res.Stdout, res.Stderr)
	}

	output := res.Stdout + res.Stderr
	g.Expect(output).To(ContainSubstring("screenshot summary"), output)
	g.Expect(output).NotTo(ContainSubstring("No image understanding provider is configured"), output)
	g.Expect(output).NotTo(ContainSubstring("No image model is configured"), output)

	jsonStart := strings.Index(output, "{")
	jsonEnd := strings.LastIndex(output, "}")
	if jsonStart >= 0 && jsonEnd > jsonStart {
		var envelope struct {
			OK      bool `json:"ok"`
			Outputs []struct {
				Text string `json:"text"`
			} `json:"outputs"`
		}
		g.Expect(json.Unmarshal([]byte(output[jsonStart:jsonEnd+1]), &envelope)).To(Succeed(), output)
		g.Expect(envelope.OK).To(BeTrue())
		if len(envelope.Outputs) > 0 {
			g.Expect(envelope.Outputs[0].Text).To(ContainSubstring("screenshot summary"))
		}
	}
}

func decodeBase64PNG(t *testing.T, encoded string) string {
	t.Helper()
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatalf("decode png fixture: %v", err)
	}
	return string(decoded)
}
