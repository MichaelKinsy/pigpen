package runner

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/MichaelKinsy/pigpen/pig-porter/internal/spec"
)

// RunDropIn verifies a read-only upstream coexistence contract (`~/.omp`, `~/.hermes`,
// `~/.copilot`, `~/.codex`, `~/.claude`, etc.).
// Every seeded UpstreamFile is SHA256-hashed before launch and re-verified after execution;
// any modification, deletion, or newly created mismatch fails the contract immediately.
func RunDropIn(ctx context.Context, binary string, suite *spec.Suite, contract spec.DropInContract, deps RunnerDeps) CaseResult {
	return runDropInWithBaseDir(ctx, "", false, binary, suite, contract, deps)
}

func runDropInWithBaseDir(ctx context.Context, baseDir string, keep bool, binary string, suite *spec.Suite, contract spec.DropInContract, deps RunnerDeps) CaseResult {
	start := time.Now()
	res := CaseResult{
		ID:          contract.ID,
		Kind:        "dropin",
		Description: contract.Description,
		Status:      StatusPass,
	}

	fail := func(msg string) CaseResult {
		res.Status = StatusFail
		res.Failures = append(res.Failures, msg)
		res.DurationMs = time.Since(start).Milliseconds()
		return res
	}

	if deps.NewSandbox == nil || deps.NewMockLLM == nil {
		return fail("runner deps incomplete: NewSandbox and NewMockLLM are required")
	}

	rootBase := baseDir
	ownsTemp := false
	if rootBase == "" {
		var err error
		rootBase, err = os.MkdirTemp("", "porter-dropin-*")
		if err != nil {
			return fail(fmt.Sprintf("create temp dir: %v", err))
		}
		ownsTemp = true
	}

	sb, err := deps.NewSandbox(rootBase, "dropin-"+contract.ID)
	if err != nil {
		if ownsTemp && !keep {
			_ = os.RemoveAll(rootBase)
		}
		return fail(fmt.Sprintf("create sandbox: %v", err))
	}
	res.SandboxDir = sb.WorkDir()
	defer func() {
		_ = sb.Close()
		if ownsTemp && !keep {
			_ = os.RemoveAll(rootBase)
		}
	}()

	protocol := "openai"
	model := spec.ModelSpec{}.Defaults()
	if suite != nil {
		if suite.Protocol != "" {
			protocol = suite.Protocol
		}
		model = suite.Model.Defaults()
	}

	marker := fmt.Sprintf("[PORTER_DROPIN_%s]", contract.ID)
	llm, err := deps.NewMockLLM(MockLLMConfig{
		Protocol:     protocol,
		Model:        model,
		ParentMarker: marker,
		Turns:        contract.Turns,
	})
	if err != nil {
		return fail(fmt.Sprintf("start mock LLM: %v", err))
	}
	defer func() { _ = llm.Close() }()

	trust := true
	if contract.TrustWorkspace != nil {
		trust = *contract.TrustWorkspace
	}

	if err := sb.WriteModelsAndConfig(llm.BaseURL(protocol), protocol, model, trust); err != nil {
		return fail(fmt.Sprintf("write models/config: %v", err))
	}

	// 1. Seed UpstreamFiles relative to sandbox HOME and record pre-launch SHA256 of EVERY file.
	expandedUpstream := expandTemplateMap(contract.UpstreamFiles, sb)
	if len(expandedUpstream) > 0 {
		if err := sb.SeedFiles(sb.HomeDir(), expandedUpstream); err != nil {
			return fail(fmt.Sprintf("seed upstreamFiles: %v", err))
		}
	}

	allowModified := make(map[string]bool, len(contract.AllowModifiedFiles))
	for _, rel := range contract.AllowModifiedFiles {
		norm := filepath.ToSlash(filepath.Clean(expandTemplateString(rel, sb)))
		if norm != "" && norm != "." {
			allowModified[norm] = true
		}
	}
	expectAppend := make(map[string]bool, len(contract.ExpectAppendOnly))
	for _, rel := range contract.ExpectAppendOnly {
		norm := filepath.ToSlash(filepath.Clean(expandTemplateString(rel, sb)))
		if norm != "" && norm != "." {
			expectAppend[norm] = true
		}
	}
	allowNew := make(map[string]bool, len(contract.AllowNewFiles))
	for _, rel := range contract.AllowNewFiles {
		norm := filepath.ToSlash(filepath.Clean(expandTemplateString(rel, sb)))
		if norm != "" && norm != "." {
			allowNew[norm] = true
		}
	}

	beforeHashes := make(map[string]string, len(expandedUpstream))
	beforeBytes := make(map[string][]byte, len(expectAppend))
	upstreamPaths := sortedMapKeys(expandedUpstream)
	seededUpstreamSet := make(map[string]bool, len(upstreamPaths))
	seededUpstreamRoots := make(map[string]bool)
	for _, rel := range upstreamPaths {
		normRel := filepath.ToSlash(filepath.Clean(rel))
		seededUpstreamSet[normRel] = true
		if idx := strings.IndexByte(normRel, '/'); idx > 0 {
			seededUpstreamRoots[normRel[:idx]] = true
		}
		full := filepath.Join(sb.HomeDir(), filepath.FromSlash(rel))
		raw, err := os.ReadFile(full)
		if err != nil {
			return fail(fmt.Sprintf("read upstream file %q before launch: %v", rel, err))
		}
		sum := sha256.Sum256(raw)
		beforeHashes[rel] = hex.EncodeToString(sum[:])
		if expectAppend[normRel] {
			beforeBytes[normRel] = raw
		}
	}
	for rel := range expectAppend {
		if _, ok := beforeBytes[rel]; ok {
			continue
		}
		full := filepath.Join(sb.HomeDir(), filepath.FromSlash(rel))
		raw, err := os.ReadFile(full)
		if err != nil {
			return fail(fmt.Sprintf("read expectAppendOnly file %q before launch: %v", rel, err))
		}
		beforeBytes[rel] = raw
	}
	// 2. Seed PigFiles (supporting `{{AGENT_DIR}}/...` prefix for agent-dir files, else relative to HOME).
	if len(contract.PigFiles) > 0 {
		homePig := make(map[string]string)
		agentPig := make(map[string]string)
		for rawRel, rawContent := range contract.PigFiles {
			content := expandTemplateString(rawContent, sb)
			if trimmed, ok := strings.CutPrefix(rawRel, "{{AGENT_DIR}}/"); ok {
				agentPig[expandTemplateString(trimmed, sb)] = content
			} else if trimmed, ok := strings.CutPrefix(rawRel, "{{AGENT_DIR}}\\"); ok {
				agentPig[expandTemplateString(trimmed, sb)] = content
			} else {
				homePig[expandTemplateString(rawRel, sb)] = content
			}
		}
		if len(homePig) > 0 {
			if err := sb.SeedFiles(sb.HomeDir(), homePig); err != nil {
				return fail(fmt.Sprintf("seed pigFiles (home): %v", err))
			}
		}
		if len(agentPig) > 0 {
			if err := sb.SeedFiles(sb.AgentDir(), agentPig); err != nil {
				return fail(fmt.Sprintf("seed pigFiles (agent): %v", err))
			}
		}
	}

	// 3. Seed WorkspaceFiles.
	if len(contract.WorkspaceFiles) > 0 {
		if err := sb.SeedFiles(sb.WorkDir(), expandTemplateMap(contract.WorkspaceFiles, sb)); err != nil {
			return fail(fmt.Sprintf("seed workspaceFiles: %v", err))
		}
	}

	// 4. Execute Piglet binary in `-p --mode json` against loopback MockLLM + RefusingProxy.
	prompt := strings.TrimSpace(contract.Prompt)
	if prompt == "" {
		prompt = marker + " Verify drop-in coexistence."
	} else if !strings.Contains(prompt, marker) {
		prompt = marker + " " + prompt
	}
	args := buildPrintArgs(model, contract.ExtraArgs, prompt)
	env := sb.CleanEnv(contract.Env)

	cmdRes, runErr := sb.RunCmd(ctx, binary, args, env, 60*time.Second)
	res.ExitCode = cmdRes.ExitCode
	res.LeakedPIDs = append([]int(nil), cmdRes.LeakedPIDs...)
	res.NetAttempts = append([]NetAttempt(nil), sb.NetAttempts()...)

	// 5. Verify upstream files AFTER launch:
	// - ExpectAppendOnly files MUST preserve exact pre-run bytes as a prefix AND be strictly longer.
	// - AllowModifiedFiles may change freely.
	// - All other seeded UpstreamFiles MUST stay byte-identical (SHA256 match).
	for _, rel := range upstreamPaths {
		normRel := filepath.ToSlash(filepath.Clean(rel))
		if expectAppend[normRel] || allowModified[normRel] {
			continue
		}
		full := filepath.Join(sb.HomeDir(), filepath.FromSlash(rel))
		afterDigest, err := sha256File(full)
		if err != nil {
			res.Failures = append(res.Failures, fmt.Sprintf(
				"upstream read-only violation: %q unreadable/deleted after launch (%v)", rel, err,
			))
			continue
		}
		if afterDigest != beforeHashes[rel] {
			res.Failures = append(res.Failures, fmt.Sprintf(
				"upstream read-only violation: %q was mutated (sha256 before=%s after=%s)",
				rel, beforeHashes[rel], afterDigest,
			))
		}
	}

	// 5b. Verify ExpectAppendOnly files preserved exact prefix bytes and strictly grew.
	appendKeys := make([]string, 0, len(expectAppend))
	for rel := range expectAppend {
		appendKeys = append(appendKeys, rel)
	}
	sort.Strings(appendKeys)
	for _, rel := range appendKeys {
		full := filepath.Join(sb.HomeDir(), filepath.FromSlash(rel))
		afterRaw, err := os.ReadFile(full)
		if err != nil {
			res.Failures = append(res.Failures, fmt.Sprintf(
				"expectAppendOnly violation: %q unreadable/deleted after launch (%v)", rel, err,
			))
			continue
		}
		pre := beforeBytes[rel]
		if !bytes.HasPrefix(afterRaw, pre) {
			res.Failures = append(res.Failures, fmt.Sprintf(
				"expectAppendOnly violation: %q pre-run prefix (%d bytes) was rewritten or truncated (post-run %d bytes)",
				rel, len(pre), len(afterRaw),
			))
			continue
		}
		if len(afterRaw) <= len(pre) {
			res.Failures = append(res.Failures, fmt.Sprintf(
				"expectAppendOnly violation: %q was not appended to (before=%d bytes, after=%d bytes)",
				rel, len(pre), len(afterRaw),
			))
		}
	}

	// 5c. Detect unexpected newly created files inside seeded upstream directories.
	if len(seededUpstreamRoots) > 0 {
		rootNames := make([]string, 0, len(seededUpstreamRoots))
		for r := range seededUpstreamRoots {
			rootNames = append(rootNames, r)
		}
		sort.Strings(rootNames)
		for _, rootName := range rootNames {
			dirPath := filepath.Join(sb.HomeDir(), filepath.FromSlash(rootName))
			_ = filepath.WalkDir(dirPath, func(p string, d fs.DirEntry, walkErr error) error {
				if walkErr != nil || d.IsDir() {
					return nil
				}
				rel, err := filepath.Rel(sb.HomeDir(), p)
				if err != nil {
					return nil
				}
				normRel := filepath.ToSlash(filepath.Clean(rel))
				if seededUpstreamSet[normRel] || allowNew[normRel] || expectAppend[normRel] || allowModified[normRel] {
					return nil
				}
				res.Failures = append(res.Failures, fmt.Sprintf(
					"upstream pollution violation: unexpected newly created file %q inside seeded directory %q",
					normRel, rootName,
				))
				return nil
			})
		}
	}
	if runErr != nil {
		res.Failures = append(res.Failures, fmt.Sprintf("execute binary: %v", runErr))
	}
	if cmdRes.TimedOut {
		res.Failures = append(res.Failures, "command timed out after 60s")
	}

	events := ParseAgentJSONEvents(cmdRes.Stdout)
	reqs := llm.Snapshot()
	res.Failures = append(res.Failures, evaluateExpect(contract.Expect, cmdRes, events, reqs, res.NetAttempts, sb)...)

	if len(res.Failures) > 0 {
		res.Status = StatusFail
	}
	res.DurationMs = time.Since(start).Milliseconds()
	return res
}

func sha256File(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}
