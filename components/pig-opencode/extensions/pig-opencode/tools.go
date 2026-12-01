package pigopencode

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/MichaelKinsy/PiG/extensions/sdk"
)

const (
	defaultReadLimit      = 2000
	defaultMaxLineChars   = 2000
	defaultMaxOutputByte  = 50 * 1024
	defaultShellTimeoutMs = 120000
)

// TodoItem mirrors OpenCode v2.4.3's todowrite item schema.
type TodoItem struct {
	Content  string `json:"content"`
	Status   string `json:"status"`
	Priority string `json:"priority,omitempty"`
}

func (s *runtimeState) registerTools(ext *sdk.Extension) {
	ext.Tool("read",
		"Read the contents of a file or directory. Supports text files, images, and PDFs. Each text line is prefixed by its 1-based line number as <line>: <content>. The prefix is for reference and is not part of the file content. Directory entries are returned one per line. Use offset and limit to read large files or directories in sections. Prefer one larger read over many small slices, and use grep to find specific content in large files.",
		sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{
					"type":        "string",
					"description": "File or directory to read",
				},
				"offset": map[string]any{
					"type":        "integer",
					"description": "The line or directory entry to start reading from (1-based)",
				},
				"limit": map[string]any{
					"type":        "integer",
					"minimum":     0,
					"description": "The maximum number of lines or directory entries to read (defaults to and capped at 2000)",
				},
			},
			"required":             []string{"path"},
			"additionalProperties": false,
		},
		s.handleRead,
	)

	ext.Tool("edit",
		"Edit the contents of a file by finding and replacing exact text. When editing text from Read output, preserve the exact indentation (tabs or spaces) and omit the line-number prefix, such as `1: `. Never include the prefix in oldString or newString. Write line breaks as \\n; the file's existing CRLF or LF line endings are matched and preserved. If there is no exact match, the edit retries while ignoring typographic quote, dash, and space variants, then trailing whitespace on each line. The edit fails if oldString is not found. By default, oldString must identify a UNIQUE location. Multiple matches FAIL unless replaceAll is true.",
		sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{
					"type":        "string",
					"description": "File to edit",
				},
				"oldString": map[string]any{
					"type":        "string",
					"description": "Exact text to find and replace",
				},
				"newString": map[string]any{
					"type":        "string",
					"description": "Text to replace oldString with (must differ from oldString)",
				},
				"replaceAll": map[string]any{
					"type":        "boolean",
					"description": "Whether to replace every occurrence of oldString. When false, oldString must match exactly once. Defaults to false.",
				},
			},
			"required":             []string{"path", "oldString", "newString"},
			"additionalProperties": false,
		},
		s.handleEdit,
	)

	ext.Tool("write",
		"Writes a file to the local filesystem, overwriting if one exists.\n\nMissing parent directories are created automatically.\n\nUse this tool to create new files or overwrite existing files. For partial changes, use the edit tool instead.",
		sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{
					"type":        "string",
					"description": "Path to the file to write to",
				},
				"content": map[string]any{
					"type":        "string",
					"description": "Content to write to the file",
				},
			},
			"required":             []string{"path", "content"},
			"additionalProperties": false,
		},
		s.handleWrite,
	)

	ext.Tool("shell",
		"Execute a shell command and return its output. Quote file paths containing spaces or special characters. Prefer dedicated tools over shell commands when possible. When output is large, the full result is saved to a file and a truncated preview is returned. Commands still running after their timeout move to the background. Background commands return immediately, and you will be notified when they complete. The current session ID is available in the OPENCODE_SESSION_ID environment variable.",
		sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"command": map[string]any{
					"type":        "string",
					"description": "Shell command string to execute",
				},
				"workdir": map[string]any{
					"type":        "string",
					"description": "Working directory to execute the command in. Defaults to the current working directory. When possible, avoid changing directories in the command and set the working directory here instead.",
				},
				"timeout": map[string]any{
					"type":        "integer",
					"minimum":     0,
					"description": "Optional timeout in milliseconds (default 120000). When it expires, a foreground command moves to the background and a background command is stopped.",
				},
				"background": map[string]any{
					"type":        "boolean",
					"description": "Run the command in the background and return immediately (useful for dev servers and long-running builds). You do not need to use '&' at the end of the command when using this parameter. You will be notified when it completes. DO NOT poll for completion.",
				},
			},
			"required":             []string{"command"},
			"additionalProperties": false,
		},
		s.handleShell,
	)

	ext.Tool("glob",
		"Search file paths using a glob pattern (examples: \"**/*.ts\", \"src/**/*.tsx\").",
		sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"pattern": map[string]any{
					"type":        "string",
					"description": "Glob pattern to match files against",
				},
				"path": map[string]any{
					"type":        "string",
					"description": "Directory to search. Defaults to the current working directory.",
				},
				"hidden": map[string]any{
					"type":        "boolean",
					"description": "Include hidden files and directories (default: false).",
				},
				"limit": map[string]any{
					"type":             "integer",
					"exclusiveMinimum": 0,
					"description":      "Maximum number of matching files to return (default: 100)",
				},
			},
			"required":             []string{"pattern"},
			"additionalProperties": false,
		},
		s.handleGlob,
	)

	ext.Tool("grep",
		"Search file contents using ripgrep's regular expression syntax or literal text matching. Use it to locate specific code, symbols, or text patterns, and narrow searches with `path` or `include`. Returns matching file paths, line numbers, and line previews.",
		sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"pattern": map[string]any{
					"type":        "string",
					"minLength":   1,
					"description": "Regular expression or literal text to match in file contents.",
				},
				"path": map[string]any{
					"type":        "string",
					"description": "File or directory to search. Defaults to the current working directory.",
				},
				"include": map[string]any{
					"type":        "string",
					"description": "Glob pattern to filter files (for example, \"*.js\" or \"*.{ts,tsx}\")",
				},
				"literal": map[string]any{
					"type":        "boolean",
					"description": "Treat `pattern` as exact text instead of a regular expression (default: false).",
				},
				"caseSensitive": map[string]any{
					"type":        "boolean",
					"description": "Use case-sensitive matching (default: true).",
				},
				"limit": map[string]any{
					"type":             "integer",
					"exclusiveMinimum": 0,
					"description":      "Maximum number of matching lines to return (default: 100)",
				},
			},
			"required":             []string{"pattern"},
			"additionalProperties": false,
		},
		s.handleGrep,
	)

	ext.Tool("webfetch",
		"Fetch content from an HTTP or HTTPS URL and return it as text, markdown, or HTML. Markdown is the default.\n\nUse a more targeted tool when one is available. This tool is read-only. Large text results may be replaced with a preview while the complete output is retained in managed storage.",
		sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"url": map[string]any{
					"type":        "string",
					"description": "The HTTP or HTTPS URL to fetch content from",
				},
				"format": map[string]any{
					"type":        "string",
					"enum":        []string{"text", "markdown", "html"},
					"description": "The format to return the content in. Defaults to markdown.",
				},
				"timeout": map[string]any{
					"type":             "number",
					"exclusiveMinimum": 0,
					"maximum":          120,
					"description":      "Optional timeout in seconds (maximum: 120)",
				},
			},
			"required":             []string{"url"},
			"additionalProperties": false,
		},
		s.handleWebFetch,
	)

	ext.Tool("skill",
		"Load a specialized skill's instructions and resources into the current conversation when the task at hand matches its description.\n\nThe skill ID must match an available skill or a skill explicitly referenced by the user.",
		sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"id": map[string]any{
					"type":        "string",
					"description": "The ID of an available skill or a skill explicitly referenced by the user",
				},
			},
			"required":             []string{"id"},
			"additionalProperties": false,
		},
		s.handleSkill,
	)

	ext.Tool("subagent",
		"Spawns an agent in a child session to work on the specified task.\nSubagents always run in the background: the call returns immediately with a sessionID, and you receive a `<background-result kind=\"subagent\">` message each time the child goes idle, including after later work.\nKeep working on non-overlapping tasks, or briefly tell the user what you launched and end your response. Do not sleep, poll, or proactively check on the child's progress.\nNew child sessions start with fresh context, so include all relevant context and instructions when you don't pass a sessionID.\nPass the returned sessionID to continue that specific child conversation. A follow-up to a running child joins its current run.",
		sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"agent": map[string]any{
					"type":        "string",
					"description": "The type of specialized agent to use for this task. If the user asks for a subagent by a name that is not one of the available subagents, they most likely mean a model: pick a suitable agent and pass the name through the model parameter instead.",
				},
				"description": map[string]any{
					"type":        "string",
					"description": "A short 3-5 word label for the task, displayed to the user",
				},
				"prompt": map[string]any{
					"type":        "string",
					"description": "The task for the subagent to perform",
				},
				"model": map[string]any{
					"type":        "string",
					"description": "NEVER set this unless the user explicitly asks for a particular model or variant. It must be a chat model; image and decision models can't run subagents. The value is written as \"providerID/modelID\", or \"providerID/modelID#variant\" to include a variant. Do not guess the ID: look the model up with the models tool, filtering to your own provider first.",
				},
				"sessionID": map[string]any{
					"type":        "string",
					"pattern":     "^ses",
					"description": "Send a follow-up to an existing subagent, running or finished. Omit to start a new one.",
				},
			},
			"required":             []string{"agent", "description", "prompt"},
			"additionalProperties": false,
		},
		s.handleSubagent,
	)

	ext.Tool("todowrite",
		"Use this tool to create and manage a structured task list for your current coding session.",
		sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"todos": map[string]any{
					"type":        "array",
					"description": "The updated todo list",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"content": map[string]any{
								"type":        "string",
								"description": "Brief description of the task",
							},
							"status": map[string]any{
								"type":        "string",
								"enum":        []string{"pending", "in_progress", "completed", "cancelled"},
								"description": "Current status of the task",
							},
						},
						"required":             []string{"content", "status"},
						"additionalProperties": false,
					},
				},
			},
			"required":             []string{"todos"},
			"additionalProperties": false,
		},
		s.handleTodoWrite,
	)
}

func safeSessionID(ctx sdk.Context) string {
	defer func() { _ = recover() }()
	if id, err := ctx.GetSessionID(); err == nil && id != "" {
		return id
	}
	return ""
}

func resolveToolPath(cwd, p string) string {
	expanded := expandHomePath(strings.TrimSpace(p))
	if expanded == "" {
		return cwd
	}
	if filepath.IsAbs(expanded) {
		return filepath.Clean(expanded)
	}
	if cwd == "" {
		if abs, err := filepath.Abs(expanded); err == nil {
			return abs
		}
		return filepath.Clean(expanded)
	}
	return filepath.Clean(filepath.Join(cwd, expanded))
}

func paramInt(params map[string]any, key string, def int) int {
	v, ok := params[key]
	if !ok || v == nil {
		return def
	}
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return int(i)
		}
	}
	return def
}

func paramHas(params map[string]any, key string) bool {
	if params == nil {
		return false
	}
	v, ok := params[key]
	return ok && v != nil
}

func paramFloat(params map[string]any, key string, def float64) float64 {
	v, ok := params[key]
	if !ok || v == nil {
		return def
	}
	switch n := v.(type) {
	case float64:
		return n
	case int:
		return float64(n)
	case int64:
		return float64(n)
	case json.Number:
		if f, err := n.Float64(); err == nil {
			return f
		}
	}
	return def
}

func paramBool(params map[string]any, key string, def bool) bool {
	v, ok := params[key]
	if !ok || v == nil {
		return def
	}
	if b, ok := v.(bool); ok {
		return b
	}
	return def
}

func (s *runtimeState) handleRead(ctx sdk.Context, params map[string]any) (any, error) {
	rawPath := sdk.Param[string](params, "path")
	if strings.TrimSpace(rawPath) == "" {
		rawPath = sdk.Param[string](params, "filePath")
	}
	if strings.TrimSpace(rawPath) == "" {
		return nil, sdk.NewToolError("path is required")
	}
	cwd := s.effectiveCwd(ctx)
	absPath := resolveToolPath(cwd, rawPath)

	if err := s.checkPermission(ctx, "read", absPath); err != nil {
		return nil, sdk.NewToolError(err.Error())
	}

	info, err := os.Stat(absPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if suggestions := suggestSimilarFiles(absPath); len(suggestions) > 0 {
				return nil, sdk.NewToolError(fmt.Sprintf("file not found: %s\n\nDid you mean one of these?\n%s", absPath, strings.Join(suggestions, "\n")))
			}
		}
		return nil, sdk.NewToolError(fmt.Sprintf("failed to read %s: %v", absPath, err))
	}

	if info.IsDir() {
		entries, err := os.ReadDir(absPath)
		if err != nil {
			return nil, sdk.NewToolError(fmt.Sprintf("failed to read directory %s: %v", absPath, err))
		}
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() {
				name += "/"
			}
			names = append(names, name)
		}
		sort.Strings(names)

		total := len(names)
		offset := paramInt(params, "offset", 1)
		if offset < 0 {
			offset = total + offset + 1
		}
		if offset < 1 {
			offset = 1
		}
		limit := paramInt(params, "limit", defaultReadLimit)
		if !paramHas(params, "limit") || limit > defaultReadLimit {
			limit = defaultReadLimit
		}
		if limit < 0 {
			limit = 0
		}
		start := offset - 1
		if start > total {
			start = total
		}
		end := start + limit
		if end > total {
			end = total
		}
		slice := names[start:end]

		var b strings.Builder
		for i, n := range slice {
			if i > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(n)
		}
		if end < total {
			fmt.Fprintf(&b, "\n\n[Output truncated. Continue reading with offset: %d]", end+1)
		}
		return sdk.ToolResult{
			Content: b.String(),
			Preview: fmt.Sprintf("%s (%d entries)", filepath.Base(absPath), total),
		}, nil
	}

	data, err := os.ReadFile(absPath)
	if err != nil {
		return nil, sdk.NewToolError(fmt.Sprintf("failed to read file %s: %v", absPath, err))
	}
	if isBinaryContent(data) {
		return nil, sdk.NewToolError(fmt.Sprintf("cannot read binary file: %s (%d bytes)", absPath, len(data)))
	}

	s.markRead(absPath)

	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	lines := strings.Split(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" && strings.HasSuffix(text, "\n") {
		lines = lines[:len(lines)-1]
	}
	totalLines := len(lines)

	offset := paramInt(params, "offset", 1)
	if offset < 0 {
		offset = totalLines + offset + 1
	}
	if offset < 1 {
		offset = 1
	}
	limit := paramInt(params, "limit", defaultReadLimit)
	if !paramHas(params, "limit") {
		limit = defaultReadLimit
	}
	if limit > defaultReadLimit {
		limit = defaultReadLimit
	}
	if limit < 0 {
		limit = 0
	}

	maxBytes := s.maxOutputBytes()
	startIdx := offset - 1
	if startIdx > totalLines {
		startIdx = totalLines
	}

	var body strings.Builder
	writtenBytes := 0
	lastLine := startIdx
	truncated := false

	for i := startIdx; i < totalLines && (i-startIdx) < limit; i++ {
		line := lines[i]
		var formatted string
		if len(line) > maxBytes {
			excerpt := line
			if len(excerpt) > defaultMaxLineChars {
				excerpt = excerpt[:defaultMaxLineChars]
			}
			formatted = fmt.Sprintf("%d: %s... [Line %d is %d bytes, exceeding %d byte limit. Use offset: %d to continue past this line.]\n",
				i+1, excerpt, i+1, len(line), maxBytes, i+2)
			if writtenBytes > 0 {
				truncated = true
				break
			}
			body.WriteString(formatted)
			writtenBytes += len(formatted)
			lastLine = i + 1
			if i+1 < totalLines {
				truncated = true
			}
			break
		}
		if len(line) > defaultMaxLineChars {
			line = line[:defaultMaxLineChars] + "... (line truncated)"
		}
		formatted = fmt.Sprintf("%d: %s\n", i+1, line)
		if writtenBytes+len(formatted) > maxBytes && i > startIdx {
			truncated = true
			break
		}
		body.WriteString(formatted)
		writtenBytes += len(formatted)
		lastLine = i + 1
	}
	if lastLine < totalLines {
		truncated = true
	}

	var out strings.Builder
	displayStart := offset
	displayEnd := lastLine
	if totalLines == 0 || displayEnd < displayStart {
		displayStart = 0
		displayEnd = 0
	}
	fmt.Fprintf(&out, "Read file %s, lines %d-%d\n", absPath, displayStart, displayEnd)
	out.WriteString(strings.TrimRight(body.String(), "\n"))
	if truncated && lastLine < totalLines {
		fmt.Fprintf(&out, "\n\n[Output truncated. Continue reading with offset: %d]", lastLine+1)
	}

	// Discover any upward AGENTS.md / CLAUDE.md not yet seen in this session.
	if extra := s.collectUpwardInstructions(absPath); extra != "" {
		out.WriteString("\n\n")
		out.WriteString(extra)
	}

	return sdk.ToolResult{
		Content: out.String(),
		Preview: fmt.Sprintf("%s (%d lines)", filepath.Base(absPath), totalLines),
	}, nil
}

func suggestSimilarFiles(absPath string) []string {
	dir := filepath.Dir(absPath)
	base := strings.ToLower(filepath.Base(absPath))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var suggestions []string
	for _, e := range entries {
		name := e.Name()
		lower := strings.ToLower(name)
		if strings.Contains(lower, base) || strings.Contains(base, lower) {
			suggestions = append(suggestions, filepath.Join(dir, name))
			if len(suggestions) >= 3 {
				break
			}
		}
	}
	return suggestions
}

func (s *runtimeState) handleWrite(ctx sdk.Context, params map[string]any) (any, error) {
	rawPath := sdk.Param[string](params, "path")
	if strings.TrimSpace(rawPath) == "" {
		rawPath = sdk.Param[string](params, "filePath")
	}
	content := sdk.Param[string](params, "content")
	if strings.TrimSpace(rawPath) == "" {
		return nil, sdk.NewToolError("path is required")
	}
	cwd := s.effectiveCwd(ctx)
	absPath := resolveToolPath(cwd, rawPath)

	relPath := absPath
	if r, err := filepath.Rel(cwd, absPath); err == nil && !strings.HasPrefix(r, "..") {
		relPath = r
	}
	if err := s.checkPermission(ctx, "edit", relPath); err != nil {
		return nil, sdk.NewToolError(err.Error())
	}

	oldContent := ""
	if existing, err := os.ReadFile(absPath); err == nil {
		oldContent = string(existing)
	}
	s.snapshotBeforeEdit(absPath)

	dir := filepath.Dir(absPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, sdk.NewToolError(fmt.Sprintf("failed to create directory %s: %v", dir, err))
	}

	if err := atomicWriteFile(absPath, []byte(content), 0o644); err != nil {
		return nil, sdk.NewToolError(fmt.Sprintf("failed to write %s: %v", absPath, err))
	}

	s.recordModifiedFile(ctx, absPath)
	s.runFormattersForFile(absPath)
	patch := buildUnifiedDiff(absPath, oldContent, content)

	return sdk.ToolResult{
		Content: "Wrote file successfully.",
		Preview: fmt.Sprintf("wrote %s (%d bytes)", filepath.Base(absPath), len(content)),
		Details: map[string]any{
			"path":     absPath,
			"filePath": absPath,
			"patch":    patch,
		},
	}, nil
}

// handleBash delegates to handleShell for internal callers.
func (s *runtimeState) handleBash(ctx sdk.Context, params map[string]any) (any, error) {
	return s.handleShell(ctx, params)
}

func (s *runtimeState) handleShell(ctx sdk.Context, params map[string]any) (any, error) {
	command := sdk.Param[string](params, "command")
	if strings.TrimSpace(command) == "" {
		return nil, sdk.NewToolError("command is required")
	}
	cwd := s.effectiveCwd(ctx)
	workdir := sdk.Param[string](params, "workdir")
	if strings.TrimSpace(workdir) != "" {
		workdir = resolveToolPath(cwd, workdir)
	} else {
		workdir = cwd
	}

	if err := s.checkPermission(ctx, "shell", command); err != nil {
		return nil, sdk.NewToolError(err.Error())
	}

	timeoutMs := paramInt(params, "timeout", defaultShellTimeoutMs)
	if timeoutMs <= 0 {
		timeoutMs = defaultShellTimeoutMs
	}
	background := paramBool(params, "background", false)
	sessionID := safeSessionID(ctx)
	if background {
		bg, err := bgShells.start(command, workdir, time.Duration(timeoutMs)*time.Millisecond, sessionID)
		if err != nil {
			return nil, sdk.NewToolError(fmt.Sprintf("failed to start background command: %v", err))
		}
		return sdk.ToolResult{
			Content: fmt.Sprintf("Command started in background.\nshellID: %s\npid: %d\noutputPath: %s", bg.ID, bg.PID, bg.OutputPath),
			Preview: fmt.Sprintf("bg %s (pid %d)", bg.ID, bg.PID),
			Details: map[string]any{
				"shellID":    bg.ID,
				"pid":        bg.PID,
				"outputPath": bg.OutputPath,
				"background": true,
				"workdir":    workdir,
			},
		}, nil
	}

	timeout := time.Duration(timeoutMs) * time.Millisecond
	cmd := buildShellCmd(command, workdir, sessionID)
	setProcAttr(cmd)
	tmpFile, err := os.CreateTemp("", "opencode-shell-*.log")
	if err != nil {
		return nil, sdk.NewToolError(fmt.Sprintf("failed to create output buffer: %v", err))
	}
	tmpPath := tmpFile.Name()
	cmd.Stdout = tmpFile
	cmd.Stderr = tmpFile

	if err := cmd.Start(); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return nil, sdk.NewToolError(fmt.Sprintf("failed to start command: %v", err))
	}

	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	reqDone := ctx.Done()
	select {
	case waitErr := <-waitCh:
		_ = tmpFile.Close()
		rawBytes, _ := os.ReadFile(tmpPath)
		rawOut := string(rawBytes)
		outStr, truncated, savedPath := capShellOutput(rawOut, s.maxOutputBytes(), s.maxOutputLines(), tmpPath)
		if !truncated {
			_ = os.Remove(tmpPath)
			savedPath = ""
		}
		if strings.TrimSpace(outStr) == "" {
			outStr = "(no output)"
		}

		exitCode := 0
		if waitErr != nil {
			var exitErr *exec.ExitError
			if errors.As(waitErr, &exitErr) {
				exitCode = exitErr.ExitCode()
			} else {
				exitCode = -1
			}
		}

		var meta []string
		if exitCode != 0 {
			meta = append(meta, fmt.Sprintf("Exit code: %d", exitCode))
		}
		if savedPath != "" {
			meta = append(meta, fmt.Sprintf("Full output saved to: %s", savedPath))
		}
		if len(meta) > 0 {
			outStr = fmt.Sprintf("%s\n\n<shell_metadata>\n%s\n</shell_metadata>", outStr, strings.Join(meta, "\n"))
		}

		details := map[string]any{
			"exitCode": exitCode,
			"timedOut": false,
			"workdir":  workdir,
		}
		if savedPath != "" {
			details["outputPath"] = savedPath
		}
		return sdk.ToolResult{
			Content: outStr,
			Preview: truncateSingleLine(outStr, 120),
			Details: details,
		}, nil

	case <-timer.C:
		// Foreground timeout transitions to background!
		bg := bgShells.adopt(cmd, tmpFile, tmpPath, waitCh, command, workdir)
		return sdk.ToolResult{
			Content: fmt.Sprintf("Command still running after %d ms; moved to background.\nshellID: %s\npid: %d\noutputPath: %s", timeoutMs, bg.ID, bg.PID, bg.OutputPath),
			Preview: fmt.Sprintf("moved to bg %s (pid %d)", bg.ID, bg.PID),
			Details: map[string]any{
				"shellID":    bg.ID,
				"pid":        bg.PID,
				"outputPath": bg.OutputPath,
				"timedOut":   true,
				"background": true,
				"workdir":    workdir,
			},
		}, nil

	case <-reqDone:
		killProcessGroup(cmd)
		<-waitCh
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return nil, sdk.NewToolError("command cancelled")
	}
}

func buildShellCmd(command, workdir, sessionID string) *exec.Cmd {
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.Command("cmd.exe", "/C", command)
	} else {
		shell := os.Getenv("SHELL")
		if shell == "" {
			shell = "/bin/sh"
		}
		cmd = exec.Command(shell, "-c", command)
	}
	if workdir != "" {
		cmd.Dir = workdir
	}
	env := os.Environ()
	if sessionID != "" {
		env = append(env, "OPENCODE_SESSION_ID="+sessionID)
	}
	cmd.Env = env
	return cmd
}

func capShellOutput(s string, maxBytes, maxLines int, existingPath string) (string, bool, string) {
	if maxBytes <= 0 {
		maxBytes = defaultMaxOutputByte
	}
	if maxLines <= 0 {
		maxLines = defaultReadLimit
	}
	lines := strings.Split(s, "\n")
	truncated := false
	if len(lines) > maxLines {
		lines = lines[:maxLines]
		truncated = true
	}
	out := strings.Join(lines, "\n")
	if len(out) > maxBytes {
		out = out[:maxBytes]
		truncated = true
	}
	if truncated {
		out += fmt.Sprintf("\n... (output truncated; full output saved to %s)", existingPath)
		return out, true, existingPath
	}
	return out, false, ""
}

func (s *runtimeState) handleTodoWrite(ctx sdk.Context, params map[string]any) (any, error) {
	if err := s.checkPermission(ctx, "todowrite", "*"); err != nil {
		return nil, sdk.NewToolError(err.Error())
	}

	rawTodos, ok := params["todos"]
	if !ok {
		return nil, sdk.NewToolError("todos is required")
	}
	encoded, err := json.Marshal(rawTodos)
	if err != nil {
		return nil, sdk.NewToolError(fmt.Sprintf("invalid todos: %v", err))
	}
	var todos []TodoItem
	if err := json.Unmarshal(encoded, &todos); err != nil {
		return nil, sdk.NewToolError(fmt.Sprintf("invalid todos array: %v", err))
	}

	s.setTodos(ctx, todos)
	pretty, _ := json.MarshalIndent(todos, "", "  ")
	return sdk.ToolResult{
		Content: string(pretty),
		Preview: fmt.Sprintf("%d todo(s)", len(todos)),
		Details: map[string]any{"todos": todos},
	}, nil
}

func (s *runtimeState) handleSkill(ctx sdk.Context, params map[string]any) (any, error) {
	id := strings.TrimSpace(sdk.Param[string](params, "id"))
	if id == "" {
		id = strings.TrimSpace(sdk.Param[string](params, "name"))
	}
	if id == "" {
		return nil, sdk.NewToolError("id is required")
	}
	if err := s.checkPermission(ctx, "skill", id); err != nil {
		return nil, sdk.NewToolError(err.Error())
	}

	cfg := s.getConfig()
	sk, ok := cfg.DiscoveredSkills[id]
	if !ok {
		available := make([]string, 0, len(cfg.DiscoveredSkills))
		for k := range cfg.DiscoveredSkills {
			available = append(available, k)
		}
		sort.Strings(available)
		return nil, sdk.NewToolError(fmt.Sprintf("skill %q not found (available: %s)", id, strings.Join(available, ", ")))
	}

	// Collect up to 10 sibling files in the skill directory.
	var files []string
	_ = filepath.WalkDir(sk.BaseDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || path == sk.SourcePath {
			return nil
		}
		if len(files) >= 10 {
			return filepath.SkipAll
		}
		files = append(files, path)
		return nil
	})

	var b strings.Builder
	fmt.Fprintf(&b, "<skill_content name=%q>\n", sk.Name)
	fmt.Fprintf(&b, "<base_dir>%s</base_dir>\n", sk.BaseDir)
	fmt.Fprintf(&b, "# Skill: %s\n\n", sk.Name)
	b.WriteString(sk.Content)
	if len(files) > 0 {
		b.WriteString("\n\n<skill_files>\n")
		for _, f := range files {
			fmt.Fprintf(&b, "<file>%s</file>\n", f)
		}
		b.WriteString("</skill_files>")
	}
	b.WriteString("\n</skill_content>")

	return sdk.ToolResult{
		Content: b.String(),
		Preview: fmt.Sprintf("loaded skill %s", sk.Name),
	}, nil
}

func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".pig-opencode-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

func isBinaryContent(data []byte) bool {
	sample := data
	if len(sample) > 4096 {
		sample = sample[:4096]
	}
	if bytes.IndexByte(sample, 0) >= 0 {
		return true
	}
	return !utf8.Valid(sample)
}

func capOutput(s string, maxBytes, maxLines int) string {
	if maxBytes <= 0 {
		maxBytes = defaultMaxOutputByte
	}
	if maxLines <= 0 {
		maxLines = defaultReadLimit
	}
	lines := strings.Split(s, "\n")
	truncated := false
	if len(lines) > maxLines {
		lines = lines[:maxLines]
		truncated = true
	}
	out := strings.Join(lines, "\n")
	if len(out) > maxBytes {
		out = out[:maxBytes]
		truncated = true
	}
	if truncated {
		out += "\n... (output truncated)"
	}
	return out
}
