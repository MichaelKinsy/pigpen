package tern

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/MichaelKinsy/pigpen/pig-porter/internal/spec"
)

// ErrTernNotFound is returned when the `tern` executable cannot be located on PATH.
var ErrTernNotFound = errors.New("tern binary not found on PATH")

// DriverConfig configures one headless `tern serve` session.
type DriverConfig struct {
	// TernBin optionally overrides the `tern` executable path (defaults to PATH lookup).
	TernBin string
	// RootDir holds `ctl.sock`, `tern-d.sock`, `tern-cfg/`, and `serve.log`.
	RootDir string
	// OutDir is passed to `tern serve --out <OutDir>`. Shots land in `<OutDir>/serve/<name>.{png,layout.json}`.
	OutDir string
	// TSPPath is the path to `tsp.jsonl` (defaults to `<OutDir>/tsp.jsonl`).
	TSPPath string
	// Theme is `"dark"` (default) or `"light"`.
	Theme string
	// Width and Height set the initial viewport size (defaults: 1280 x 800).
	Width  int
	Height int
	// StartTimeout bounds waiting for `tern ctl stats` (default 20s).
	StartTimeout time.Duration
	// CtlTimeout bounds individual `tern ctl` commands (default 15s).
	CtlTimeout time.Duration
	// ReadyTimeout bounds waiting for `WaitReadyNeedle` (default 45s).
	ReadyTimeout time.Duration
	// WaitTurnsFn optionally implements `wait_turn` steps against the caller's mock LLM.
	WaitTurnsFn func(ctx context.Context, target int, timeout time.Duration) error
	// BaseEnv optionally supplies a pre-sanitized environment (e.g. sandbox.CleanEnv)
	// for `tern serve` and `tern ctl`, keeping HOME/XDG/API keys isolated.
	BaseEnv []string
	// ExtraEnv adds or overrides environment variables for `tern serve` and `tern ctl`.
	ExtraEnv map[string]string
}

// ShotRecord captures artifacts produced by a `shot` step.
type ShotRecord struct {
	Name       string
	PNGPath    string
	PNGSize    int64
	LayoutPath string
	Layout     *LayoutDoc
}

// StepResult captures the outcome of one executed spec.TernStep.
type StepResult struct {
	Name       string
	Action     string
	Passed     bool
	DurationMs int64
	Failures   []string
	Shot       *ShotRecord
}

// RunResult summarizes a full Tern scenario run.
type RunResult struct {
	Passed   bool
	Steps    []StepResult
	Shots    []ShotRecord
	Failures []string
	TSPPath  string
	ServeLog string
}

// Driver manages a single isolated `tern serve` process and executes `tern ctl` commands against it.
type Driver struct {
	cfg        DriverConfig
	ternBin    string
	controlEP  string
	configDir  string
	daemonSock string
	sockDir    string // short /tmp dir used when RootDir would exceed Unix SUN_LEN (104 bytes on macOS)
	serveLog   string

	mu         sync.Mutex
	cmd        *exec.Cmd
	waitDone   chan error
	serveLogF  *os.File
	started    bool
	closed     bool
	latestShot *ShotRecord
}

// FindTernBinary locates `tern` (either explicit override or via PATH).
func FindTernBinary(override string) (string, error) {
	if strings.TrimSpace(override) != "" {
		if _, err := os.Stat(override); err != nil {
			return "", fmt.Errorf("%w: %v", ErrTernNotFound, err)
		}
		return override, nil
	}
	p, err := exec.LookPath("tern")
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrTernNotFound, err)
	}
	return p, nil
}

// NewDriver constructs a Driver after resolving the `tern` executable and normalizing defaults.
func NewDriver(cfg DriverConfig) (*Driver, error) {
	ternBin, err := FindTernBinary(cfg.TernBin)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(cfg.RootDir) == "" {
		return nil, errors.New("tern driver: RootDir is required")
	}
	if strings.TrimSpace(cfg.OutDir) == "" {
		cfg.OutDir = filepath.Join(cfg.RootDir, "out")
	}
	if strings.TrimSpace(cfg.TSPPath) == "" {
		cfg.TSPPath = filepath.Join(cfg.OutDir, "tsp.jsonl")
	}
	if cfg.Theme == "" {
		cfg.Theme = "dark"
	}
	if cfg.Width <= 0 {
		cfg.Width = 1280
	}
	if cfg.Height <= 0 {
		cfg.Height = 800
	}
	if cfg.StartTimeout <= 0 {
		cfg.StartTimeout = 20 * time.Second
	}
	if cfg.CtlTimeout <= 0 {
		cfg.CtlTimeout = 15 * time.Second
	}
	if cfg.ReadyTimeout <= 0 {
		cfg.ReadyTimeout = 45 * time.Second
	}

	controlEP := filepath.Join(cfg.RootDir, "ctl.sock")
	daemonSock := filepath.Join(cfg.RootDir, "tern-d.sock")
	var sockDir string
	if runtime.GOOS == "windows" {
		controlEP = "127.0.0.1:0"
	} else if len(controlEP) >= 92 || len(daemonSock) >= 92 {
		// macOS sun_path is 104 bytes; allocate a short socket directory under /tmp.
		shortDir, mkErr := os.MkdirTemp("/tmp", "pt-")
		if mkErr != nil {
			shortDir, mkErr = os.MkdirTemp("", "pt-")
		}
		if mkErr != nil {
			return nil, fmt.Errorf("create short socket dir: %w", mkErr)
		}
		sockDir = shortDir
		controlEP = filepath.Join(sockDir, "c.sock")
		daemonSock = filepath.Join(sockDir, "d.sock")
	}

	return &Driver{
		cfg:        cfg,
		ternBin:    ternBin,
		controlEP:  controlEP,
		configDir:  filepath.Join(cfg.RootDir, "tern-cfg"),
		daemonSock: daemonSock,
		sockDir:    sockDir,
		serveLog:   filepath.Join(cfg.RootDir, "serve.log"),
	}, nil
}

// TSPPath returns the configured path to `tsp.jsonl`.
func (d *Driver) TSPPath() string {
	return d.cfg.TSPPath
}

// ControlEndpoint returns the control socket/endpoint passed to `tern serve --control`.
func (d *Driver) ControlEndpoint() string {
	return d.controlEP
}

// LatestShot returns the most recently captured shot record (if any).
func (d *Driver) LatestShot() *ShotRecord {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.latestShot
}

// Start launches isolated `tern serve`, seeds `TERN_CONFIG_DIR/settings.json` for the
// requested theme, waits until `tern ctl stats` succeeds, and applies viewport size,
// theme/appearance, and `ready`.
func (d *Driver) Start(ctx context.Context) error {
	d.mu.Lock()
	if d.started {
		d.mu.Unlock()
		return errors.New("tern driver already started")
	}
	d.started = true
	d.mu.Unlock()

	if err := os.MkdirAll(d.cfg.RootDir, 0o755); err != nil {
		return fmt.Errorf("create tern root dir: %w", err)
	}
	if err := os.MkdirAll(d.configDir, 0o755); err != nil {
		return fmt.Errorf("create tern config dir: %w", err)
	}
	if err := os.MkdirAll(d.cfg.OutDir, 0o755); err != nil {
		return fmt.Errorf("create tern out dir: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(d.cfg.TSPPath), 0o755); err != nil {
		return fmt.Errorf("create tsp parent dir: %w", err)
	}

	if runtime.GOOS != "windows" {
		_ = os.Remove(d.controlEP)
		_ = os.Remove(d.daemonSock)
	}

	if err := seedTernSettings(d.configDir, d.cfg.Theme); err != nil {
		return fmt.Errorf("seed tern settings.json: %w", err)
	}

	logFile, err := os.OpenFile(d.serveLog, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return fmt.Errorf("open tern serve log: %w", err)
	}

	serveCmd := exec.Command(d.ternBin, "serve", "--control", d.controlEP, "--out", d.cfg.OutDir)
	serveCmd.Env = d.isolatedEnv()
	serveCmd.Stdout = logFile
	serveCmd.Stderr = logFile
	serveCmd.WaitDelay = 5 * time.Second
	configureProcessGroup(serveCmd)

	if err := serveCmd.Start(); err != nil {
		_ = logFile.Close()
		return fmt.Errorf("start tern serve: %w", err)
	}

	waitDone := make(chan error, 1)
	go func() {
		waitDone <- serveCmd.Wait()
	}()

	d.mu.Lock()
	d.cmd = serveCmd
	d.waitDone = waitDone
	d.serveLogF = logFile
	d.mu.Unlock()

	if err := d.waitForServeReady(ctx); err != nil {
		_ = d.Close()
		return err
	}

	if _, err := d.Ctl(ctx, "size", strconv.Itoa(d.cfg.Width), strconv.Itoa(d.cfg.Height)); err != nil {
		_ = d.Close()
		return fmt.Errorf("tern ctl size %d %d: %w", d.cfg.Width, d.cfg.Height, err)
	}

	if d.cfg.Theme == "light" || d.cfg.Theme == "dark" {
		// Apply appearance (Tern's system light/dark setting) and also attempt `theme <dark|light>`
		// gracefully if supported by the Tern version/stub.
		if _, err := d.Ctl(ctx, "appearance", d.cfg.Theme); err != nil {
			if _, err2 := d.Ctl(ctx, "theme", d.cfg.Theme); err2 != nil {
				_ = d.Close()
				return fmt.Errorf("tern ctl set theme %q: appearance=%v; theme=%v", d.cfg.Theme, err, err2)
			}
		}
	}

	if _, err := d.Ctl(ctx, "ready"); err != nil {
		_ = d.Close()
		return fmt.Errorf("tern ctl ready: %w", err)
	}

	return nil
}

// LaunchScript runs a launch script inside the focused headless Tern pane using `tern ctl run`
// and waits until `waitReadyNeedle` (default `"omp.welcome"`) appears in `tsp.jsonl`.
func (d *Driver) LaunchScript(ctx context.Context, launchScript string, waitReadyNeedle string) error {
	if strings.TrimSpace(launchScript) == "" {
		return errors.New("tern launch script path is empty")
	}
	if strings.TrimSpace(waitReadyNeedle) == "" {
		waitReadyNeedle = "omp.welcome"
	}

	quoted := strconv.Quote(launchScript)
	if _, err := d.Ctl(ctx, "run", quoted); err != nil {
		return fmt.Errorf("tern ctl run %s: %w", quoted, err)
	}

	if err := d.WaitTSP(ctx, waitReadyNeedle, d.cfg.ReadyTimeout); err != nil {
		return fmt.Errorf("wait for ready needle %q in %s: %w", waitReadyNeedle, d.cfg.TSPPath, err)
	}
	return nil
}

// Ctl invokes `tern ctl --control <sock> <args...>` with an isolated environment and WaitDelay.
func (d *Driver) Ctl(ctx context.Context, args ...string) (string, error) {
	ctlCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		ctlCtx, cancel = context.WithTimeout(ctx, d.cfg.CtlTimeout)
		defer cancel()
	}

	fullArgs := make([]string, 0, len(args)+3)
	fullArgs = append(fullArgs, "ctl", "--control", d.controlEP)
	fullArgs = append(fullArgs, args...)

	cmd := exec.CommandContext(ctlCtx, d.ternBin, fullArgs...)
	cmd.Env = d.isolatedEnv()
	cmd.WaitDelay = 5 * time.Second

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	if err != nil {
		errMsg := strings.TrimSpace(stderr.String())
		if errMsg == "" {
			errMsg = strings.TrimSpace(stdout.String())
		}
		if errMsg != "" {
			return stdout.String(), fmt.Errorf("tern %s: %w (%s)", strings.Join(fullArgs, " "), err, errMsg)
		}
		return stdout.String(), fmt.Errorf("tern %s: %w", strings.Join(fullArgs, " "), err)
	}
	return stdout.String(), nil
}

// WaitTSP polls `tsp.jsonl` until `needle` appears or `timeout` / `ctx` expires.
// Uses os.Stat size gating to skip re-reading unchanged files and bytes.Contains
// to avoid allocating a string copy of the full wire log on every poll.
func (d *Driver) WaitTSP(ctx context.Context, needle string, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	needleBytes := []byte(needle)
	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(40 * time.Millisecond)
	defer ticker.Stop()

	var lastSize int64 = -1
	for {
		if st, err := os.Stat(d.cfg.TSPPath); err == nil && st.Size() != lastSize {
			lastSize = st.Size()
			content, rerr := os.ReadFile(d.cfg.TSPPath)
			if rerr == nil && bytes.Contains(content, needleBytes) {
				return nil
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out after %s waiting for %q in %s", timeout, needle, d.cfg.TSPPath)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// ExecuteSteps executes a sequence of spec.TernStep actions against the live Tern session.
func (d *Driver) ExecuteSteps(ctx context.Context, steps []spec.TernStep) RunResult {
	res := RunResult{
		Passed:   true,
		Steps:    make([]StepResult, 0, len(steps)),
		TSPPath:  d.cfg.TSPPath,
		ServeLog: d.serveLog,
	}

	for i, step := range steps {
		sr := d.executeOneStep(ctx, i, step)
		res.Steps = append(res.Steps, sr)
		if sr.Shot != nil {
			res.Shots = append(res.Shots, *sr.Shot)
		}
		if !sr.Passed {
			res.Passed = false
			for _, f := range sr.Failures {
				stepName := step.Name
				if stepName == "" {
					stepName = fmt.Sprintf("step[%d](%s)", i, step.Action)
				}
				res.Failures = append(res.Failures, fmt.Sprintf("%s: %s", stepName, f))
			}
		}
	}
	return res
}

func (d *Driver) executeOneStep(ctx context.Context, idx int, step spec.TernStep) StepResult {
	start := time.Now()
	name := step.Name
	if name == "" {
		name = fmt.Sprintf("step-%d-%s", idx, step.Action)
	}
	sr := StepResult{
		Name:   name,
		Action: step.Action,
		Passed: true,
	}

	fail := func(msg string) StepResult {
		sr.Passed = false
		sr.Failures = append(sr.Failures, msg)
		sr.DurationMs = time.Since(start).Milliseconds()
		return sr
	}

	switch step.Action {
	case "sleep":
		ms := step.Ms
		if ms < 0 {
			ms = 0
		}
		timer := time.NewTimer(time.Duration(ms) * time.Millisecond)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return fail(fmt.Sprintf("sleep interrupted: %v", ctx.Err()))
		case <-timer.C:
		}

	case "type":
		if _, err := d.Ctl(ctx, "type", strconv.Quote(step.Text)); err != nil {
			return fail(err.Error())
		}

	case "key":
		if strings.TrimSpace(step.Text) == "" {
			return fail("key step requires non-empty text")
		}
		if _, err := d.Ctl(ctx, "key", step.Text); err != nil {
			return fail(err.Error())
		}

	case "click":
		target := strings.TrimSpace(step.Text)
		if target == "" {
			return fail("click step requires selector or coordinates in text")
		}
		// Allow either CSS selector (e.g. ".sf-button") or "X Y" coordinates.
		fields := strings.Fields(target)
		var args []string
		if len(fields) >= 2 && isNumericToken(fields[0]) && isNumericToken(fields[1]) {
			args = append([]string{"click"}, fields...)
		} else {
			args = []string{"click", target}
		}
		if _, err := d.Ctl(ctx, args...); err != nil {
			return fail(err.Error())
		}

	case "shot":
		shotName := strings.TrimSpace(step.Text)
		if shotName == "" {
			shotName = name
		}
		rec, err := d.captureShot(ctx, shotName)
		if err != nil {
			return fail(err.Error())
		}
		sr.Shot = rec
		d.mu.Lock()
		d.latestShot = rec
		d.mu.Unlock()
		// If inline layout checks are attached to the shot step, run them immediately.
		if len(step.LayoutChecks) > 0 {
			if errs := EvaluateLayoutAssertions(rec.Layout, step.LayoutChecks); len(errs) > 0 {
				sr.Passed = false
				sr.Failures = append(sr.Failures, errs...)
			}
		}

	case "wait_tsp":
		if step.Text == "" {
			return fail("wait_tsp step requires non-empty text needle")
		}
		timeout := 15 * time.Second
		if step.Ms > 0 {
			timeout = time.Duration(step.Ms) * time.Millisecond
		}
		if err := d.WaitTSP(ctx, step.Text, timeout); err != nil {
			return fail(err.Error())
		}

	case "wait_turn":
		if d.cfg.WaitTurnsFn == nil {
			return fail("wait_turn requested, but WaitTurnsFn hook is not configured")
		}
		timeout := 20 * time.Second
		if step.Ms > 0 {
			timeout = time.Duration(step.Ms) * time.Millisecond
		}
		if err := d.cfg.WaitTurnsFn(ctx, step.TurnTarget, timeout); err != nil {
			return fail(fmt.Sprintf("wait_turn(%d): %v", step.TurnTarget, err))
		}

	case "assert_layout":
		latest := d.LatestShot()
		if latest == nil || latest.Layout == nil {
			return fail("assert_layout requires a preceding shot step with parsed layout.json")
		}
		if errs := EvaluateLayoutAssertions(latest.Layout, step.LayoutChecks); len(errs) > 0 {
			sr.Passed = false
			sr.Failures = append(sr.Failures, errs...)
		}

	case "assert_tsp":
		raw, err := os.ReadFile(d.cfg.TSPPath)
		if err != nil {
			return fail(fmt.Sprintf("read tsp log %s: %v", d.cfg.TSPPath, err))
		}
		tspText := string(raw)
		if errs := CheckTSPSubstrings(tspText, step.TspContains, step.TspNotContains); len(errs) > 0 {
			sr.Passed = false
			sr.Failures = append(sr.Failures, errs...)
		}
		if step.RequireZeroStylesheetErrors {
			if sheetErrs := FindStylesheetErrors(tspText); len(sheetErrs) > 0 {
				sr.Passed = false
				for _, se := range sheetErrs {
					sr.Failures = append(sr.Failures, "stylesheet error: "+se)
				}
			}
		}

	default:
		return fail(fmt.Sprintf("unsupported tern step action %q", step.Action))
	}

	sr.DurationMs = time.Since(start).Milliseconds()
	return sr
}

var pngMagic = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}

func (d *Driver) captureShot(ctx context.Context, shotName string) (*ShotRecord, error) {
	if _, err := d.Ctl(ctx, "shot", shotName); err != nil {
		return nil, fmt.Errorf("tern ctl shot %q: %w", shotName, err)
	}

	pngPath, layoutPath := d.resolveShotPaths(shotName)
	info, err := os.Stat(pngPath)
	if err != nil {
		return nil, fmt.Errorf("shot %q png missing at %s: %w", shotName, pngPath, err)
	}
	if info.Size() < int64(len(pngMagic)) {
		return nil, fmt.Errorf("shot %q png at %s is empty/truncated (%d bytes)", shotName, pngPath, info.Size())
	}
	hdr, err := readFilePrefix(pngPath, len(pngMagic))
	if err != nil {
		return nil, fmt.Errorf("shot %q read png header %s: %w", shotName, pngPath, err)
	}
	if !bytes.Equal(hdr, pngMagic) {
		return nil, fmt.Errorf("shot %q file %s is not a valid PNG", shotName, pngPath)
	}

	layoutDoc, err := ReadLayoutFile(layoutPath)
	if err != nil {
		return nil, fmt.Errorf("shot %q layout parse failed: %w", shotName, err)
	}

	return &ShotRecord{
		Name:       shotName,
		PNGPath:    pngPath,
		PNGSize:    info.Size(),
		LayoutPath: layoutPath,
		Layout:     layoutDoc,
	}, nil
}

func (d *Driver) resolveShotPaths(shotName string) (string, string) {
	// `tern serve --out <outDir>` writes shots under `<outDir>/serve/<name>.{png,layout.json}`.
	servePNG := filepath.Join(d.cfg.OutDir, "serve", shotName+".png")
	serveLayout := filepath.Join(d.cfg.OutDir, "serve", shotName+".layout.json")
	if _, err := os.Stat(servePNG); err == nil {
		return servePNG, serveLayout
	}
	flatPNG := filepath.Join(d.cfg.OutDir, shotName+".png")
	flatLayout := filepath.Join(d.cfg.OutDir, shotName+".layout.json")
	if _, err := os.Stat(flatPNG); err == nil {
		return flatPNG, flatLayout
	}
	return servePNG, serveLayout
}

func readFilePrefix(path string, n int) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf := make([]byte, n)
	readN, err := f.Read(buf)
	if err != nil {
		return nil, err
	}
	return buf[:readN], nil
}

// Close stops the running `tern serve` cleanly via `tern ctl quit`, falling back to
// process-group termination if it does not exit promptly.
func (d *Driver) Close() error {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil
	}
	d.closed = true
	cmd := d.cmd
	waitDone := d.waitDone
	logF := d.serveLogF
	d.mu.Unlock()

	if cmd != nil && cmd.Process != nil {
		quitCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_, _ = d.Ctl(quitCtx, "quit")
		cancel()

		select {
		case <-waitDone:
		case <-time.After(4 * time.Second):
			killProcessGroup(cmd)
			select {
			case <-waitDone:
			case <-time.After(3 * time.Second):
			}
		}
	}

	if logF != nil {
		_ = logF.Close()
	}
	if runtime.GOOS != "windows" {
		_ = os.Remove(d.controlEP)
		_ = os.Remove(d.daemonSock)
		if d.sockDir != "" {
			_ = os.RemoveAll(d.sockDir)
		}
	}
	return nil
}

func (d *Driver) waitForServeReady(ctx context.Context) error {
	deadline := time.Now().Add(d.cfg.StartTimeout)
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case err := <-d.waitDone:
			// Put the exit error back so Close() doesn't block waiting on waitDone.
			d.waitDone <- err
			logBytes, _ := os.ReadFile(d.serveLog)
			return fmt.Errorf("tern serve exited prematurely (%v): %s", err, strings.TrimSpace(string(logBytes)))
		default:
		}

		probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		_, err := d.Ctl(probeCtx, "stats")
		cancel()
		if err == nil {
			return nil
		}

		if time.Now().After(deadline) {
			logBytes, _ := os.ReadFile(d.serveLog)
			return fmt.Errorf("timed out after %s waiting for tern serve on %s (last err: %v; log: %s)",
				d.cfg.StartTimeout, d.controlEP, err, strings.TrimSpace(string(logBytes)))
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (d *Driver) isolatedEnv() []string {
	stripPrefixes := []string{
		"TERN_", "TERM_PROGRAM", "TMUX", "STY", "ZELLIJ",
	}
	envMap := make(map[string]string)
	source := d.cfg.BaseEnv
	if len(source) == 0 {
		source = os.Environ()
	}
	for _, kv := range source {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		skip := false
		for _, p := range stripPrefixes {
			if strings.HasPrefix(k, p) {
				skip = true
				break
			}
		}
		if !skip {
			envMap[k] = v
		}
	}
	envMap["TERN_CONFIG_DIR"] = d.configDir
	envMap["TERN_DAEMON_SOCKET"] = d.daemonSock
	envMap["TERN_TSP_RECORD"] = d.cfg.TSPPath
	for k, v := range d.cfg.ExtraEnv {
		envMap[k] = v
	}
	out := make([]string, 0, len(envMap))
	for k, v := range envMap {
		out = append(out, k+"="+v)
	}
	return out
}

func seedTernSettings(configDir, theme string) error {
	if theme != "light" && theme != "dark" {
		theme = "dark"
	}
	payload := map[string]any{
		"appearance": theme,
		"theme":      theme,
	}
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(configDir, "settings.json"), raw, 0o644)
}

func isNumericToken(s string) bool {
	_, err := strconv.ParseFloat(s, 64)
	return err == nil
}
