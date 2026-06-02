package mediaauth_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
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

func waitGatewayHealthy(port int, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	url := "http://127.0.0.1:" + strconv.Itoa(port) + "/healthz"

	for time.Now().Before(deadline) {
		resp, err := http.Get(url)
		if err == nil {
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK && strings.Contains(string(body), `"ok":true`) {
				return nil
			}
		}
		time.Sleep(500 * time.Millisecond)
	}

	return fmt.Errorf("gateway did not become healthy on %s within %s", url, timeout)
}

func ensureBuiltOpenClaw(t *testing.T, repo string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(repo, "dist", "entry.mjs")); err == nil {
		return
	}
	if _, err := os.Stat(filepath.Join(repo, "dist", "entry.js")); err == nil {
		return
	}

	buildRes := runner.RunCommand(repo, 20*time.Minute, "pnpm", "build")
	combined := buildRes.Stdout + "\n" + buildRes.Stderr
	if buildRes.ExitCode != 0 {
		t.Fatalf("pnpm build failed while preparing media auth e2e target:\n%s", combined)
	}
}

func writeFile(t *testing.T, path string, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func writeWebSocketTextFrame(t *testing.T, conn net.Conn, payload []byte) {
	t.Helper()

	header := []byte{0x81}
	if len(payload) < 126 {
		header = append(header, byte(0x80|len(payload)))
	} else if len(payload) <= 65535 {
		header = append(header, 0x80|126)
		var extended [2]byte
		binary.BigEndian.PutUint16(extended[:], uint16(len(payload)))
		header = append(header, extended[:]...)
	} else {
		t.Fatalf("websocket payload too large: %d", len(payload))
	}

	var mask [4]byte
	if _, err := rand.Read(mask[:]); err != nil {
		t.Fatalf("read websocket mask: %v", err)
	}
	header = append(header, mask[:]...)
	masked := make([]byte, len(payload))
	for i, b := range payload {
		masked[i] = b ^ mask[i%4]
	}
	if _, err := conn.Write(append(header, masked...)); err != nil {
		t.Fatalf("write websocket frame: %v", err)
	}
}

func readWebSocketTextFrame(t *testing.T, reader *bufio.Reader) []byte {
	t.Helper()
	for {
		header := make([]byte, 2)
		if _, err := io.ReadFull(reader, header); err != nil {
			t.Fatalf("read websocket frame header: %v", err)
		}
		opcode := header[0] & 0x0f
		masked := header[1]&0x80 != 0
		length := uint64(header[1] & 0x7f)
		if length == 126 {
			extended := make([]byte, 2)
			if _, err := io.ReadFull(reader, extended); err != nil {
				t.Fatalf("read websocket frame length: %v", err)
			}
			length = uint64(binary.BigEndian.Uint16(extended))
		} else if length == 127 {
			extended := make([]byte, 8)
			if _, err := io.ReadFull(reader, extended); err != nil {
				t.Fatalf("read websocket frame length: %v", err)
			}
			length = binary.BigEndian.Uint64(extended)
		}
		var mask [4]byte
		if masked {
			if _, err := io.ReadFull(reader, mask[:]); err != nil {
				t.Fatalf("read websocket frame mask: %v", err)
			}
		}
		payload := make([]byte, length)
		if _, err := io.ReadFull(reader, payload); err != nil {
			t.Fatalf("read websocket frame payload: %v", err)
		}
		if masked {
			for i := range payload {
				payload[i] ^= mask[i%4]
			}
		}
		switch opcode {
		case 0x1:
			return payload
		case 0x8:
			t.Fatalf("websocket closed by server: %s", string(payload))
		case 0x9, 0xA:
			continue
		default:
			continue
		}
	}
}

func connectGatewayWebSocket(t *testing.T, port int) (net.Conn, *bufio.Reader) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(port), 10*time.Second)
	if err != nil {
		t.Fatalf("dial gateway websocket: %v", err)
	}
	if err := conn.SetDeadline(time.Now().Add(45 * time.Second)); err != nil {
		t.Fatalf("set websocket deadline: %v", err)
	}
	keyBytes := make([]byte, 16)
	if _, err := rand.Read(keyBytes); err != nil {
		t.Fatalf("read websocket key: %v", err)
	}
	key := base64.StdEncoding.EncodeToString(keyBytes)
	request := fmt.Sprintf("GET / HTTP/1.1\r\nHost: 127.0.0.1:%d\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n", port, key)
	if _, err := conn.Write([]byte(request)); err != nil {
		t.Fatalf("write websocket handshake: %v", err)
	}
	reader := bufio.NewReader(conn)
	status, err := reader.ReadString('\n')
	if err != nil {
		t.Fatalf("read websocket handshake status: %v", err)
	}
	if !strings.Contains(status, "101") {
		t.Fatalf("unexpected websocket handshake status: %s", strings.TrimSpace(status))
	}
	expectedAcceptRaw := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	expectedAccept := base64.StdEncoding.EncodeToString(expectedAcceptRaw[:])
	seenAccept := false
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read websocket handshake header: %v", err)
		}
		line = strings.TrimSpace(line)
		if line == "" {
			break
		}
		if strings.HasPrefix(strings.ToLower(line), "sec-websocket-accept:") &&
			strings.Contains(line, expectedAccept) {
			seenAccept = true
		}
	}
	if !seenAccept {
		t.Fatalf("websocket handshake missing expected Sec-WebSocket-Accept")
	}
	return conn, reader
}

func gatewayRPC(t *testing.T, conn net.Conn, reader *bufio.Reader, id string, method string, params string) string {
	t.Helper()
	writeWebSocketTextFrame(t, conn, []byte(fmt.Sprintf(`{"type":"req","id":%q,"method":%q,"params":%s}`, id, method, params)))
	for {
		payload := readWebSocketTextFrame(t, reader)
		var message struct {
			Type string          `json:"type"`
			ID   string          `json:"id"`
			OK   bool            `json:"ok"`
			Raw  json.RawMessage `json:"payload"`
			Err  json.RawMessage `json:"error"`
		}
		if err := json.Unmarshal(payload, &message); err != nil {
			t.Fatalf("decode websocket message %q: %v", string(payload), err)
		}
		if message.Type == "res" && message.ID == id {
			if !message.OK {
				t.Fatalf("gateway rpc %s failed: %s", method, string(payload))
			}
			return string(payload)
		}
	}
}

func queryEffectiveTools(t *testing.T, port int) string {
	t.Helper()
	conn, reader := connectGatewayWebSocket(t, port)
	defer conn.Close()
	gatewayRPC(t, conn, reader, "connect-1", "connect", `{
  "minProtocol": 4,
  "maxProtocol": 4,
  "client": { "id": "openclaw-e2e-go", "version": "1.0.0", "platform": "test" },
  "caps": [],
  "role": "operator",
  "scopes": ["operator.read"]
}`)
	return gatewayRPC(t, conn, reader, "tools-1", "tools.effective", `{ "sessionKey": "agent:main:main" }`)
}

func TestBedrockAgentProfileExposesImageTool(t *testing.T) {
	g := NewWithT(t)

	targetRepo := os.Getenv("OPENCLAW_E2E_TARGET_REPO")
	if targetRepo == "" {
		targetRepo = filepath.Clean("../openclaw")
	}
	ensureBuiltOpenClaw(t, targetRepo)

	stateRoot, err := os.MkdirTemp("", "openclaw-e2e-mediaauth-*")
	if err != nil {
		t.Fatalf("mktemp state root: %v", err)
	}
	defer os.RemoveAll(stateRoot)

	port := getFreePort(t)
	configPath := filepath.Join(stateRoot, "openclaw.json")
	writeFile(t, configPath, fmt.Sprintf(`{
  "gateway": { "mode": "local", "port": %d },
  "agents": {
    "defaults": {
      "model": { "primary": "amazon-bedrock/text-1" }
    }
  },
  "models": {
    "providers": {
      "amazon-bedrock": {
        "baseUrl": "https://bedrock-runtime.us-east-1.amazonaws.com",
        "models": [
          {
            "id": "text-1",
            "name": "Text 1",
            "input": ["text"],
            "cost": { "input": 0, "output": 0, "cacheRead": 0, "cacheWrite": 0 },
            "contextWindow": 32000,
            "maxTokens": 4096
          },
          {
            "id": "vision-1",
            "name": "Vision 1",
            "input": ["text", "image"],
            "cost": { "input": 0, "output": 0, "cacheRead": 0, "cacheWrite": 0 },
            "contextWindow": 32000,
            "maxTokens": 4096
          }
        ]
      }
    }
  }
}`, port))

	writeFile(t, filepath.Join(stateRoot, "agents", "main", "agent", "auth-profiles.json"), `{
  "version": 1,
  "profiles": {
    "amazon-bedrock:default": {
      "provider": "amazon-bedrock",
      "type": "api_key",
      "key": "sk-e2e-profile"
    }
  }
}`)

	writeFile(t, filepath.Join(stateRoot, "agents", "main", "sessions", "sessions.json"), `{
  "agent:main:main": {
    "sessionId": "mediaauth-main",
    "updatedAt": 1
  }
}`)

	gatewayCtx, cancelGateway := context.WithCancel(context.Background())
	defer cancelGateway()

	gatewayCmd := exec.CommandContext(
		gatewayCtx,
		"node",
		"openclaw.mjs",
		"gateway",
		"--allow-unconfigured",
		"--port",
		strconv.Itoa(port),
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

	if err := waitGatewayHealthy(port, 120*time.Second); err != nil {
		t.Fatalf("%v\ngateway output:\n%s", err, gatewayOut.String())
	}

	combined := queryEffectiveTools(t, port)
	g.Expect(combined).To(ContainSubstring(`"id":"image"`), combined)
	g.Expect(combined).To(ContainSubstring(`"source":"core"`), combined)
	g.Expect(combined).NotTo(ContainSubstring(`tools.effective failed`), combined)
	g.Expect(strings.ToUpper(combined)).NotTo(ContainSubstring("FAIL:"), combined)
}
