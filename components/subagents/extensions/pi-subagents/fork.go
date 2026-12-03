package pi_subagents

// `context: "fork"`: the original's createForkContextResolver (src/shared/fork-context.ts) over PiG's
// SessionManager.createBranchedSession — the parent's transcript up to its current leaf becomes a new session file in
// the run's session directory, and the child continues that branch. The branch is opened on a separate manager over
// the parent's file, never on the live one, so the parent's active log stays where the user left it (the original
// opens the source the same way). The error texts are the original's, wrapped exactly where it wraps them.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// forkParentSession creates the branched session for one `context: "fork"` launch and returns the branch's session
// id, which pins the child instead of a fresh id. childDir is the run's session directory (childSessionDirFor).
func forkParentSession(ctx sdk.Context, childDir string) (string, error) {
	file, err := ctx.GetSessionFile()
	if err != nil || file == nil || *file == "" {
		return "", errors.New("Forked subagent context requires a persisted parent session.")
	}
	if childDir == "" {
		// the port pins a child's session only where the parent's own session gave it a directory; without one there
		// is nowhere for a branch to live that the child would continue
		return "", errors.New("Forked subagent context requires a persisted parent session.")
	}
	// the wrapped region: everything below the two precondition checks is the original's resolveFork
	wrap := func(cause error) error {
		return fmt.Errorf("Failed to create forked subagent session: %s", cause.Error())
	}
	if _, statErr := os.Stat(*file); statErr != nil {
		return "", wrap(fmt.Errorf("Parent session file does not exist: %s. Pi has not persisted enough history to fork yet.", *file))
	}
	opened, err := sdk.SessionManagerOpen(ctx, *file, &childDir, nil)
	if err != nil {
		return "", wrap(err)
	}
	leaf, err := opened.GetLeafID()
	if err != nil {
		return "", wrap(err)
	}
	if leaf == nil || *leaf == "" {
		return "", errors.New("Forked subagent context requires a current leaf to fork from.")
	}
	branch, err := opened.CreateBranchedSession(*leaf)
	if err != nil {
		return "", wrap(err)
	}
	if branch == nil || *branch == "" {
		return "", wrap(errors.New("Session manager did not return a forked session file."))
	}
	if _, statErr := os.Stat(*branch); statErr != nil {
		// the manager kept the branch in memory: rebuild the file from its header and entries, as the original's
		// fallback write does
		header, err := opened.GetHeader()
		if err != nil {
			return "", wrap(err)
		}
		entries, err := opened.GetEntries()
		if err != nil {
			return "", wrap(err)
		}
		if header == nil {
			return "", wrap(errors.New("Session manager returned a forked session file that does not exist and cannot be persisted by fallback: " + *branch))
		}
		sanitizeUnsafeThinkingBlocks(entries)
		var b strings.Builder
		writeLine(&b, header)
		for _, e := range entries {
			writeLine(&b, e)
		}
		if err := os.MkdirAll(childDir, 0o755); err != nil {
			return "", wrap(err)
		}
		if err := os.WriteFile(*branch, []byte(b.String()), 0o644); err != nil {
			return "", wrap(err)
		}
	} else if err := rewriteForkSanitized(*branch); err != nil {
		return "", wrap(err)
	}
	id, err := opened.GetSessionID()
	if err != nil || id == "" {
		// the branch's id is the file's own: <prefix>_<id>.jsonl in the run's session directory
		base := strings.TrimSuffix(*branch, ".jsonl")
		if i := strings.LastIndex(base, "_"); i >= 0 && i+1 < len(base) {
			return base[i+1:], nil
		}
		return "", wrap(errors.New("Session manager did not return a forked session file."))
	}
	return id, nil
}

// rewriteForkSanitized drops the thinking blocks a branch may not carry from the written file (the original reads the
// created file back, sanitizes, and rewrites it only when something changed).
func rewriteForkSanitized(path string) error {
	entries, changed, err := readForkEntries(path)
	if err != nil {
		return err
	}
	if !changed {
		return nil
	}
	var b strings.Builder
	for _, e := range entries {
		writeLine(&b, e)
	}
	return os.WriteFile(path, []byte(b.String()), 0o644)
}

// readForkEntries parses a session file's JSONL and reports whether sanitizeUnsafeThinkingBlocks changed anything.
func readForkEntries(path string) ([]map[string]any, bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false, err
	}
	var entries []map[string]any
	for i, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			return nil, false, fmt.Errorf("Unable to inspect forked session %s: invalid JSONL on line %d: %v", path, i+1, err)
		}
		if entry == nil {
			return nil, false, fmt.Errorf("Unable to inspect forked session %s: invalid JSONL on line %d: not a JSON object", path, i+1)
		}
		entries = append(entries, entry)
	}
	changed := sanitizeUnsafeThinkingBlocks(entries)
	return entries, changed, nil
}

// writeLine appends one JSONL entry.
func writeLine(b *strings.Builder, entry map[string]any) {
	if line, err := json.Marshal(entry); err == nil {
		b.Write(line)
		b.WriteByte('\n')
	}
}

// sanitizeUnsafeThinkingBlocks is the original's: a thinking signature is bound to the session that produced it and
// cannot be replayed into a branch, so signed and redacted Anthropic thinking blocks are dropped (the child keeps its
// thinking level and reasons fresh from its first turn). It reports whether any entry changed.
func sanitizeUnsafeThinkingBlocks(entries []map[string]any) bool {
	byID := map[string]map[string]any{}
	for _, e := range entries {
		if id, ok := e["id"].(string); ok && id != "" {
			byID[id] = e
		}
	}
	changed := false
	for _, entry := range entries {
		isContextEdit := entry["type"] == "context_edit"
		var target map[string]any
		if isContextEdit {
			if tid, ok := entry["targetId"].(string); ok && tid != "" {
				target = byID[tid]
			}
		} else {
			target = entry
		}
		var targetMessage map[string]any
		if target != nil {
			targetMessage, _ = target["message"].(map[string]any)
		}
		var owner map[string]any
		if isContextEdit {
			owner, _ = entry["replacement"].(map[string]any)
		} else {
			owner = targetMessage
		}
		if targetMessage == nil || targetMessage["role"] != "assistant" || owner == nil {
			continue
		}
		content, ok := owner["content"].([]any)
		if !ok {
			continue
		}
		kept := make([]any, 0, len(content))
		for _, raw := range content {
			block, ok := raw.(map[string]any)
			if ok && unsafeThinkingBlock(targetMessage, block) {
				changed = true
				continue
			}
			kept = append(kept, raw)
		}
		if len(kept) != len(content) {
			owner["content"] = kept
		}
	}
	return changed
}

// unsafeThinkingBlock is the original's isUnsafeAnthropicThinkingBlock.
func unsafeThinkingBlock(message, block map[string]any) bool {
	if message == nil || block == nil {
		return false
	}
	provider, _ := message["provider"].(string)
	api, _ := message["api"].(string)
	model, _ := message["model"].(string)
	isAnthropic := strings.EqualFold(provider, "anthropic") || strings.EqualFold(api, "anthropic-messages") ||
		strings.HasPrefix(strings.ToLower(model), "anthropic/")
	blockType, _ := block["type"].(string)
	if blockType == "redacted_thinking" {
		return true
	}
	if blockType != "thinking" || !isAnthropic {
		return false
	}
	signature, ok := block["thinkingSignature"].(string)
	if !ok {
		signature, _ = block["signature"].(string)
	}
	redacted, _ := block["redacted"].(bool)
	return redacted || signature != ""
}
