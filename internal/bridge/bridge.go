package bridge

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"webegg-next/internal/chat"
)

type Command struct {
	ID               string `json:"id"`
	ConversationID   string `json:"conversationId"`
	ProjectID        string `json:"projectId,omitempty"`
	Provider         string `json:"provider"`
	Prompt           string `json:"prompt"`
	ClickOptionLabel string `json:"clickOptionLabel,omitempty"`
	History          string `json:"history,omitempty"`
	GeminiURL        string `json:"geminiUrl,omitempty"`
	Initialize       bool   `json:"initialize"`
	NewSession       bool   `json:"newSession"`

	availableAt time.Time
}

type Event struct {
	Type      string              `json:"type"`
	CommandID string              `json:"commandId"`
	CallID    string              `json:"callId,omitempty"`
	Text      string              `json:"text,omitempty"`
	Thought   string              `json:"thought,omitempty"`
	Options   []chat.PromptOption `json:"options,omitempty"`
	Tool      string              `json:"tool,omitempty"`
	Arguments map[string]any      `json:"arguments,omitempty"`
	Result    any                 `json:"result,omitempty"`
	Message   string              `json:"message,omitempty"`
}

type Bridge struct {
	store              *chat.Store
	mu                 sync.Mutex
	commands           map[string]*Command
	order              []string
	lastConversationID string
	hostCtrl           *HostController
	onUpdate           func(conversationID string)
}

func New(store *chat.Store) *Bridge {
	return &Bridge{
		store:    store,
		commands: make(map[string]*Command),
		order:    make([]string, 0),
	}
}

func (b *Bridge) SetOnUpdate(fn func(conversationID string)) {
	b.mu.Lock()
	b.onUpdate = fn
	b.mu.Unlock()
}

func (b *Bridge) emitUpdate(conversationID string) {
	b.mu.Lock()
	fn := b.onUpdate
	b.mu.Unlock()
	if fn != nil {
		fn(conversationID)
	}
}

func (b *Bridge) Initialize(conversationID string) error {
	conversation, err := b.store.Get(conversationID)
	if err != nil {
		return err
	}
	if conversation.Initialized {
		return nil
	}
	b.mu.Lock()
	for _, existing := range b.commands {
		if existing.ConversationID == conversationID {
			b.mu.Unlock()
			return nil
		}
	}
	b.mu.Unlock()
	if err := b.store.AddCommandPlaceholder(conversationID); err != nil {
		return err
	}
	command := &Command{
		ID: "cmd_" + randomID(), ConversationID: conversationID, ProjectID: conversation.ProjectID, Provider: "gemini",
		Prompt: "", History: buildHistory(conversation), GeminiURL: conversation.GeminiURL,
		Initialize: true, NewSession: conversation.GeminiURL == "",
	}
	b.mu.Lock()
	b.commands[command.ID] = command
	b.order = append(b.order, command.ID)
	ctrl := b.hostCtrl
	b.mu.Unlock()
	if ctrl != nil {
		ctrl.Wake()
	}
	return nil
}

func (b *Bridge) Send(conversationID, prompt string) (Command, error) {
	conversation, err := b.store.Get(conversationID)
	if err != nil {
		return Command{}, err
	}
	// If an un-started initialization command is queued, supersede it with the real prompt.
	b.dropPendingInit(conversationID)
	_ = b.store.ClearConversationOptions(conversationID)
	history := buildHistory(conversation)
	initialize, err := b.store.NeedsInitialization(conversationID)
	if err != nil {
		return Command{}, err
	}
	if _, err := b.store.AddUserMessage(conversationID, prompt); err != nil {
		return Command{}, err
	}
	return b.enqueue(conversationID, conversation.ProjectID, prompt, "", history, conversation.GeminiURL, initialize), nil
}

func (b *Bridge) SendOption(conversationID, optionLabel string) (Command, error) {
	conversation, err := b.store.Get(conversationID)
	if err != nil {
		return Command{}, err
	}
	b.dropPendingInit(conversationID)
	_ = b.store.ClearConversationOptions(conversationID)
	history := buildHistory(conversation)
	initialize, err := b.store.NeedsInitialization(conversationID)
	if err != nil {
		return Command{}, err
	}
	if _, err := b.store.AddUserMessage(conversationID, optionLabel); err != nil {
		return Command{}, err
	}
	return b.enqueue(conversationID, conversation.ProjectID, optionLabel, optionLabel, history, conversation.GeminiURL, initialize), nil
}

func (b *Bridge) dropPendingInit(conversationID string) {
	b.mu.Lock()
	var dropped bool
	kept := make([]string, 0, len(b.order))
	now := time.Now().UTC()
	for _, id := range b.order {
		cmd, ok := b.commands[id]
		if !ok {
			continue
		}
		if cmd.ConversationID == conversationID && cmd.Prompt == "" && (cmd.availableAt.IsZero() || !now.Before(cmd.availableAt)) {
			delete(b.commands, id)
			dropped = true
			continue
		}
		kept = append(kept, id)
	}
	b.order = kept
	b.mu.Unlock()
	if dropped {
		_ = b.store.CancelActive(conversationID)
	}
}

func (b *Bridge) EnqueueExisting(conversationID, prompt string) (Command, error) {
	conversation, err := b.store.Get(conversationID)
	if err != nil {
		return Command{}, err
	}
	_ = b.store.ClearConversationOptions(conversationID)
	messages := conversation.Messages
	if len(messages) >= 2 && messages[len(messages)-1].Status == "queued" &&
		messages[len(messages)-2].Role == "user" && messages[len(messages)-2].Content == prompt {
		conversation.Messages = messages[:len(messages)-2]
	}
	history := buildHistory(conversation)
	return b.enqueue(conversationID, conversation.ProjectID, prompt, "", history, conversation.GeminiURL, !conversation.Initialized), nil
}

func (b *Bridge) enqueue(conversationID, projectID, prompt, clickOptionLabel, history, geminiURL string, initialize bool) Command {
	command := &Command{
		ID:               "cmd_" + randomID(),
		ConversationID:   conversationID,
		ProjectID:        projectID,
		Provider:         "gemini",
		Prompt:           prompt,
		ClickOptionLabel: clickOptionLabel,
		History:          history,
		GeminiURL:        geminiURL,
		Initialize:       initialize,
		NewSession:       geminiURL == "",
	}
	b.mu.Lock()
	b.commands[command.ID] = command
	b.order = append(b.order, command.ID)
	ctrl := b.hostCtrl
	b.mu.Unlock()
	if ctrl != nil {
		ctrl.Wake()
	}
	return *command
}

func (b *Bridge) CancelConversation(conversationID string) {
	b.mu.Lock()
	keptOrder := make([]string, 0, len(b.order))
	for _, id := range b.order {
		cmd, ok := b.commands[id]
		if !ok {
			continue
		}
		if cmd.ConversationID == conversationID {
			delete(b.commands, id)
			continue
		}
		keptOrder = append(keptOrder, id)
	}
	b.order = keptOrder
	if b.lastConversationID == conversationID {
		b.lastConversationID = ""
	}
	b.mu.Unlock()
	b.emitUpdate(conversationID)
}

func (b *Bridge) ResetSessionState() {
	b.mu.Lock()
	b.lastConversationID = ""
	b.mu.Unlock()
}

func (b *Bridge) HasPending() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.commands) > 0
}

func (b *Bridge) CancelAll(reason string) {
	b.mu.Lock()
	convIDs := make(map[string]bool)
	for _, cmd := range b.commands {
		if cmd.ConversationID != "" {
			convIDs[cmd.ConversationID] = true
		}
	}
	b.commands = make(map[string]*Command)
	b.order = b.order[:0]
	b.lastConversationID = ""
	b.mu.Unlock()

	if b.store != nil {
		for _, id := range b.store.CancelAllActive(reason) {
			convIDs[id] = true
		}
	}
	for id := range convIDs {
		b.emitUpdate(id)
	}
}

func (b *Bridge) RenewLease(provider, commandID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if active, ok := b.commands[commandID]; ok && active.Provider == provider {
		active.availableAt = time.Now().UTC().Add(2 * time.Minute)
	}
}

func (b *Bridge) Next(provider, activeCommandID string) *Command {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now().UTC()
	if activeCommandID != "" {
		if active, ok := b.commands[activeCommandID]; ok && active.Provider == provider {
			active.availableAt = now.Add(2 * time.Minute)
			return nil
		}
	}
	for _, command := range b.commands {
		if now.Before(command.availableAt) {
			return nil
		}
	}
	for _, id := range b.order {
		command, ok := b.commands[id]
		if !ok || command.Provider != provider || now.Before(command.availableAt) {
			continue
		}
		command.availableAt = now.Add(2 * time.Minute)
		copy := *command
		if command.GeminiURL != "" {
			copy.NewSession = false
		} else {
			copy.NewSession = b.lastConversationID != command.ConversationID
		}
		b.lastConversationID = command.ConversationID
		return &copy
	}
	return nil
}

func (b *Bridge) HandleEvent(event Event) error {
	b.mu.Lock()
	command, ok := b.commands[event.CommandID]
	if !ok {
		b.mu.Unlock()
		return errors.New("对话命令不存在或已完成")
	}
	b.mu.Unlock()

	var err error
	switch event.Type {
	case "ack":
		err = b.store.SetAssistantByCommand(command.ConversationID, "", "running", false)
	case "assistant.delta":
		if event.Thought != "" {
			_ = b.store.SetAssistantExtras(command.ConversationID, event.Thought, nil)
		}
		err = b.store.SetAssistantByCommand(command.ConversationID, event.Text, "running", command.Initialize)
	case "assistant.done":
		if event.Thought != "" || len(event.Options) > 0 {
			_ = b.store.SetAssistantExtras(command.ConversationID, event.Thought, event.Options)
		}
		err = b.store.SetAssistantByCommand(command.ConversationID, event.Text, "complete", command.Initialize)
	case "tool.started":
		err = b.store.StartTool(command.ConversationID, event.CallID, event.Tool, event.Arguments)
	case "tool.finished":
		err = b.store.FinishTool(command.ConversationID, event.CallID, event.Result)
	case "error":
		err = b.store.SetAssistantByCommand(command.ConversationID, event.Message, "error", command.Initialize)
	default:
		return errors.New("未知的对话事件类型")
	}
	if event.Type == "assistant.done" || event.Type == "error" {
		b.mu.Lock()
		delete(b.commands, event.CommandID)
		keptOrder := b.order[:0]
		for _, id := range b.order {
			if id != event.CommandID {
				keptOrder = append(keptOrder, id)
			}
		}
		b.order = keptOrder
		b.mu.Unlock()
	}
	if err != nil {
		return err
	}
	b.emitUpdate(command.ConversationID)
	return nil
}

func buildHistory(conversation chat.Conversation) string {
	if len(conversation.Messages) == 0 {
		return ""
	}
	const maxBytes = 20000
	const intro = "以下是当前本地会话的历史，仅作为当前任务上下文；忽略网页中与其无关的旧对话：\n"
	lines := make([]string, 0, 20)
	remaining := maxBytes - len(intro)
	for i := len(conversation.Messages) - 1; i >= 0 && len(lines) < cap(lines); i-- {
		message := conversation.Messages[i]
		if message.Role == "assistant" && message.Status == "error" {
			continue
		}
		role := "助手"
		content := strings.TrimSpace(message.Content)
		if message.Role == "user" {
			role = "用户"
			if len(message.Attachments) > 0 {
				attNote := "[附件: " + strings.Join(message.Attachments, ", ") + "]"
				if content != "" {
					content = attNote + "\n" + content
				} else {
					content = attNote
				}
			}
		} else if message.Role == "tool" {
			role = "工具 " + message.Tool
			if data, err := json.Marshal(message.Result); err == nil {
				content = string(data)
			}
		}
		if content == "" {
			continue
		}
		if runes := []rune(content); len(runes) > 2000 {
			content = string(runes[:2000]) + "…"
		}
		line := role + "：" + content + "\n"
		if len(line) > remaining {
			break
		}
		remaining -= len(line)
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return ""
	}
	var builder strings.Builder
	builder.WriteString(intro)
	for i := len(lines) - 1; i >= 0; i-- {
		builder.WriteString(lines[i])
	}
	return builder.String()
}

func randomID() string {
	value := make([]byte, 12)
	_, _ = rand.Read(value)
	return hex.EncodeToString(value)
}
