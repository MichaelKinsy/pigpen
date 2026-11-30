package pigopencode

import (
	"context"
	"fmt"
	"html"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/MichaelKinsy/PiG/extensions/sdk"
)

const (
	maxWebFetchBytes   = 5 * 1024 * 1024
	defaultWebFetchSec = 30.0
	maxWebFetchSec     = 120.0
	openCodeUserAgent  = "opencode"
)

var (
	reScriptStyle = regexp.MustCompile(`(?is)<(script|style|noscript|svg)[^>]*>.*?</(script|style|noscript|svg)>`)
	reHeading     = regexp.MustCompile(`(?is)<h([1-6])[^>]*>(.*?)</h[1-6]>`)
	reLink        = regexp.MustCompile(`(?is)<a[^>]*href=["']([^"']+)["'][^>]*>(.*?)</a>`)
	reCodeBlock   = regexp.MustCompile(`(?is)<pre[^>]*><code[^>]*>(.*?)</code></pre>`)
	reInlineCode  = regexp.MustCompile(`(?is)<code[^>]*>(.*?)</code>`)
	reListItem    = regexp.MustCompile(`(?is)<li[^>]*>(.*?)</li>`)
	reBlockTag    = regexp.MustCompile(`(?is)</?(p|div|section|article|br|hr|tr|table|ul|ol|blockquote)[^>]*>`)
	reAnyTag      = regexp.MustCompile(`(?s)<[^>]+>`)
	reMultiBlank  = regexp.MustCompile(`\n{3,}`)
)

func (s *runtimeState) handleWebFetch(ctx sdk.Context, params map[string]any) (any, error) {
	rawURL := strings.TrimSpace(sdk.Param[string](params, "url"))
	if rawURL == "" {
		return nil, sdk.NewToolError("url is required")
	}
	if !strings.HasPrefix(rawURL, "http://") && !strings.HasPrefix(rawURL, "https://") {
		return nil, sdk.NewToolError("url must start with http:// or https://")
	}

	format := strings.ToLower(strings.TrimSpace(sdk.Param[string](params, "format")))
	if format == "" {
		format = "markdown"
	}
	if format != "markdown" && format != "text" && format != "html" {
		return nil, sdk.NewToolError(fmt.Sprintf("unsupported format %q (must be text, markdown, or html)", format))
	}

	if err := s.checkPermission(ctx, "webfetch", rawURL); err != nil {
		return nil, sdk.NewToolError(err.Error())
	}

	timeoutSec := paramFloat(params, "timeout", defaultWebFetchSec)
	if timeoutSec <= 0 {
		timeoutSec = defaultWebFetchSec
	}
	if timeoutSec > maxWebFetchSec {
		timeoutSec = maxWebFetchSec
	}

	reqCtx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutSec*float64(time.Second)))
	defer cancel()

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

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, sdk.NewToolError(fmt.Sprintf("invalid url %q: %v", rawURL, err))
	}
	req.Header.Set("User-Agent", openCodeUserAgent)
	switch format {
	case "markdown":
		req.Header.Set("Accept", "text/markdown;q=1.0, text/plain;q=0.8, text/html;q=0.7, */*;q=0.1")
	case "text":
		req.Header.Set("Accept", "text/plain;q=1.0, text/html;q=0.8, */*;q=0.1")
	case "html":
		req.Header.Set("Accept", "text/html;q=1.0, */*;q=0.1")
	}

	client := &http.Client{
		Timeout: time.Duration(timeoutSec * float64(time.Second)),
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, sdk.NewToolError(fmt.Sprintf("webfetch failed: %v", err))
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, sdk.NewToolError(fmt.Sprintf("webfetch HTTP %d %s", resp.StatusCode, resp.Status))
	}

	limited := io.LimitReader(resp.Body, maxWebFetchBytes+1)
	bodyBytes, err := io.ReadAll(limited)
	if err != nil {
		return nil, sdk.NewToolError(fmt.Sprintf("failed reading response body: %v", err))
	}
	if len(bodyBytes) > maxWebFetchBytes {
		return nil, sdk.NewToolError("response body exceeds 5MB limit")
	}

	contentType := strings.ToLower(resp.Header.Get("Content-Type"))
	rawBody := string(bodyBytes)

	var out string
	switch format {
	case "html":
		out = rawBody
	case "text":
		if strings.Contains(contentType, "html") || looksLikeHTML(rawBody) {
			out = htmlToText(rawBody)
		} else {
			out = rawBody
		}
	default: // markdown
		if strings.Contains(contentType, "html") || looksLikeHTML(rawBody) {
			out = htmlToMarkdown(rawBody)
		} else {
			out = rawBody
		}
	}

	out = capOutput(out, s.maxOutputBytes(), s.maxOutputLines())
	return sdk.ToolResult{
		Content: out,
		Preview: fmt.Sprintf("fetched %s (%d bytes)", rawURL, len(out)),
		Details: map[string]any{
			"url":         rawURL,
			"status":      resp.StatusCode,
			"contentType": contentType,
			"format":      format,
		},
	}, nil
}

func looksLikeHTML(s string) bool {
	trimmed := strings.TrimSpace(strings.ToLower(s))
	return strings.HasPrefix(trimmed, "<!doctype html") || strings.HasPrefix(trimmed, "<html")
}

func htmlToMarkdown(raw string) string {
	s := reScriptStyle.ReplaceAllString(raw, "")
	s = reCodeBlock.ReplaceAllStringFunc(s, func(m string) string {
		sub := reCodeBlock.FindStringSubmatch(m)
		if len(sub) < 2 {
			return m
		}
		return "\n```\n" + html.UnescapeString(reAnyTag.ReplaceAllString(sub[1], "")) + "\n```\n"
	})
	s = reHeading.ReplaceAllStringFunc(s, func(m string) string {
		sub := reHeading.FindStringSubmatch(m)
		if len(sub) < 3 {
			return m
		}
		level := int(sub[1][0] - '0')
		if level < 1 || level > 6 {
			level = 1
		}
		return "\n" + strings.Repeat("#", level) + " " + strings.TrimSpace(reAnyTag.ReplaceAllString(sub[2], "")) + "\n"
	})
	s = reLink.ReplaceAllStringFunc(s, func(m string) string {
		sub := reLink.FindStringSubmatch(m)
		if len(sub) < 3 {
			return m
		}
		label := strings.TrimSpace(reAnyTag.ReplaceAllString(sub[2], ""))
		if label == "" {
			label = sub[1]
		}
		return fmt.Sprintf("[%s](%s)", label, sub[1])
	})
	s = reInlineCode.ReplaceAllString(s, "`$1`")
	s = reListItem.ReplaceAllString(s, "\n- $1")
	s = reBlockTag.ReplaceAllString(s, "\n")
	s = reAnyTag.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = reMultiBlank.ReplaceAllString(s, "\n\n")
	return strings.TrimSpace(s)
}

func htmlToText(raw string) string {
	s := reScriptStyle.ReplaceAllString(raw, "")
	s = reBlockTag.ReplaceAllString(s, "\n")
	s = reAnyTag.ReplaceAllString(s, "")
	s = html.UnescapeString(s)
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = reMultiBlank.ReplaceAllString(s, "\n\n")
	return strings.TrimSpace(s)
}
