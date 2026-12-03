package porter

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"

	"github.com/MichaelKinsy/pigpen/pig-porter/internal/allowlist"
	"github.com/MichaelKinsy/pigpen/pig-porter/internal/pin"
	"github.com/MichaelKinsy/pigpen/pig-porter/internal/runner"
)

// Extension registers pig-porter's verification and upstream-pinning tools
// inside PiG (fused or standalone).
func Extension() *sdk.Extension {
	e := sdk.New("pig-porter")

	e.Tool("porter_verify",
		"Run a declarative pig-porter verification suite (read-only upstream drop-in coexistence contracts, real-binary E2E scenarios over deterministic OpenAI/Anthropic mock LLM + refusing proxy, interactive Tern visual/DOM/keystroke checks, interactive PTY+VT100 cell-grid scenarios, dual-lane upstream-vs-port differential suites, and allowlist citation verification) against a compiled Piglet binary.",
		sdk.Schema{
			"type":     "object",
			"required": []any{"suite"},
			"properties": map[string]any{
				"suite":    map[string]any{"type": "string", "description": "Path to the pig-porter JSON suite file (e.g. suites/oh-my-pig.json, suites/pig-hermes.json)"},
				"bin":      map[string]any{"type": "string", "description": "Path to the compiled Piglet binary (defaults to PORTER_BIN or suite.binary)"},
				"only":     map[string]any{"type": "string", "description": "Optional comma-separated filter matching case IDs or kind/id (e.g. dropin/,pty/,diff/,tern/)"},
				"skipTern": map[string]any{"type": "boolean", "description": "Skip interactive Tern suites"},
				"skipPty":  map[string]any{"type": "boolean", "description": "Skip interactive PTY+VT100 suites"},
				"skipDiff": map[string]any{"type": "boolean", "description": "Skip dual-lane upstream-vs-port diff suites"},
				"keep":     map[string]any{"type": "boolean", "description": "Keep temporary sandbox directories on disk after run"},
				"jobs":     map[string]any{"type": "integer", "description": "Parallel case concurrency (0 = auto, 1 = sequential)"},
				"repoRoot": map[string]any{"type": "string", "description": "Repository root for resolving allowlist refFile citations"},
				"ternBin":  map[string]any{"type": "string", "description": "Optional path to tern executable"},
				"format":   map[string]any{"type": "string", "enum": []any{"markdown", "json"}, "description": "Output format (default markdown)"},
			},
		},
		func(ctx sdk.Context, params map[string]any) (any, error) {
			suitePath := resolvePath(ctx, strParam(params, "suite"))
			binPath := strParam(params, "bin")
			if binPath != "" {
				binPath = resolvePath(ctx, binPath)
			}
			repoRoot := strParam(params, "repoRoot")
			if repoRoot != "" {
				repoRoot = resolvePath(ctx, repoRoot)
			} else {
				repoRoot = ctx.Cwd()
			}
			var only []string
			if raw := strings.TrimSpace(strParam(params, "only")); raw != "" {
				for _, part := range strings.Split(raw, ",") {
					if s := strings.TrimSpace(part); s != "" {
						only = append(only, s)
					}
				}
			}
			opts := runner.RunOptions{
				Binary:   binPath,
				Only:     only,
				SkipTern: boolParam(params, "skipTern"),
				SkipPTY:  boolParam(params, "skipPty"),
				SkipDiff: boolParam(params, "skipDiff"),
				Keep:     boolParam(params, "keep"),
				Jobs:     intParam(params, "jobs"),
				RepoRoot: repoRoot,
			}
			// ctx.Signal() always returns a non-nil context (context.Background() when unattached to a run).
			rep, err := VerifySuite(ctx.Signal(), suitePath, opts, strParam(params, "ternBin"))
			if err != nil {
				return nil, err
			}
			if strParam(params, "format") == "json" {
				raw, jerr := rep.FormatJSON()
				if jerr != nil {
					return nil, jerr
				}
				return string(raw), nil
			}
			return rep.FormatMarkdown(), nil
		})

	e.Tool("porter_allowlist",
		"Validate a classified monotonic allowlist JSON file (strict ON_PURPOSE/HOST/LISTED/TIMING/PORT_EXTRA/UPSTREAM_ARTIFACT classes, RE2 regexes, and refFile + refTerms citations on disk).",
		sdk.Schema{
			"type":     "object",
			"required": []any{"file"},
			"properties": map[string]any{
				"file":        map[string]any{"type": "string", "description": "Path to allowlist JSON file"},
				"repoRoot":    map[string]any{"type": "string", "description": "Repository root for refFile citation checks (defaults to cwd)"},
				"hostSrcRoot": map[string]any{"type": "string", "description": "Optional PiG host source checkout for 'PiG <path>' citations"},
			},
		},
		func(ctx sdk.Context, params map[string]any) (any, error) {
			alPath := resolvePath(ctx, strParam(params, "file"))
			al, err := allowlist.Load(alPath)
			if err != nil {
				return nil, err
			}
			repoRoot := strParam(params, "repoRoot")
			if repoRoot != "" {
				repoRoot = resolvePath(ctx, repoRoot)
			} else {
				repoRoot = ctx.Cwd()
			}
			hostRoot := strParam(params, "hostSrcRoot")
			if hostRoot != "" {
				hostRoot = resolvePath(ctx, hostRoot)
			}
			var viols []allowlist.RefViolation
			if hostRoot != "" {
				viols = al.VerifyRefsWithRoots(repoRoot, hostRoot)
			} else {
				viols = al.VerifyRefs(repoRoot)
			}
			tr := allowlist.NewTracker(al)
			tr.SetViolations(viols)
			if len(viols) == 0 {
				return fmt.Sprintf("PASS: %d allowlist entries valid, 0 citation violations (%s)", len(al.Entries), alPath), nil
			}
			var b strings.Builder
			fmt.Fprintf(&b, "FAIL: %d citation violation(s) in %s:\n", len(viols), alPath)
			for _, v := range viols {
				fmt.Fprintf(&b, "- %s\n", v.String())
			}
			return b.String(), nil
		})

	e.Tool("porter_pin",
		"Manage pinned upstream reference binaries outside auto-updating caches (pin, resolve with SHA256 check, or list).",
		sdk.Schema{
			"type":     "object",
			"required": []any{"action"},
			"properties": map[string]any{
				"action":     map[string]any{"type": "string", "enum": []any{"pin", "resolve", "list"}},
				"name":       map[string]any{"type": "string", "description": "Upstream tool name (e.g. omp, hermes, codex, claude)"},
				"version":    map[string]any{"type": "string", "description": "Pinned upstream version string"},
				"src":        map[string]any{"type": "string", "description": "Source executable path (for action=pin)"},
				"cacheDir":   map[string]any{"type": "string", "description": "Optional pin cache directory override (default $PORTER_REF_DIR or ~/.local/share/pig-porter/refs)"},
				"versionCmd": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Optional args passed to binary to verify version output (e.g. [\"--version\"])"},
			},
		},
		func(ctx sdk.Context, params map[string]any) (any, error) {
			action := strParam(params, "action")
			cacheDir := strParam(params, "cacheDir")
			if cacheDir != "" {
				cacheDir = resolvePath(ctx, cacheDir)
			}
			switch action {
			case "pin":
				src := resolvePath(ctx, strParam(params, "src"))
				m, err := pin.Pin(pin.PinOptions{
					CacheDir:   cacheDir,
					Name:       strParam(params, "name"),
					Version:    strParam(params, "version"),
					SourcePath: src,
					VersionCmd: strSliceParam(params, "versionCmd"),
					Context:    ctx.Signal(),
				})
				if err != nil {
					return nil, err
				}
				raw, _ := json.MarshalIndent(m, "", "  ")
				return string(raw), nil
			case "resolve":
				m, err := pin.Resolve(cacheDir, strParam(params, "name"), strParam(params, "version"))
				if err != nil {
					return nil, err
				}
				raw, _ := json.MarshalIndent(m, "", "  ")
				return string(raw), nil
			case "list":
				list, err := pin.List(cacheDir)
				if err != nil {
					return nil, err
				}
				raw, _ := json.MarshalIndent(list, "", "  ")
				return string(raw), nil
			default:
				return nil, fmt.Errorf("unknown action %q (want pin, resolve, or list)", action)
			}
		})

	e.Tool("porter_diff_upstream",
		"Run deterministic CLI/help probes against two upstream binary versions and return unified line diffs.",
		sdk.Schema{
			"type":     "object",
			"required": []any{"oldBin", "newBin"},
			"properties": map[string]any{
				"oldBin": map[string]any{"type": "string", "description": "Path to older upstream binary"},
				"newBin": map[string]any{"type": "string", "description": "Path to newer upstream binary"},
				"probes": map[string]any{"type": "array", "items": map[string]any{"type": "array", "items": map[string]any{"type": "string"}}, "description": "Optional probe argument lists (defaults to [[\"--version\"], [\"--help\"]])"},
			},
		},
		func(ctx sdk.Context, params map[string]any) (any, error) {
			oldBin := resolvePath(ctx, strParam(params, "oldBin"))
			newBin := resolvePath(ctx, strParam(params, "newBin"))
			var probes [][]string
			if rawProbes, ok := params["probes"].([]any); ok && len(rawProbes) > 0 {
				for _, p := range rawProbes {
					if arr, ok := p.([]any); ok {
						var args []string
						for _, a := range arr {
							if s, ok := a.(string); ok {
								args = append(args, s)
							}
						}
						probes = append(probes, args)
					}
				}
			}
			diff, err := pin.DiffVersionsContext(ctx.Signal(), oldBin, newBin, probes, 15*time.Second)
			if err != nil {
				return nil, err
			}
			return diff.Summary(), nil
		})

	e.Tool("porter_portmap",
		"Verify a derived completeness portmap.json against its machine-extracted upstream inventory.json, Go AST symbols/tests, suite proof cases, and shrink-only gap baseline; optionally render PARITY.md or update the gap baseline.",
		sdk.Schema{
			"type":     "object",
			"required": []any{"file"},
			"properties": map[string]any{
				"file":            map[string]any{"type": "string", "description": "Path to portmap.json"},
				"suite":           map[string]any{"type": "string", "description": "Optional path to pig-porter suite JSON for declared proof-case validation"},
				"repo":            map[string]any{"type": "string", "description": "Optional repository root for Go AST symbol/test verification"},
				"format":          map[string]any{"type": "string", "enum": []any{"md", "json", "parity"}, "description": "Output format: md (default), json, or parity"},
				"write_parity":    map[string]any{"type": "string", "description": "Optional file path to write generated PARITY.md"},
				"update_baseline": map[string]any{"type": "boolean", "description": "If true, write current GAP IDs to the portmap's gapBaselineFile"},
			},
		},
		func(ctx sdk.Context, params map[string]any) (any, error) {
			file := resolvePath(ctx, strParam(params, "file"))
			if file == "" {
				return nil, fmt.Errorf("porter_portmap: file is required")
			}
			suitePath := resolvePath(ctx, strParam(params, "suite"))
			repoRoot := resolvePath(ctx, strParam(params, "repo"))
			if repoRoot == "" {
				repoRoot = ctx.Cwd()
			}
			rep, err := CheckPortMap(file, suitePath, repoRoot)
			if err != nil {
				return nil, err
			}
			if boolParam(params, "update_baseline") {
				if _, err := UpdatePortMapGapBaseline(file, rep.Gaps); err != nil {
					return nil, err
				}
				rep, err = CheckPortMap(file, suitePath, repoRoot)
				if err != nil {
					return nil, err
				}
			}
			if wp := resolvePath(ctx, strParam(params, "write_parity")); wp != "" {
				if err := os.WriteFile(wp, []byte(rep.FormatParityDoc()), 0o644); err != nil {
					return nil, err
				}
			}
			switch strings.ToLower(strParam(params, "format")) {
			case "json":
				return rep.FormatJSON()
			case "parity":
				return rep.FormatParityDoc(), nil
			default:
				return rep.FormatMarkdown(), nil
			}
		})

	e.Tool("porter_audit",
		"Run pig-porter's 14 compiler-grade Go AST invariant passes (FUSE001, TERM001-004, INPUT001-002, FS001, PROC001-002, PROMPT001, RPC001, TRUST001, NOCOLOR001) across a Piglet repository to catch P0/P1/P2 bugs mechanically before runtime.",
		sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"repo":       map[string]any{"type": "string", "description": "Repository root to audit (defaults to cwd)"},
				"include_p2": map[string]any{"type": "boolean", "description": "Include P2 findings (default true)"},
				"format":     map[string]any{"type": "string", "enum": []any{"markdown", "json"}, "description": "Output format (default markdown)"},
			},
		},
		func(ctx sdk.Context, params map[string]any) (any, error) {
			repo := resolvePath(ctx, strParam(params, "repo"))
			if repo == "" {
				repo = ctx.Cwd()
			}
			includeP2 := true
			if v, ok := params["include_p2"].(bool); ok {
				includeP2 = v
			}
			rep, err := AuditRepo(repo, LintOptions{IncludeP2: includeP2})
			if err != nil {
				return nil, err
			}
			if strings.ToLower(strParam(params, "format")) == "json" {
				raw, err := rep.FormatJSON()
				if err != nil {
					return nil, err
				}
				return string(raw), nil
			}
			return rep.FormatMarkdown(), nil
		})

	e.Tool("porter_extract",
		"Deterministically extract an upstream Pi extension or coding agent's surface inventory (tools, commands, shortcuts, events, flags, config, UI panels, themes, modules) into inventory.json and an optional starter portmap.json.",
		sdk.Schema{
			"type":     "object",
			"required": []any{"src"},
			"properties": map[string]any{
				"src":             map[string]any{"type": "string", "description": "Path to upstream repository or extension directory"},
				"name":            map[string]any{"type": "string", "description": "Optional upstream name override"},
				"version":         map[string]any{"type": "string", "description": "Optional upstream version override"},
				"repo_url":        map[string]any{"type": "string", "description": "Optional upstream repo URL override"},
				"commit":          map[string]any{"type": "string", "description": "Optional upstream 40-char commit SHA override"},
				"write_inventory": map[string]any{"type": "string", "description": "Optional path to write inventory.json"},
				"write_portmap":   map[string]any{"type": "string", "description": "Optional path to write starter portmap.json"},
				"agent":           map[string]any{"type": "string", "description": "Target Piglet agent name (for starter portmap.json)"},
			},
		},
		func(ctx sdk.Context, params map[string]any) (any, error) {
			src := resolvePath(ctx, strParam(params, "src"))
			if src == "" {
				return nil, fmt.Errorf("porter_extract: src is required")
			}
			inv, err := ExtractInventory(ExtractOptions{
				SrcDir:  src,
				Name:    strParam(params, "name"),
				Version: strParam(params, "version"),
				RepoURL: strParam(params, "repo_url"),
				Commit:  strParam(params, "commit"),
			})
			if err != nil {
				return nil, err
			}
			invJSON, err := json.MarshalIndent(inv, "", "  ")
			if err != nil {
				return nil, err
			}
			invPath := resolvePath(ctx, strParam(params, "write_inventory"))
			if invPath != "" {
				if err := os.WriteFile(invPath, append(invJSON, '\n'), 0o644); err != nil {
					return nil, err
				}
			}
			pmPath := resolvePath(ctx, strParam(params, "write_portmap"))
			if pmPath != "" {
				relInv := "inventory.json"
				if invPath != "" {
					if r, err := filepath.Rel(filepath.Dir(pmPath), invPath); err == nil {
						relInv = filepath.ToSlash(r)
					}
				}
				agent := strParam(params, "agent")
				if agent == "" {
					agent = inv.Upstream.Name
				}
				pm := GeneratePortMapSkeleton(inv, agent, relInv)
				pmJSON, err := json.MarshalIndent(pm, "", "  ")
				if err != nil {
					return nil, err
				}
				if err := os.WriteFile(pmPath, append(pmJSON, '\n'), 0o644); err != nil {
					return nil, err
				}
			}
			return string(invJSON), nil
		})

	return e
}

func resolvePath(ctx sdk.Context, p string) string {
	p = strings.TrimSpace(p)
	if p == "" || filepath.IsAbs(p) {
		return p
	}
	cwd := ctx.Cwd()
	if cwd == "" {
		return p
	}
	return filepath.Join(cwd, p)
}

func strParam(m map[string]any, key string) string {
	v, _ := m[key].(string)
	return strings.TrimSpace(v)
}

func boolParam(m map[string]any, key string) bool {
	v, _ := m[key].(bool)
	return v
}

func intParam(m map[string]any, key string) int {
	switch v := m[key].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	default:
		return 0
	}
}
func strSliceParam(m map[string]any, key string) []string {
	raw, ok := m[key].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}
