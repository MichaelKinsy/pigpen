package sandbox

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/MichaelKinsy/pigpen/pig-porter/internal/spec"
)

func TestRefusingProxyCatchesHTTPAndCONNECT(t *testing.T) {
	p, err := StartRefusingProxy()
	if err != nil {
		t.Fatalf("StartRefusingProxy: %v", err)
	}
	defer func() { _ = p.Close() }()

	if !strings.HasPrefix(p.URL(), "http://127.0.0.1:") {
		t.Fatalf("unexpected proxy URL %q", p.URL())
	}

	proxyURL, err := url.Parse(p.URL())
	if err != nil {
		t.Fatalf("parse proxy url: %v", err)
	}

	// 1. Plain HTTP request routed via proxy.
	client := &http.Client{
		Transport: &http.Transport{
			Proxy: http.ProxyURL(proxyURL),
		},
		Timeout: 5 * time.Second,
	}
	resp, err := client.Get("http://example.invalid/leak-test")
	if err != nil {
		t.Fatalf("proxied HTTP GET failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected 502 Bad Gateway for HTTP request, got %d", resp.StatusCode)
	}

	// 2. HTTPS CONNECT request sent directly to the proxy listener.
	conn, err := net.DialTimeout("tcp", proxyURL.Host, 5*time.Second)
	if err != nil {
		t.Fatalf("dial proxy: %v", err)
	}
	defer func() { _ = conn.Close() }()
	_, err = conn.Write([]byte("CONNECT api.openai.com:443 HTTP/1.1\r\nHost: api.openai.com:443\r\n\r\n"))
	if err != nil {
		t.Fatalf("write CONNECT: %v", err)
	}
	br := bufio.NewReader(conn)
	statusLine, err := br.ReadString('\n')
	if err != nil {
		t.Fatalf("read CONNECT response: %v", err)
	}
	if !strings.Contains(statusLine, "502") {
		t.Fatalf("expected 502 Bad Gateway for CONNECT, got %q", statusLine)
	}

	attempts := p.Attempts()
	if len(attempts) != 2 {
		t.Fatalf("expected 2 recorded attempts, got %d: %+v", len(attempts), attempts)
	}
	if attempts[0].Method != http.MethodGet || !strings.Contains(attempts[0].Host, "example.invalid") {
		t.Fatalf("unexpected first attempt: %+v", attempts[0])
	}
	if attempts[1].Method != http.MethodConnect || attempts[1].Host != "api.openai.com:443" {
		t.Fatalf("unexpected second attempt: %+v", attempts[1])
	}
	if attempts[0].Time.IsZero() || attempts[1].Time.IsZero() {
		t.Fatalf("expected non-zero timestamps on attempts: %+v", attempts)
	}

	p.Reset()
	if got := p.Attempts(); len(got) != 0 {
		t.Fatalf("expected 0 attempts after Reset, got %d", len(got))
	}
}

func TestSandboxCleanEnvStripsLeakedSecrets(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "sk-secret-openai")
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-secret")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "aws-secret")
	t.Setenv("GH_TOKEN", "ghp-secret")
	t.Setenv("SSH_AUTH_SOCK", "/tmp/ssh-agent.sock")
	t.Setenv("OMP_TEST_VAR", "omp-val")
	t.Setenv("PI_CUSTOM_KEY", "pi-val")
	t.Setenv("PIG_CUSTOM_KEY", "pig-val")
	t.Setenv("TERN_SOCKET", "/tmp/tern.sock")
	t.Setenv("HTTP_PROXY", "http://old-proxy:9999")

	sb, err := New(t.TempDir(), "env-test")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	env := sb.CleanEnv("http://127.0.0.1:43210", map[string]string{
		"CUSTOM_EXTRA": "yes",
	})
	envMap := make(map[string]string, len(env))
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if ok {
			envMap[k] = v
		}
	}

	mustBeAbsent := []string{
		"OPENAI_API_KEY",
		"ANTHROPIC_API_KEY",
		"AWS_SECRET_ACCESS_KEY",
		"GH_TOKEN",
		"SSH_AUTH_SOCK",
		"OMP_TEST_VAR",
		"PI_CUSTOM_KEY",
		"PIG_CUSTOM_KEY",
		"TERN_SOCKET",
	}
	for _, k := range mustBeAbsent {
		if v, exists := envMap[k]; exists {
			t.Fatalf("expected env var %s to be stripped, got %q", k, v)
		}
	}

	wantExact := map[string]string{
		"HOME":                 sb.Home,
		"USERPROFILE":          sb.Home,
		"PIG_HOME":             sb.PigHome,
		"PI_HOME":              sb.PigHome,
		"PIG_CODING_AGENT_DIR": sb.AgentDir,
		"PI_CODING_AGENT_DIR":  sb.AgentDir,
		"PIG_OFFLINE":          "1",
		"PI_OFFLINE":           "1",
		"TMPDIR":               sb.TmpDir,
		"HTTP_PROXY":           "http://127.0.0.1:43210",
		"http_proxy":           "http://127.0.0.1:43210",
		"HTTPS_PROXY":          "http://127.0.0.1:43210",
		"https_proxy":          "http://127.0.0.1:43210",
		"ALL_PROXY":            "http://127.0.0.1:43210",
		"all_proxy":            "http://127.0.0.1:43210",
		"NO_PROXY":             "127.0.0.1,localhost,::1",
		"no_proxy":             "127.0.0.1,localhost,::1",
		RunTagEnvKey:           sb.RunTag,
		"GIT_TERMINAL_PROMPT":  "0",
		"CUSTOM_EXTRA":         "yes",
	}
	for k, want := range wantExact {
		if got := envMap[k]; got != want {
			t.Fatalf("env[%s] = %q, want %q", k, got, want)
		}
	}
}

func TestSandboxWriteModelsSeedFilesAndGit(t *testing.T) {
	sb, err := New(t.TempDir(), "config-test")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	if err := sb.WriteModelsAndConfig("http://127.0.0.1:9999/v1", "anthropic", spec.ModelSpec{Reasoning: true}, true); err != nil {
		t.Fatalf("WriteModelsAndConfig: %v", err)
	}

	modelsRaw, err := os.ReadFile(filepath.Join(sb.AgentDir, "models.json"))
	if err != nil {
		t.Fatalf("read models.json: %v", err)
	}
	var modelsDoc map[string]any
	if err := json.Unmarshal(modelsRaw, &modelsDoc); err != nil {
		t.Fatalf("parse models.json: %v", err)
	}
	providers := modelsDoc["providers"].(map[string]any)
	porter := providers["porter"].(map[string]any)
	if porter["api"] != "anthropic-messages" {
		t.Fatalf("expected api=anthropic-messages, got %v", porter["api"])
	}

	settingsRaw, err := os.ReadFile(filepath.Join(sb.AgentDir, "settings.json"))
	if err != nil {
		t.Fatalf("read settings.json: %v", err)
	}
	var settingsDoc map[string]any
	if err := json.Unmarshal(settingsRaw, &settingsDoc); err != nil {
		t.Fatalf("parse settings.json: %v", err)
	}
	if settingsDoc["lastChangelogVersion"] != "1.6.0" || settingsDoc["defaultThinkingLevel"] != "medium" {
		t.Fatalf("unexpected settings.json: %+v", settingsDoc)
	}

	trustRaw, err := os.ReadFile(filepath.Join(sb.AgentDir, "trust.json"))
	if err != nil {
		t.Fatalf("read trust.json: %v", err)
	}
	var trustDoc map[string]bool
	if err := json.Unmarshal(trustRaw, &trustDoc); err != nil {
		t.Fatalf("parse trust.json: %v", err)
	}
	if !trustDoc[sb.WorkDir] {
		t.Fatalf("expected WorkDir %s to be trusted in trust.json: %+v", sb.WorkDir, trustDoc)
	}

	// SeedFiles: valid files succeed, traversal and absolute paths rejected.
	if err := sb.SeedFiles(sb.WorkDir, map[string]string{
		"dir/hello.txt": "hello\n",
		"bin/run.sh":    "#!/bin/sh\necho ok\n",
	}); err != nil {
		t.Fatalf("SeedFiles valid: %v", err)
	}
	if err := sb.SeedFiles(sb.WorkDir, map[string]string{"../escape.txt": "nope"}); err == nil {
		t.Fatal("expected error for ../escape.txt")
	}
	if err := sb.SeedFiles(sb.WorkDir, map[string]string{"/tmp/abs.txt": "nope"}); err == nil {
		t.Fatal("expected error for /tmp/abs.txt")
	}

	if err := sb.InitGitRepo(); err != nil {
		t.Fatalf("InitGitRepo: %v", err)
	}
	if _, err := os.Stat(filepath.Join(sb.WorkDir, ".git")); err != nil {
		t.Fatalf("expected .git directory: %v", err)
	}
}

func TestRunCmdKillsProcessGroupOnTimeoutWithoutLeaks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("process group shell sleep test is unix-specific")
	}

	sb, err := New(t.TempDir(), "timeout-pgid")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// Spawn a shell that forks a background child sleep and waits, ensuring
	// both parent and child share the child process group and PORTER_RUN_TAG.
	env := sb.CleanEnv("", nil)
	out, err := sb.RunCmd(
		context.Background(),
		"sh",
		[]string{"-c", "sleep 30 & sleep 30 & wait"},
		env,
		300*time.Millisecond,
	)
	if err != nil {
		t.Fatalf("RunCmd unexpected error: %v", err)
	}
	if !out.TimedOut {
		t.Fatalf("expected TimedOut=true, got %+v", out)
	}
	if len(out.LeakedPIDs) != 0 {
		t.Fatalf("expected zero leaked PIDs, got %v", out.LeakedPIDs)
	}
	if remaining := FindTaggedPIDs(sb.RunTag); len(remaining) != 0 {
		t.Fatalf("expected zero tagged PIDs remaining after RunCmd, got %v", remaining)
	}
}
