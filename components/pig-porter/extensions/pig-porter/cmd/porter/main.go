// Command porter is the standalone single-binary CLI for pig-porter.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	porter "github.com/MichaelKinsy/pigpen/pig-porter"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		printUsage()
		return 0
	}
	switch args[0] {
	case "verify":
		return cmdVerify(args[1:])
	case "allowlist-check":
		return cmdAllowlistCheck(args[1:])
	case "pin":
		return cmdPin(args[1:])
	case "refs":
		return cmdRefs(args[1:])
	case "diff-upstream":
		return cmdDiffUpstream(args[1:])
	case "portmap":
		return cmdPortMap(args[1:])
	default:
		fmt.Fprintf(os.Stderr, "porter: unknown subcommand %q\n\n", args[0])
		printUsage()
		return 2
	}
}

func printUsage() {
	fmt.Fprintln(os.Stderr, `porter — multi-agent Piglet porting & parity verification CLI

Usage:
  porter verify          --suite FILE [--bin EXE] [--only FILTERS] [--skip-tern] [--keep] [--repo DIR] [--tern-bin EXE] [--format md|json]
  porter allowlist-check --file FILE [--repo DIR] [--host-src DIR]
  porter pin             --name NAME --version VER --src EXE [--cache-dir DIR] [--version-arg ARG]
  porter refs            [--cache-dir DIR]
  porter diff-upstream   --old EXE --new EXE [--timeout 15s]
  porter portmap         --file FILE [--suite SUITE] [--repo DIR] [--format md|json|parity] [--write-parity FILE] [--update-baseline]`)
}

func cmdVerify(args []string) int {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	suitePath := fs.String("suite", "", "path to pig-porter JSON suite")
	binPath := fs.String("bin", "", "path to compiled Piglet binary (default $PORTER_BIN or suite.binary)")
	only := fs.String("only", "", "comma-separated case filter (id or kind/id)")
	skipTern := fs.Bool("skip-tern", false, "skip interactive Tern visual/DOM suites")
	skipPTY := fs.Bool("skip-pty", false, "skip interactive PTY+VT100 cell-grid suites")
	skipDiff := fs.Bool("skip-diff", false, "skip dual-lane upstream-vs-port diff suites")
	keep := fs.Bool("keep", false, "preserve temporary sandbox directories on disk")
	jobs := fs.Int("jobs", 0, "parallel case concurrency (0 = auto, 1 = sequential)")
	repoRoot := fs.String("repo", "", "repository root for allowlist ref checks")
	ternBin := fs.String("tern-bin", "", "optional path to tern executable")
	format := fs.String("format", "md", "output format: md or json")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*suitePath) == "" {
		fmt.Fprintln(os.Stderr, "porter verify: --suite is required")
		return 2
	}
	var onlyList []string
	if strings.TrimSpace(*only) != "" {
		for _, part := range strings.Split(*only, ",") {
			if s := strings.TrimSpace(part); s != "" {
				onlyList = append(onlyList, s)
			}
		}
	}
	rep, err := porter.VerifySuite(context.Background(), *suitePath, porter.RunOptions{
		Binary:   *binPath,
		Only:     onlyList,
		SkipTern: *skipTern,
		SkipPTY:  *skipPTY,
		SkipDiff: *skipDiff,
		Keep:     *keep,
		Jobs:     *jobs,
		RepoRoot: *repoRoot,
	}, *ternBin)
	if err != nil {
		fmt.Fprintf(os.Stderr, "porter verify: %v\n", err)
		return 1
	}
	if *format == "json" {
		raw, err := rep.FormatJSON()
		if err != nil {
			fmt.Fprintf(os.Stderr, "porter verify: marshal report: %v\n", err)
			return 1
		}
		fmt.Println(string(raw))
	} else {
		fmt.Print(rep.FormatMarkdown())
	}
	if !rep.OK() {
		return 1
	}
	return 0
}

func cmdAllowlistCheck(args []string) int {
	fs := flag.NewFlagSet("allowlist-check", flag.ContinueOnError)
	file := fs.String("file", "", "path to allowlist JSON file")
	repo := fs.String("repo", ".", "repository root for refFile resolution")
	hostSrc := fs.String("host-src", "", "optional PiG host checkout for 'PiG <path>' citations")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*file) == "" {
		fmt.Fprintln(os.Stderr, "porter allowlist-check: --file is required")
		return 2
	}
	count, viols, err := porter.CheckAllowlist(*file, *repo, *hostSrc)
	if err != nil {
		fmt.Fprintf(os.Stderr, "porter allowlist-check: %v\n", err)
		return 1
	}
	if len(viols) > 0 {
		fmt.Fprintf(os.Stderr, "FAIL: %d citation violation(s):\n", len(viols))
		for _, v := range viols {
			fmt.Fprintf(os.Stderr, "  - %s\n", v.String())
		}
		return 1
	}
	fmt.Printf("PASS: %d allowlist entries valid, 0 citation violations (%s)\n", count, *file)
	return 0
}

func cmdPin(args []string) int {
	fs := flag.NewFlagSet("pin", flag.ContinueOnError)
	name := fs.String("name", "", "upstream binary name")
	version := fs.String("version", "", "upstream version string")
	src := fs.String("src", "", "path to source executable")
	cacheDir := fs.String("cache-dir", "", "optional pin cache root")
	verArg := fs.String("version-arg", "--version", "arg to verify binary version output (empty disables check)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	var verCmd []string
	if strings.TrimSpace(*verArg) != "" {
		verCmd = strings.Fields(*verArg)
	}
	m, err := porter.PinRef(porter.PinOptions{
		CacheDir:   *cacheDir,
		Name:       *name,
		Version:    *version,
		SourcePath: *src,
		VersionCmd: verCmd,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "porter pin: %v\n", err)
		return 1
	}
	raw, _ := json.MarshalIndent(m, "", "  ")
	fmt.Println(string(raw))
	return 0
}

func cmdRefs(args []string) int {
	fs := flag.NewFlagSet("refs", flag.ContinueOnError)
	cacheDir := fs.String("cache-dir", "", "optional pin cache root")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	list, err := porter.ListRefs(*cacheDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "porter refs: %v\n", err)
		return 1
	}
	raw, _ := json.MarshalIndent(list, "", "  ")
	fmt.Println(string(raw))
	return 0
}

func cmdDiffUpstream(args []string) int {
	fs := flag.NewFlagSet("diff-upstream", flag.ContinueOnError)
	oldBin := fs.String("old", "", "older upstream binary")
	newBin := fs.String("new", "", "newer upstream binary")
	timeout := fs.Duration("timeout", 15*time.Second, "per-probe timeout")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *oldBin == "" || *newBin == "" {
		fmt.Fprintln(os.Stderr, "porter diff-upstream: --old and --new are required")
		return 2
	}
	diff, err := porter.DiffUpstream(*oldBin, *newBin, nil, *timeout)
	if err != nil {
		fmt.Fprintf(os.Stderr, "porter diff-upstream: %v\n", err)
		return 1
	}
	fmt.Print(diff.Summary())
	return 0
}

func cmdPortMap(args []string) int {
	fs := flag.NewFlagSet("portmap", flag.ContinueOnError)
	filePath := fs.String("file", "", "path to portmap.json")
	suitePath := fs.String("suite", "", "optional path to pig-porter suite JSON for declared proof-case checks")
	repoRoot := fs.String("repo", "", "repository root for Go AST symbol/test verification")
	format := fs.String("format", "md", "output format: md, json, or parity")
	writeParity := fs.String("write-parity", "", "optional path to write generated PARITY.md")
	updateBaseline := fs.Bool("update-baseline", false, "write current GAP IDs to portmap's gapBaselineFile")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*filePath) == "" {
		fmt.Fprintln(os.Stderr, "porter portmap: --file is required")
		return 2
	}
	rep, err := porter.CheckPortMap(*filePath, *suitePath, *repoRoot)
	if err != nil {
		fmt.Fprintf(os.Stderr, "porter portmap: %v\n", err)
		return 1
	}
	if *updateBaseline {
		basePath, err := porter.UpdatePortMapGapBaseline(*filePath, rep.Gaps)
		if err != nil {
			fmt.Fprintf(os.Stderr, "porter portmap --update-baseline: %v\n", err)
			return 1
		}
		fmt.Fprintf(os.Stderr, "porter portmap: updated gap baseline %s (%d gap(s))\n", basePath, len(rep.Gaps))
		rep, err = porter.CheckPortMap(*filePath, *suitePath, *repoRoot)
		if err != nil {
			fmt.Fprintf(os.Stderr, "porter portmap: %v\n", err)
			return 1
		}
	}
	if strings.TrimSpace(*writeParity) != "" {
		if err := os.WriteFile(*writeParity, []byte(rep.FormatParityDoc()), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "porter portmap --write-parity: %v\n", err)
			return 1
		}
	}
	switch strings.ToLower(*format) {
	case "json":
		js, err := rep.FormatJSON()
		if err != nil {
			fmt.Fprintf(os.Stderr, "porter portmap: %v\n", err)
			return 1
		}
		fmt.Print(js)
	case "parity":
		fmt.Print(rep.FormatParityDoc())
	default:
		fmt.Print(rep.FormatMarkdown())
	}
	if !rep.OK() {
		return 1
	}
	return 0
}
