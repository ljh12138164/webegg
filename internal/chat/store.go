package chat

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

var ErrConversationNotFound = errors.New("会话不存在")

type PromptOption struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

type Message struct {
	ID           string         `json:"id"`
	Role         string         `json:"role"`
	Content      string         `json:"content"`
	Thought      string         `json:"thought,omitempty"`
	Options      []PromptOption `json:"options,omitempty"`
	Attachments  []string       `json:"attachments,omitempty"`
	Status       string         `json:"status"`
	CreatedAt    time.Time      `json:"createdAt"`
	Model        string         `json:"model,omitempty"`
	AccountEmail string         `json:"accountEmail,omitempty"`
	Tool         string         `json:"tool,omitempty"`
	Arguments    map[string]any `json:"arguments,omitempty"`
	Result       any            `json:"result,omitempty"`
}

type Conversation struct {
	ID            string            `json:"id"`
	ProjectID     string            `json:"projectId"`
	Provider      string            `json:"provider"`
	Title         string            `json:"title"`
	Model         string            `json:"model,omitempty"`
	GeminiURL     string            `json:"geminiUrl,omitempty"`
	ProfileID     string            `json:"profileId,omitempty"`
	AccountEmail  string            `json:"accountEmail,omitempty"`
	GeminiThreads map[string]string `json:"geminiThreads,omitempty"`
	CreatedAt     time.Time         `json:"createdAt"`
	UpdatedAt     time.Time         `json:"updatedAt"`
	Archived      bool              `json:"archived,omitempty"`
	Initialized   bool              `json:"initialized"`
	Messages      []Message         `json:"messages"`
}

type Summary struct {
	ID           string    `json:"id"`
	ProjectID    string    `json:"projectId"`
	Provider     string    `json:"provider"`
	Title        string    `json:"title"`
	Model        string    `json:"model,omitempty"`
	ProfileID    string    `json:"profileId,omitempty"`
	AccountEmail string    `json:"accountEmail,omitempty"`
	AccountKeys  []string  `json:"accountKeys,omitempty"`
	UpdatedAt    time.Time `json:"updatedAt"`
	Archived     bool      `json:"archived"`
}

type List struct {
	Active   []Summary `json:"active"`
	Archived []Summary `json:"archived"`
}

type Store struct {
	mu            sync.RWMutex
	path          string
	Conversations []Conversation `json:"conversations"`
}

func Open(path string) (*Store, error) {
	store := &Store{path: path, Conversations: make([]Conversation, 0)}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return store, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, store); err != nil {
		return nil, fmt.Errorf("解析会话记录: %w", err)
	}
	if store.Conversations == nil {
		store.Conversations = make([]Conversation, 0)
	}
	return store, nil
}

func (s *Store) List(projectID string) List {
	s.mu.RLock()
	defer s.mu.RUnlock()
	result := List{Active: make([]Summary, 0), Archived: make([]Summary, 0)}
	for _, conversation := range s.Conversations {
		if conversation.ProjectID != projectID {
			continue
		}
		var accountKeys []string
		if len(conversation.GeminiThreads) > 0 {
			accountKeys = make([]string, 0, len(conversation.GeminiThreads))
			for key := range conversation.GeminiThreads {
				accountKeys = append(accountKeys, key)
			}
			sort.Strings(accountKeys)
		}
		summary := Summary{
			ID:           conversation.ID,
			ProjectID:    conversation.ProjectID,
			Provider:     conversation.Provider,
			Title:        conversation.Title,
			Model:        conversation.Model,
			ProfileID:    conversation.ProfileID,
			AccountEmail: conversation.AccountEmail,
			AccountKeys:  accountKeys,
			UpdatedAt:    conversation.UpdatedAt,
			Archived:     conversation.Archived,
		}
		if conversation.Archived {
			result.Archived = append(result.Archived, summary)
		} else {
			result.Active = append(result.Active, summary)
		}
	}
	sort.Slice(result.Active, func(i, j int) bool { return result.Active[i].UpdatedAt.After(result.Active[j].UpdatedAt) })
	sort.Slice(result.Archived, func(i, j int) bool { return result.Archived[i].UpdatedAt.After(result.Archived[j].UpdatedAt) })
	return result
}

func (s *Store) Create(projectID, provider string) (Conversation, error) {
	if provider == "" {
		provider = "gemini"
	}
	now := time.Now().UTC()
	conversation := Conversation{
		ID: "chat_" + randomID(), ProjectID: projectID, Provider: provider, Title: "新会话",
		CreatedAt: now, UpdatedAt: now, Messages: make([]Message, 0),
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Conversations = append(s.Conversations, conversation)
	return conversation, s.saveLocked()
}

func (s *Store) Get(id string) (Conversation, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	conversation, _, ok := s.getLocked(id)
	if !ok {
		return Conversation{}, ErrConversationNotFound
	}
	return cloneConversation(conversation), nil
}

func (s *Store) Archive(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, index, ok := s.getLocked(id)
	if !ok {
		return ErrConversationNotFound
	}
	s.Conversations[index].Archived = true
	s.Conversations[index].UpdatedAt = time.Now().UTC()
	return s.saveLocked()
}

func (s *Store) Restore(id string) (Conversation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	original, _, ok := s.getLocked(id)
	if !ok || !original.Archived {
		return Conversation{}, errors.New("归档会话不存在")
	}
	now := time.Now().UTC()
	restored := cloneConversation(original)
	restored.ID = "chat_" + randomID()
	restored.Title = strings.TrimSuffix(original.Title, "（已删除）") + " · 复活"
	restored.CreatedAt = now
	restored.UpdatedAt = now
	restored.Archived = false
	restored.Initialized = false
	restored.GeminiURL = ""
	restored.ProfileID = ""
	restored.AccountEmail = ""
	restored.GeminiThreads = nil
	s.Conversations = append(s.Conversations, restored)
	return restored, s.saveLocked()
}

func (s *Store) Rename(id, title string) (Conversation, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return Conversation{}, errors.New("会话标题不能为空")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, index, ok := s.getLocked(id)
	if !ok {
		return Conversation{}, ErrConversationNotFound
	}
	s.Conversations[index].Title = conversationTitle(title)
	s.Conversations[index].UpdatedAt = time.Now().UTC()
	if err := s.saveLocked(); err != nil {
		return Conversation{}, err
	}
	return cloneConversation(s.Conversations[index]), nil
}

func (s *Store) Fork(id, upToMessageID string) (Conversation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	original, _, ok := s.getLocked(id)
	if !ok {
		return Conversation{}, ErrConversationNotFound
	}
	cut := len(original.Messages)
	if upToMessageID != "" {
		for i, msg := range original.Messages {
			if msg.ID == upToMessageID {
				cut = i + 1
				break
			}
		}
	}
	now := time.Now().UTC()
	forked := cloneConversation(original)
	forked.ID = "chat_" + randomID()
	forked.Title = strings.TrimSuffix(original.Title, " · 分支") + " · 分支"
	forked.CreatedAt = now
	forked.UpdatedAt = now
	forked.Archived = false
	forked.Initialized = false
	forked.GeminiURL = ""
	forked.ProfileID = ""
	forked.AccountEmail = ""
	forked.GeminiThreads = nil
	if cut < len(forked.Messages) {
		forked.Messages = forked.Messages[:cut]
	}
	s.Conversations = append(s.Conversations, forked)
	if err := s.saveLocked(); err != nil {
		return Conversation{}, err
	}
	return cloneConversation(forked), nil
}

func AccountThreadKey(profileID, accountEmail string) string {
	email := strings.ToLower(strings.TrimSpace(accountEmail))
	if email != "" {
		return "email:" + email
	}
	profile := strings.TrimSpace(profileID)
	if profile == "" {
		profile = "default"
	}
	return "profile:" + profile
}

func (s *Store) SetGeminiSession(conversationID, geminiURL, model string) error {
	return s.SetGeminiSessionForAccount(conversationID, geminiURL, model, "", "")
}

func (s *Store) SetGeminiSessionForAccount(conversationID, geminiURL, model, profileID, accountEmail string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, index, ok := s.getLocked(conversationID)
	if !ok {
		return ErrConversationNotFound
	}
	conv := &s.Conversations[index]
	changed := false
	if geminiURL != "" && conv.GeminiURL != geminiURL {
		conv.GeminiURL = geminiURL
		changed = true
	}
	if model != "" && conv.Model != model {
		conv.Model = model
		changed = true
	}
	profileID = strings.TrimSpace(profileID)
	accountEmail = strings.TrimSpace(accountEmail)
	if geminiURL != "" && profileID != "" && conv.ProfileID != profileID {
		conv.ProfileID = profileID
		changed = true
	}
	if geminiURL != "" && (profileID != "" || accountEmail != "") && !strings.EqualFold(conv.AccountEmail, accountEmail) {
		conv.AccountEmail = accountEmail
		changed = true
	}
	if geminiURL != "" && (profileID != "" || accountEmail != "") {
		key := AccountThreadKey(profileID, accountEmail)
		if conv.GeminiThreads == nil {
			conv.GeminiThreads = make(map[string]string)
		}
		if conv.GeminiThreads[key] != geminiURL {
			conv.GeminiThreads[key] = geminiURL
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return s.saveLocked()
}

// ResolveGeminiURL returns the web thread URL belonging to the current account/profile,
// or empty string when switching to an account that has not yet initialized a web thread.
func (s *Store) ResolveGeminiURL(conversationID, profileID, accountEmail string) (url string, accountSwitched bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	conv, _, ok := s.getLocked(conversationID)
	if !ok {
		return "", false
	}
	effectiveProfile := strings.TrimSpace(profileID)
	if effectiveProfile == "" {
		effectiveProfile = "default"
	}
	effectiveEmail := strings.TrimSpace(accountEmail)

	lastMsgEmail := ""
	for i := len(conv.Messages) - 1; i >= 0; i-- {
		if conv.Messages[i].Role == "assistant" && conv.Messages[i].Status == "complete" && strings.TrimSpace(conv.Messages[i].AccountEmail) != "" {
			lastMsgEmail = strings.TrimSpace(conv.Messages[i].AccountEmail)
			break
		}
	}
	if lastMsgEmail != "" && effectiveEmail != "" && !strings.EqualFold(lastMsgEmail, effectiveEmail) {
		accountSwitched = true
	} else if effectiveEmail == "" && conv.ProfileID != "" && conv.ProfileID != effectiveProfile {
		accountSwitched = true
	}

	if len(conv.GeminiThreads) > 0 {
		key := AccountThreadKey(effectiveProfile, effectiveEmail)
		if mapped, exists := conv.GeminiThreads[key]; exists && mapped != "" {
			return mapped, accountSwitched
		}
		return "", accountSwitched
	}

	if conv.GeminiURL == "" {
		return "", accountSwitched
	}
	ownerEmail := lastMsgEmail
	if ownerEmail == "" {
		ownerEmail = strings.TrimSpace(conv.AccountEmail)
	}
	if effectiveEmail != "" {
		if ownerEmail != "" && !strings.EqualFold(ownerEmail, effectiveEmail) {
			return "", true
		}
		if ownerEmail == "" && ((conv.ProfileID != "" && conv.ProfileID != effectiveProfile) || (conv.ProfileID == "" && effectiveProfile != "default")) {
			return "", conv.ProfileID != "" && conv.ProfileID != effectiveProfile
		}
		return conv.GeminiURL, accountSwitched
	}
	if ownerEmail != "" {
		return "", accountSwitched
	}
	if (conv.ProfileID != "" && conv.ProfileID != effectiveProfile) || (conv.ProfileID == "" && effectiveProfile != "default") {
		return "", conv.ProfileID != "" && conv.ProfileID != effectiveProfile
	}
	return conv.GeminiURL, accountSwitched
}

func (s *Store) SetAssistantMeta(conversationID, model, accountEmail string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	conversation, index, ok := s.getLocked(conversationID)
	if !ok {
		return ErrConversationNotFound
	}
	changed := false
	if model != "" && s.Conversations[index].Model != model {
		s.Conversations[index].Model = model
		changed = true
	}
	for i := len(conversation.Messages) - 1; i >= 0; i-- {
		if conversation.Messages[i].Role == "assistant" && conversation.Messages[i].Status != "complete" {
			if model != "" && conversation.Messages[i].Model != model {
				conversation.Messages[i].Model = model
				changed = true
			}
			if accountEmail != "" && conversation.Messages[i].AccountEmail != accountEmail {
				conversation.Messages[i].AccountEmail = accountEmail
				changed = true
			}
			break
		}
	}
	if !changed {
		return nil
	}
	return s.saveLocked()
}

func (s *Store) SetAssistantExtras(conversationID, thought string, options []PromptOption) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	conversation, index, ok := s.getLocked(conversationID)
	if !ok {
		return ErrConversationNotFound
	}
	targetIdx := -1
	for i := len(conversation.Messages) - 1; i >= 0; i-- {
		if conversation.Messages[i].Role == "assistant" {
			targetIdx = i
			break
		}
	}
	if targetIdx < 0 {
		return nil
	}
	msg := &s.Conversations[index].Messages[targetIdx]
	changed := false
	if thought != "" && msg.Thought != thought {
		msg.Thought = thought
		changed = true
	}
	if options != nil && !promptOptionsEqual(msg.Options, options) {
		copied := make([]PromptOption, len(options))
		copy(copied, options)
		msg.Options = copied
		changed = true
	}
	if !changed {
		return nil
	}
	return s.saveLocked()
}

func (s *Store) ClearConversationOptions(conversationID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, index, ok := s.getLocked(conversationID)
	if !ok {
		return ErrConversationNotFound
	}
	changed := false
	for i := range s.Conversations[index].Messages {
		if len(s.Conversations[index].Messages[i].Options) > 0 {
			s.Conversations[index].Messages[i].Options = nil
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return s.saveLocked()
}

func (s *Store) SetLatestUserAttachments(conversationID string, attachments []string) error {
	if len(attachments) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, index, ok := s.getLocked(conversationID)
	if !ok {
		return ErrConversationNotFound
	}
	for i := len(s.Conversations[index].Messages) - 1; i >= 0; i-- {
		if s.Conversations[index].Messages[i].Role == "user" {
			copied := make([]string, len(attachments))
			copy(copied, attachments)
			s.Conversations[index].Messages[i].Attachments = copied
			return s.saveLocked()
		}
	}
	return nil
}

func promptOptionsEqual(a, b []PromptOption) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (s *Store) EditUserMessage(conversationID, messageID, newContent string) (Conversation, error) {
	newContent = strings.TrimSpace(newContent)
	if newContent == "" {
		return Conversation{}, errors.New("消息不能为空")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, index, ok := s.getLocked(conversationID)
	if !ok || s.Conversations[index].Archived {
		return Conversation{}, ErrConversationNotFound
	}
	msgs := s.Conversations[index].Messages
	targetIdx := -1
	for i, msg := range msgs {
		if msg.ID == messageID && msg.Role == "user" {
			targetIdx = i
			break
		}
	}
	if targetIdx < 0 {
		return Conversation{}, errors.New("未找到要编辑的用户消息")
	}
	msgs[targetIdx].Content = newContent
	msgs[targetIdx].CreatedAt = time.Now().UTC()
	kept := append([]Message(nil), msgs[:targetIdx+1]...)
	kept = append(kept, Message{ID: "msg_" + randomID(), Role: "assistant", Status: "queued", CreatedAt: time.Now().UTC()})
	s.Conversations[index].Messages = kept
	s.Conversations[index].UpdatedAt = time.Now().UTC()
	if err := s.saveLocked(); err != nil {
		return Conversation{}, err
	}
	return cloneConversation(s.Conversations[index]), nil
}

func (s *Store) PrepareRegenerate(conversationID string) (string, Conversation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, index, ok := s.getLocked(conversationID)
	if !ok || s.Conversations[index].Archived {
		return "", Conversation{}, ErrConversationNotFound
	}
	msgs := s.Conversations[index].Messages
	lastUserIdx := -1
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			lastUserIdx = i
			break
		}
	}
	if lastUserIdx < 0 {
		return "", Conversation{}, errors.New("没有可重新生成的用户消息")
	}
	prompt := msgs[lastUserIdx].Content
	kept := append([]Message(nil), msgs[:lastUserIdx+1]...)
	kept = append(kept, Message{ID: "msg_" + randomID(), Role: "assistant", Status: "queued", CreatedAt: time.Now().UTC()})
	s.Conversations[index].Messages = kept
	s.Conversations[index].UpdatedAt = time.Now().UTC()
	if err := s.saveLocked(); err != nil {
		return "", Conversation{}, err
	}
	return prompt, cloneConversation(s.Conversations[index]), nil
}

func (s *Store) CancelActive(conversationID string) error {
	return s.CancelActiveWithMessage(conversationID, "已手动停止生成。")
}

func (s *Store) CancelActiveWithMessage(conversationID, reason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, index, ok := s.getLocked(conversationID)
	if !ok {
		return ErrConversationNotFound
	}
	if cancelConversationLocked(&s.Conversations[index], reason) {
		return s.saveLocked()
	}
	return nil
}

func (s *Store) CancelAllActive(reason string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var affected []string
	for i := range s.Conversations {
		if cancelConversationLocked(&s.Conversations[i], reason) {
			affected = append(affected, s.Conversations[i].ID)
		}
	}
	if len(affected) > 0 {
		_ = s.saveLocked()
	}
	return affected
}

func cancelConversationLocked(conv *Conversation, reason string) bool {
	if strings.TrimSpace(reason) == "" {
		reason = "已手动停止生成。"
	}
	changed := false
	for i := range conv.Messages {
		msg := &conv.Messages[i]
		if msg.Role == "assistant" && (msg.Status == "queued" || msg.Status == "running") {
			if strings.TrimSpace(msg.Content) != "" {
				msg.Status = "complete"
			} else {
				msg.Status = "error"
				msg.Content = reason
			}
			changed = true
		} else if msg.Role == "tool" && msg.Status == "running" {
			msg.Status = "complete"
			msg.Result = map[string]any{"ok": false, "error": map[string]string{"code": "CANCELLED", "message": reason}}
			changed = true
		}
	}
	if changed {
		conv.UpdatedAt = time.Now().UTC()
	}
	return changed
}

func (s *Store) AddUserMessage(conversationID, content string) (Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	conversation, index, ok := s.getLocked(conversationID)
	if !ok || conversation.Archived {
		return Message{}, ErrConversationNotFound
	}
	message := Message{ID: "msg_" + randomID(), Role: "user", Content: content, Status: "complete", CreatedAt: time.Now().UTC()}
	s.Conversations[index].Messages = append(s.Conversations[index].Messages, message)
	if len(s.Conversations[index].Messages) == 1 || s.Conversations[index].Title == "新会话" {
		s.Conversations[index].Title = conversationTitle(content)
	}
	s.Conversations[index].Messages = append(s.Conversations[index].Messages, Message{ID: "msg_" + randomID(), Role: "assistant", Status: "queued", CreatedAt: time.Now().UTC()})
	s.Conversations[index].UpdatedAt = time.Now().UTC()
	return message, s.saveLocked()
}

func (s *Store) SetAssistantByCommand(conversationID, content, status string, initialize bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	conversation, index, ok := s.getLocked(conversationID)
	if !ok {
		return ErrConversationNotFound
	}
	for i := len(conversation.Messages) - 1; i >= 0; i-- {
		if conversation.Messages[i].Role == "assistant" && conversation.Messages[i].Status != "complete" {
			conversation.Messages[i].Content = content
			conversation.Messages[i].Status = status
			if initialize {
				s.Conversations[index].Initialized = true
			}
			s.Conversations[index].UpdatedAt = time.Now().UTC()
			return s.saveLocked()
		}
	}
	return errors.New("没有待更新的助手消息")
}

func (s *Store) StartTool(conversationID, callID, tool string, arguments map[string]any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, index, ok := s.getLocked(conversationID)
	if !ok {
		return ErrConversationNotFound
	}
	for i := range s.Conversations[index].Messages {
		if s.Conversations[index].Messages[i].ID == callID {
			return nil
		}
	}
	toolMessage := Message{ID: callID, Role: "tool", Status: "running", Tool: tool, Arguments: arguments, CreatedAt: time.Now().UTC()}
	insertAt := len(s.Conversations[index].Messages)
	for i := len(s.Conversations[index].Messages) - 1; i >= 0; i-- {
		if s.Conversations[index].Messages[i].Role == "assistant" && s.Conversations[index].Messages[i].Status != "complete" {
			insertAt = i
			break
		}
	}
	s.Conversations[index].Messages = append(s.Conversations[index].Messages, Message{})
	copy(s.Conversations[index].Messages[insertAt+1:], s.Conversations[index].Messages[insertAt:])
	s.Conversations[index].Messages[insertAt] = toolMessage
	s.Conversations[index].UpdatedAt = time.Now().UTC()
	return s.saveLocked()
}

func (s *Store) FinishTool(conversationID, callID string, result any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, index, ok := s.getLocked(conversationID)
	if !ok {
		return ErrConversationNotFound
	}
	for i := range s.Conversations[index].Messages {
		if s.Conversations[index].Messages[i].ID == callID && s.Conversations[index].Messages[i].Role == "tool" {
			s.Conversations[index].Messages[i].Status = "complete"
			s.Conversations[index].Messages[i].Result = result
			s.Conversations[index].UpdatedAt = time.Now().UTC()
			return s.saveLocked()
		}
	}
	return errors.New("工具消息不存在")
}

func (s *Store) NeedsInitialization(conversationID string) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	conversation, _, ok := s.getLocked(conversationID)
	if !ok {
		return false, ErrConversationNotFound
	}
	return !conversation.Initialized, nil
}

func (s *Store) MarkInitialized(conversationID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, index, ok := s.getLocked(conversationID)
	if !ok {
		return ErrConversationNotFound
	}
	s.Conversations[index].Initialized = true
	return s.saveLocked()
}

func (s *Store) DeleteEmpty(projectID string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	removed := 0
	kept := s.Conversations[:0]
	for _, conversation := range s.Conversations {
		if conversation.ProjectID == projectID && !conversation.Archived && len(conversation.Messages) == 0 {
			removed++
			continue
		}
		kept = append(kept, conversation)
	}
	s.Conversations = kept
	if removed == 0 {
		return 0, nil
	}
	return removed, s.saveLocked()
}

func (s *Store) RecoverInterrupted() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := false
	for index := range s.Conversations {
		for messageIndex := range s.Conversations[index].Messages {
			message := &s.Conversations[index].Messages[messageIndex]
			switch message.Role {
			case "assistant":
				if message.Status == "queued" || message.Status == "running" {
					message.Status = "error"
					message.Content = "上次任务因 WebEgg 重启而中断，请重新发送。"
					changed = true
				}
			case "tool":
				if message.Status == "running" {
					message.Status = "complete"
					message.Result = map[string]any{"ok": false, "error": map[string]string{"code": "INTERRUPTED", "message": "工具执行因 WebEgg 重启而中断"}}
					changed = true
				}
			}
		}
	}
	if !changed {
		return nil
	}
	return s.saveLocked()
}

func (s *Store) Clear(projectID string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	removed := 0
	kept := s.Conversations[:0]
	for _, conversation := range s.Conversations {
		if conversation.ProjectID == projectID {
			removed++
			continue
		}
		kept = append(kept, conversation)
	}
	s.Conversations = kept
	if removed == 0 {
		return 0, nil
	}
	return removed, s.saveLocked()
}

func (s *Store) AddCommandPlaceholder(conversationID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, index, ok := s.getLocked(conversationID)
	if !ok {
		return ErrConversationNotFound
	}
	s.Conversations[index].Messages = append(s.Conversations[index].Messages, Message{ID: "msg_" + randomID(), Role: "assistant", Status: "queued", CreatedAt: time.Now().UTC()})
	s.Conversations[index].UpdatedAt = time.Now().UTC()
	return s.saveLocked()
}

type ToolUsage struct {
	Name     string `json:"name"`
	Category string `json:"category"`
	Count    int    `json:"count"`
}

type CategoryUsage struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type DayUsage struct {
	Date      string `json:"date"`
	Messages  int    `json:"messages"`
	ToolCalls int    `json:"toolCalls"`
}

type ModelUsage struct {
	Model           string `json:"model"`
	Messages        int    `json:"messages"`
	ToolCalls       int    `json:"toolCalls"`
	PromptChars     int    `json:"promptChars"`
	ResponseChars   int    `json:"responseChars"`
	EstimatedTokens int    `json:"estimatedTokens"`
	Errors          int    `json:"errors"`
}

type AccountUsage struct {
	AccountEmail    string `json:"accountEmail"`
	Messages3h      int    `json:"messages3h"`
	Messages24h     int    `json:"messages24h"`
	Messages7d      int    `json:"messages7d"`
	ToolCalls24h    int    `json:"toolCalls24h"`
	Tokens24h       int    `json:"tokens24h"`
	Errors24h       int    `json:"errors24h"`
	TotalMessages   int    `json:"totalMessages"`
	EstimatedTokens int    `json:"estimatedTokens"`
	chars24h        int
	totalChars      int
}

type Usage struct {
	Conversations   int             `json:"conversations"`
	ArchivedCount   int             `json:"archivedCount"`
	Messages        int             `json:"messages"`
	ToolCalls       int             `json:"toolCalls"`
	PromptChars     int             `json:"promptChars"`
	ResponseChars   int             `json:"responseChars"`
	EstimatedTokens int             `json:"estimatedTokens"`
	ErrorCount      int             `json:"errorCount"`
	Tools           []ToolUsage     `json:"tools"`
	Categories      []CategoryUsage `json:"categories"`
	Days            []DayUsage      `json:"days"`
	Models          []ModelUsage    `json:"models"`
	Accounts        []AccountUsage  `json:"accounts"`
}

func (s *Store) Usage(days int) Usage {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if days < 1 {
		days = 7
	}
	usage := Usage{
		Tools:      make([]ToolUsage, 0),
		Categories: make([]CategoryUsage, 0),
		Days:       make([]DayUsage, 0),
		Models:     make([]ModelUsage, 0),
		Accounts:   make([]AccountUsage, 0),
	}
	now := time.Now().UTC()
	dayIndex := make(map[string]int, days)
	for offset := days - 1; offset >= 0; offset-- {
		date := now.AddDate(0, 0, -offset).Format("2006-01-02")
		dayIndex[date] = len(usage.Days)
		usage.Days = append(usage.Days, DayUsage{Date: date})
	}
	toolCounts := make(map[string]int)
	categoryCounts := make(map[string]int)
	modelStats := make(map[string]*ModelUsage)
	accountStats := make(map[string]*AccountUsage)
	getModelStat := func(modelName string) *ModelUsage {
		if strings.TrimSpace(modelName) == "" {
			modelName = "未标记模型"
		}
		stat, ok := modelStats[modelName]
		if !ok {
			stat = &ModelUsage{Model: modelName}
			modelStats[modelName] = stat
		}
		return stat
	}
	getAccountStat := func(email string) *AccountUsage {
		email = strings.TrimSpace(email)
		if email == "" {
			email = "未识别账号"
		}
		stat, ok := accountStats[email]
		if !ok {
			stat = &AccountUsage{AccountEmail: email}
			accountStats[email] = stat
		}
		return stat
	}

	for _, conversation := range s.Conversations {
		if conversation.Archived {
			usage.ArchivedCount++
			continue
		}
		usage.Conversations++
		// User and tool messages precede the assistant message that owns their turn.
		turnAccount, turnModel := "", ""
		for i := len(conversation.Messages) - 1; i >= 0; i-- {
			message := conversation.Messages[i]
			if message.Role == "assistant" {
				turnAccount, turnModel = message.AccountEmail, message.Model
			}
			date := message.CreatedAt.UTC().Format("2006-01-02")
			index, ok := dayIndex[date]
			age := now.Sub(message.CreatedAt.UTC())
			msgModel := message.Model
			if msgModel == "" {
				msgModel = turnModel
			}
			if msgModel == "" {
				msgModel = conversation.Model
			}
			msgAccount := message.AccountEmail
			if msgAccount == "" {
				msgAccount = turnAccount
			}
			if message.Role == "user" {
				turnAccount, turnModel = "", ""
			}
			accStat := getAccountStat(msgAccount)
			if message.Role == "tool" {
				usage.ToolCalls++
				toolCounts[message.Tool]++
				category := toolCategory(message.Tool)
				categoryCounts[category]++
				stat := getModelStat(msgModel)
				stat.ToolCalls++
				if age <= 24*time.Hour {
					accStat.ToolCalls24h++
				}
				if ok {
					usage.Days[index].ToolCalls++
				}
				continue
			}
			if message.Role == "user" || message.Role == "assistant" {
				usage.Messages++
				charCount := len([]rune(message.Content))
				stat := getModelStat(msgModel)
				stat.Messages++
				accStat.TotalMessages++
				accStat.totalChars += charCount
				if age <= 3*time.Hour {
					accStat.Messages3h++
				}
				if age <= 24*time.Hour {
					accStat.Messages24h++
					accStat.chars24h += charCount
				}
				if age <= 7*24*time.Hour {
					accStat.Messages7d++
				}
				if message.Role == "user" {
					usage.PromptChars += charCount
					stat.PromptChars += charCount
				} else {
					usage.ResponseChars += charCount
					stat.ResponseChars += charCount
					if message.Status == "error" {
						usage.ErrorCount++
						stat.Errors++
						if age <= 24*time.Hour {
							accStat.Errors24h++
						}
					}
				}
				if ok {
					usage.Days[index].Messages++
				}
			}
		}
	}
	usage.EstimatedTokens = estimateTokenCount(usage.PromptChars + usage.ResponseChars)
	for _, stat := range modelStats {
		stat.EstimatedTokens = estimateTokenCount(stat.PromptChars + stat.ResponseChars)
		usage.Models = append(usage.Models, *stat)
	}
	sort.Slice(usage.Models, func(i, j int) bool {
		if usage.Models[i].Messages == usage.Models[j].Messages {
			return usage.Models[i].Model < usage.Models[j].Model
		}
		return usage.Models[i].Messages > usage.Models[j].Messages
	})
	for _, stat := range accountStats {
		stat.Tokens24h = estimateTokenCount(stat.chars24h)
		stat.EstimatedTokens = estimateTokenCount(stat.totalChars)
		usage.Accounts = append(usage.Accounts, *stat)
	}
	sort.Slice(usage.Accounts, func(i, j int) bool {
		if usage.Accounts[i].TotalMessages == usage.Accounts[j].TotalMessages {
			return usage.Accounts[i].AccountEmail < usage.Accounts[j].AccountEmail
		}
		return usage.Accounts[i].TotalMessages > usage.Accounts[j].TotalMessages
	})
	for name, count := range toolCounts {
		usage.Tools = append(usage.Tools, ToolUsage{Name: name, Category: toolCategory(name), Count: count})
	}
	for name, count := range categoryCounts {
		usage.Categories = append(usage.Categories, CategoryUsage{Name: name, Count: count})
	}
	sort.Slice(usage.Tools, func(i, j int) bool {
		if usage.Tools[i].Count == usage.Tools[j].Count {
			return usage.Tools[i].Name < usage.Tools[j].Name
		}
		return usage.Tools[i].Count > usage.Tools[j].Count
	})
	sort.Slice(usage.Categories, func(i, j int) bool { return usage.Categories[i].Count > usage.Categories[j].Count })
	return usage
}

func (s *Store) AccountWindowUsage(accountEmail string) AccountUsage {
	target := strings.TrimSpace(accountEmail)
	if target == "" {
		target = "未识别账号"
	}
	usage := s.Usage(7)
	for _, acc := range usage.Accounts {
		if strings.EqualFold(acc.AccountEmail, target) {
			return acc
		}
	}
	return AccountUsage{AccountEmail: target}
}

func estimateTokenCount(chars int) int {
	if chars <= 0 {
		return 0
	}
	tokens := (chars + 2) / 3
	if tokens < 1 {
		return 1
	}
	return tokens
}

func toolCategory(tool string) string {
	switch {
	case strings.Contains(tool, "project_") || strings.Contains(tool, "directory_"):
		return "项目与目录"
	case strings.Contains(tool, "file_stat") || strings.Contains(tool, "file_read"):
		return "文件读取"
	case strings.HasPrefix(tool, "webegg_file_"):
		return "文件编辑"
	case strings.Contains(tool, "glob") || strings.Contains(tool, "grep"):
		return "搜索"
	case strings.Contains(tool, "git_"):
		return "Git"
	case strings.Contains(tool, "shell") || strings.Contains(tool, "script") || strings.Contains(tool, "process_"):
		return "执行"
	default:
		return "其他"
	}
}

func (s *Store) getLocked(id string) (Conversation, int, bool) {
	for index, conversation := range s.Conversations {
		if conversation.ID == id {
			return conversation, index, true
		}
	}
	return Conversation{}, -1, false
}

func (s *Store) saveLocked() error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(s.path), ".chat-*.tmp")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	encoder := json.NewEncoder(temporary)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(s); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Sync(); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return os.Rename(temporaryPath, s.path)
}

func cloneConversation(source Conversation) Conversation {
	data, _ := json.Marshal(source)
	var cloned Conversation
	_ = json.Unmarshal(data, &cloned)
	return cloned
}

func conversationTitle(content string) string {
	content = strings.Join(strings.Fields(content), " ")
	runes := []rune(content)
	if len(runes) > 28 {
		return string(runes[:28]) + "…"
	}
	if content == "" {
		return "新会话"
	}
	return content
}

func randomID() string {
	value := make([]byte, 12)
	_, _ = rand.Read(value)
	return hex.EncodeToString(value)
}
