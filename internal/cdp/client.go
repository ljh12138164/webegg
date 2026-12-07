package cdp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

var (
	ErrClientClosed = errors.New("CDP 连接已关闭")
)

type RPCError struct {
	Code    int64  `json:"code"`
	Message string `json:"message"`
	Data    string `json:"data,omitempty"`
}

func (e *RPCError) Error() string {
	if e.Data != "" {
		return fmt.Sprintf("CDP error %d: %s (%s)", e.Code, e.Message, e.Data)
	}
	return fmt.Sprintf("CDP error %d: %s", e.Code, e.Message)
}

type rpcRequest struct {
	ID     int64 `json:"id"`
	Method string `json:"method"`
	Params any    `json:"params,omitempty"`
}

type rpcMessage struct {
	ID     *int64          `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *RPCError       `json:"error,omitempty"`
}

type EventHandler func(method string, params json.RawMessage)

type Client struct {
	conn *websocket.Conn

	nextID  atomic.Int64
	writeMu sync.Mutex

	pendingMu sync.Mutex
	pending   map[int64]chan rpcMessage

	subMu       sync.RWMutex
	subscribers map[string][]EventHandler

	closeOnce sync.Once
	done      chan struct{}
	closeErr  error
}

func Dial(ctx context.Context, wsURL string) (*Client, error) {
	dialer := websocket.Dialer{
		HandshakeTimeout: 10 * time.Second,
		ReadBufferSize:   64 * 1024,
		WriteBufferSize:  64 * 1024,
	}
	// Explicitly pass nil header so no Origin header is sent to Chrome/Edge CDP.
	conn, resp, err := dialer.DialContext(ctx, wsURL, nil)
	if resp != nil && resp.Body != nil {
		resp.Body.Close()
	}
	if err != nil {
		return nil, fmt.Errorf("连接 CDP WebSocket 失败: %w", err)
	}
	conn.SetReadLimit(16 << 20)

	client := &Client{
		conn:        conn,
		pending:     make(map[int64]chan rpcMessage),
		subscribers: make(map[string][]EventHandler),
		done:        make(chan struct{}),
	}
	go client.readLoop()
	return client, nil
}

func (c *Client) Done() <-chan struct{} {
	return c.done
}

func (c *Client) Err() error {
	<-c.done
	return c.closeErr
}

func (c *Client) Subscribe(method string, handler EventHandler) {
	c.subMu.Lock()
	c.subscribers[method] = append(c.subscribers[method], handler)
	c.subMu.Unlock()
}

func (c *Client) Call(ctx context.Context, method string, params any, resultOut any) error {
	select {
	case <-c.done:
		return ErrClientClosed
	default:
	}

	id := c.nextID.Add(1)
	replyCh := make(chan rpcMessage, 1)

	c.pendingMu.Lock()
	select {
	case <-c.done:
		c.pendingMu.Unlock()
		return ErrClientClosed
	default:
		c.pending[id] = replyCh
	}
	c.pendingMu.Unlock()

	defer func() {
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
	}()

	req := rpcRequest{ID: id, Method: method, Params: params}
	c.writeMu.Lock()
	if deadline, ok := ctx.Deadline(); ok {
		_ = c.conn.SetWriteDeadline(deadline)
	} else {
		_ = c.conn.SetWriteDeadline(time.Now().Add(15 * time.Second))
	}
	err := c.conn.WriteJSON(req)
	_ = c.conn.SetWriteDeadline(time.Time{})
	c.writeMu.Unlock()

	if err != nil {
		return fmt.Errorf("发送 CDP 命令 %s: %w", method, err)
	}

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		if c.closeErr != nil {
			return fmt.Errorf("%w: %v", ErrClientClosed, c.closeErr)
		}
		return ErrClientClosed
	case msg := <-replyCh:
		if msg.Error != nil {
			return msg.Error
		}
		if resultOut != nil && len(msg.Result) > 0 {
			if err := json.Unmarshal(msg.Result, resultOut); err != nil {
				return fmt.Errorf("解析 CDP %s 响应: %w", method, err)
			}
		}
		return nil
	}
}

func (c *Client) Close() error {
	var err error
	c.closeOnce.Do(func() {
		_ = c.conn.WriteControl(
			websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""),
			time.Now().Add(500*time.Millisecond),
		)
		err = c.conn.Close()
		close(c.done)
	})
	return err
}

func (c *Client) readLoop() {
	defer func() {
		c.closeOnce.Do(func() {
			_ = c.conn.Close()
			close(c.done)
		})
	}()

	for {
		_, data, err := c.conn.ReadMessage()
		if err != nil {
			c.closeErr = err
			return
		}
		var msg rpcMessage
		if err := json.Unmarshal(data, &msg); err != nil {
			continue
		}
		if msg.ID != nil {
			c.pendingMu.Lock()
			ch, ok := c.pending[*msg.ID]
			if ok {
				delete(c.pending, *msg.ID)
			}
			c.pendingMu.Unlock()
			if ok {
				ch <- msg
			}
			continue
		}
		if msg.Method != "" {
			c.dispatchEvent(msg.Method, msg.Params)
		}
	}
}

func (c *Client) dispatchEvent(method string, params json.RawMessage) {
	c.subMu.RLock()
	specific := append([]EventHandler(nil), c.subscribers[method]...)
	wildcard := append([]EventHandler(nil), c.subscribers["*"]...)
	c.subMu.RUnlock()

	for _, handler := range specific {
		handler(method, params)
	}
	for _, handler := range wildcard {
		handler(method, params)
	}
}
