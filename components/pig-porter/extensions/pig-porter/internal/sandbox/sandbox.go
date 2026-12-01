package sandbox

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/MichaelKinsy/pigpen/pig-porter/internal/spec"
)

const (
	// RunTagEnvKey is injected into sandboxed child environments for process leak detection.
	RunTagEnvKey = "PORTER_RUN_TAG"
	noProxyValue = "127.0.0.1,localhost,::1"
)

var runTagSeq atomic.Uint64

var stripEnvPrefixes = []string{
	"TERN_", "TERM_PROGRAM", "TMUX", "STY", "ZELLIJ",
	"OMP_", "PI_", "PIG_", "HERMES_", "OMH_",
	"CLAUDE_", "CODEX_", "NPM_",
	"OPENAI_", "ANTHROPIC_", "GEMINI_", "COPILOT_", "GOOGLE_",
	"EXA_", "BRAVE_", "TAVILY_", "PERPLEXITY_", "FIRECRAWL_",
	"TYPESAFE_", "TINYFISH_", "KEENABLE_", "SOFYA_",
	"JINA_", "PARALLEL_", "KAGI_",
	"GH_", "GLAB_", "GITHUB_", "GITLAB_",
	"AWS_", "AZURE_", "MISTRAL_", "GROQ_", "XAI_", "DEEPSEEK_",
	"OPENROUTER_", "CEREBRAS_", "HF_", "HUGGINGFACE_",
	"SSH_",
}

var stripEnvExact = map[string]struct{}{
	"HTTP_PROXY":    {},
	"http_proxy":    {},
	"HTTPS_PROXY":   {},
	"https_proxy":   {},
	"ALL_PROXY":     {},
	"all_proxy":     {},
	"NO_PROXY":      {},
	"no_proxy":      {},
	"FTP_PROXY":     {},
	"ftp_proxy":     {},
	"SSH_AUTH_SOCK": {},
	"SSH_AGENT_PID": {},
}

var proxyEnvKeys = []string{
	"HTTP_PROXY", "http_proxy",
	"HTTPS_PROXY", "https_proxy",
	"ALL_PROXY", "all_proxy",
}

// Sandbox represents an isolated filesystem and execution environment for one run.
type Sandbox struct {
	Root     string
	Home     string
	PigHome  string
	AgentDir string
	WorkDir  string
	TmpDir   string
	RunTag   string
}

// RunOutput holds the captured output, timing, exit status, and leak data from RunCmd.
type RunOutput struct {
	ExitCode   int
	Stdout     string
	Stderr     string
	TimedOut   bool
	Elapsed    time.Duration
	LeakedPIDs []int
}

// New creates a clean isolated Sandbox under baseDir/name with subdirectories:
// home, pighome, agent, work, and tmp. Symlinks on WorkDir (and sibling dirs)
// are resolved so trust.json and cwd match the OS-canonical path.
func New(baseDir, name string) (*Sandbox, error) {
	if strings.TrimSpace(baseDir) == "" {
		return nil, errors.New("sandbox baseDir is required")
	}
	safeName := sanitizeName(name)
	if safeName == "" {
		safeName = "run"
	}

	absBase, err := filepath.Abs(baseDir)
	if err != nil {
		return nil, fmt.Errorf("resolve sandbox baseDir: %w", err)
	}
	root := filepath.Join(absBase, safeName)
	if err := os.RemoveAll(root); err != nil {
		return nil, fmt.Errorf("clean sandbox root %s: %w", root, err)
	}

	home := filepath.Join(root, "home")
	pighome := filepath.Join(root, "pighome")
	agent := filepath.Join(root, "agent")
	work := filepath.Join(root, "work")
	tmp := filepath.Join(root, "tmp")

	dirs := []string{
		home,
		filepath.Join(home, ".config"),
		filepath.Join(home, ".local", "share"),
		filepath.Join(home, ".local", "state"),
		filepath.Join(home, ".cache"),
		pighome,
		agent,
		work,
		tmp,
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, fmt.Errorf("create sandbox dir %s: %w", d, err)
		}
	}

	root = resolveRealPath(root)
	home = resolveRealPath(home)
	pighome = resolveRealPath(pighome)
	agent = resolveRealPath(agent)
	work = resolveRealPath(work)
	tmp = resolveRealPath(tmp)

	return &Sandbox{
		Root:     root,
		Home:     home,
		PigHome:  pighome,
		AgentDir: agent,
		WorkDir:  work,
		TmpDir:   tmp,
		RunTag:   newRunTag(safeName),
	}, nil
}

func resolveRealPath(p string) string {
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	}
	return p
}

func sanitizeName(name string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(name) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "._")
	return out
}

func newRunTag(prefix string) string {
	var buf [6]byte
	_, _ = rand.Read(buf[:])
	seq := runTagSeq.Add(1)
	return fmt.Sprintf("porter-%s-%d-%d-%s", prefix, os.Getpid(), seq, hex.EncodeToString(buf[:]))
}

// CleanEnv constructs a sanitized environment slice for sandboxed child processes.
// It strips provider/API/OMP/PI/PIG/TERN/proxy/SSH/AWS/GH variables, isolates
// HOME/PIG/PI/XDG/TMPDIR paths, points HTTP/HTTPS/ALL proxies at proxyURL,
// sets PORTER_RUN_TAG, and applies extra overrides.
func (s *Sandbox) CleanEnv(proxyURL string, extra map[string]string) []string {
	envMap := make(map[string]string)
	for _, kv := range os.Environ() {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			continue
		}
		if shouldStripEnvKey(k) {
			continue
		}
		envMap[k] = v
	}

	envMap["HOME"] = s.Home
	envMap["USERPROFILE"] = s.Home
	envMap["PIG_HOME"] = s.PigHome
	envMap["PI_HOME"] = s.PigHome
	envMap["PIG_CODING_AGENT_DIR"] = s.AgentDir
	envMap["PI_CODING_AGENT_DIR"] = s.AgentDir
	envMap["PIG_OFFLINE"] = "1"
	envMap["PI_OFFLINE"] = "1"
	envMap["XDG_CONFIG_HOME"] = filepath.Join(s.Home, ".config")
	envMap["XDG_DATA_HOME"] = filepath.Join(s.Home, ".local", "share")
	envMap["XDG_STATE_HOME"] = filepath.Join(s.Home, ".local", "state")
	envMap["XDG_CACHE_HOME"] = filepath.Join(s.Home, ".cache")
	envMap["TMPDIR"] = s.TmpDir
	envMap["TEMP"] = s.TmpDir
	envMap["TMP"] = s.TmpDir
	envMap[RunTagEnvKey] = s.RunTag
	envMap["GIT_TERMINAL_PROMPT"] = "0"

	if proxyURL != "" {
		for _, k := range proxyEnvKeys {
			envMap[k] = proxyURL
		}
	}
	envMap["NO_PROXY"] = noProxyValue
	envMap["no_proxy"] = noProxyValue

	for k, v := range extra {
		envMap[k] = v
	}

	keys := make([]string, 0, len(envMap))
	for k := range envMap {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+envMap[k])
	}
	return out
}

func shouldStripEnvKey(k string) bool {
	if _, ok := stripEnvExact[k]; ok {
		return true
	}
	upper := strings.ToUpper(k)
	if _, ok := stripEnvExact[upper]; ok {
		return true
	}
	for _, prefix := range stripEnvPrefixes {
		if strings.HasPrefix(upper, prefix) {
			return true
		}
	}
	return false
}

// WriteModelsAndConfig writes agent/models.json, agent/settings.json, and
// optionally agent/trust.json into the sandbox AgentDir.
func (s *Sandbox) WriteModelsAndConfig(llmURL, protocol string, model spec.ModelSpec, trustWorkspace bool) error {
	m := model.Defaults()
	apiName := "openai-completions"
	switch strings.ToLower(strings.TrimSpace(protocol)) {
	case "", "openai", "openai-completions":
		apiName = "openai-completions"
	case "anthropic", "anthropic-messages":
		apiName = "anthropic-messages"
	default:
		return fmt.Errorf("unsupported model protocol %q", protocol)
	}

	modelsDoc := map[string]any{
		"providers": map[string]any{
			m.Provider: map[string]any{
				"baseUrl": llmURL,
				"apiKey":  m.MockHeader,
				"api":     apiName,
				"models": []map[string]any{
					{
						"id":        m.ID,
						"name":      m.Name,
						"reasoning": m.Reasoning,
						"input":     []string{"text"},
						"cost": map[string]int{
							"input":      0,
							"output":     0,
							"cacheRead":  0,
							"cacheWrite": 0,
						},
						"contextWindow": m.ContextWindow,
						"maxTokens":     m.MaxTokens,
					},
				},
			},
		},
	}
	if err := writeJSONFile(filepath.Join(s.AgentDir, "models.json"), modelsDoc); err != nil {
		return fmt.Errorf("write models.json: %w", err)
	}

	settingsDoc := map[string]any{
		"lastChangelogVersion": "1.6.0",
		"defaultProvider":      m.Provider,
		"defaultModel":         m.ID,
		"defaultThinkingLevel": "medium",
	}
	if err := writeJSONFile(filepath.Join(s.AgentDir, "settings.json"), settingsDoc); err != nil {
		return fmt.Errorf("write settings.json: %w", err)
	}

	trustPath := filepath.Join(s.AgentDir, "trust.json")
	if trustWorkspace {
		trustDoc := map[string]bool{
			s.WorkDir: true,
		}
		if err := writeJSONFile(trustPath, trustDoc); err != nil {
			return fmt.Errorf("write trust.json: %w", err)
		}
	} else {
		if err := os.Remove(trustPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove trust.json: %w", err)
		}
	}

	return nil
}

func writeJSONFile(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

// SeedFiles writes relative files under baseDir, rejecting absolute paths or
// directory traversal outside baseDir. Directories are created with 0755 and
// files are written with 0600 (or 0755 if the content starts with "#!").
func (s *Sandbox) SeedFiles(baseDir string, files map[string]string) error {
	if len(files) == 0 {
		return nil
	}
	absBase, err := filepath.Abs(baseDir)
	if err != nil {
		return fmt.Errorf("resolve seed baseDir: %w", err)
	}
	absBase = resolveRealPath(absBase)

	for rel, content := range files {
		if strings.TrimSpace(rel) == "" {
			return errors.New("seed file path must not be empty")
		}
		if filepath.IsAbs(rel) || strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, "\\") {
			return fmt.Errorf("seed file path %q must be relative", rel)
		}
		cleaned := filepath.Clean(rel)
		if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
			return fmt.Errorf("seed file path %q escapes base directory", rel)
		}
		target := filepath.Join(absBase, cleaned)
		relCheck, err := filepath.Rel(absBase, target)
		if err != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) || filepath.IsAbs(relCheck) {
			return fmt.Errorf("seed file path %q escapes base directory", rel)
		}

		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return fmt.Errorf("create parent dir for %s: %w", rel, err)
		}
		mode := os.FileMode(0o600)
		if strings.HasPrefix(content, "#!") {
			mode = 0o755
		}
		if err := os.WriteFile(target, []byte(content), mode); err != nil {
			return fmt.Errorf("write seed file %s: %w", rel, err)
		}
	}
	return nil
}

// InitGitRepo initializes a deterministic local git repository in WorkDir with
// a configured user.name, user.email, and an initial commit.
func (s *Sandbox) InitGitRepo() error {
	gitEnv := s.CleanEnv("", map[string]string{
		"GIT_AUTHOR_NAME":     "Porter Test",
		"GIT_AUTHOR_EMAIL":    "porter@example.invalid",
		"GIT_COMMITTER_NAME":  "Porter Test",
		"GIT_COMMITTER_EMAIL": "porter@example.invalid",
		"GIT_AUTHOR_DATE":     "2026-01-01T00:00:00Z",
		"GIT_COMMITTER_DATE":  "2026-01-01T00:00:00Z",
		"GIT_CONFIG_NOSYSTEM": "1",
		"GIT_CONFIG_GLOBAL":   filepath.Join(s.TmpDir, "empty-gitconfig"),
	})

	runGit := func(args ...string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = s.WorkDir
		cmd.Env = gitEnv
		cmd.WaitDelay = 5 * time.Second
		out, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
		}
		return nil
	}

	if err := runGit("init", "-b", "main"); err != nil {
		// Fallback for older git versions without -b.
		if err2 := runGit("init"); err2 != nil {
			return err
		}
	}
	if err := runGit("config", "user.name", "Porter Test"); err != nil {
		return err
	}
	if err := runGit("config", "user.email", "porter@example.invalid"); err != nil {
		return err
	}
	if err := runGit("config", "commit.gpgsign", "false"); err != nil {
		return err
	}

	entries, err := os.ReadDir(s.WorkDir)
	if err != nil {
		return fmt.Errorf("read workdir: %w", err)
	}
	hasFiles := false
	for _, e := range entries {
		if e.Name() != ".git" {
			hasFiles = true
			break
		}
	}
	if !hasFiles {
		if err := os.WriteFile(filepath.Join(s.WorkDir, "README.md"), []byte("# Porter Sandbox\n"), 0o600); err != nil {
			return fmt.Errorf("write initial README.md: %w", err)
		}
	}

	if err := runGit("add", "-A"); err != nil {
		return err
	}
	if err := runGit("commit", "-m", "initial commit"); err != nil {
		return err
	}
	return nil
}

// RunCmd executes bin with args and env in WorkDir inside its own process group.
// On timeout or context cancellation it cleanly terminates and kills the process
// group, then polls up to 2s for leaked processes carrying PORTER_RUN_TAG and
// reaps any stragglers.
func (s *Sandbox) RunCmd(ctx context.Context, bin string, args []string, env []string, timeout time.Duration) (RunOutput, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx := ctx
	var cancel context.CancelFunc
	if timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	cmd := exec.CommandContext(runCtx, bin, args...)
	cmd.Dir = s.WorkDir
	if len(env) > 0 {
		cmd.Env = env
	} else {
		cmd.Env = s.CleanEnv("", nil)
	}
	cmd.WaitDelay = 5 * time.Second
	configureProcAttr(cmd)

	var stdoutBuf, stderrBuf bytes.Buffer
	cmd.Stdout = &stdoutBuf
	cmd.Stderr = &stderrBuf

	// Override Cancel so the entire process group receives SIGTERM on timeout/cancel.
	cmd.Cancel = func() error {
		terminateProcessGroup(cmd)
		return nil
	}

	start := time.Now()
	if err := cmd.Start(); err != nil {
		return RunOutput{ExitCode: -1, Elapsed: time.Since(start)}, fmt.Errorf("start %s: %w", bin, err)
	}

	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()

	var waitErr error
	timedOut := false
	select {
	case waitErr = <-waitCh:
	case <-runCtx.Done():
		timedOut = errors.Is(runCtx.Err(), context.DeadlineExceeded)
		terminateProcessGroup(cmd)
		select {
		case waitErr = <-waitCh:
		case <-time.After(1500 * time.Millisecond):
			killProcessGroup(cmd)
			waitErr = <-waitCh
		}
	}

	elapsed := time.Since(start)

	// Poll up to 2s for short-lived children to finish exiting before declaring leaks.
	leaked := pollTaggedLeaks(s.RunTag, 2*time.Second)
	if len(leaked) > 0 {
		ReapTagged(s.RunTag)
	}

	out := RunOutput{
		ExitCode:   exitCodeFromErr(waitErr),
		Stdout:     stdoutBuf.String(),
		Stderr:     stderrBuf.String(),
		TimedOut:   timedOut,
		Elapsed:    elapsed,
		LeakedPIDs: leaked,
	}

	if timedOut {
		return out, nil
	}
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	return out, nil
}

func pollTaggedLeaks(tag string, maxWait time.Duration) []int {
	if tag == "" {
		return nil
	}
	deadline := time.Now().Add(maxWait)
	leaked := FindTaggedPIDs(tag)
	for len(leaked) > 0 && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
		leaked = FindTaggedPIDs(tag)
	}
	return leaked
}
