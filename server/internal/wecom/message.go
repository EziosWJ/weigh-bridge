// Package wecom implements the WeCom AI bot WebSocket long-connection protocol.
package wecom

import (
	"encoding/json"
	"errors"
	"fmt"
)

const (
	// DefaultWSURL 是企业微信智能机器人长连接默认地址。
	DefaultWSURL = "wss://openws.work.weixin.qq.com"

	// 开发者发送的命令。
	CmdSubscribe         = "aibot_subscribe"
	CmdPing              = "ping"
	CmdRespondMsg        = "aibot_respond_msg"
	CmdRespondWelcomeMsg = "aibot_respond_welcome_msg"
	CmdSendMsg           = "aibot_send_msg"
	CmdUploadMediaInit   = "aibot_upload_media_init"
	CmdUploadMediaChunk  = "aibot_upload_media_chunk"
	CmdUploadMediaFinish = "aibot_upload_media_finish"

	// 企业微信推送的命令。
	CmdMsgCallback   = "aibot_msg_callback"
	CmdEventCallback = "aibot_event_callback"

	// 事件类型。
	EventDisconnected = "disconnected_event"
	EventEnterChat    = "enter_chat"
)

var (
	// ErrReplaced 表示同一机器人建立了新连接，当前连接被服务端替换。
	ErrReplaced = errors.New("wecom: 机器人已在其他位置建立长连接，服务端断开了当前连接")
	// ErrNotConnected 表示当前没有可用的长连接。
	ErrNotConnected = errors.New("wecom: 长连接尚未建立")
	// ErrAckTimeout 表示发送命令后未在超时时间内收到回执。
	ErrAckTimeout = errors.New("wecom: 等待回执超时")
)

// FrameHeaders 是长连接帧的请求头，回复时必须透传回调的 req_id。
type FrameHeaders struct {
	ReqID string `json:"req_id"`
}

type outgoingFrame struct {
	Cmd     string       `json:"cmd"`
	Headers FrameHeaders `json:"headers"`
	Body    any          `json:"body,omitempty"`
}

type incomingFrame struct {
	Cmd     string          `json:"cmd,omitempty"`
	Headers FrameHeaders    `json:"headers"`
	Body    json.RawMessage `json:"body,omitempty"`
	ErrCode int             `json:"errcode,omitempty"`
	ErrMsg  string          `json:"errmsg,omitempty"`
}

// APIError 是企业微信返回非 0 errcode 时的回执错误。
type APIError struct {
	Cmd  string
	Code int
	Msg  string
}

func (e *APIError) Error() string {
	if e.Msg == "" {
		return fmt.Sprintf("企业微信返回 errcode=%d（cmd=%s）", e.Code, e.Cmd)
	}
	return fmt.Sprintf("企业微信返回 errcode=%d errmsg=%s（cmd=%s）", e.Code, e.Msg, e.Cmd)
}

// Callback 是一次消息或事件回调。回复时需要携带 ReqID。
type Callback struct {
	ReqID   string
	Kind    string
	Message *Message
}

// Message 是回调 body 的公共结构，按 msgtype 填充对应字段。
type Message struct {
	MsgID       string          `json:"msgid"`
	AIBotID     string          `json:"aibotid"`
	ChatID      string          `json:"chatid,omitempty"`
	ChatType    string          `json:"chattype"`
	From        MessageFrom     `json:"from"`
	CreateTime  int64           `json:"create_time,omitempty"`
	ResponseURL string          `json:"response_url,omitempty"`
	MsgType     string          `json:"msgtype"`
	Text        *TextContent    `json:"text,omitempty"`
	Image       *MediaContent   `json:"image,omitempty"`
	Mixed       *MixedContent   `json:"mixed,omitempty"`
	Voice       *TextContent    `json:"voice,omitempty"`
	File        *MediaContent   `json:"file,omitempty"`
	Video       *MediaContent   `json:"video,omitempty"`
	Quote       json.RawMessage `json:"quote,omitempty"`
	Event       *Event          `json:"event,omitempty"`
}

// MessageFrom 是消息发送者信息。
type MessageFrom struct {
	UserID string `json:"userid"`
	CorpID string `json:"corpid,omitempty"`
}

// TextContent 是文本或语音转写内容。
type TextContent struct {
	Content string `json:"content"`
}

// MediaContent 是图片、文件、视频的下载信息，长连接模式下附带独立解密密钥。
type MediaContent struct {
	URL    string `json:"url"`
	AESKey string `json:"aeskey,omitempty"`
}

// MixedContent 是图文混排内容。
type MixedContent struct {
	Items []MixedItem `json:"msg_item"`
}

// MixedItem 是图文混排中的一项。
type MixedItem struct {
	MsgType string        `json:"msgtype"`
	Text    *TextContent  `json:"text,omitempty"`
	Image   *MediaContent `json:"image,omitempty"`
}

// Event 是事件回调内容。
type Event struct {
	EventType string `json:"eventtype"`
	EventKey  string `json:"event_key,omitempty"`
	TaskID    string `json:"task_id,omitempty"`
}

type streamReplyBody struct {
	MsgType string     `json:"msgtype"`
	Stream  streamBody `json:"stream"`
}

type streamBody struct {
	ID      string `json:"id"`
	Finish  bool   `json:"finish"`
	Content string `json:"content"`
}

type textReplyBody struct {
	MsgType string      `json:"msgtype"`
	Text    TextContent `json:"text"`
}

type uploadMediaInitBody struct {
	Type        string `json:"type"`
	Filename    string `json:"filename"`
	TotalSize   int    `json:"total_size"`
	TotalChunks int    `json:"total_chunks"`
	MD5         string `json:"md5"`
}

type uploadMediaChunkBody struct {
	UploadID   string `json:"upload_id"`
	ChunkIndex int    `json:"chunk_index"`
	Base64Data string `json:"base64_data"`
}

type uploadMediaFinishBody struct {
	UploadID string `json:"upload_id"`
}

type uploadMediaInitResponse struct {
	UploadID string `json:"upload_id"`
}

type uploadMediaFinishResponse struct {
	Type      string `json:"type"`
	MediaID   string `json:"media_id"`
	CreatedAt int64  `json:"created_at"`
}

type imageContent struct {
	MediaID string `json:"media_id"`
}

type imageSendBody struct {
	ChatID  string       `json:"chatid"`
	MsgType string       `json:"msgtype"`
	Image   imageContent `json:"image"`
}

// markdownContent is the body shared by proactive markdown messages.
// aibot_send_msg does not accept msgtype=text; proactive text-like messages
// must use msgtype=markdown with a markdown.content field.
type markdownContent struct {
	Content string `json:"content"`
}

type markdownSendBody struct {
	ChatID   string          `json:"chatid"`
	MsgType  string          `json:"msgtype"`
	Markdown markdownContent `json:"markdown"`
}
