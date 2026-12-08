package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"webegg-next/internal/auth"
	"webegg-next/internal/bridge"
	"webegg-next/internal/chat"
	"webegg-next/internal/config"
	"webegg-next/internal/host"
	localserver "webegg-next/internal/server"
)

func TestSnapshotReportsGeminiConnection(t *testing.T) {
	token, hash, err := auth.GenerateToken()
	if err != nil {
		t.Fatal(err)
	}
	server := localserver.New("127.0.0.1:0", func() string { return hash })
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = server.Close(ctx)
	}()

	app := &App{server: server}
	if app.GetSnapshot().Extension.Connected {
		t.Fatal("extension should be disconnected before discovery")
	}

	payload, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "server/discover",
		"params": map[string]any{"_meta": map[string]any{
			"io.modelcontextprotocol/protocolVersion":    localserver.ProtocolVersion,
			"io.modelcontextprotocol/clientInfo":         map[string]string{"name": "webegg-extension", "version": "0.9.8"},
			"io.modelcontextprotocol/clientCapabilities": map[string]any{},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequest(http.MethodPost, server.MCPURL(), bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	request.Header.Set("MCP-Protocol-Version", localserver.ProtocolVersion)
	request.Header.Set("Mcp-Method", "server/discover")
	request.Header.Set("X-WebEgg-Client", "gemini-extension")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("discovery failed with HTTP %d", response.StatusCode)
	}

	snapshot := app.GetSnapshot()
	if !snapshot.Extension.Connected || snapshot.Extension.LastSeen == "" {
		t.Fatalf("snapshot did not report Gemini connection: %#v", snapshot.Extension)
	}
}

func TestCreateConversationDoesNotAutoInitialize(t *testing.T) {
	dir := t.TempDir()
	projDir := filepath.Join(dir, "proj")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgStore, err := config.Open(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	proj, err := cfgStore.AddProject(projDir)
	if err != nil {
		t.Fatal(err)
	}
	chatStore, err := chat.Open(filepath.Join(dir, "chats.json"))
	if err != nil {
		t.Fatal(err)
	}
	b := bridge.New(chatStore)
	app := &App{store: cfgStore, chatStore: chatStore, chatBridge: b}

	conv, err := app.CreateConversation(proj.ID)
	if err != nil {
		t.Fatal(err)
	}
	if conv.Initialized || len(conv.Messages) != 0 {
		t.Fatalf("expected uninitialized empty conversation, got %#v", conv)
	}
	if cmd := b.Next("gemini", ""); cmd != nil {
		t.Fatalf("CreateConversation must not enqueue bridge init command, got %#v", cmd)
	}
}

func TestUploadPastedFilesRejectsEmptyAndRetainsCleanupOnController(t *testing.T) {
	mgr, err := host.NewManager()
	if err != nil {
		t.Fatal(err)
	}
	b := bridge.New(nil)
	hc := b.AttachHost(mgr, nil, nil, nil, nil)
	app := &App{hostCtrl: hc}

	// Empty payload must be rejected cleanly.
	if _, err := app.UploadPastedFiles([]string{"empty.png"}, []string{""}); err == nil {
		t.Fatal("expected empty pasted file content to be rejected")
	}

	// Without a live CDP session, UploadFiles fails and temp dir is cleaned up (no leaked temp files).
	pngB64 := base64.StdEncoding.EncodeToString([]byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a})
	if _, err := app.UploadPastedFiles([]string{"clip.png"}, []string{"data:image/png;base64," + pngB64}); err == nil {
		t.Fatal("expected error when host session is not ready")
	}

	// Registered temp dir remains alive until ClearAttachments or Stop cleans it up.
	tempDir := t.TempDir()
	staged := filepath.Join(tempDir, "staged.png")
	if err := os.WriteFile(staged, []byte("png"), 0o600); err != nil {
		t.Fatal(err)
	}
	hc.RegisterTempUploadDir(tempDir)
	if _, err := os.Stat(staged); err != nil {
		t.Fatalf("expected staged file to remain on disk before ClearAttachments: %v", err)
	}
	if err := hc.ClearAttachments(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(tempDir); !os.IsNotExist(err) {
		t.Fatalf("expected ClearAttachments to remove registered temp dir, stat err=%v", err)
	}
}
