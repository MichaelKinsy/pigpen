package tern

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/MichaelKinsy/pigpen/pig-porter/internal/spec"
)

// LayoutDoc represents Tern's `<shot>.layout.json` snapshot emitted by `tern ctl shot`.
type LayoutDoc struct {
	Scenario  string          `json:"scenario"`
	Shot      string          `json:"shot"`
	Theme     string          `json:"theme"`
	HTMLClass string          `json:"htmlClass"`
	Elements  []LayoutElement `json:"elements"`
}

// LayoutElement describes one element's DOM path, opacity, bounding rect, and visibility.
// Opacity is parsed flexibly from either a JSON number (0.5) or string ("0.5").
type LayoutElement struct {
	Path    string     `json:"path"`
	Opacity float64    `json:"opacity"`
	Rect    [4]float64 `json:"rect"` // [x, y, width, height]
	Visible *bool      `json:"visible,omitempty"`
}

// UnmarshalJSON accepts Tern's real layout.json format where `opacity` is emitted as a
// JSON string (e.g. `"1"`, `"0"`) as well as numeric JSON values (e.g. `1`, `0.5`).
func (e *LayoutElement) UnmarshalJSON(data []byte) error {
	var raw struct {
		Path    string          `json:"path"`
		Opacity json.RawMessage `json:"opacity"`
		Rect    []float64       `json:"rect"`
		Visible *bool           `json:"visible,omitempty"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	e.Path = raw.Path
	e.Visible = raw.Visible
	e.Rect = [4]float64{}
	for i := range min(len(raw.Rect), 4) {
		e.Rect[i] = raw.Rect[i]
	}

	e.Opacity = 0
	trimmed := strings.TrimSpace(string(raw.Opacity))
	if trimmed != "" && trimmed != "null" {
		if strings.HasPrefix(trimmed, "\"") {
			var s string
			if err := json.Unmarshal(raw.Opacity, &s); err != nil {
				return fmt.Errorf("layout element %q opacity string: %w", raw.Path, err)
			}
			s = strings.TrimSpace(s)
			if s != "" {
				v, err := strconv.ParseFloat(s, 64)
				if err != nil {
					return fmt.Errorf("layout element %q opacity %q: %w", raw.Path, s, err)
				}
				e.Opacity = v
			}
		} else {
			var v float64
			if err := json.Unmarshal(raw.Opacity, &v); err != nil {
				return fmt.Errorf("layout element %q opacity number: %w", raw.Path, err)
			}
			e.Opacity = v
		}
	}
	return nil
}

// ParseLayoutJSON parses raw `<shot>.layout.json` bytes into a LayoutDoc.
func ParseLayoutJSON(data []byte) (*LayoutDoc, error) {
	var doc LayoutDoc
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse layout.json: %w", err)
	}
	return &doc, nil
}

// ReadLayoutFile reads and parses a `<shot>.layout.json` file from disk.
func ReadLayoutFile(path string) (*LayoutDoc, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read layout file %s: %w", path, err)
	}
	return ParseLayoutJSON(raw)
}

// EvaluateLayoutAssertions evaluates computed-style and bounding-box checks against a LayoutDoc.
// Returns detailed failure strings; an empty slice means every assertion passed.
func EvaluateLayoutAssertions(doc *LayoutDoc, checks []spec.LayoutAssertion) []string {
	if len(checks) == 0 {
		return nil
	}
	if doc == nil {
		return []string{"layout assertions requested, but no layout snapshot has been captured"}
	}

	var failures []string
	for idx, c := range checks {
		var matched []LayoutElement
		for _, el := range doc.Elements {
			if c.PathContains != "" && !strings.Contains(el.Path, c.PathContains) {
				continue
			}
			if c.PathExcludes != "" && strings.Contains(el.Path, c.PathExcludes) {
				continue
			}
			matched = append(matched, el)
		}

		minMatches := c.MinMatches
		if minMatches == 0 && c.MaxMatches == nil {
			minMatches = 1
		}

		label := describeLayoutCheck(idx, c)
		if len(matched) < minMatches {
			failures = append(failures, fmt.Sprintf(
				"%s: matched %d elements, want at least %d (shot=%q)",
				label, len(matched), minMatches, doc.Shot,
			))
			continue
		}
		if c.MaxMatches != nil && len(matched) > *c.MaxMatches {
			failures = append(failures, fmt.Sprintf(
				"%s: matched %d elements, want at most %d (shot=%q)",
				label, len(matched), *c.MaxMatches, doc.Shot,
			))
		}

		for _, el := range matched {
			width := el.Rect[2]
			height := el.Rect[3]
			if c.MinOpacity != nil && el.Opacity < *c.MinOpacity {
				failures = append(failures, fmt.Sprintf(
					"%s: element %q has opacity %.4g < minOpacity %.4g (rect=[%.1f,%.1f,%.1f,%.1f], shot=%q)",
					label, el.Path, el.Opacity, *c.MinOpacity,
					el.Rect[0], el.Rect[1], width, height, doc.Shot,
				))
			}
			if c.MaxOpacity != nil && el.Opacity > *c.MaxOpacity {
				failures = append(failures, fmt.Sprintf(
					"%s: element %q has opacity %.4g > maxOpacity %.4g (rect=[%.1f,%.1f,%.1f,%.1f], shot=%q)",
					label, el.Path, el.Opacity, *c.MaxOpacity,
					el.Rect[0], el.Rect[1], width, height, doc.Shot,
				))
			}
			if c.MinWidth != nil && width < *c.MinWidth {
				failures = append(failures, fmt.Sprintf(
					"%s: element %q has width %.4g < minWidth %.4g (rect=[%.1f,%.1f,%.1f,%.1f], shot=%q)",
					label, el.Path, width, *c.MinWidth,
					el.Rect[0], el.Rect[1], width, height, doc.Shot,
				))
			}
			if c.MinHeight != nil && height < *c.MinHeight {
				failures = append(failures, fmt.Sprintf(
					"%s: element %q has height %.4g < minHeight %.4g (rect=[%.1f,%.1f,%.1f,%.1f], shot=%q)",
					label, el.Path, height, *c.MinHeight,
					el.Rect[0], el.Rect[1], width, height, doc.Shot,
				))
			}
		}
	}
	return failures
}

func describeLayoutCheck(idx int, c spec.LayoutAssertion) string {
	var parts []string
	if c.PathContains != "" {
		parts = append(parts, fmt.Sprintf("pathContains=%q", c.PathContains))
	}
	if c.PathExcludes != "" {
		parts = append(parts, fmt.Sprintf("pathExcludes=%q", c.PathExcludes))
	}
	if len(parts) == 0 {
		return fmt.Sprintf("layout[%d]", idx)
	}
	return fmt.Sprintf("layout[%d](%s)", idx, strings.Join(parts, ", "))
}

// FindStylesheetErrors scans recorded TSP JSONL lines for `"ev":"error"` events that
// reference a stylesheet (`"sheet"` / rejected CSS rules) and returns one human-readable
// entry per rejected rule / stylesheet error.
func FindStylesheetErrors(tspJSONL string) []string {
	var errs []string
	lines := strings.Split(tspJSONL, "\n")
	for i, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if line == "" || !strings.HasPrefix(line, "{") {
			continue
		}
		var obj map[string]any
		if err := json.Unmarshal([]byte(line), &obj); err != nil {
			continue
		}
		if !isErrorEvent(obj) {
			continue
		}
		if detail, ok := extractStylesheetError(obj, line); ok {
			errs = append(errs, fmt.Sprintf("line %d: %s", i+1, detail))
		}
	}
	return errs
}

func isErrorEvent(obj map[string]any) bool {
	if ev, ok := obj["ev"].(string); ok && ev == "error" {
		return true
	}
	// Some TSP recordings wrap frames inside an envelope object (e.g. {"msg": {"ev": "error", ...}}).
	for _, key := range []string{"msg", "frame", "event", "payload", "data"} {
		if nested, ok := obj[key].(map[string]any); ok {
			if ev, ok := nested["ev"].(string); ok && ev == "error" {
				return true
			}
		}
	}
	return false
}

func extractStylesheetError(obj map[string]any, rawLine string) (string, bool) {
	// Unwrap envelope if the error fields live under a nested map.
	target := obj
	if ev, _ := obj["ev"].(string); ev != "error" {
		for _, key := range []string{"msg", "frame", "event", "payload", "data"} {
			if nested, ok := obj[key].(map[string]any); ok {
				if nev, _ := nested["ev"].(string); nev == "error" {
					target = nested
					break
				}
			}
		}
	}

	hasSheet := false
	for k, v := range target {
		if k == "sheet" || strings.Contains(strings.ToLower(k), "sheet") {
			hasSheet = true
			break
		}
		if s, ok := v.(string); ok && strings.Contains(strings.ToLower(s), "sheet") {
			hasSheet = true
			break
		}
	}
	if !hasSheet && strings.Contains(rawLine, `"sheet"`) {
		hasSheet = true
	}
	if !hasSheet {
		return "", false
	}

	var parts []string
	if sheet, ok := target["sheet"]; ok {
		parts = append(parts, fmt.Sprintf("sheet=%v", sheet))
	}
	for _, key := range []string{"rule", "selector", "property", "code", "reason", "message", "msg", "error", "detail"} {
		if v, ok := target[key]; ok {
			if s := strings.TrimSpace(fmt.Sprint(v)); s != "" {
				parts = append(parts, fmt.Sprintf("%s=%s", key, s))
			}
		}
	}
	if len(parts) == 0 {
		return rawLine, true
	}
	return strings.Join(parts, " "), true
}

// CheckTSPSubstrings verifies required and forbidden substrings against recorded TSP JSONL output.
func CheckTSPSubstrings(tspJSONL string, want, forbid []string) []string {
	var failures []string
	for _, needle := range want {
		if !strings.Contains(tspJSONL, needle) {
			failures = append(failures, fmt.Sprintf("tsp log missing required substring %q", needle))
		}
	}
	for _, needle := range forbid {
		if needle != "" && strings.Contains(tspJSONL, needle) {
			failures = append(failures, fmt.Sprintf("tsp log contains forbidden substring %q", needle))
		}
	}
	return failures
}
