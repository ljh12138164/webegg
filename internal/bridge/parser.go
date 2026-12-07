package bridge

import (
	"encoding/json"
	"regexp"
	"strings"
)

type ToolCall struct {
	Tool      string         `json:"tool"`
	Arguments map[string]any `json:"arguments"`
	Invalid   bool           `json:"invalid,omitempty"`
	Raw       string         `json:"raw,omitempty"`
}

var (
	reFencedWebegg   = regexp.MustCompile("(?is)```webegg\\s*([\\s\\S]*?)```")
	reFencedGeneric  = regexp.MustCompile("(?is)```(?:json)?\\s*([\\s\\S]*?)```")
	reCompletionMark = regexp.MustCompile(`(?i)\[WebEgg:DONE\]`)
	reDepthTask      = regexp.MustCompile(`分析|修复|实现|重构|检查|浏览|优化|添加|开发|排查|审阅|改造|设计|搭建`)
)

func ExtractToolCall(text string) *ToolCall {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}

	if matches := reFencedWebegg.FindAllStringSubmatch(text, -1); len(matches) > 0 {
		candidate := strings.TrimSpace(matches[len(matches)-1][1])
		return parseToolCallCandidate(candidate)
	}

	if matches := reFencedGeneric.FindAllStringSubmatch(text, -1); len(matches) > 0 {
		for i := len(matches) - 1; i >= 0; i-- {
			candidate := strings.TrimSpace(matches[i][1])
			if strings.HasPrefix(candidate, "webegg\n") || strings.HasPrefix(candidate, "webegg\r\n") {
				candidate = strings.TrimSpace(strings.TrimPrefix(candidate, "webegg"))
				return parseToolCallCandidate(candidate)
			}
			if strings.Contains(candidate, `"tool"`) && strings.Contains(candidate, "webegg_") {
				return parseToolCallCandidate(candidate)
			}
		}
	}

	if strings.HasPrefix(text, "{") && strings.Contains(text, `"tool"`) && strings.Contains(text, "webegg_") {
		return parseToolCallCandidate(text)
	}
	return nil
}

func parseToolCallCandidate(candidate string) *ToolCall {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(candidate), &raw); err != nil {
		return &ToolCall{Invalid: true, Raw: candidate}
	}

	var toolName string
	if toolRaw, ok := raw["tool"]; !ok || json.Unmarshal(toolRaw, &toolName) != nil {
		return &ToolCall{Invalid: true, Raw: candidate}
	}
	if !strings.HasPrefix(toolName, "webegg_") {
		return &ToolCall{Invalid: true, Raw: candidate}
	}

	argsRaw, ok := raw["arguments"]
	if !ok {
		return &ToolCall{Invalid: true, Raw: candidate}
	}
	trimmedArgs := strings.TrimSpace(string(argsRaw))
	if !strings.HasPrefix(trimmedArgs, "{") {
		return &ToolCall{Invalid: true, Raw: candidate}
	}
	var args map[string]any
	if err := json.Unmarshal(argsRaw, &args); err != nil || args == nil {
		return &ToolCall{Invalid: true, Raw: candidate}
	}

	return &ToolCall{
		Tool:      toolName,
		Arguments: args,
		Raw:       candidate,
	}
}

func HasCompletionMarker(text string) bool {
	return reCompletionMark.MatchString(text)
}

func StripCompletionMarker(text string) string {
	cleaned := reCompletionMark.ReplaceAllString(text, "")
	return strings.TrimSpace(cleaned)
}

func StripToolBlocks(text string) string {
	cleaned := reFencedWebegg.ReplaceAllString(text, "")
	cleaned = reFencedGeneric.ReplaceAllStringFunc(cleaned, func(block string) string {
		if strings.Contains(block, `"tool"`) && strings.Contains(block, "webegg_") {
			return ""
		}
		return block
	})
	trimmed := strings.TrimSpace(cleaned)
	if strings.HasPrefix(trimmed, "{") && strings.Contains(trimmed, `"tool"`) && strings.Contains(trimmed, "webegg_") {
		if call := parseToolCallCandidate(trimmed); call != nil && !call.Invalid {
			return ""
		}
	}
	return strings.TrimSpace(cleaned)
}

func NeedsContinuation(text string, toolCount int, taskText string) bool {
	completed := HasCompletionMarker(text)
	requiresDepth := reDepthTask.MatchString(taskText)
	tooShallow := requiresDepth && toolCount < 2
	return !completed || tooShallow
}

var reQuotaLimit = regexp.MustCompile(`(?i)(已达到.*上限|配额.*用尽|quota|rate limit|too many requests|try again later|请稍后再试)`)

func IsQuotaLimited(text string) bool {
	return reQuotaLimit.MatchString(text)
}
