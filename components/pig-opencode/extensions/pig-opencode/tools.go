package pigopencode

import (
	"bytes"
	"context"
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
	defaultReadLimit     = 2000
	defaultMaxLineChars  = 2000
	defaultMaxOutputByte = 50 * 1024
	defaultBashTimeoutMs = 120000
)

// TodoItem mirrors OpenCode's todowrite item schema.
type TodoItem struct {
	Content  string `json:"content"`
	Status   string `json:"status"`
	Priority string `json:"priority"`
}

func (s *runtimeState) registerTools(ext *sdk.Extension) {
	ext.Tool("read",
		"Reads a file or directory from the local filesystem. Supports line offset (1-indexed) and limit.",
		sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"filePath": map[string]any{
					"type":        "string",
					"description": "The absolute or relative path to the file or directory to read",
				},
				"offset": map[string]any{
					"type":        "integer",
					"minimum":     0,
					"description": "The line number to start reading from (1-indexed)",
				},
				"limit": map[string]any{
					"type":        "integer",
					"minimum":     0,
					"description": "The maximum number of lines to read (defaults to 2000)",
				},
			},
			"required": []string{"filePath"},
		},
		s.handleRead,
	)

	ext.Tool("edit",
		"Performs exact or fuzzy string replacements in files.",
		sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"filePath": map[string]any{
					"type":        "string",
					"description": "The path to the file to modify",
				},
				"oldString": map[string]any{
					"type":        "string",
					"description": "The text to replace",
				},
				"newString": map[string]any{
					"type":        "string",
					"description": "The text to replace it with (must be different from oldString)",
				},
				"replaceAll": map[string]any{
					"type":        "boolean",
					"description": "Replace all occurrences of oldString (default false)",
				},
			},
			"required": []string{"filePath", "oldString", "newString"},
		},
		s.handleEdit,
	)

	ext.Tool("write",
		"Writes a file to the local filesystem, creating parent directories as needed.",
		sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"content": map[string]any{
					"type":        "string",
					"description": "The content to write to the file",
				},
				"filePath": map[string]any{
					"type":        "string",
					"description": "The path to the file to write",
				},
			},
			"required": []string{"content", "filePath"},
		},
		s.handleWrite,
	)

	ext.Tool("bash",
		"Executes a shell command with optional timeout (ms) and working directory.",
		sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"command": map[string]any{
					"type":        "string",
					"description": "The shell command to execute",
				},
				"timeout": map[string]any{
					"type":             "integer",
					"exclusiveMinimum": 0,
					"description":      "Optional timeout in milliseconds (default 120000)",
				},
				"workdir": map[string]any{
					"type":        "string",
					"description": "The working directory to run the command in",
				},
			},
			"required": []string{"command"},
		},
		s.handleBash,
	)

	ext.Tool("glob",
		"Fast file pattern matching tool that works with any codebase size.",
		sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"pattern": map[string]any{
					"type":        "string",
					"description": "The glob pattern to match files against",
				},
				"path": map[string]any{
					"type":        "string",
					"description": "The directory to search in",
				},
			},
			"required": []string{"pattern"},
		},
		s.handleGlob,
	)

	ext.Tool("grep",
		"Fast content search tool using regular expressions.",
		sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"pattern": map[string]any{
					"type":        "string",
					"description": "The regex pattern to search for in file contents",
				},
				"path": map[string]any{
					"type":        "string",
					"description": "The directory to search in",
				},
				"include": map[string]any{
					"type":        "string",
					"description": "File pattern to include in the search (e.g. \"*.js\", \"*.{ts,tsx}\")",
				},
			},
			"required": []string{"pattern"},
		},
		s.handleGrep,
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
								"description": "Current status of the task: pending, in_progress, completed, cancelled",
							},
							"priority": map[string]any{
								"type":        "string",
								"description": "Priority level of the task: high, medium, low",
							},
						},
						"required": []string{"content", "status", "priority"},
					},
				},
			},
			"required": []string{"todos"},
		},
		s.handleTodoWrite,
	)

	ext.Tool("webfetch",
		"Fetches content from a specified URL and returns it as markdown, text, or html.",
		sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"url": map[string]any{
					"type":        "string",
					"description": "The URL to fetch content from",
				},
				"format": map[string]any{
					"type":        "string",
					"enum":        []string{"text", "markdown", "html"},
					"default":     "markdown",
					"description": "The format to return the content in (text, markdown, or html)",
				},
				"timeout": map[string]any{
					"type":        "number",
					"description": "Optional timeout in seconds (max 120)",
				},
			},
			"required": []string{"url"},
		},
		s.handleWebFetch,
	)

	ext.Tool("skill",
		"Load a specialized skill by name to obtain domain-specific instructions.",
		sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"name": map[string]any{
					"type":        "string",
					"description": "The name of the skill to load",
				},
			},
			"required": []string{"name"},
		},
		s.handleSkill,
	)

	ext.Tool("task",
		"Launch a specialized subagent to handle a complex, multi-step task autonomously.",
		sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"description": map[string]any{
					"type":        "string",
					"description": "A short (3-5 words) description of the task",
				},
				"prompt": map[string]any{
					"type":        "string",
					"description": "The task for the agent to perform",
				},
				"subagent_type": map[string]any{
					"type":        "string",
					"description": "The type of specialized agent to use for this task",
				},
				"task_id": map[string]any{
					"type":        "string",
					"description": "Optional task ID to resume an existing subagent session",
				},
				"command": map[string]any{
					"type":        "string",
					"description": "Optional command that triggered this task",
				},
			},
			"required": []string{"description", "prompt", "subagent_type"},
		},
		s.handleTask,
	)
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
	rawPath := sdk.Param[string](params, "filePath")
	if strings.TrimSpace(rawPath) == "" {
		return nil, sdk.NewToolError("filePath is required")
	}
	cwd := s.effectiveCwd(ctx)
	absPath := resolveToolPath(cwd, rawPath)

	if err := s.checkPermission(ctx, "read", absPath); err != nil {
		return nil, sdk.NewToolError(err.Error())
	}

	info, err := os.Stat(absPath)
	if err != nil {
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

		offset := paramInt(params, "offset", 1)
		if offset < 1 {
			offset = 1
		}
		limit := paramInt(params, "limit", defaultReadLimit)
		if limit <= 0 {
			limit = defaultReadLimit
		}
		start := offset - 1
		if start > len(names) {
			start = len(names)
		}
		end := start + limit
		if end > len(names) {
			end = len(names)
		}
		slice := names[start:end]

		var b strings.Builder
		fmt.Fprintf(&b, "<path>%s</path>\n<type>directory</type>\n<entries>\n", absPath)
		for _, n := range slice {
			b.WriteString(n)
			b.WriteByte('\n')
		}
		if end < len(names) {
			fmt.Fprintf(&b, "\n(Showing entries %d-%d of %d. Use offset=%d to continue.)\n", start+1, end, len(names), end+1)
		} else {
			fmt.Fprintf(&b, "\n(End of directory - total %d entries)\n", len(names))
		}
		b.WriteString("</entries>")
		return sdk.ToolResult{
			Content: b.String(),
			Preview: fmt.Sprintf("%s (%d entries)", filepath.Base(absPath), len(names)),
		}, nil
	}

	data, err := os.ReadFile(absPath)
	if err != nil {
		return nil, sdk.NewToolError(fmt.Sprintf("failed to read file %s: %v", absPath, err))
	}
	if isBinaryContent(data) {
		return nil, sdk.NewToolError(fmt.Sprintf("cannot read binary file: %s (%d bytes)", absPath, len(data)))
	}

	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	lines := strings.Split(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" && strings.HasSuffix(text, "\n") {
		lines = lines[:len(lines)-1]
	}
	totalLines := len(lines)

	offset := paramInt(params, "offset", 1)
	if offset < 1 {
		offset = 1
	}
	limit := paramInt(params, "limit", defaultReadLimit)
	if limit <= 0 {
		limit = defaultReadLimit
	}

	maxBytes := s.maxOutputBytes()
	startIdx := offset - 1
	if startIdx > totalLines {
		startIdx = totalLines
	}

	var b strings.Builder
	fmt.Fprintf(&b, "<path>%s</path>\n<type>file</type>\n<content>\n", absPath)
	writtenBytes := 0
	lastLine := startIdx
	truncatedByBytes := false

	for i := startIdx; i < totalLines && (i-startIdx) < limit; i++ {
		line := lines[i]
		if len(line) > defaultMaxLineChars {
			line = line[:defaultMaxLineChars] + "... (line truncated)"
		}
		formatted := fmt.Sprintf("%d: %s\n", i+1, line)
		if writtenBytes+len(formatted) > maxBytes && i > startIdx {
			truncatedByBytes = true
			break
		}
		b.WriteString(formatted)
		writtenBytes += len(formatted)
		lastLine = i + 1
	}

	if lastLine >= totalLines && !truncatedByBytes {
		fmt.Fprintf(&b, "\n(End of file - total %d lines)\n", totalLines)
	} else {
		fmt.Fprintf(&b, "\n(Showing lines %d-%d of %d. Use offset=%d to continue.)\n", offset, lastLine, totalLines, lastLine+1)
	}
	b.WriteString("</content>")

	// Discover any upward AGENTS.md not yet seen in this session.
	if extra := s.discoverUpwardAgentsMD(absPath, cwd); extra != "" {
		b.WriteString("\n\n")
		b.WriteString(extra)
	}

	return sdk.ToolResult{
		Content: b.String(),
		Preview: fmt.Sprintf("%s (%d lines)", filepath.Base(absPath), totalLines),
	}, nil
}

func (s *runtimeState) handleWrite(ctx sdk.Context, params map[string]any) (any, error) {
	rawPath := sdk.Param[string](params, "filePath")
	content := sdk.Param[string](params, "content")
	if strings.TrimSpace(rawPath) == "" {
		return nil, sdk.NewToolError("filePath is required")
	}
	cwd := s.effectiveCwd(ctx)
	absPath := resolveToolPath(cwd, rawPath)

	if err := s.checkPermission(ctx, "write", absPath); err != nil {
		return nil, sdk.NewToolError(err.Error())
	}

	oldContent := ""
	if existing, err := os.ReadFile(absPath); err == nil {
		oldContent = string(existing)
	}

	dir := filepath.Dir(absPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, sdk.NewToolError(fmt.Sprintf("failed to create directory %s: %v", dir, err))
	}

	if err := atomicWriteFile(absPath, []byte(content), 0o644); err != nil {
		return nil, sdk.NewToolError(fmt.Sprintf("failed to write %s: %v", absPath, err))
	}

	s.recordModifiedFile(ctx, absPath)
	patch := buildUnifiedDiff(absPath, oldContent, content)

	return sdk.ToolResult{
		Content: "Wrote file successfully.",
		Preview: fmt.Sprintf("wrote %s (%d bytes)", filepath.Base(absPath), len(content)),
		Details: map[string]any{
			"filePath": absPath,
			"patch":    patch,
		},
	}, nil
}

func (s *runtimeState) handleBash(ctx sdk.Context, params map[string]any) (any, error) {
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

	if err := s.checkPermission(ctx, "bash", command); err != nil {
		return nil, sdk.NewToolError(err.Error())
	}

	timeoutMs := paramInt(params, "timeout", defaultBashTimeoutMs)
	if timeoutMs <= 0 {
		timeoutMs = defaultBashTimeoutMs
	}
	timeout := time.Duration(timeoutMs) * time.Millisecond

	execCtx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	// Cancel if the SDK request context is cancelled.
	done := make(chan struct{})
	defer close(done)
	if reqDone := ctx.Done(); reqDone != nil {
		go func() {
			select {
			case <-reqDone:
				cancel()
			case <-done:
			}
		}()
	}

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(execCtx, "cmd.exe", "/C", command)
	} else {
		shell := os.Getenv("SHELL")
		if shell == "" {
			shell = "/bin/sh"
		}
		cmd = exec.CommandContext(execCtx, shell, "-c", command)
	}
	if workdir != "" {
		cmd.Dir = workdir
	}
	setProcAttr(cmd)

	var combined bytes.Buffer
	cmd.Stdout = &combined
	cmd.Stderr = &combined

	if err := cmd.Start(); err != nil {
		return nil, sdk.NewToolError(fmt.Sprintf("failed to start command: %v", err))
	}

	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()

	var waitErr error
	timedOut := false
	select {
	case waitErr = <-waitCh:
	case <-execCtx.Done():
		timedOut = errors.Is(execCtx.Err(), context.DeadlineExceeded)
		killProcessGroup(cmd)
		waitErr = <-waitCh
	}

	outStr := capOutput(combined.String(), s.maxOutputBytes(), s.maxOutputLines())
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
	if timedOut {
		meta = append(meta, fmt.Sprintf("Command timed out after %d ms", timeoutMs))
	}
	if exitCode != 0 {
		meta = append(meta, fmt.Sprintf("Exit code: %d", exitCode))
	}
	if len(meta) > 0 {
		outStr = fmt.Sprintf("%s\n\n<shell_metadata>\n%s\n</shell_metadata>", outStr, strings.Join(meta, "\n"))
	}

	return sdk.ToolResult{
		Content: outStr,
		Preview: truncateSingleLine(outStr, 120),
		Details: map[string]any{
			"exitCode": exitCode,
			"timedOut": timedOut,
			"workdir":  workdir,
		},
	}, nil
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
	name := strings.TrimSpace(sdk.Param[string](params, "name"))
	if name == "" {
		return nil, sdk.NewToolError("name is required")
	}
	if err := s.checkPermission(ctx, "skill", name); err != nil {
		return nil, sdk.NewToolError(err.Error())
	}

	cfg := s.getConfig()
	sk, ok := cfg.DiscoveredSkills[name]
	if !ok {
		available := make([]string, 0, len(cfg.DiscoveredSkills))
		for k := range cfg.DiscoveredSkills {
			available = append(available, k)
		}
		sort.Strings(available)
		return nil, sdk.NewToolError(fmt.Sprintf("skill %q not found (available: %s)", name, strings.Join(available, ", ")))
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
	fmt.Fprintf(&b, "# Skill: %s\n\n", sk.Name)
	b.WriteString(sk.Content)
	fmt.Fprintf(&b, "\n\nBase directory: %s\n", sk.BaseDir)
	b.WriteString("<skill_files>\n")
	for _, f := range files {
		fmt.Fprintf(&b, "<file>%s</file>\n", f)
	}
	b.WriteString("</skill_files>\n</skill_content>")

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
