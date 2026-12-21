package wecom

import (
	"context"
	"crypto/md5" // #nosec G501 -- WeCom media upload protocol requires an MD5 checksum.
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

const (
	// WeCom accepts at most 512 KiB of raw data per uploaded media chunk and
	// at most 100 chunks per upload.
	mediaChunkSize = 512 * 1024
	maxMediaChunks = 100
	mediaTypeImage = "image"
)

// MessageHandler 处理用户消息回调。回调在独立 goroutine 中执行，不得阻塞读循环。
type MessageHandler func(ctx context.Context, cb Callback)

// EventHandler 处理事件回调，例如进入会话、模板卡片点击。
type EventHandler func(ctx context.Context, cb Callback)

// Config 是长连接客户端配置。零值字段会使用默认值。
type Config struct {
	BotID  string
	Secret string
	WSURL  string
	// NoProxy 为 true 时不使用系统代理环境变量直连企业微信。
	NoProxy bool
	// Logger 默认使用 slog.Default()。
	Logger *slog.Logger
	// HeartbeatInterval 默认 30s。
	HeartbeatInterval time.Duration
	// AckTimeout 是认证之外命令等待回执的超时，默认 5s。
	AckTimeout time.Duration
	// AuthTimeout 是等待订阅认证回执的超时，默认 10s。
	AuthTimeout time.Duration
	// HandshakeTimeout 是 WebSocket 握手超时，默认 15s。
	HandshakeTimeout time.Duration
	// WriteTimeout 是单次写帧超时，默认 10s。
	WriteTimeout time.Duration
	// ReconnectBaseDelay、ReconnectMaxDelay 控制指数退避重连，默认 1s、30s。
	ReconnectBaseDelay time.Duration
	ReconnectMaxDelay  time.Duration
	// MaxAuthFailureAttempts 是连续认证失败上限，默认 5；小于 0 表示无限重试。
	MaxAuthFailureAttempts int
	// OnAuthenticated 在每次认证成功后调用。
	OnAuthenticated func()
	// OnMessage 处理 aibot_msg_callback。
	OnMessage MessageHandler
	// OnEvent 处理 aibot_event_callback（disconnected_event 除外）。
	OnEvent EventHandler
}

func (c *Config) applyDefaults() {
	if c.WSURL == "" {
		c.WSURL = DefaultWSURL
	}
	if c.HeartbeatInterval <= 0 {
		c.HeartbeatInterval = 30 * time.Second
	}
	if c.AckTimeout <= 0 {
		c.AckTimeout = 5 * time.Second
	}
	if c.AuthTimeout <= 0 {
		c.AuthTimeout = 10 * time.Second
	}
	if c.HandshakeTimeout <= 0 {
		c.HandshakeTimeout = 15 * time.Second
	}
	if c.WriteTimeout <= 0 {
		c.WriteTimeout = 10 * time.Second
	}
	if c.ReconnectBaseDelay <= 0 {
		c.ReconnectBaseDelay = time.Second
	}
	if c.ReconnectMaxDelay <= 0 {
		c.ReconnectMaxDelay = 30 * time.Second
	}
	if c.ReconnectMaxDelay < c.ReconnectBaseDelay {
		c.ReconnectMaxDelay = c.ReconnectBaseDelay
	}
	if c.MaxAuthFailureAttempts == 0 {
		c.MaxAuthFailureAttempts = 5
	}
	if c.Logger == nil {
		c.Logger = slog.Default()
	}
}

// Client 维护机器人 WebSocket 长连接，负责订阅认证、心跳、重连与收帧分发。
type Client struct {
	cfg    Config
	log    *slog.Logger
	dialer *websocket.Dialer
	dedup  *deduper

	connMu sync.RWMutex
	conn   *connection
}

// NewClient 校验凭证并创建长连接客户端。
func NewClient(cfg Config) (*Client, error) {
	cfg.BotID = strings.TrimSpace(cfg.BotID)
	cfg.Secret = strings.TrimSpace(cfg.Secret)
	if cfg.BotID == "" {
		return nil, errors.New("wecom: 缺少 BotID")
	}
	if cfg.Secret == "" {
		return nil, errors.New("wecom: 缺少 Secret")
	}
	cfg.applyDefaults()

	dialer := &websocket.Dialer{
		HandshakeTimeout: cfg.HandshakeTimeout,
		Proxy:            http.ProxyFromEnvironment,
	}
	if cfg.NoProxy {
		dialer.Proxy = nil
	}
	return &Client{
		cfg:    cfg,
		log:    cfg.Logger,
		dialer: dialer,
		dedup:  newDeduper(10*time.Minute, 2048),
	}, nil
}

// Run 建立并保持长连接，直到 ctx 取消、连续认证失败或机器人被其他连接替换。
// ctx 取消时返回 nil。
func (c *Client) Run(ctx context.Context) error {
	backoff := c.cfg.ReconnectBaseDelay
	authFailures := 0

	for {
		if ctx.Err() != nil {
			return nil
		}
		authenticated, err := c.runOnce(ctx)
		if ctx.Err() != nil {
			return nil
		}
		if authenticated {
			backoff = c.cfg.ReconnectBaseDelay
			authFailures = 0
		}
		if errors.Is(err, ErrReplaced) {
			return err
		}
		if err == nil {
			err = errors.New("wecom: 长连接已结束")
		}

		var apiErr *APIError
		if errors.As(err, &apiErr) && apiErr.Cmd == CmdSubscribe {
			authFailures++
			c.log.Error("长连接认证失败，请检查 WECOM_BOT_ID 与 WECOM_BOT_SECRET",
				"errcode", apiErr.Code, "errmsg", apiErr.Msg, "attempt", authFailures)
			if c.cfg.MaxAuthFailureAttempts > 0 && authFailures >= c.cfg.MaxAuthFailureAttempts {
				return fmt.Errorf("连续 %d 次认证失败: %w", authFailures, err)
			}
		} else {
			c.log.Warn("长连接已断开，准备重连", "err", err, "delay", backoff)
		}

		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
		backoff *= 2
		if backoff > c.cfg.ReconnectMaxDelay {
			backoff = c.cfg.ReconnectMaxDelay
		}
	}
}

func (c *Client) runOnce(ctx context.Context) (authenticated bool, err error) {
	ws, err := c.dial(ctx)
	if err != nil {
		return false, fmt.Errorf("连接企业微信失败: %w", err)
	}

	sess := newConnection(c, ws, ctx)
	c.setConn(sess)
	defer func() {
		c.clearConn(sess)
		sess.close()
		<-sess.done
	}()

	go sess.readLoop()

	c.log.Info("WebSocket 已连接，发送订阅认证")
	reqID := newReqID(CmdSubscribe)
	subscribe := outgoingFrame{
		Cmd:     CmdSubscribe,
		Headers: FrameHeaders{ReqID: reqID},
		Body: map[string]string{
			"bot_id": c.cfg.BotID,
			"secret": c.cfg.Secret,
		},
	}
	if _, err := sess.sendAndWait(ctx, reqID, subscribe, c.cfg.AuthTimeout); err != nil {
		return false, err
	}

	c.log.Info("长连接认证成功")
	sess.ready.Store(true)
	go sess.heartbeatLoop()
	if c.cfg.OnAuthenticated != nil {
		go callNoPanic(c.log, "OnAuthenticated", c.cfg.OnAuthenticated)
	}

	select {
	case <-ctx.Done():
		sess.close()
		<-sess.done
		return true, nil
	case <-sess.done:
		if sess.replaced() {
			return true, ErrReplaced
		}
		return true, sess.closeReason()
	}
}

func (c *Client) dial(ctx context.Context) (*websocket.Conn, error) {
	ws, resp, err := c.dialer.DialContext(ctx, c.cfg.WSURL, nil)
	if err != nil {
		if resp != nil {
			if resp.Body != nil {
				_ = resp.Body.Close()
			}
			return nil, fmt.Errorf("%w（HTTP %s）", err, resp.Status)
		}
		return nil, err
	}
	return ws, nil
}

func (c *Client) setConn(conn *connection) {
	c.connMu.Lock()
	c.conn = conn
	c.connMu.Unlock()
}

func (c *Client) clearConn(conn *connection) {
	c.connMu.Lock()
	if c.conn == conn {
		c.conn = nil
	}
	c.connMu.Unlock()
}

func (c *Client) currentConn() *connection {
	c.connMu.RLock()
	defer c.connMu.RUnlock()
	return c.conn
}

// Connected reports whether the client currently has an authenticated long connection.
func (c *Client) Connected() bool {
	conn := c.currentConn()
	if conn == nil {
		return false
	}
	select {
	case <-conn.done:
		return false
	case <-conn.ctx.Done():
		return false
	default:
		return conn.ready.Load()
	}
}

func (c *Client) sendRequest(ctx context.Context, cmd string, body any) (incomingFrame, error) {
	conn := c.currentConn()
	if conn == nil {
		return incomingFrame{}, ErrNotConnected
	}
	if ctx == nil {
		ctx = context.Background()
	}
	reqID := newReqID(cmd)
	return conn.sendAndWait(ctx, reqID, outgoingFrame{
		Cmd:     cmd,
		Headers: FrameHeaders{ReqID: reqID},
		Body:    body,
	}, c.cfg.AckTimeout)
}

// UploadImage uploads a PNG/JPEG payload as WeCom image media and returns its media_id.
func (c *Client) UploadImage(ctx context.Context, filename string, data []byte) (string, error) {
	return c.UploadMedia(ctx, mediaTypeImage, filename, data)
}

// UploadMedia uploads media in 512 KiB chunks and returns the media_id issued by WeCom.
func (c *Client) UploadMedia(ctx context.Context, mediaType, filename string, data []byte) (string, error) {
	mediaType = strings.TrimSpace(mediaType)
	filename = strings.TrimSpace(filename)
	if mediaType == "" {
		return "", errors.New("wecom: 缺少素材类型")
	}
	if filename == "" {
		return "", errors.New("wecom: 缺少素材文件名")
	}
	if len(data) == 0 {
		return "", errors.New("wecom: 素材内容不能为空")
	}
	if len(data) > mediaChunkSize*maxMediaChunks {
		return "", fmt.Errorf("wecom: 素材超过最大分片限制（%d 字节）", mediaChunkSize*maxMediaChunks)
	}
	chunks := (len(data) + mediaChunkSize - 1) / mediaChunkSize
	sum := md5.Sum(data) // #nosec G401 -- protocol checksum, not a security primitive.

	ack, err := c.sendRequest(ctx, CmdUploadMediaInit, uploadMediaInitBody{
		Type:        mediaType,
		Filename:    filename,
		TotalSize:   len(data),
		TotalChunks: chunks,
		MD5:         hex.EncodeToString(sum[:]),
	})
	if err != nil {
		return "", fmt.Errorf("wecom: 初始化素材上传失败: %w", err)
	}
	var initResp uploadMediaInitResponse
	if err := json.Unmarshal(ack.Body, &initResp); err != nil || strings.TrimSpace(initResp.UploadID) == "" {
		return "", errors.New("wecom: 初始化素材上传响应缺少 upload_id")
	}

	for index := 0; index < chunks; index++ {
		start := index * mediaChunkSize
		end := start + mediaChunkSize
		if end > len(data) {
			end = len(data)
		}
		if _, err := c.sendRequest(ctx, CmdUploadMediaChunk, uploadMediaChunkBody{
			UploadID:   initResp.UploadID,
			ChunkIndex: index,
			Base64Data: base64.StdEncoding.EncodeToString(data[start:end]),
		}); err != nil {
			return "", fmt.Errorf("wecom: 上传素材分片 %d/%d 失败: %w", index+1, chunks, err)
		}
	}

	ack, err = c.sendRequest(ctx, CmdUploadMediaFinish, uploadMediaFinishBody{UploadID: initResp.UploadID})
	if err != nil {
		return "", fmt.Errorf("wecom: 完成素材上传失败: %w", err)
	}
	var finishResp uploadMediaFinishResponse
	if err := json.Unmarshal(ack.Body, &finishResp); err != nil || strings.TrimSpace(finishResp.MediaID) == "" {
		return "", errors.New("wecom: 完成素材上传响应缺少 media_id")
	}
	return finishResp.MediaID, nil
}

// SendImage proactively sends one image message to a WeCom chat.
func (c *Client) SendImage(ctx context.Context, chatID, mediaID string) error {
	chatID = strings.TrimSpace(chatID)
	mediaID = strings.TrimSpace(mediaID)
	if chatID == "" {
		return errors.New("wecom: 缺少目标会话 chatid")
	}
	if mediaID == "" {
		return errors.New("wecom: 缺少图片 media_id")
	}
	_, err := c.sendRequest(ctx, CmdSendMsg, imageSendBody{
		ChatID:  chatID,
		MsgType: mediaTypeImage,
		Image:   imageContent{MediaID: mediaID},
	})
	return err
}

// SendText proactively sends one text-like message to a WeCom chat.
// The aibot_send_msg channel rejects msgtype=text (errcode 40008 invalid
// message type), so proactive messages are sent as msgtype=markdown.
func (c *Client) SendText(ctx context.Context, chatID, content string) error {
	chatID = strings.TrimSpace(chatID)
	content = strings.TrimSpace(content)
	if chatID == "" {
		return errors.New("wecom: 缺少目标会话 chatid")
	}
	if content == "" {
		return errors.New("wecom: 文本内容不能为空")
	}
	_, err := c.sendRequest(ctx, CmdSendMsg, markdownSendBody{
		ChatID:   chatID,
		MsgType:  "markdown",
		Markdown: markdownContent{Content: content},
	})
	return err
}

// ReplyStream 通过回调的 req_id 回复一条流式消息；首次和后续刷新复用同一个 streamID，finish 为 true 结束消息。
func (c *Client) ReplyStream(ctx context.Context, reqID, streamID, content string, finish bool) error {
	if reqID == "" {
		return errors.New("wecom: 缺少回调 req_id")
	}
	if streamID == "" {
		return errors.New("wecom: 缺少 stream id")
	}
	conn := c.currentConn()
	if conn == nil {
		return ErrNotConnected
	}
	if ctx == nil {
		ctx = context.Background()
	}

	conn.replyMu.Lock()
	defer conn.replyMu.Unlock()

	frame := outgoingFrame{
		Cmd:     CmdRespondMsg,
		Headers: FrameHeaders{ReqID: reqID},
		Body: streamReplyBody{
			MsgType: "stream",
			Stream: streamBody{
				ID:      streamID,
				Finish:  finish,
				Content: content,
			},
		},
	}
	_, err := conn.sendAndWait(ctx, reqID, frame, c.cfg.AckTimeout)
	return err
}

// ReplyWelcome 在收到 enter_chat 事件后 5 秒内回复文本欢迎语。
func (c *Client) ReplyWelcome(ctx context.Context, reqID, content string) error {
	if reqID == "" {
		return errors.New("wecom: 缺少回调 req_id")
	}
	conn := c.currentConn()
	if conn == nil {
		return ErrNotConnected
	}
	if ctx == nil {
		ctx = context.Background()
	}

	conn.replyMu.Lock()
	defer conn.replyMu.Unlock()

	frame := outgoingFrame{
		Cmd:     CmdRespondWelcomeMsg,
		Headers: FrameHeaders{ReqID: reqID},
		Body: textReplyBody{
			MsgType: "text",
			Text:    TextContent{Content: content},
		},
	}
	_, err := conn.sendAndWait(ctx, reqID, frame, c.cfg.AckTimeout)
	return err
}

// dispatch 在读循环中同步完成解析与去重，再把处理器放到独立 goroutine 执行。
func (c *Client) dispatch(sess *connection, frame incomingFrame) {
	var msg Message
	if err := json.Unmarshal(frame.Body, &msg); err != nil {
		c.log.Warn("回调 body 解析失败", "cmd", frame.Cmd, "req_id", frame.Headers.ReqID, "err", err)
		return
	}

	if frame.Cmd == CmdEventCallback && msg.Event != nil && msg.Event.EventType == EventDisconnected {
		c.log.Warn("服务端通知已有新连接建立，当前长连接被替换")
		sess.markReplaced()
		sess.close()
		return
	}

	key := msg.MsgID
	if key == "" {
		key = frame.Headers.ReqID
	}
	if key != "" && c.dedup.Seen(key) {
		c.log.Debug("忽略重复回调", "msgid", key)
		return
	}

	cb := Callback{ReqID: frame.Headers.ReqID, Kind: frame.Cmd, Message: &msg}
	if frame.Cmd == CmdEventCallback {
		eventType := ""
		if msg.Event != nil {
			eventType = msg.Event.EventType
		}
		c.log.Info("收到事件", "eventtype", eventType, "from", msg.From.UserID, "chattype", msg.ChatType, "req_id", frame.Headers.ReqID)
		if c.cfg.OnEvent != nil {
			go callHandler(c.log, "OnEvent", sess.ctx, cb, c.cfg.OnEvent)
		}
		return
	}

	c.log.Info("收到消息", "msgtype", msg.MsgType, "from", msg.From.UserID, "chattype", msg.ChatType,
		"chatid", msg.ChatID, "msgid", msg.MsgID)
	if c.cfg.OnMessage != nil {
		go callHandler(c.log, "OnMessage", sess.ctx, cb, c.cfg.OnMessage)
	}
}

func callHandler(log *slog.Logger, name string, ctx context.Context, cb Callback, handler func(context.Context, Callback)) {
	defer func() {
		if r := recover(); r != nil {
			log.Error("回调处理器抛出 panic", "handler", name, "panic", r)
		}
	}()
	handler(ctx, cb)
}

func callNoPanic(log *slog.Logger, name string, fn func()) {
	defer func() {
		if r := recover(); r != nil {
			log.Error("回调抛出 panic", "handler", name, "panic", r)
		}
	}()
	fn()
}

type connection struct {
	client *Client
	log    *slog.Logger
	ctx    context.Context
	cancel context.CancelFunc
	ws     *websocket.Conn

	writeMu sync.Mutex
	replyMu sync.Mutex
	ready   atomic.Bool

	pendingMu sync.Mutex
	pending   map[string]chan incomingFrame

	done      chan struct{}
	closeOnce sync.Once

	mu         sync.Mutex
	reason     error
	isReplaced bool
}

func newConnection(client *Client, ws *websocket.Conn, parent context.Context) *connection {
	ctx, cancel := context.WithCancel(parent)
	return &connection{
		client:  client,
		log:     client.log,
		ctx:     ctx,
		cancel:  cancel,
		ws:      ws,
		pending: make(map[string]chan incomingFrame),
		done:    make(chan struct{}),
	}
}

func (c *connection) readLoop() {
	defer close(c.done)
	defer c.close()

	for {
		var frame incomingFrame
		if err := c.ws.ReadJSON(&frame); err != nil {
			if c.ctx.Err() == nil {
				c.setReason(fmt.Errorf("WebSocket 连接断开: %w", err))
			}
			return
		}
		c.handleFrame(frame)
	}
}

func (c *connection) handleFrame(frame incomingFrame) {
	switch frame.Cmd {
	case CmdMsgCallback, CmdEventCallback:
		c.client.dispatch(c, frame)
	case "":
		c.resolveAck(frame)
	default:
		c.log.Debug("忽略未知帧", "cmd", frame.Cmd, "req_id", frame.Headers.ReqID)
	}
}

func (c *connection) resolveAck(frame incomingFrame) {
	c.pendingMu.Lock()
	ch, ok := c.pending[frame.Headers.ReqID]
	c.pendingMu.Unlock()
	if !ok {
		c.log.Debug("收到无等待请求的响应帧", "req_id", frame.Headers.ReqID, "errcode", frame.ErrCode, "errmsg", frame.ErrMsg)
		return
	}
	select {
	case ch <- frame:
	default:
	}
}

func (c *connection) writeFrame(frame outgoingFrame) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if err := c.ws.SetWriteDeadline(time.Now().Add(c.client.cfg.WriteTimeout)); err != nil {
		return err
	}
	return c.ws.WriteJSON(frame)
}

func (c *connection) sendAndWait(ctx context.Context, reqID string, frame outgoingFrame, timeout time.Duration) (incomingFrame, error) {
	ch := make(chan incomingFrame, 1)
	c.pendingMu.Lock()
	if _, exists := c.pending[reqID]; exists {
		c.pendingMu.Unlock()
		return incomingFrame{}, fmt.Errorf("wecom: req_id %s 已有等待中的请求", reqID)
	}
	c.pending[reqID] = ch
	c.pendingMu.Unlock()
	defer func() {
		c.pendingMu.Lock()
		delete(c.pending, reqID)
		c.pendingMu.Unlock()
	}()

	if err := c.writeFrame(frame); err != nil {
		return incomingFrame{}, fmt.Errorf("发送 %s 失败: %w", frame.Cmd, err)
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case ack := <-ch:
		if ack.ErrCode != 0 {
			return ack, &APIError{Cmd: frame.Cmd, Code: ack.ErrCode, Msg: ack.ErrMsg}
		}
		return ack, nil
	case <-c.ctx.Done():
		return incomingFrame{}, c.closeReason()
	case <-ctx.Done():
		return incomingFrame{}, ctx.Err()
	case <-timer.C:
		return incomingFrame{}, fmt.Errorf("%s 等待回执超时（%s）: %w", frame.Cmd, timeout, ErrAckTimeout)
	}
}

func (c *connection) heartbeatLoop() {
	ticker := time.NewTicker(c.client.cfg.HeartbeatInterval)
	defer ticker.Stop()
	missed := 0

	for {
		select {
		case <-c.ctx.Done():
			return
		case <-ticker.C:
			reqID := newReqID(CmdPing)
			_, err := c.sendAndWait(c.ctx, reqID, outgoingFrame{Cmd: CmdPing, Headers: FrameHeaders{ReqID: reqID}}, c.client.cfg.AckTimeout)
			if err == nil {
				if missed > 0 {
					c.log.Info("心跳已恢复")
				}
				missed = 0
				c.log.Debug("心跳正常")
				continue
			}
			if c.ctx.Err() != nil {
				return
			}
			missed++
			c.log.Warn("心跳未收到确认", "missed", missed, "err", err)
			if missed >= 2 {
				c.setReason(fmt.Errorf("心跳连续 %d 次未收到确认: %w", missed, err))
				c.close()
				return
			}
		}
	}
}

func (c *connection) close() {
	c.closeOnce.Do(func() {
		c.cancel()
		_ = c.ws.Close()
	})
}

func (c *connection) setReason(err error) {
	if err == nil {
		return
	}
	c.mu.Lock()
	if c.reason == nil {
		c.reason = err
	}
	c.mu.Unlock()
}

func (c *connection) markReplaced() {
	c.mu.Lock()
	c.isReplaced = true
	if c.reason == nil {
		c.reason = ErrReplaced
	}
	c.mu.Unlock()
}

func (c *connection) replaced() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.isReplaced
}

func (c *connection) closeReason() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.reason != nil {
		return c.reason
	}
	return context.Canceled
}

type deduper struct {
	mu   sync.Mutex
	ttl  time.Duration
	max  int
	seen map[string]time.Time
}

func newDeduper(ttl time.Duration, max int) *deduper {
	return &deduper{ttl: ttl, max: max, seen: make(map[string]time.Time)}
}

func (d *deduper) Seen(key string) bool {
	if key == "" {
		return false
	}
	now := time.Now()
	d.mu.Lock()
	defer d.mu.Unlock()

	if t, ok := d.seen[key]; ok {
		if now.Sub(t) < d.ttl {
			return true
		}
		delete(d.seen, key)
	}
	if len(d.seen) >= d.max {
		for k, t := range d.seen {
			if now.Sub(t) >= d.ttl {
				delete(d.seen, k)
			}
		}
		if len(d.seen) >= d.max {
			clear(d.seen)
		}
	}
	d.seen[key] = now
	return false
}

// NewStreamID 生成流式消息 ID。
func NewStreamID() string {
	return newReqID("stream")
}

func newReqID(prefix string) string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%s_%d", prefix, time.Now().UnixMilli())
	}
	return fmt.Sprintf("%s_%d_%x", prefix, time.Now().UnixMilli(), b[:])
}
