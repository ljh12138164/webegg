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

type fencedBlock struct {
	tag       string
	candidate string
	start     int
	end       int
}

var (
	reFencedGeneric  = regexp.MustCompile("(?is)```[^\\r\\n]*[\\r\\n]?[\\s\\S]*?```")
	reCompletionMark = regexp.MustCompile(`(?i)\[WebEgg:DONE\]`)
	reDepthTask      = regexp.MustCompile(`分析|修复|实现|重构|检查|浏览|优化|添加|开发|排查|审阅|改造|设计|搭建`)
)

func ExtractToolCall(text string) *ToolCall {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}

	blocks := scanFencedBlocks(text)
	for i := len(blocks) - 1; i >= 0; i-- {
		if blocks[i].tag == "webegg" {
			return parseToolCallCandidate(blocks[i].candidate)
		}
	}
	for i := len(blocks) - 1; i >= 0; i-- {
		cand := blocks[i].candidate
		if strings.Contains(cand, `"tool"`) && strings.Contains(cand, "webegg_") {
			return parseToolCallCandidate(cand)
		}
	}

	if strings.HasPrefix(text, "{") && strings.Contains(text, `"tool"`) && strings.Contains(text, "webegg_") {
		return parseToolCallCandidate(text)
	}
	return nil
}

func scanFencedBlocks(text string) []fencedBlock {
	var blocks []fencedBlock
	pos := 0
	for pos < len(text) {
		rel := strings.Index(text[pos:], "```")
		if rel < 0 {
			break
		}
		start := pos + rel
		afterFence := start + 3
		lineEndRel := strings.IndexByte(text[afterFence:], '\n')
		tagRaw := ""
		bodyStart := len(text)
		if lineEndRel >= 0 {
			tagRaw = strings.TrimSpace(strings.TrimSuffix(text[afterFence:afterFence+lineEndRel], "\r"))
			bodyStart = afterFence + lineEndRel + 1
		} else {
			rest := strings.TrimSpace(text[afterFence:])
			if braceIdx := strings.IndexByte(rest, '{'); braceIdx >= 0 {
				tagRaw = strings.TrimSpace(rest[:braceIdx])
				bodyStart = strings.IndexByte(text[afterFence:], '{') + afterFence
			} else {
				tagRaw = rest
			}
		}
		tag := strings.ToLower(tagRaw)
		if strings.HasPrefix(tag, "webegg ") {
			// Handle inline ```webegg {"tool":...} without newline.
			if braceIdx := strings.IndexByte(text[afterFence:], '{'); braceIdx >= 0 {
				tag = "webegg"
				bodyStart = afterFence + braceIdx
			}
		}

		if tag == "webegg" || tag == "json" || tag == "" {
			trimmedOffset := skipASCIIWhitespace(text, bodyStart)
			if trimmedOffset < len(text) && strings.HasPrefix(text[trimmedOffset:], "webegg") {
				afterWord := trimmedOffset + len("webegg")
				if afterWord < len(text) && (text[afterWord] == '\n' || text[afterWord] == '\r' || text[afterWord] == ' ' || text[afterWord] == '\t') {
					tag = "webegg"
					trimmedOffset = skipASCIIWhitespace(text, afterWord)
				}
			}
			if trimmedOffset < len(text) && text[trimmedOffset] == '{' {
				if endBrace := scanBalancedJSONObject(text, trimmedOffset); endBrace > trimmedOffset {
					candidate := text[trimmedOffset : endBrace+1]
					afterJSON := skipASCIIWhitespace(text, endBrace+1)
					blockEnd := afterJSON
					if strings.HasPrefix(text[afterJSON:], "```") {
						blockEnd = afterJSON + 3
					}
					blocks = append(blocks, fencedBlock{
						tag:       tag,
						candidate: candidate,
						start:     start,
						end:       blockEnd,
					})
					pos = blockEnd
					continue
				}
			}
		}

		closeRel := strings.Index(text[bodyStart:], "```")
		if closeRel < 0 {
			if tag == "webegg" {
				blocks = append(blocks, fencedBlock{
					tag:       tag,
					candidate: strings.TrimSpace(text[bodyStart:]),
					start:     start,
					end:       len(text),
				})
			}
			break
		}
		closeStart := bodyStart + closeRel
		blockEnd := closeStart + 3
		if tag == "webegg" || tag == "json" || tag == "" {
			blocks = append(blocks, fencedBlock{
				tag:       tag,
				candidate: strings.TrimSpace(text[bodyStart:closeStart]),
				start:     start,
				end:       blockEnd,
			})
		}
		pos = blockEnd
	}
	return blocks
}

func skipASCIIWhitespace(s string, idx int) int {
	for idx < len(s) {
		switch s[idx] {
		case ' ', '\t', '\r', '\n':
			idx++
		default:
			return idx
		}
	}
	return idx
}

func scanBalancedJSONObject(s string, start int) int {
	if start < 0 || start >= len(s) || s[start] != '{' {
		return -1
	}
	depth := 0
	inString := false
	escaped := false
	for i := start; i < len(s); i++ {
		ch := s[i]
		if inString {
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '"' {
				inString = false
			}
			continue
		}
		switch ch {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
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
	blocks := scanFencedBlocks(text)
	if len(blocks) > 0 {
		var out strings.Builder
		cursor := 0
		for _, blk := range blocks {
			isToolBlock := blk.tag == "webegg" || (strings.Contains(blk.candidate, `"tool"`) && strings.Contains(blk.candidate, "webegg_"))
			if !isToolBlock {
				continue
			}
			if blk.start > cursor {
				out.WriteString(text[cursor:blk.start])
			}
			cursor = blk.end
		}
		if cursor < len(text) {
			out.WriteString(text[cursor:])
		}
		text = out.String()
	}
	trimmed := strings.TrimSpace(text)
	if strings.HasPrefix(trimmed, "{") && strings.Contains(trimmed, `"tool"`) && strings.Contains(trimmed, "webegg_") {
		if call := parseToolCallCandidate(trimmed); call != nil && !call.Invalid {
			return ""
		}
	}
	return strings.TrimSpace(text)
}

func NeedsContinuation(text string, toolCount int, taskText string) bool {
	return NeedsContinuationForScope(text, toolCount, taskText, false)
}

func isPrematureToolStop(text string) bool {
	cleaned := reFencedGeneric.ReplaceAllString(StripToolBlocks(text), "")
	return reFakeToolLimit.MatchString(cleaned) || rePrematureStop.MatchString(cleaned)
}

func NeedsContinuationForScope(text string, toolCount int, taskText string, scopedProject bool) bool {
	completed := HasCompletionMarker(text)
	if isPrematureToolStop(text) {
		return true
	}
	requiresDepth := reDepthTask.MatchString(taskText)
	minTools := 2
	if scopedProject {
		minTools = 1
	}
	tooShallow := requiresDepth && toolCount < minTools
	return !completed || tooShallow
}

var (
	reQuotaLimit    = regexp.MustCompile(`(?i)(?:已达到|已达|已超过|超出).{0,30}(?:上限|限额|配额)|(?:额度|配额|限额).{0,12}(?:用尽|耗尽|已满|已用完)|\b(?:reached|exceeded)\s+(?:(?:your|the|a|usage|message|prompt|rate|daily|hourly|current)\s+)*limit\b|\b(?:limit|quota)\s+(?:has\s+been\s+)?(?:exceeded|reached|exhausted)\b|\btoo\s+many\s+requests\b`)
	reFakeToolLimit = regexp.MustCompile(`(?i)(?:工具调用|调用次数).{0,20}(?:(?:已达|达到|单轮).{0,15}上限|(?:额度|配额|限额|次数).{0,12}(?:用尽|耗尽|已满|已用完|不足)|剩余\s*0\s*次)|已达(?:到)?单轮上限|tool\s*call\s*limit`)
	rePrematureStop = regexp.MustCompile(`(?i)(?:尚未(?:修改任何代码|执行.{0,12}修改)|还未修改任何代码|下一轮需读取|下一轮(?:可)?继续完成|下轮继续|下一轮再(?:继续|完成))`)
)

func IsQuotaLimited(text string) bool {
	if HasCompletionMarker(text) {
		return false
	}
	if call := ExtractToolCall(text); call != nil && !call.Invalid {
		return false
	}
	cleaned := reFencedGeneric.ReplaceAllString(StripToolBlocks(text), "")
	if reFakeToolLimit.MatchString(cleaned) {
		return false
	}
	return reQuotaLimit.MatchString(cleaned)
}
