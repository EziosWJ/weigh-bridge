package wecom

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

type testFrame struct {
	Cmd     string          `json:"cmd"`
	Headers FrameHeaders    `json:"headers"`
	Body    json.RawMessage `json:"body"`
	ErrCode int             `json:"errcode"`
	ErrMsg  string          `json:"errmsg"`
}

func quietLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func newTestServer(t *testing.T, handle func(conn *websocket.Conn)) string {
	t.Helper()
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		handle(conn)
	}))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http")
}

func readTestFrame(conn *websocket.Conn, timeout time.Duration) (testFrame, error) {
	if err := conn.SetReadDeadline(time.Now().Add(timeout)); err != nil {
		return testFrame{}, err
	}
	var frame testFrame
	if err := conn.ReadJSON(&frame); err != nil {
		return testFrame{}, err
	}
	return frame, nil
}

func writeTestAck(conn *websocket.Conn, reqID string, errcode int, errmsg string) error {
	return conn.WriteJSON(map[string]any{
		"headers": map[string]string{"req_id": reqID},
		"errcode": errcode,
		"errmsg":  errmsg,
	})
}

func testConfig(wsURL string) Config {
	return Config{
		BotID:                  "bot-1",
		Secret:                 "secret-1",
		WSURL:                  wsURL,
		NoProxy:                true,
		Logger:                 quietLogger(),
		HeartbeatInterval:      20 * time.Millisecond,
		AckTimeout:             time.Second,
		AuthTimeout:            time.Second,
		HandshakeTimeout:       time.Second,
		ReconnectBaseDelay:     10 * time.Millisecond,
		ReconnectMaxDelay:      50 * time.Millisecond,
		MaxAuthFailureAttempts: 5,
	}
}

func TestClientSubscribeEchoAndPing(t *testing.T) {
	replyCh := make(chan testFrame, 1)
	pingCh := make(chan struct{}, 1)

	wsURL := newTestServer(t, func(conn *websocket.Conn) {
		first, err := readTestFrame(conn, 3*time.Second)
		if err != nil {
			t.Errorf("读取订阅帧失败: %v", err)
			return
		}
		if first.Cmd != CmdSubscribe {
			t.Errorf("首帧 cmd=%q，期望 %q", first.Cmd, CmdSubscribe)
			return
		}
		var auth struct {
			BotID  string `json:"bot_id"`
			Secret string `json:"secret"`
		}
		if err := json.Unmarshal(first.Body, &auth); err != nil {
			t.Errorf("解析订阅 body 失败: %v", err)
			return
		}
		if auth.BotID != "bot-1" || auth.Secret != "secret-1" {
			t.Errorf("订阅凭证错误: %+v", auth)
			return
		}
		if err := writeTestAck(conn, first.Headers.ReqID, 0, "ok"); err != nil {
			t.Errorf("发送订阅 ack 失败: %v", err)
			return
		}

		callback := map[string]any{
			"cmd":     CmdMsgCallback,
			"headers": map[string]string{"req_id": "cb-req-1"},
			"body": map[string]any{
				"msgid":    "msg-1",
				"aibotid":  "bot-1",
				"chattype": "single",
				"from":     map[string]string{"userid": "user-1"},
				"msgtype":  "text",
				"text":     map[string]string{"content": "你好"},
			},
		}
		if err := conn.WriteJSON(callback); err != nil {
			t.Errorf("发送回调失败: %v", err)
			return
		}

		for {
			frame, err := readTestFrame(conn, 5*time.Second)
			if err != nil {
				return
			}
			switch frame.Cmd {
			case CmdPing:
				select {
				case pingCh <- struct{}{}:
				default:
				}
				if err := writeTestAck(conn, frame.Headers.ReqID, 0, "ok"); err != nil {
					return
				}
			case CmdRespondMsg:
				select {
				case replyCh <- frame:
				default:
				}
				if err := writeTestAck(conn, frame.Headers.ReqID, 0, "ok"); err != nil {
					return
				}
			default:
				t.Errorf("收到意外帧: cmd=%q", frame.Cmd)
			}
		}
	})

	authCh := make(chan struct{}, 1)
	handledCh := make(chan string, 1)
	replyDone := make(chan error, 1)

	cfg := testConfig(wsURL)
	cfg.OnAuthenticated = func() {
		select {
		case authCh <- struct{}{}:
		default:
		}
	}
	var client *Client
	cfg.OnMessage = func(ctx context.Context, cb Callback) {
		if cb.Message == nil || cb.Message.Text == nil {
			replyDone <- errors.New("文本消息为空")
			return
		}
		select {
		case handledCh <- cb.Message.Text.Content:
		default:
		}
		replyDone <- client.ReplyStream(ctx, cb.ReqID, "stream-1", "echo:"+cb.Message.Text.Content, true)
	}
	var err error
	client, err = NewClient(cfg)
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runErr := make(chan error, 1)
	go func() { runErr <- client.Run(ctx) }()

	select {
	case <-authCh:
	case <-time.After(3 * time.Second):
		t.Fatal("等待认证成功超时")
	}
	select {
	case got := <-handledCh:
		if got != "你好" {
			t.Fatalf("收到文本 = %q，期望 %q", got, "你好")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("等待消息回调超时")
	}

	select {
	case frame := <-replyCh:
		if frame.Cmd != CmdRespondMsg {
			t.Fatalf("回复 cmd = %q，期望 %q", frame.Cmd, CmdRespondMsg)
		}
		if frame.Headers.ReqID != "cb-req-1" {
			t.Fatalf("回复 req_id = %q，期望 %q", frame.Headers.ReqID, "cb-req-1")
		}
		var body struct {
			MsgType string `json:"msgtype"`
			Stream  struct {
				ID      string `json:"id"`
				Finish  bool   `json:"finish"`
				Content string `json:"content"`
			} `json:"stream"`
		}
		if err := json.Unmarshal(frame.Body, &body); err != nil {
			t.Fatalf("解析回复 body 失败: %v", err)
		}
		if body.MsgType != "stream" || body.Stream.ID != "stream-1" || !body.Stream.Finish || body.Stream.Content != "echo:你好" {
			t.Fatalf("回复 body 不符合预期: %+v", body)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("等待回复帧超时")
	}
	select {
	case err := <-replyDone:
		if err != nil {
			t.Fatalf("ReplyStream() error = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("等待回复回执超时")
	}
	select {
	case <-pingCh:
	case <-time.After(3 * time.Second):
		t.Fatal("等待心跳超时")
	}

	cancel()
	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("Run() error = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run 未在取消后退出")
	}
}

func TestClientDeduplicatesMessages(t *testing.T) {
	wsURL := newTestServer(t, func(conn *websocket.Conn) {
		first, err := readTestFrame(conn, 3*time.Second)
		if err != nil {
			return
		}
		if err := writeTestAck(conn, first.Headers.ReqID, 0, "ok"); err != nil {
			return
		}
		for i, reqID := range []string{"cb-dup-1", "cb-dup-2"} {
			callback := map[string]any{
				"cmd":     CmdMsgCallback,
				"headers": map[string]string{"req_id": reqID},
				"body": map[string]any{
					"msgid":    "dup-1",
					"aibotid":  "bot-1",
					"chattype": "single",
					"from":     map[string]string{"userid": "user-1"},
					"msgtype":  "text",
					"text":     map[string]string{"content": strings.Repeat("x", i+1)},
				},
			}
			if err := conn.WriteJSON(callback); err != nil {
				return
			}
		}
		for {
			frame, err := readTestFrame(conn, 5*time.Second)
			if err != nil {
				return
			}
			if frame.Cmd == CmdRespondMsg {
				if err := writeTestAck(conn, frame.Headers.ReqID, 0, "ok"); err != nil {
					return
				}
			}
		}
	})

	var calls atomic.Int32
	handledCh := make(chan struct{}, 1)
	cfg := testConfig(wsURL)
	var client *Client
	cfg.OnMessage = func(ctx context.Context, cb Callback) {
		calls.Add(1)
		select {
		case handledCh <- struct{}{}:
		default:
		}
		_ = client.ReplyStream(ctx, cb.ReqID, NewStreamID(), "ok", true)
	}
	var err error
	client, err = NewClient(cfg)
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runErr := make(chan error, 1)
	go func() { runErr <- client.Run(ctx) }()

	select {
	case <-handledCh:
	case <-time.After(3 * time.Second):
		t.Fatal("等待消息处理超时")
	}
	time.Sleep(150 * time.Millisecond)
	if got := calls.Load(); got != 1 {
		t.Fatalf("相同 msgid 的消息处理次数 = %d，期望 1", got)
	}

	cancel()
	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("Run() error = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run 未在取消后退出")
	}
}

func TestClientStopsOnDisconnectedEvent(t *testing.T) {
	var connCount atomic.Int32
	wsURL := newTestServer(t, func(conn *websocket.Conn) {
		connCount.Add(1)
		first, err := readTestFrame(conn, 3*time.Second)
		if err != nil {
			return
		}
		if err := writeTestAck(conn, first.Headers.ReqID, 0, "ok"); err != nil {
			return
		}
		event := map[string]any{
			"cmd":     CmdEventCallback,
			"headers": map[string]string{"req_id": "evt-req-1"},
			"body": map[string]any{
				"msgid":    "evt-1",
				"aibotid":  "bot-1",
				"chattype": "single",
				"from":     map[string]string{"userid": "user-1"},
				"msgtype":  "event",
				"event":    map[string]string{"eventtype": EventDisconnected},
			},
		}
		if err := conn.WriteJSON(event); err != nil {
			return
		}
		for {
			if _, err := readTestFrame(conn, 5*time.Second); err != nil {
				return
			}
		}
	})

	var eventCalls atomic.Int32
	cfg := testConfig(wsURL)
	cfg.HeartbeatInterval = 5 * time.Second
	cfg.OnEvent = func(context.Context, Callback) { eventCalls.Add(1) }
	client, err := NewClient(cfg)
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runErr := make(chan error, 1)
	go func() { runErr <- client.Run(ctx) }()

	select {
	case err := <-runErr:
		if !errors.Is(err, ErrReplaced) {
			t.Fatalf("Run() error = %v，期望 ErrReplaced", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("等待 Run 识别连接被替换超时")
	}
	time.Sleep(100 * time.Millisecond)
	if got := connCount.Load(); got != 1 {
		t.Fatalf("连接次数 = %d，期望 1（被替换后不应自动重连）", got)
	}
	if got := eventCalls.Load(); got != 0 {
		t.Fatalf("OnEvent 调用次数 = %d，期望 0", got)
	}
}

func TestClientReconnectsAfterMissedHeartbeats(t *testing.T) {
	var connCount atomic.Int32
	secondConn := make(chan struct{}, 1)
	wsURL := newTestServer(t, func(conn *websocket.Conn) {
		n := connCount.Add(1)
		first, err := readTestFrame(conn, 3*time.Second)
		if err != nil {
			return
		}
		if first.Cmd != CmdSubscribe {
			t.Errorf("连接 %d 首帧 cmd=%q，期望 %q", n, first.Cmd, CmdSubscribe)
			return
		}
		if err := writeTestAck(conn, first.Headers.ReqID, 0, "ok"); err != nil {
			return
		}
		if n >= 2 {
			select {
			case secondConn <- struct{}{}:
			default:
			}
		}
		for {
			frame, err := readTestFrame(conn, 3*time.Second)
			if err != nil {
				return
			}
			// 第一条连接故意不回心跳，验证客户端会断开并重连。
			if frame.Cmd == CmdPing && n >= 2 {
				if err := writeTestAck(conn, frame.Headers.ReqID, 0, "ok"); err != nil {
					return
				}
			}
		}
	})

	cfg := testConfig(wsURL)
	cfg.HeartbeatInterval = 40 * time.Millisecond
	cfg.AckTimeout = 20 * time.Millisecond
	cfg.ReconnectBaseDelay = 15 * time.Millisecond
	cfg.ReconnectMaxDelay = 30 * time.Millisecond
	client, err := NewClient(cfg)
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runErr := make(chan error, 1)
	go func() { runErr <- client.Run(ctx) }()

	select {
	case <-secondConn:
	case <-time.After(4 * time.Second):
		t.Fatalf("等待心跳超时重连超时，连接次数 = %d", connCount.Load())
	}

	cancel()
	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("Run() error = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run 未在取消后退出")
	}
}

func TestClientStopsAfterAuthFailures(t *testing.T) {
	var connCount atomic.Int32
	wsURL := newTestServer(t, func(conn *websocket.Conn) {
		connCount.Add(1)
		first, err := readTestFrame(conn, 3*time.Second)
		if err != nil {
			return
		}
		if err := writeTestAck(conn, first.Headers.ReqID, 40001, "invalid secret"); err != nil {
			return
		}
		for {
			if _, err := readTestFrame(conn, 5*time.Second); err != nil {
				return
			}
		}
	})

	var authCalls atomic.Int32
	cfg := testConfig(wsURL)
	cfg.MaxAuthFailureAttempts = 2
	cfg.OnAuthenticated = func() { authCalls.Add(1) }
	client, err := NewClient(cfg)
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runErr := make(chan error, 1)
	go func() { runErr <- client.Run(ctx) }()

	select {
	case err := <-runErr:
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Code != 40001 || apiErr.Cmd != CmdSubscribe {
			t.Fatalf("Run() error = %v，期望订阅 APIError 40001", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("等待认证失败退出超时")
	}
	if got := connCount.Load(); got != 2 {
		t.Fatalf("连接次数 = %d，期望 2", got)
	}
	if got := authCalls.Load(); got != 0 {
		t.Fatalf("OnAuthenticated 调用次数 = %d，期望 0", got)
	}
}

func TestDeduperExpiresEntries(t *testing.T) {
	d := newDeduper(30*time.Millisecond, 2)
	if d.Seen("a") {
		t.Fatal("首次出现的 key 不应判定为重复")
	}
	if !d.Seen("a") {
		t.Fatal("TTL 内重复的 key 应判定为重复")
	}
	time.Sleep(45 * time.Millisecond)
	if d.Seen("a") {
		t.Fatal("超过 TTL 的 key 不应判定为重复")
	}
	_ = d.Seen("b")
	_ = d.Seen("c")
	if d.Seen("d") {
		t.Fatal("未出现过的 key 不应判定为重复")
	}
}
