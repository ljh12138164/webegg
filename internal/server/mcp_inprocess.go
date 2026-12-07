package server

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"webegg-next/internal/bridge"
)

type inProcessExecutor struct {
	session *mcp.ClientSession
}

func (s *Server) NewInProcessExecutor(ctx context.Context) (bridge.MCPExecutor, func(), error) {
	if s.mcpServer == nil {
		return nil, nil, fmt.Errorf("MCP 服务未初始化")
	}
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	serverSession, err := s.mcpServer.Connect(ctx, serverTransport, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("连接内置 MCP 服务端: %w", err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "webegg-host", Version: Version}, nil)
	clientSession, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		_ = serverSession.Close()
		return nil, nil, fmt.Errorf("连接内置 MCP 客户端: %w", err)
	}
	cleanup := func() {
		_ = clientSession.Close()
		_ = serverSession.Close()
	}
	return &inProcessExecutor{session: clientSession}, cleanup, nil
}

func (e *inProcessExecutor) ListTools(ctx context.Context) ([]bridge.ToolDefinition, error) {
	res, err := e.session.ListTools(ctx, &mcp.ListToolsParams{})
	if err != nil {
		return nil, err
	}
	defs := make([]bridge.ToolDefinition, 0, len(res.Tools))
	for _, tool := range res.Tools {
		defs = append(defs, bridge.ToolDefinition{
			Name:        tool.Name,
			Description: tool.Description,
			InputSchema: tool.InputSchema,
		})
	}
	return defs, nil
}

func (e *inProcessExecutor) CallTool(ctx context.Context, name string, arguments map[string]any) (bridge.ToolCallOutcome, error) {
	if arguments == nil {
		arguments = map[string]any{}
	}
	res, err := e.session.CallTool(ctx, &mcp.CallToolParams{
		Name:      name,
		Arguments: arguments,
	})
	if err != nil {
		return bridge.ToolCallOutcome{}, err
	}
	for _, item := range res.Content {
		if textContent, ok := item.(*mcp.TextContent); ok && textContent.Text != "" {
			var outcome bridge.ToolCallOutcome
			if err := json.Unmarshal([]byte(textContent.Text), &outcome); err == nil {
				if res.IsError {
					outcome.OK = false
				}
				return outcome, nil
			}
			return bridge.ToolCallOutcome{
				OK:     !res.IsError,
				Result: textContent.Text,
			}, nil
		}
	}
	return bridge.ToolCallOutcome{
		OK:     !res.IsError,
		Result: res.StructuredContent,
	}, nil
}
