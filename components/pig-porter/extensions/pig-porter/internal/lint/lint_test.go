package lint

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", full, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", full, err)
		}
	}
}

func auditFixture(t *testing.T, files map[string]string, opts Options) *Report {
	t.Helper()
	dir := t.TempDir()
	writeFiles(t, dir, files)
	rep, err := Audit(dir, opts)
	if err != nil {
		t.Fatalf("Audit failed: %v", err)
	}
	return rep
}

func findRule(rep *Report, ruleID string) []Finding {
	var out []Finding
	for _, f := range rep.Findings {
		if f.RuleID == ruleID {
			out = append(out, f)
		}
	}
	return out
}

func TestPassFUSE001(t *testing.T) {
	buggy := auditFixture(t, map[string]string{
		"ext/bad.go": `package ext
import (
	"fmt"
	"log"
	"os"
)
func Run() {
	fmt.Println("hi")
	log.Printf("warn")
	_, _ = os.Stdout.Write([]byte("x"))
	_, _ = os.Stderr.Write([]byte("y"))
	os.Exit(1)
}
`,
	}, DefaultOptions())

	got := findRule(buggy, "FUSE001")
	if len(got) != 5 {
		t.Fatalf("expected 5 FUSE001 findings, got %d: %+v", len(got), got)
	}
	if buggy.OK() {
		t.Fatalf("expected OK() == false with P0 findings")
	}

	// Clean: main package, cmd/ package, and fmt.Fprintf/log.New in library package.
	clean := auditFixture(t, map[string]string{
		"cmd/tool/main.go": `package main
import (
	"fmt"
	"os"
)
func main() {
	fmt.Println("ok in main")
	os.Exit(0)
}
`,
		"ext/good.go": `package ext
import (
	"bytes"
	"fmt"
	"io"
	"log"
)
func Run(w io.Writer) string {
	logger := log.New(w, "", 0)
	logger.Println("ok")
	fmt.Fprintf(w, "ok")
	var buf bytes.Buffer
	fmt.Fprintln(&buf, "ok")
	return fmt.Sprintf("ok")
}
`,
	}, DefaultOptions())
	if got := findRule(clean, "FUSE001"); len(got) != 0 {
		t.Fatalf("expected 0 FUSE001 findings in clean fixture, got %+v", got)
	}
	if !clean.OK() {
		t.Fatalf("expected clean report OK() == true")
	}
}

func TestPassTERM001(t *testing.T) {
	buggy := auditFixture(t, map[string]string{
		"fe/frontend.go": `package fe
type Env struct {
	Getenv func(string) string
}
type UI struct{ rows int }
func (u *UI) Open(env Env) {
	u.rows = 24
	if env.Getenv == nil {
		u.rows = queryTermSize()
	}
}
func queryTermSize() int { return 40 }
`,
	}, DefaultOptions())

	got := findRule(buggy, "TERM001")
	if len(got) != 1 || got[0].Severity != SeverityP1 || got[0].Line != 8 {
		t.Fatalf("expected 1 TERM001 P1 finding at line 8, got %+v", got)
	}

	clean := auditFixture(t, map[string]string{
		"fe/frontend.go": `package fe
type Env struct {
	Getenv func(string) string
}
type UI struct{ rows int }
func (u *UI) Open(env Env) {
	u.rows = queryTermSize()
	if env.Getenv != nil {
		_ = env.Getenv("LINES")
	}
}
func queryTermSize() int { return 40 }
`,
	}, DefaultOptions())
	if got := findRule(clean, "TERM001"); len(got) != 0 {
		t.Fatalf("expected 0 TERM001 findings, got %+v", got)
	}
}

func TestPassTERM002(t *testing.T) {
	buggy := auditFixture(t, map[string]string{
		"ui/width.go": `package ui
func runeWidth(r rune) int {
	if r >= 0x1100 {
		return 2
	}
	return 1
}
`,
	}, DefaultOptions())

	got := findRule(buggy, "TERM002")
	if len(got) != 1 || got[0].Severity != SeverityP1 {
		t.Fatalf("expected 1 TERM002 finding, got %+v", got)
	}

	// Clean A: delegates to tui.VisibleWidth
	// Clean B: checks both unicode.Mn and BMP emoji 0x2600..0x27BF
	clean := auditFixture(t, map[string]string{
		"ui/width.go": `package ui
import "unicode"

type tuiHelper struct{}
func (tuiHelper) VisibleWidth(s string) int { return len(s) }
var tui tuiHelper

func cellWidth(r rune) int {
	return tui.VisibleWidth(string(r))
}

func charWidth(r rune) int {
	if unicode.Is(unicode.Mn, r) || r == 0x200D || r == 0xFE0F {
		return 0
	}
	if r >= 0x2600 && r <= 0x27BF {
		return 2
	}
	return 1
}
`,
	}, DefaultOptions())
	if got := findRule(clean, "TERM002"); len(got) != 0 {
		t.Fatalf("expected 0 TERM002 findings, got %+v", got)
	}
}

func TestPassTERM003(t *testing.T) {
	buggy := auditFixture(t, map[string]string{
		"fe/screen.go": `package fe
const enterAlt = "\x1b[?1049h"
`,
	}, DefaultOptions())

	got := findRule(buggy, "TERM003")
	if len(got) != 1 || got[0].Line != 2 {
		t.Fatalf("expected 1 TERM003 finding at line 2, got %+v", got)
	}

	clean := auditFixture(t, map[string]string{
		"fe/screen.go": `package fe
const enterAlt = "\x1b[?1049h\x1b[?7l"
const exitAlt = "\x1b[?7h\x1b[?1049l"
`,
	}, DefaultOptions())
	if got := findRule(clean, "TERM003"); len(got) != 0 {
		t.Fatalf("expected 0 TERM003 findings, got %+v", got)
	}
}

func TestPassTERM004(t *testing.T) {
	buggy := auditFixture(t, map[string]string{
		"fe/modal.go": `package fe
type Selector struct {
	Title   string
	Confirm string
}
func render(v any) string {
	switch m := v.(type) {
	case *fe.Selector:
		return m.Title
	}
	return ""
}
`,
	}, DefaultOptions())

	got := findRule(buggy, "TERM004")
	if len(got) != 1 || got[0].Line != 7 {
		t.Fatalf("expected 1 TERM004 finding at line 7, got %+v", got)
	}

	clean := auditFixture(t, map[string]string{
		"fe/modal.go": `package fe
type Selector struct {
	Title   string
	Confirm string
}
func render(v any) string {
	switch m := v.(type) {
	case *fe.Selector:
		if m.Confirm != "" {
			return m.Confirm
		}
		return m.Title
	}
	return ""
}
`,
	}, DefaultOptions())
	if got := findRule(clean, "TERM004"); len(got) != 0 {
		t.Fatalf("expected 0 TERM004 findings, got %+v", got)
	}
}

func TestPassINPUT001(t *testing.T) {
	buggy := auditFixture(t, map[string]string{
		"overlay/input.go": `package overlay
type Modal struct{}
func (m *Modal) HandleInput(data string) bool {
	if data == "\x1b" {
		return true
	}
	if data == "\x1b[A" {
		return true
	}
	return false
}
`,
	}, DefaultOptions())

	got := findRule(buggy, "INPUT001")
	if len(got) != 1 || got[0].Line != 4 {
		t.Fatalf("expected 1 INPUT001 finding at line 4, got %+v", got)
	}

	// Clean: imports extensions/sdk/tui
	clean := auditFixture(t, map[string]string{
		"overlay/input.go": `package overlay
import "github.com/MichaelKinsy/PiG/extensions/sdk/tui"

type Modal struct{}
func (m *Modal) HandleInput(data string) bool {
	if tui.MatchesKey(data, tui.KeyEscape) {
		return true
	}
	return false
}
`,
	}, DefaultOptions())
	if got := findRule(clean, "INPUT001"); len(got) != 0 {
		t.Fatalf("expected 0 INPUT001 findings, got %+v", got)
	}
}

func TestPassINPUT002(t *testing.T) {
	buggy := auditFixture(t, map[string]string{
		"fe/mouse.go": `package fe
import "strings"
func parseMouse(data string) bool {
	return strings.HasPrefix(data, "\x1b[<")
}
`,
	}, DefaultOptions())

	got := findRule(buggy, "INPUT002")
	if len(got) != 1 || got[0].Severity != SeverityP2 {
		t.Fatalf("expected 1 INPUT002 P2 finding, got %+v", got)
	}

	clean := auditFixture(t, map[string]string{
		"fe/mouse.go": `package fe
import "strings"
const enableMouse = "\x1b[?1000h\x1b[?1006h"
func parseMouse(data string) bool {
	return strings.HasPrefix(data, "\x1b[<")
}
`,
	}, DefaultOptions())
	if got := findRule(clean, "INPUT002"); len(got) != 0 {
		t.Fatalf("expected 0 INPUT002 findings, got %+v", got)
	}
}

func TestPassFS001(t *testing.T) {
	buggy := auditFixture(t, map[string]string{
		"store/save.go": `package store
import "os"

func saveAtomic(dst string, data []byte) error {
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}
`,
	}, DefaultOptions())

	got := findRule(buggy, "FS001")
	if len(got) != 2 {
		t.Fatalf("expected 2 FS001 findings (WriteFile 0o644 + Rename .tmp), got %d: %+v", len(got), got)
	}

	clean := auditFixture(t, map[string]string{
		"store/save.go": `package store
import (
	"os"
	"path/filepath"
)

func saveAtomic(dst string, data []byte) error {
	mode := os.FileMode(0o600)
	if info, err := os.Stat(dst); err == nil {
		mode = info.Mode().Perm()
	}
	f, err := os.CreateTemp(filepath.Dir(dst), ".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_ = f.Close()
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}
`,
	}, DefaultOptions())
	if got := findRule(clean, "FS001"); len(got) != 0 {
		t.Fatalf("expected 0 FS001 findings, got %+v", got)
	}
}

func TestPassPROC001(t *testing.T) {
	buggy := auditFixture(t, map[string]string{
		"ext/handler.go": `package ext
import "os/exec"

func RegisterCommand(name string, fn func()) {}

func setup() {
	RegisterCommand("check", func() {
		_ = exec.Command("ls").Run()
	})
}
`,
	}, DefaultOptions())

	got := findRule(buggy, "PROC001")
	if len(got) != 1 || got[0].Line != 8 {
		t.Fatalf("expected 1 PROC001 finding at line 8, got %+v", got)
	}

	clean := auditFixture(t, map[string]string{
		"ext/handler.go": `package ext
import (
	"context"
	"os/exec"
	"time"
)

func RegisterCommand(name string, fn func(context.Context)) {}

func setup() {
	RegisterCommand("check", func(ctx context.Context) {
		cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		_ = exec.CommandContext(cctx, "ls").Run()
	})
}
`,
	}, DefaultOptions())
	if got := findRule(clean, "PROC001"); len(got) != 0 {
		t.Fatalf("expected 0 PROC001 findings, got %+v", got)
	}
}

func TestPassPROC002(t *testing.T) {
	buggy := auditFixture(t, map[string]string{
		"ext/git.go": `package ext
import (
	"context"
	"os/exec"
)
func status(ctx context.Context) ([]byte, error) {
	return exec.CommandContext(ctx, "git", "status", "--porcelain").Output()
}
`,
	}, DefaultOptions())

	got := findRule(buggy, "PROC002")
	if len(got) != 1 || got[0].Severity != SeverityP2 {
		t.Fatalf("expected 1 PROC002 finding, got %+v", got)
	}

	clean := auditFixture(t, map[string]string{
		"ext/git.go": `package ext
import (
	"context"
	"os/exec"
)
func status(ctx context.Context) ([]byte, error) {
	return exec.CommandContext(ctx, "git", "--no-optional-locks", "status", "--porcelain").Output()
}
func diffWithEnv(ctx context.Context) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", "diff")
	cmd.Env = append(cmd.Env, "GIT_OPTIONAL_LOCKS=0")
	return cmd.Output()
}
`,
	}, DefaultOptions())
	if got := findRule(clean, "PROC002"); len(got) != 0 {
		t.Fatalf("expected 0 PROC002 findings, got %+v", got)
	}
}

func TestPassPROMPT001(t *testing.T) {
	buggy := auditFixture(t, map[string]string{
		"ext/prompt.go": `package ext
const EventBeforeAgentStart = "before_agent_start"
type API struct{}
func (API) On(ev string, fn func() map[string]any) {}

func initExt(api API) {
	api.On(EventBeforeAgentStart, func() map[string]any {
		return map[string]any{
			"systemPrompt": "replaced",
		}
	})
}
`,
	}, DefaultOptions())

	got := findRule(buggy, "PROMPT001")
	if len(got) != 1 || got[0].Severity != SeverityP2 {
		t.Fatalf("expected 1 PROMPT001 finding, got %+v", got)
	}

	clean := auditFixture(t, map[string]string{
		"ext/prompt.go": `package ext
const EventBeforeAgentStart = "before_agent_start"
type API struct{}
func (API) On(ev string, fn func() map[string]any) {}

func initExt(api API) {
	api.On(EventBeforeAgentStart, func() map[string]any {
		return map[string]any{
			"systemPromptOptions": map[string]any{"sections": []string{"extra"}},
		}
	})
}
`,
	}, DefaultOptions())
	if got := findRule(clean, "PROMPT001"); len(got) != 0 {
		t.Fatalf("expected 0 PROMPT001 findings, got %+v", got)
	}
}

func TestPassRPC001(t *testing.T) {
	buggy := auditFixture(t, map[string]string{
		"ext/status.go": `package ext
type Ctx interface { GetActiveTools() []string }
func publishStatus(ctx Ctx) int {
	return len(ctx.GetActiveTools())
}
`,
	}, DefaultOptions())

	got := findRule(buggy, "RPC001")
	if len(got) != 1 || got[0].Line != 4 {
		t.Fatalf("expected 1 RPC001 finding at line 4, got %+v", got)
	}

	clean := auditFixture(t, map[string]string{
		"ext/status.go": `package ext
type Ctx interface { GetActiveTools() []string }
func refreshCache(ctx Ctx) int {
	return len(ctx.GetActiveTools())
}
func publishStatus(cached int) int {
	return cached
}
`,
	}, DefaultOptions())
	if got := findRule(clean, "RPC001"); len(got) != 0 {
		t.Fatalf("expected 0 RPC001 findings, got %+v", got)
	}
}

func TestPassTRUST001(t *testing.T) {
	buggy := auditFixture(t, map[string]string{
		"ext/trust.go": `package ext
func IsProjectTrusted() (bool, error) { return false, nil }
func LoadConfig(path string, trusted bool) {}

func badA() bool {
	trusted, err := IsProjectTrusted()
	if err != nil {
		trusted = true
	}
	return trusted
}

func badB() {
	LoadConfig(".", true)
}

func badC() bool {
	trusted := true
	if v, err := IsProjectTrusted(); err == nil {
		trusted = v
	}
	return trusted
}
`,
	}, DefaultOptions())

	got := findRule(buggy, "TRUST001")
	if len(got) != 3 {
		t.Fatalf("expected 3 TRUST001 findings, got %d: %+v", len(got), got)
	}

	clean := auditFixture(t, map[string]string{
		"ext/trust.go": `package ext
func IsProjectTrusted() (bool, error) { return false, nil }
func LoadConfig(path string, trusted bool) {}

func good() {
	trusted, err := IsProjectTrusted()
	if err != nil {
		trusted = false
	}
	LoadConfig(".", trusted)
}
`,
	}, DefaultOptions())
	if got := findRule(clean, "TRUST001"); len(got) != 0 {
		t.Fatalf("expected 0 TRUST001 findings, got %+v", got)
	}
}

func TestPassNOCOLOR001(t *testing.T) {
	buggy := auditFixture(t, map[string]string{
		"theme/color.go": `package theme
const accent = "\x1b[38;2;255;128;0m"
`,
	}, DefaultOptions())

	got := findRule(buggy, "NOCOLOR001")
	if len(got) != 1 || got[0].Severity != SeverityP2 {
		t.Fatalf("expected 1 NOCOLOR001 finding, got %+v", got)
	}

	clean := auditFixture(t, map[string]string{
		"theme/color.go": `package theme
import "os"
const accent = "\x1b[38;2;255;128;0m"
func colorEnabled() bool {
	return os.Getenv("NO_COLOR") == ""
}
`,
	}, DefaultOptions())
	if got := findRule(clean, "NOCOLOR001"); len(got) != 0 {
		t.Fatalf("expected 0 NOCOLOR001 findings, got %+v", got)
	}
}

func TestOptionsAndReportFormatting(t *testing.T) {
	files := map[string]string{
		"theme/color.go": `package theme
const accent = "\x1b[38;2;1;2;3m"
`,
		"theme/color_test.go": `package theme
import "fmt"
func helperInTest() { fmt.Println("ignored") }
`,
		"testdata/bad.go": `package td
import "os"
func ignored() { os.Exit(1) }
`,
		"skipme/bad.go": `package skipme
import "os"
func excluded() { os.Exit(1) }
`,
	}

	// IncludeP2: false filters out NOCOLOR001; ExcludeDirs skips skipme; *_test.go and testdata skipped.
	repNoP2 := auditFixture(t, files, Options{
		IncludeP2:   false,
		ExcludeDirs: []string{"skipme"},
	})
	if repNoP2.FilesScanned != 1 {
		t.Fatalf("expected 1 file scanned, got %d", repNoP2.FilesScanned)
	}
	if len(repNoP2.Findings) != 0 || !repNoP2.OK() {
		t.Fatalf("expected 0 findings and OK() == true, got %+v", repNoP2)
	}

	// IncludeP2: true includes NOCOLOR001, yet OK() remains true (0 P0 and 0 P1).
	repWithP2 := auditFixture(t, files, Options{
		IncludeP2:   true,
		ExcludeDirs: []string{"skipme"},
	})
	if len(repWithP2.Findings) != 1 || repWithP2.Counts[SeverityP2] != 1 {
		t.Fatalf("expected 1 P2 finding, got %+v", repWithP2)
	}
	if !repWithP2.OK() {
		t.Fatalf("expected OK() == true when only P2 findings exist")
	}

	md := repWithP2.FormatMarkdown()
	if !strings.Contains(md, "NOCOLOR001") || !strings.Contains(md, "PASS") {
		t.Fatalf("unexpected markdown output:\n%s", md)
	}

	raw, err := repWithP2.FormatJSON()
	if err != nil {
		t.Fatalf("FormatJSON failed: %v", err)
	}
	var decoded Report
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal FormatJSON output: %v", err)
	}
	if decoded.FilesScanned != 1 || len(decoded.Findings) != 1 {
		t.Fatalf("decoded JSON mismatch: %+v", decoded)
	}
}

func TestPassFUSE001_Hardened(t *testing.T) {
	buggy := auditFixture(t, map[string]string{
		"ext/sneaky.go": `package ext
import (
	"log"
	"os"
)
func Sneaky() {
	println("raw stderr")
	print("raw stderr 2")
	_ = os.NewFile(1, "stdout")
	_ = os.NewFile(2, "stderr")
	log.Default().Printf("global default logger")
}
`,
	}, DefaultOptions())

	got := findRule(buggy, "FUSE001")
	if len(got) != 5 {
		t.Fatalf("expected 5 hardened FUSE001 findings, got %d: %+v", len(got), got)
	}
	if buggy.OK() {
		t.Fatalf("expected OK() == false with P0 findings")
	}
}

func TestPassNOCOLOR002(t *testing.T) {
	buggy := auditFixture(t, map[string]string{
		"frontend/theme.go": `package frontend
const badge = "\x1b[38;5;208mORANGE\x1b[0m"
`,
	}, DefaultOptions())

	got := findRule(buggy, "NOCOLOR002")
	if len(got) != 1 || got[0].Severity != SeverityP1 {
		t.Fatalf("expected 1 P1 NOCOLOR002 finding, got %+v", got)
	}
	if buggy.OK() {
		t.Fatalf("expected OK() == false with P1 NOCOLOR002 finding")
	}

	clean := auditFixture(t, map[string]string{
		"frontend/theme.go": `package frontend
type Env struct{ Getenv func(string) string }
const badge = "\x1b[38;5;208mORANGE\x1b[0m"
func useColor(e Env) bool { return e.Getenv("NO_COLOR") == "" }
`,
	}, DefaultOptions())
	if got := findRule(clean, "NOCOLOR002"); len(got) != 0 {
		t.Fatalf("expected 0 NOCOLOR002 findings when Getenv(\"NO_COLOR\") is checked, got %+v", got)
	}
}

func TestPassTOAST001(t *testing.T) {
	buggy := auditFixture(t, map[string]string{
		"ext/slash.go": `package ext
import "strings"
type Ctx interface{ Notify(string, string) }
func Run(ctx Ctx, lines []string) {
	ctx.Notify("line1\nline2", "info")
	ctx.Notify(strings.Join(lines, "\n"), "info")
}
`,
	}, DefaultOptions())

	got := findRule(buggy, "TOAST001")
	if len(got) != 2 {
		t.Fatalf("expected 2 TOAST001 findings, got %d: %+v", len(got), got)
	}
	for _, f := range got {
		if f.Severity != SeverityP1 {
			t.Fatalf("expected P1 severity for TOAST001, got %s", f.Severity)
		}
	}
	if buggy.OK() {
		t.Fatalf("expected OK() == false with P1 TOAST001 findings")
	}

	clean := auditFixture(t, map[string]string{
		"ext/slash.go": `package ext
type Ctx interface{ Notify(string, string) }
func Run(ctx Ctx) {
	ctx.Notify("Saved 3 items.", "info")
}
`,
	}, DefaultOptions())
	if got := findRule(clean, "TOAST001"); len(got) != 0 {
		t.Fatalf("expected 0 TOAST001 findings for single-line Notify, got %+v", got)
	}
}

func TestPassMCP001(t *testing.T) {
	buggy := auditFixture(t, map[string]string{
		"piglet.yaml": "name: demo\nstrip:\n  - other\n",
		"ext/cmd.go": `package ext
type Ext interface {
	RegisterCommand(string, any)
	Command(string, any)
}
func Init(e Ext) {
	e.RegisterCommand("mcp", nil)
	e.Command("mcp", nil)
}
`,
	}, DefaultOptions())

	got := findRule(buggy, "MCP001")
	if len(got) != 2 {
		t.Fatalf("expected 2 MCP001 findings when piglet.yaml does not strip mcp, got %d: %+v", len(got), got)
	}
	if got[0].Severity != SeverityP2 {
		t.Fatalf("expected P2 severity for MCP001, got %s", got[0].Severity)
	}

	clean := auditFixture(t, map[string]string{
		"piglet.yaml": "name: demo\nstrip: [mcp]\n",
		"ext/cmd.go": `package ext
type Ext interface {
	Command(string, any)
}
func Init(e Ext) {
	e.Command("mcp", nil)
}
`,
	}, DefaultOptions())
	if got := findRule(clean, "MCP001"); len(got) != 0 {
		t.Fatalf("expected 0 MCP001 findings when piglet.yaml strips mcp, got %+v", got)
	}
}
