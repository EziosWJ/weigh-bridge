package wecom

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func writeTestAckWithBody(conn *websocket.Conn, reqID string, body any) error {
	return conn.WriteJSON(map[string]any{
		"headers": map[string]string{"req_id": reqID},
		"errcode": 0,
		"errmsg":  "ok",
		"body":    body,
	})
}

func TestClientUploadImageAndSendImage(t *testing.T) {
	imageData := bytes.Repeat([]byte{0x42}, mediaChunkSize+123)
	authReady := make(chan struct{}, 1)
	sendCh := make(chan testFrame, 1)
	errCh := make(chan error, 8)

	var mu sync.Mutex
	var chunks [][]byte
	var initBody uploadMediaInitBody

	wsURL := newTestServer(t, func(conn *websocket.Conn) {
		first, err := readTestFrame(conn, 3*time.Second)
		if err != nil {
			errCh <- err
			return
		}
		if err := writeTestAck(conn, first.Headers.ReqID, 0, "ok"); err != nil {
			errCh <- err
			return
		}
		select {
		case authReady <- struct{}{}:
		default:
		}
		for {
			frame, err := readTestFrame(conn, 5*time.Second)
			if err != nil {
				return
			}
			switch frame.Cmd {
			case CmdPing:
				if err := writeTestAck(conn, frame.Headers.ReqID, 0, "ok"); err != nil {
					return
				}
			case CmdUploadMediaInit:
				if err := json.Unmarshal(frame.Body, &initBody); err != nil {
					errCh <- err
					return
				}
				if err := writeTestAckWithBody(conn, frame.Headers.ReqID, map[string]any{"upload_id": "upload-1"}); err != nil {
					errCh <- err
					return
				}
			case CmdUploadMediaChunk:
				var body uploadMediaChunkBody
				if err := json.Unmarshal(frame.Body, &body); err != nil {
					errCh <- err
					return
				}
				if body.UploadID != "upload-1" {
					errCh <- errorsNew("unexpected upload_id")
					return
				}
				decoded, err := base64.StdEncoding.DecodeString(body.Base64Data)
				if err != nil {
					errCh <- err
					return
				}
				mu.Lock()
				if body.ChunkIndex != len(chunks) {
					mu.Unlock()
					errCh <- errorsNew("unexpected chunk index")
					return
				}
				chunks = append(chunks, decoded)
				mu.Unlock()
				if err := writeTestAck(conn, frame.Headers.ReqID, 0, "ok"); err != nil {
					errCh <- err
					return
				}
			case CmdUploadMediaFinish:
				if err := writeTestAckWithBody(conn, frame.Headers.ReqID, map[string]any{
					"type": "image", "media_id": "media-42", "created_at": 123,
				}); err != nil {
					errCh <- err
					return
				}
			case CmdSendMsg:
				select {
				case sendCh <- frame:
				default:
				}
				if err := writeTestAck(conn, frame.Headers.ReqID, 0, "ok"); err != nil {
					errCh <- err
					return
				}
			default:
				errCh <- errorsNew("unexpected command " + frame.Cmd)
				return
			}
		}
	})

	cfg := testConfig(wsURL)
	client, err := NewClient(cfg)
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	if client.Connected() {
		t.Fatal("Connected() 在认证前不应为 true")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runDone := make(chan error, 1)
	go func() { runDone <- client.Run(ctx) }()
	select {
	case <-authReady:
	case <-time.After(3 * time.Second):
		t.Fatal("等待认证超时")
	}
	deadline := time.Now().Add(2 * time.Second)
	for !client.Connected() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !client.Connected() {
		t.Fatal("认证后 Connected() 应为 true")
	}

	mediaID, err := client.UploadImage(context.Background(), "weight.png", imageData)
	if err != nil {
		t.Fatalf("UploadImage() error = %v", err)
	}
	if mediaID != "media-42" {
		t.Fatalf("mediaID = %q, 期望 media-42", mediaID)
	}
	if initBody.Type != "image" || initBody.Filename != "weight.png" || initBody.TotalSize != len(imageData) || initBody.TotalChunks != 2 {
		t.Fatalf("init body = %+v", initBody)
	}
	if len(chunks) != 2 || !bytes.Equal(bytes.Join(chunks, nil), imageData) {
		t.Fatalf("上传分片不完整: chunks=%d", len(chunks))
	}
	if err := client.SendImage(context.Background(), "chat-1", mediaID); err != nil {
		t.Fatalf("SendImage() error = %v", err)
	}
	select {
	case frame := <-sendCh:
		var body imageSendBody
		if err := json.Unmarshal(frame.Body, &body); err != nil {
			t.Fatalf("解析发送 body 失败: %v", err)
		}
		if body.ChatID != "chat-1" || body.MsgType != "image" || body.Image.MediaID != "media-42" {
			t.Fatalf("发送 body = %+v", body)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("等待发送图片帧超时")
	}
	select {
	case err := <-errCh:
		t.Fatalf("测试服务端错误: %v", err)
	default:
	}
	cancel()
	if err := <-runDone; err != nil {
		t.Fatalf("Run() error = %v", err)
	}
}

func errorsNew(message string) error {
	return &testError{message: message}
}

type testError struct{ message string }

func (e *testError) Error() string { return e.message }

func TestClientSendTextUsesMarkdownMessageType(t *testing.T) {
	authReady := make(chan struct{}, 1)
	sendCh := make(chan testFrame, 1)
	wsURL := newTestServer(t, func(conn *websocket.Conn) {
		first, err := readTestFrame(conn, 3*time.Second)
		if err != nil {
			return
		}
		if err := writeTestAck(conn, first.Headers.ReqID, 0, "ok"); err != nil {
			return
		}
		select {
		case authReady <- struct{}{}:
		default:
		}
		for {
			frame, err := readTestFrame(conn, 5*time.Second)
			if err != nil {
				return
			}
			switch frame.Cmd {
			case CmdPing:
				_ = writeTestAck(conn, frame.Headers.ReqID, 0, "ok")
			case CmdSendMsg:
				select {
				case sendCh <- frame:
				default:
				}
				_ = writeTestAck(conn, frame.Headers.ReqID, 0, "ok")
			default:
				return
			}
		}
	})
	client, err := NewClient(testConfig(wsURL))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- client.Run(ctx) }()
	select {
	case <-authReady:
	case <-time.After(3 * time.Second):
		t.Fatal("等待认证超时")
	}
	deadline := time.Now().Add(2 * time.Second)
	for !client.Connected() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if err := client.SendText(context.Background(), "chat-1", "企业微信机器人连接测试"); err != nil {
		t.Fatalf("SendText() error = %v", err)
	}
	select {
	case frame := <-sendCh:
		var body markdownSendBody
		if err := json.Unmarshal(frame.Body, &body); err != nil {
			t.Fatalf("解析发送 body 失败: %v", err)
		}
		if body.ChatID != "chat-1" || body.MsgType != "markdown" || body.Markdown.Content != "企业微信机器人连接测试" {
			t.Fatalf("发送 body = %+v", body)
		}
		var raw map[string]any
		if err := json.Unmarshal(frame.Body, &raw); err != nil {
			t.Fatal(err)
		}
		if _, exists := raw["text"]; exists {
			t.Fatalf("proactive message must not include text field: %v", raw)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("等待发送消息帧超时")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run() error = %v", err)
	}
}
