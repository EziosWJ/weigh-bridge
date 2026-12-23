package wecomnotify

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/EziosWJ/weighbridge/server/internal/agentbridge"
	"github.com/EziosWJ/weighbridge/server/internal/agentprinter"
	"github.com/EziosWJ/weighbridge/server/internal/audit"
	"github.com/EziosWJ/weighbridge/server/internal/camera"
	"github.com/EziosWJ/weighbridge/server/internal/wecom"
)

const (
	connectionStateDisabled     = "disabled"
	connectionStateUnconfigured = "unconfigured"
	connectionStateConnecting   = "connecting"
	connectionStateConnected    = "connected"
	connectionStateError        = "error"
)

// Sender is the WeCom client subset required to deliver notification media.
type Sender interface {
	UploadImage(ctx context.Context, filename string, data []byte) (string, error)
	SendImage(ctx context.Context, chatID, mediaID string) error
	SendText(ctx context.Context, chatID, content string) error
	Connected() bool
}

// botClient is the long-connection client owned by the supervisor.
type botClient interface {
	Sender
	Run(ctx context.Context) error
}

type activeBot struct {
	botID      string
	chatID     string
	ciphertext string
	cancel     context.CancelFunc
	ctx        context.Context
	done       chan struct{}
	client     botClient
}

// Service owns the factory-local bot configuration, the long-connection
// supervisor, chat hint recording and test sends.
type Service struct {
	repo             *Repository
	key              []byte
	camera           *camera.Service
	agents           *agentbridge.Hub
	logger           *slog.Logger
	now              func() time.Time
	render           func(context.Context, *agentprinter.Sheet) ([]byte, error)
	renderWeightCard func(context.Context, *agentprinter.WeightCard) ([]byte, error)
	newBot           func(wecom.Config) (botClient, error)
	rootCtx          context.Context

	reconcileMu sync.Mutex
	mu          sync.Mutex
	started     bool
	active      *activeBot
	state       string
	runtimeErr  string
	runtimeAt   *time.Time
	failureSig  string
	signal      chan struct{}
}

// NewService builds the notification service. A nil or invalid secretKey keeps
// the service read-only for Secret changes and prevents connection attempts.
func NewService(repo *Repository, secretKey []byte, cameraService *camera.Service, agents *agentbridge.Hub) *Service {
	if len(secretKey) != secretKeySize {
		secretKey = nil
	}
	s := &Service{
		repo:             repo,
		key:              append([]byte(nil), secretKey...),
		camera:           cameraService,
		agents:           agents,
		logger:           slog.Default(),
		now:              time.Now,
		render:           agentprinter.RenderPNG,
		renderWeightCard: agentprinter.RenderWeightCardPNG,
		signal:           make(chan struct{}, 1),
		state:            connectionStateDisabled,
		rootCtx:          context.Background(),
	}
	s.newBot = func(cfg wecom.Config) (botClient, error) {
		return wecom.NewClient(cfg)
	}
	return s
}

// Start launches the supervisor loop. It is safe to call once; repeated calls
// are ignored. The service runs regardless of cloud sync configuration.
func (s *Service) Start(ctx context.Context) {
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return
	}
	s.started = true
	s.rootCtx = ctx
	s.mu.Unlock()
	go s.supervise(ctx)
}

func (s *Service) supervise(ctx context.Context) {
	defer s.stopActive()
	reconcile := func() {
		if err := s.reconcile(ctx, false); err != nil && ctx.Err() == nil {
			s.logger.Warn("企业微信机器人状态刷新失败", "err", err)
		}
	}
	reconcile()
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.signal:
			reconcile()
		case <-ticker.C:
			reconcile()
		}
	}
}

// Reconnect triggers an immediate reload and restart of the long connection.
func (s *Service) Reconnect(ctx context.Context, e audit.Event) (BotConfigView, error) {
	e.Action = "wecom-bot.reconnect"
	e.Resource = "weighing.wecom.bot"
	e.ResourceID = 1
	if err := s.repo.RecordAudit(ctx, e); err != nil {
		return BotConfigView{}, err
	}
	if err := s.reconcile(ctx, true); err != nil {
		return BotConfigView{}, err
	}
	return s.View(ctx)
}

func (s *Service) keyConfigured() bool { return len(s.key) == secretKeySize }

func (s *Service) photoCameraOptions(ctx context.Context) ([]PhotoCamera, error) {
	if s.camera == nil {
		return []PhotoCamera{}, nil
	}
	list, err := s.camera.List(ctx)
	if err != nil {
		return nil, err
	}
	options := make([]PhotoCamera, 0, len(list.Cameras))
	for _, item := range list.Cameras {
		options = append(options, PhotoCamera{
			ID: item.ID, PublicID: item.PublicID, Name: item.Name,
			CaptureEnabled: item.CaptureEnabled, Enabled: item.Enabled,
		})
	}
	return options, nil
}

func (s *Service) normalizePhotoSelection(ctx context.Context, rawMode string, ids []int64) (string, []int64, error) {
	modeValue := strings.ToLower(strings.TrimSpace(rawMode))
	if modeValue == "" {
		modeValue = PhotoModeAll
	}
	mode, ok := normalizePhotoModeValue(modeValue)
	if !ok || len(ids) > 100 {
		return "", nil, ErrInvalid
	}
	seen := make(map[int64]bool, len(ids))
	cleaned := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id < 1 {
			return "", nil, ErrInvalid
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		cleaned = append(cleaned, id)
	}
	sort.Slice(cleaned, func(i, j int) bool { return cleaned[i] < cleaned[j] })
	if s.camera != nil {
		options, err := s.photoCameraOptions(ctx)
		if err != nil {
			return "", nil, err
		}
		active := make(map[int64]bool, len(options))
		for _, option := range options {
			active[option.ID] = true
		}
		kept := make([]int64, 0, len(cleaned))
		for _, id := range cleaned {
			if active[id] {
				kept = append(kept, id)
			}
		}
		cleaned = kept
	}
	if mode == PhotoModeSelected && len(cleaned) == 0 {
		return "", nil, ErrInvalid
	}
	return mode, cleaned, nil
}

// View returns the admin-facing configuration without any Secret material.
func (s *Service) View(ctx context.Context) (BotConfigView, error) {
	cfg, err := s.repo.LoadConfig(ctx)
	if err != nil {
		return BotConfigView{}, err
	}
	hints, err := s.repo.ListChatHints(ctx, 20)
	if err != nil {
		return BotConfigView{}, err
	}
	queue, err := s.repo.QueueStats(ctx)
	if err != nil {
		return BotConfigView{}, err
	}
	configured := strings.TrimSpace(cfg.SecretCiphertext) != ""
	photoMode, ok := normalizePhotoModeValue(cfg.PhotoMode)
	if !ok {
		photoMode = PhotoModeAll
	}
	photoIDs := append([]int64{}, cfg.PhotoCameraIDs...)
	photoCameras, err := s.photoCameraOptions(ctx)
	if err != nil {
		return BotConfigView{}, err
	}
	view := BotConfigView{
		Enabled:            cfg.Enabled,
		BotID:              cfg.BotID,
		SecretConfigured:   configured,
		SecretMasked:       MaskSecret(configured),
		ChatID:             cfg.ChatID,
		DisplayName:        cfg.DisplayName,
		WeightNotifyFormat: normalizeWeightFormat(cfg.WeightNotifyFormat),
		TextTemplate:       normalizeTextTemplate(cfg.TextTemplate),
		TextCustomTemplate: cfg.TextCustomTemplate,
		TextCustomDefault:  DefaultCustomTextTemplate,
		TextPlaceholders:   WeightTextPlaceholders(),
		PhotoMode:          photoMode,
		PhotoCameraIDs:     photoIDs,
		PhotoCameras:       photoCameras,
		Version:            cfg.Version,
		KeyConfigured:      s.keyConfigured(),
		Connection:         s.connectionStatus(cfg),
		ChatHints:          hints,
		Queue:              queue,
	}
	if !cfg.UpdateTime.IsZero() {
		t := cfg.UpdateTime
		view.UpdateTime = &t
	}
	return view, nil
}

func (s *Service) connectionStatus(cfg BotConfig) ConnectionStatus {
	s.mu.Lock()
	active := s.active
	state := s.state
	rtErr := s.runtimeErr
	rtAt := s.runtimeAt
	s.mu.Unlock()

	if !cfg.Enabled {
		state = connectionStateDisabled
	} else if active != nil {
		if active.client.Connected() {
			state = connectionStateConnected
		} else if state != connectionStateError {
			state = connectionStateConnecting
		}
	} else if state == "" || state == connectionStateDisabled {
		state = connectionStateConnecting
	}
	status := ConnectionStatus{
		State:           state,
		LastError:       cfg.LastError,
		LastErrorAt:     cfg.LastErrorAt,
		LastConnectedAt: cfg.LastConnectedAt,
	}
	if rtErr != "" {
		status.LastError = rtErr
		status.LastErrorAt = rtAt
	}
	if cfg.Enabled && active != nil && active.client.Connected() {
		status.LastError = ""
		status.LastErrorAt = nil
	}
	return status
}

// SaveConfig validates, encrypts and persists the singleton configuration,
// then immediately reconciles the long connection.
func (s *Service) SaveConfig(ctx context.Context, in BotConfigInput, e audit.Event) (BotConfigView, error) {
	current, err := s.repo.LoadConfig(ctx)
	if err != nil {
		return BotConfigView{}, err
	}
	if in.Version < 1 || in.Version != current.Version {
		return BotConfigView{}, ErrConflict
	}
	botID := strings.TrimSpace(in.BotID)
	chatID := strings.TrimSpace(in.ChatID)
	displayName := strings.TrimSpace(in.DisplayName)
	weightFormat, formatErr := normalizeWeightFormatInput(in.WeightNotifyFormat)
	if formatErr != nil {
		return BotConfigView{}, formatErr
	}
	textTemplate, templateErr := normalizeTextTemplateInput(in.TextTemplate)
	if templateErr != nil {
		return BotConfigView{}, templateErr
	}
	textCustomTemplate, customErr := normalizeCustomTextTemplateSource(in.TextCustomTemplate)
	if customErr != nil {
		return BotConfigView{}, customErr
	}
	if _, planErr := compileWeightTextPlan(textTemplate, textCustomTemplate); planErr != nil {
		return BotConfigView{}, planErr
	}
	photoMode, photoIDs, photoErr := s.normalizePhotoSelection(ctx, in.PhotoMode, in.PhotoCameraIDs)
	if photoErr != nil {
		return BotConfigView{}, photoErr
	}
	action := strings.ToLower(strings.TrimSpace(in.SecretAction))
	if action == "" {
		action = "keep"
	}
	if action != "keep" && action != "set" && action != "clear" {
		return BotConfigView{}, ErrInvalid
	}
	if len(botID) > 200 || len(chatID) > 200 || utf8.RuneCountInString(displayName) > 120 {
		return BotConfigView{}, ErrInvalid
	}

	var ciphertext string
	secretChanged := false
	switch action {
	case "keep":
		ciphertext = current.SecretCiphertext
	case "clear":
		ciphertext = ""
		secretChanged = current.SecretCiphertext != ""
	case "set":
		secret := strings.TrimSpace(in.Secret)
		if secret == "" || len(secret) > 512 {
			return BotConfigView{}, ErrInvalid
		}
		if !s.keyConfigured() {
			return BotConfigView{}, ErrKeyMissing
		}
		encrypted, encryptErr := EncryptSecret(s.key, secret)
		if encryptErr != nil {
			return BotConfigView{}, encryptErr
		}
		ciphertext = encrypted
		secretChanged = true
	}
	if in.Enabled && ciphertext != "" && !s.keyConfigured() {
		return BotConfigView{}, ErrKeyMissing
	}
	if in.Enabled {
		if botID == "" || ciphertext == "" {
			return BotConfigView{}, ErrInvalid
		}
	}

	e.Action = "wecom-bot.save"
	e.Resource = "weighing.wecom.bot"
	e.ResourceID = 1
	// The audit log only records that the secret changed, never its value.
	summary := "enabled=" + boolText(in.Enabled) + " botId=" + botID + " chatId=" + chatID +
		" weightFormat=" + weightFormat + " textTemplate=" + textTemplate +
		" photoMode=" + photoMode + " photoCameras=" + strconv.Itoa(len(photoIDs)) +
		" secretAction=" + action
	if textTemplate == TextTemplateCustom {
		summary += " customLen=" + strconv.Itoa(utf8.RuneCountInString(textCustomTemplate))
	}
	if secretChanged {
		summary += " secretChanged=true"
	}
	e.Summary = summary

	now := s.now().UTC()
	if _, err := s.repo.UpdateConfig(ctx, in.Version, in.Enabled, botID, ciphertext, chatID, displayName, weightFormat, textTemplate, textCustomTemplate, photoMode, photoIDs, now, e); err != nil {
		return BotConfigView{}, err
	}
	s.mu.Lock()
	s.failureSig = ""
	s.mu.Unlock()
	// Connection settings compare inside reconcile; format/name-only saves
	// update delivery presentation without dropping the active connection.
	if err := s.reconcile(ctx, false); err != nil {
		s.logger.Warn("企业微信机器人保存后重连失败", "err", err)
	}
	return s.View(ctx)
}

func normalizeWeightFormat(value string) string {
	return normalizeWeightFormatOr(value, WeightFormatImage)
}

func normalizeWeightFormatOr(value, fallback string) string {
	if strings.EqualFold(strings.TrimSpace(value), WeightFormatText) {
		return WeightFormatText
	}
	if strings.EqualFold(strings.TrimSpace(value), WeightFormatImage) {
		return WeightFormatImage
	}
	return fallback
}

func normalizeWeightFormatInput(value string) (string, error) {
	trimmed := strings.ToLower(strings.TrimSpace(value))
	if trimmed == "" {
		return WeightFormatImage, nil
	}
	if trimmed != WeightFormatImage && trimmed != WeightFormatText {
		return "", ErrInvalid
	}
	return trimmed, nil
}

func normalizeTextTemplate(value string) string {
	if matched, ok := lookupTextTemplate(value); ok {
		return matched
	}
	return TextTemplateDetailed
}

func normalizeTextTemplateInput(value string) (string, error) {
	trimmed := strings.ToLower(strings.TrimSpace(value))
	if trimmed == "" {
		return TextTemplateDetailed, nil
	}
	if matched, ok := lookupTextTemplate(trimmed); ok {
		return matched, nil
	}
	return "", ErrInvalid
}

func boolText(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

func normalizeChatID(raw string) (string, error) {
	chatID := strings.TrimSpace(raw)
	if len(chatID) > 200 || strings.ContainsAny(chatID, "\r\n\x00") {
		return "", ErrInvalid
	}
	return chatID, nil
}

func newVerifyCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

// SendTest sends a verification-code message to the configured target chat or
// an explicitly supplied chat using the active long connection. WeCom does not
// expose group names to bots, so seeing which real group receives the code is
// how an admin confirms the target chat.
func (s *Service) SendTest(ctx context.Context, in TestInput, e audit.Event) (TestResult, error) {
	cfg, err := s.repo.LoadConfig(ctx)
	if err != nil {
		return TestResult{}, err
	}
	chatID, err := normalizeChatID(in.ChatID)
	if err != nil {
		return TestResult{}, err
	}
	if chatID == "" {
		chatID, err = normalizeChatID(cfg.ChatID)
		if err != nil {
			return TestResult{}, err
		}
	}
	if chatID == "" {
		return TestResult{}, ErrInvalid
	}
	botID, sender := s.CurrentSender()
	if sender == nil || botID == "" || botID != cfg.BotID || !sender.Connected() {
		return TestResult{}, ErrNotReady
	}
	code, err := newVerifyCode()
	if err != nil {
		return TestResult{}, err
	}
	title := "企业微信机器人测试验证"
	if cfg.DisplayName != "" {
		title = "【" + cfg.DisplayName + "】" + title
	}
	content := strings.Join([]string{
		title,
		"验证码：" + code,
		"收到此验证码的企业微信群，就是当前配置的推送目标群。",
	}, markdownHardBreak)
	sendCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := sender.SendText(sendCtx, chatID, content); err != nil {
		return TestResult{}, err
	}
	e.Action = "wecom-bot.test"
	e.Resource = "weighing.wecom.bot"
	e.ResourceID = 1
	e.Summary = "chatId=" + chatID
	if err := s.repo.RecordAudit(ctx, e); err != nil {
		return TestResult{}, err
	}
	return TestResult{Sent: true, ChatID: chatID, Code: code}, nil
}

// Preview renders a sample first/second weigh notification using the requested
// format and text template for the configuration page. It never sends a message.
func (s *Service) Preview(ctx context.Context, in PreviewInput) (PreviewResult, error) {
	stage := strings.ToLower(strings.TrimSpace(in.Stage))
	if stage == "" {
		stage = "second"
	}
	if stage != "first" && stage != "second" {
		return PreviewResult{}, ErrInvalid
	}
	format, err := normalizeWeightFormatInput(in.Format)
	if err != nil {
		return PreviewResult{}, err
	}
	template, err := normalizeTextTemplateInput(in.TextTemplate)
	if err != nil {
		return PreviewResult{}, err
	}
	card := previewWeighCard(stage)
	result := PreviewResult{Format: format, Stage: stage, TextTemplate: template}
	if format == WeightFormatText {
		plan, planErr := compileWeightTextPlan(template, in.TextCustomTemplate)
		if planErr != nil {
			return PreviewResult{}, planErr
		}
		result.Text = plan.Render(card)
		return result, nil
	}
	renderer := s.renderWeightCard
	if renderer == nil {
		renderer = agentprinter.RenderWeightCardPNG
	}
	data, err := renderer(ctx, toAgentWeightCard(card))
	if err != nil {
		return PreviewResult{}, err
	}
	result.ImageDataURL = "data:image/png;base64," + base64.StdEncoding.EncodeToString(data)
	return result, nil
}

// CurrentSender returns the bot ID and connected client of the active bot.
func (s *Service) CurrentSender() (string, Sender) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active == nil {
		return "", nil
	}
	return s.active.botID, s.active.client
}

func (s *Service) reconcile(ctx context.Context, force bool) error {
	s.reconcileMu.Lock()
	defer s.reconcileMu.Unlock()

	cfg, err := s.repo.LoadConfig(ctx)
	if err != nil {
		return err
	}
	if !cfg.Enabled {
		s.stopActive()
		s.mu.Lock()
		s.active = nil
		s.state = connectionStateDisabled
		s.runtimeErr = ""
		s.runtimeAt = nil
		s.failureSig = ""
		s.mu.Unlock()
		return nil
	}
	if cfg.BotID == "" || cfg.SecretCiphertext == "" {
		s.stopActive()
		s.setFailure(cfg.BotID, "请先完整填写 BotID 与 Secret", false, cfg.BotID, cfg.BotID+"\x00"+cfg.SecretCiphertext)
		return nil
	}
	if !s.keyConfigured() {
		s.stopActive()
		s.setFailure(cfg.BotID, ErrKeyMissing.Error(), true, cfg.BotID, cfg.SecretCiphertext+"\x00"+cfg.ChatID)
		return nil
	}
	secret, err := DecryptSecret(s.key, cfg.SecretCiphertext)
	if err != nil {
		s.stopActive()
		s.setFailure(cfg.BotID, err.Error(), true, cfg.BotID, cfg.SecretCiphertext+"\x00"+cfg.ChatID)
		return nil
	}

	s.mu.Lock()
	active := s.active
	same := active != nil && active.botID == cfg.BotID && active.ciphertext == cfg.SecretCiphertext &&
		active.chatID == cfg.ChatID && cfg.Enabled
	sig := cfg.BotID + "\x00" + cfg.SecretCiphertext + "\x00" + cfg.ChatID
	if !force && !same && s.failureSig == sig {
		s.mu.Unlock()
		return nil
	}
	if !force && same {
		if active.client.Connected() {
			s.state = connectionStateConnected
		} else {
			s.state = connectionStateConnecting
		}
		s.mu.Unlock()
		return nil
	}
	s.mu.Unlock()

	s.stopActive()

	var bot *activeBot
	newClient := s.newBot
	if newClient == nil {
		newClient = func(c wecom.Config) (botClient, error) { return wecom.NewClient(c) }
	}
	client, err := newClient(wecom.Config{
		BotID:  cfg.BotID,
		Secret: secret,
		Logger: s.logger,
		OnAuthenticated: func() {
			s.onAuthenticated(bot, cfg.BotID)
		},
		OnMessage: s.handleCallback,
		OnEvent:   s.handleCallback,
	})
	if err != nil {
		s.setFailure(cfg.BotID, err.Error(), true, cfg.BotID, cfg.SecretCiphertext+"\x00"+cfg.ChatID)
		return nil
	}
	root := s.rootCtx
	if root == nil {
		root = context.Background()
	}
	botCtx, cancel := context.WithCancel(root)
	bot = &activeBot{
		botID: cfg.BotID, chatID: cfg.ChatID, ciphertext: cfg.SecretCiphertext,
		cancel: cancel, ctx: botCtx, done: make(chan struct{}), client: client,
	}
	s.mu.Lock()
	s.active = bot
	s.state = connectionStateConnecting
	s.runtimeErr = ""
	s.runtimeAt = nil
	s.failureSig = ""
	s.mu.Unlock()

	go func() {
		runErr := client.Run(botCtx)
		close(bot.done)
		s.onBotExit(bot, runErr, sig)
	}()
	return nil
}

func (s *Service) setFailure(botID, message string, persist bool, persistBotID, sig string) {
	now := s.now().UTC()
	s.mu.Lock()
	s.state = connectionStateError
	if message == ErrKeyMissing.Error() {
		s.state = connectionStateUnconfigured
	}
	s.runtimeErr = message
	s.runtimeAt = &now
	s.failureSig = sig
	s.mu.Unlock()
	if persist && persistBotID != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := s.repo.SaveConnectionError(ctx, persistBotID, message, now); err != nil {
			s.logger.Warn("保存企业微信连接错误失败", "err", err)
		}
	}
}

func (s *Service) onAuthenticated(bot *activeBot, botID string) {
	now := s.now().UTC()
	s.mu.Lock()
	if bot == nil || s.active != bot {
		s.mu.Unlock()
		return
	}
	s.state = connectionStateConnected
	s.runtimeErr = ""
	s.runtimeAt = nil
	s.failureSig = ""
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.repo.SaveConnectionSuccess(ctx, botID, now); err != nil {
		s.logger.Warn("保存企业微信连接成功状态失败", "err", err)
	}
}

func (s *Service) onBotExit(bot *activeBot, err error, sig string) {
	if bot == nil || bot.ctx.Err() != nil {
		return
	}
	if err == nil {
		err = errors.New("企业微信长连接已断开")
	}
	message := err.Error()
	if errors.Is(err, wecom.ErrReplaced) {
		message = "同一 BotID 已在其他位置建立长连接，当前连接被服务端断开"
	}
	now := s.now().UTC()
	s.mu.Lock()
	if s.active == bot {
		s.active = nil
	}
	s.state = connectionStateError
	s.runtimeErr = message
	s.runtimeAt = &now
	// Allow the supervisor to retry on its next tick. Only pre-flight
	// configuration errors stay suppressed until the config is saved.
	s.failureSig = ""
	s.mu.Unlock()
	s.logger.Warn("企业微信长连接结束", "bot_id", bot.botID, "err", err)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if saveErr := s.repo.SaveConnectionError(ctx, bot.botID, message, now); saveErr != nil {
		s.logger.Warn("保存企业微信连接错误失败", "err", saveErr)
	}
}

func (s *Service) stopActive() {
	s.mu.Lock()
	bot := s.active
	s.active = nil
	s.mu.Unlock()
	if bot == nil {
		return
	}
	bot.cancel()
	<-bot.done
}

func (s *Service) handleCallback(ctx context.Context, cb wecom.Callback) {
	if cb.Message == nil {
		return
	}
	msg := cb.Message
	chatID := strings.TrimSpace(msg.ChatID)
	if chatID == "" {
		return
	}
	at := s.now().UTC()
	if msg.CreateTime > 0 {
		at = time.Unix(msg.CreateTime, 0).UTC()
	}
	hint := ChatHint{
		ChatID:        chatID,
		ChatType:      strings.TrimSpace(msg.ChatType),
		LastSender:    strings.TrimSpace(msg.From.UserID),
		LastMessageAt: at,
	}
	recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := s.repo.RecordChatHint(recordCtx, hint); err != nil {
		s.logger.Warn("记录企业微信会话提示失败", "err", err)
	}
}
