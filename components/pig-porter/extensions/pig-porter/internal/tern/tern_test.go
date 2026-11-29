package tern

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MichaelKinsy/pigpen/pig-porter/internal/spec"
)

func TestEvaluateLayoutAssertions_OpacityRegression(t *testing.T) {
	// Exact Tern 0.9.37 splash regression: `.sf-img-svg` inside `omp.welcome.logo`
	// had computed opacity "0" (emitted as JSON string by Tern).
	rawZero := `{
		"scenario": "serve",
		"shot": "00-splash",
		"theme": "dark",
		"htmlClass": "tn-themed",
		"elements": [
			{
				"path": "div.sf-main>div.omp-welcome>div.omp-welcome-logo>svg.sf-img-svg",
				"opacity": "0",
				"rect": [120, 80, 64, 64],
				"visible": true
			},
			{
				"path": "div.sf-main>div.omp-welcome>div.omp-welcome-logo>svg.sf-img-svg>rect",
				"opacity": "1",
				"rect": [0, 0, 64, 64],
				"visible": true
			}
		]
	}`

	docZero, err := ParseLayoutJSON([]byte(rawZero))
	if err != nil {
		t.Fatalf("ParseLayoutJSON failed: %v", err)
	}
	checks := []spec.LayoutAssertion{
		{
			PathContains: ".sf-img-svg",
			PathExcludes: ">rect",
			MinOpacity:   new(float64(0.9)),
			MinWidth:     new(float64(32)),
			MinHeight:    new(float64(32)),
		},
	}

	failures := EvaluateLayoutAssertions(docZero, checks)
	if len(failures) != 1 {
		t.Fatalf("expected 1 opacity failure, got %d: %v", len(failures), failures)
	}
	if !strings.Contains(failures[0], "opacity 0 < minOpacity 0.9") {
		t.Fatalf("unexpected failure message: %q", failures[0])
	}
	if !strings.Contains(failures[0], ".sf-img-svg") {
		t.Fatalf("failure should mention .sf-img-svg, got %q", failures[0])
	}

	// Now with opacity 1 (numeric JSON value also supported): must pass.
	rawFixed := `{
		"scenario": "serve",
		"shot": "00-splash",
		"theme": "dark",
		"htmlClass": "tn-themed",
		"elements": [
			{
				"path": "div.sf-main>div.omp-welcome>div.omp-welcome-logo>svg.sf-img-svg",
				"opacity": 1,
				"rect": [120, 80, 64, 64],
				"visible": true
			}
		]
	}`
	docFixed, err := ParseLayoutJSON([]byte(rawFixed))
	if err != nil {
		t.Fatalf("ParseLayoutJSON fixed failed: %v", err)
	}
	if failures := EvaluateLayoutAssertions(docFixed, checks); len(failures) != 0 {
		t.Fatalf("expected 0 failures when opacity=1, got: %v", failures)
	}
}

func TestEvaluateLayoutAssertions_MatchBoundsAndGeometry(t *testing.T) {
	doc := &LayoutDoc{
		Shot: "panel",
		Elements: []LayoutElement{
			{Path: "div.sf-dock>div.item", Opacity: 0.5, Rect: [4]float64{0, 0, 10, 20}},
			{Path: "div.sf-dock>div.item", Opacity: 0.8, Rect: [4]float64{10, 0, 100, 40}},
		},
	}

	checks := []spec.LayoutAssertion{
		// Default minMatches=1 fails when nothing matches.
		{PathContains: "does-not-exist"},
		// MaxMatches=0 passes when nothing matches.
		{PathContains: "absent-overlay", MaxMatches: new(0)},
		// MaxMatches=1 fails when 2 match; MaxOpacity=0.6 fails on 0.8; MinWidth=50 fails on 10; MinHeight=30 fails on 20.
		{
			PathContains: "div.item",
			MaxMatches:   new(1),
			MaxOpacity:   new(float64(0.6)),
			MinWidth:     new(float64(50)),
			MinHeight:    new(float64(30)),
		},
	}

	failures := EvaluateLayoutAssertions(doc, checks)
	joined := strings.Join(failures, "\n")
	for _, want := range []string{
		"does-not-exist",
		"want at most 1",
		"opacity 0.8 > maxOpacity 0.6",
		"width 10 < minWidth 50",
		"height 20 < minHeight 30",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("expected failure containing %q, got:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "absent-overlay") {
		t.Errorf("absent-overlay with MaxMatches=0 should have passed, got:\n%s", joined)
	}
}

func TestFindStylesheetErrorsAndCheckTSPSubstrings(t *testing.T) {
	tsp := strings.Join([]string{
		`{"ev":"hello","version":1}`,
		`{"ev":"frame","id":"omp.welcome","kind":"card"}`,
		`{"ev":"error","sheet":"omp.css","rule":".sf-img-svg { bad-prop: 1; }","message":"unknown property"}`,
		`{"ev":"error","code":"unrelated","message":"transient"}`,
		`{"dir":"in","msg":{"ev":"error","sheet":"theme.css","selector":".bad","reason":"parse error"}}`,
	}, "\n")

	sheetErrs := FindStylesheetErrors(tsp)
	if len(sheetErrs) != 2 {
		t.Fatalf("expected 2 stylesheet errors, got %d: %v", len(sheetErrs), sheetErrs)
	}
	if !strings.Contains(sheetErrs[0], "omp.css") || !strings.Contains(sheetErrs[0], "bad-prop") {
		t.Fatalf("unexpected first stylesheet error: %q", sheetErrs[0])
	}
	if !strings.Contains(sheetErrs[1], "theme.css") || !strings.Contains(sheetErrs[1], "parse error") {
		t.Fatalf("unexpected second stylesheet error: %q", sheetErrs[1])
	}

	subErrs := CheckTSPSubstrings(tsp, []string{"omp.welcome", "omp.missing"}, []string{"unknown property", "never-here"})
	if len(subErrs) != 2 {
		t.Fatalf("expected 2 substring errors, got %d: %v", len(subErrs), subErrs)
	}
	if !strings.Contains(subErrs[0], "omp.missing") || !strings.Contains(subErrs[1], "unknown property") {
		t.Fatalf("unexpected substring errors: %v", subErrs)
	}
}

func TestFindTernBinary_Missing(t *testing.T) {
	_, err := FindTernBinary(filepath.Join(t.TempDir(), "no-such-tern"))
	if !errors.Is(err, ErrTernNotFound) {
		t.Fatalf("expected ErrTernNotFound, got %v", err)
	}
}

// 1x1 transparent PNG.
const tinyPNGBase64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII="

func TestDriver_StepDispatchWithFakeTern(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fake tern runs on unix only")
	}

	tmp := t.TempDir()
	fakeBin := filepath.Join(tmp, "fake-tern")
	cmdLog := filepath.Join(tmp, "ctl-commands.log")
	pngFixture := filepath.Join(tmp, "fixture.png")

	pngBytes, err := base64.StdEncoding.DecodeString(tinyPNGBase64)
	if err != nil {
		t.Fatalf("decode png fixture: %v", err)
	}
	if err := os.WriteFile(pngFixture, pngBytes, 0o644); err != nil {
		t.Fatalf("write png fixture: %v", err)
	}

	// Fake tern script:
	// - `serve --control <sock> --out <outDir>`: records outDir into <sock>.out, creates <sock>.ready, waits until <sock>.quit exists.
	// - `ctl --control <sock> <subcmd...>`: logs subcmd, handles stats/shot/run/quit/etc.
	script := `#!/bin/sh
set -eu
CMD_LOG="` + cmdLog + `"
PNG_FIXTURE="` + pngFixture + `"

sub="${1:-}"
shift || true

if [ "$sub" = "serve" ]; then
  sock=""
  out=""
  while [ $# -gt 0 ]; do
    case "$1" in
      --control) sock="$2"; shift 2 ;;
      --out) out="$2"; shift 2 ;;
      *) shift ;;
    esac
  done
  printf '%s' "$out" > "${sock}.out"
  touch "${sock}.ready"
  while [ ! -f "${sock}.quit" ]; do
    sleep 0.05
  done
  exit 0
fi

if [ "$sub" = "ctl" ]; then
  sock=""
  if [ "${1:-}" = "--control" ]; then
    sock="$2"
    shift 2
  fi
  action="${1:-}"
  printf '%s\n' "$*" >> "$CMD_LOG"
  case "$action" in
    stats)
      [ -f "${sock}.ready" ] || exit 1
      echo '{"frames":1}'
      exit 0
      ;;
    size|appearance|theme|ready|type|key|click)
      exit 0
      ;;
    run)
      # Write ready needle into TERN_TSP_RECORD as if the launched app rendered welcome.
      printf '{"ev":"frame","id":"omp.welcome"}\n' >> "$TERN_TSP_RECORD"
      printf '{"ev":"frame","id":"omp.ready","text":"hello-world"}\n' >> "$TERN_TSP_RECORD"
      exit 0
      ;;
    shot)
      shot_name="${2:-unnamed}"
      out_dir="$(cat "${sock}.out")"
      mkdir -p "$out_dir/serve"
      cp "$PNG_FIXTURE" "$out_dir/serve/${shot_name}.png"
      cat > "$out_dir/serve/${shot_name}.layout.json" <<JSON
{"scenario":"serve","shot":"${shot_name}","theme":"dark","htmlClass":"tn-themed","elements":[{"path":"div.sf-main>svg.sf-img-svg","opacity":"1","rect":[10,20,64,64],"visible":true}]}
JSON
      exit 0
      ;;
    quit)
      touch "${sock}.quit"
      exit 0
      ;;
    *)
      echo "unknown ctl action: $action" >&2
      exit 1
      ;;
  esac
fi

echo "unknown subcommand: $sub" >&2
exit 1
`
	if err := os.WriteFile(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake tern: %v", err)
	}

	var waitTurnCalled atomic.Int32
	drv, err := NewDriver(DriverConfig{
		TernBin:      fakeBin,
		RootDir:      filepath.Join(tmp, "tern-root"),
		OutDir:       filepath.Join(tmp, "tern-out"),
		Theme:        "dark",
		Width:        1024,
		Height:       768,
		StartTimeout: 5 * time.Second,
		CtlTimeout:   5 * time.Second,
		ReadyTimeout: 5 * time.Second,
		WaitTurnsFn: func(_ context.Context, target int, _ time.Duration) error {
			waitTurnCalled.Store(int32(target))
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewDriver failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	if err := drv.Start(ctx); err != nil {
		t.Fatalf("Driver.Start failed: %v", err)
	}
	defer func() {
		if err := drv.Close(); err != nil {
			t.Errorf("Driver.Close failed: %v", err)
		}
	}()

	// Verify settings.json seeded in isolated TERN_CONFIG_DIR.
	settingsBytes, err := os.ReadFile(filepath.Join(tmp, "tern-root", "tern-cfg", "settings.json"))
	if err != nil || !strings.Contains(string(settingsBytes), `"dark"`) {
		t.Fatalf("expected dark settings.json, err=%v content=%q", err, string(settingsBytes))
	}

	launchScript := filepath.Join(tmp, "launch.sh")
	if err := drv.LaunchScript(ctx, launchScript, ""); err != nil {
		t.Fatalf("LaunchScript failed: %v", err)
	}

	steps := []spec.TernStep{
		{Name: "pause", Action: "sleep", Ms: 20},
		{Name: "type-msg", Action: "type", Text: "hello"},
		{Name: "submit", Action: "key", Text: "Enter"},
		{Name: "click-btn", Action: "click", Text: ".sf-btn"},
		{Name: "wait-turn", Action: "wait_turn", TurnTarget: 2, Ms: 2000},
		{Name: "wait-tsp", Action: "wait_tsp", Text: "hello-world", Ms: 2000},
		{Name: "snap", Action: "shot", Text: "01-after"},
		{
			Name:   "check-layout",
			Action: "assert_layout",
			LayoutChecks: []spec.LayoutAssertion{
				{PathContains: ".sf-img-svg", MinOpacity: new(float64(0.9)), MinWidth: new(float64(32)), MinHeight: new(float64(32))},
			},
		},
		{
			Name:                        "check-tsp",
			Action:                      "assert_tsp",
			TspContains:                 []string{"omp.welcome", "hello-world"},
			TspNotContains:              []string{"fatal-panic"},
			RequireZeroStylesheetErrors: true,
		},
	}

	res := drv.ExecuteSteps(ctx, steps)
	if !res.Passed {
		t.Fatalf("expected all steps to pass, failures: %v", res.Failures)
	}
	if len(res.Shots) != 1 || res.Shots[0].Name != "01-after" {
		t.Fatalf("expected 1 shot named 01-after, got %+v", res.Shots)
	}
	if got := waitTurnCalled.Load(); got != 2 {
		t.Fatalf("expected WaitTurnsFn target=2, got %d", got)
	}

	loggedBytes, err := os.ReadFile(cmdLog)
	if err != nil {
		t.Fatalf("read cmdLog: %v", err)
	}
	logged := string(loggedBytes)
	for _, want := range []string{
		"size 1024 768",
		"appearance dark",
		"ready",
		`type "hello"`,
		"key Enter",
		"click .sf-btn",
		"shot 01-after",
	} {
		if !strings.Contains(logged, want) {
			t.Errorf("expected ctl log to contain %q, got:\n%s", want, logged)
		}
	}
}
