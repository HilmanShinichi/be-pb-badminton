package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pb-kecebong/backend/internal/config"
)

const (
	defaultTelegramBaseURL = "https://api.telegram.org"
	defaultQueueSize       = 64
	defaultSendTimeout     = 8 * time.Second
)

// TelegramNotifier sends HTML notifications asynchronously via Telegram Bot API.
// If bot token or chat ID is empty, all calls are safe no-ops.
type TelegramNotifier struct {
	baseURL    string
	botToken   string
	chatID     string
	threadID   *int
	httpClient *http.Client

	mu     sync.RWMutex
	closed bool
	queue  chan string
	done   chan struct{}
}

type sendMessageRequest struct {
	ChatID                string `json:"chat_id"`
	Text                  string `json:"text"`
	ParseMode             string `json:"parse_mode"`
	DisableWebPagePreview bool   `json:"disable_web_page_preview"`
	MessageThreadID       *int   `json:"message_thread_id,omitempty"`
}

func NewTelegram(cfg config.Config) *TelegramNotifier {
	return newTelegram(defaultTelegramBaseURL, cfg.TelegramBotToken, cfg.TelegramChatID, cfg.TelegramThreadID)
}

func newTelegram(baseURL, botToken, chatID, threadIDRaw string) *TelegramNotifier {
	var threadID *int
	if trimmed := strings.TrimSpace(threadIDRaw); trimmed != "" {
		if parsed, err := strconv.Atoi(trimmed); err == nil && parsed > 0 {
			threadID = &parsed
		} else {
			log.Printf("telegram notifier: ignoring invalid TELEGRAM_THREAD_ID %q", trimmed)
		}
	}

	n := &TelegramNotifier{
		baseURL:    strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		botToken:   strings.TrimSpace(botToken),
		chatID:     strings.TrimSpace(chatID),
		threadID:   threadID,
		httpClient: &http.Client{Timeout: defaultSendTimeout},
	}

	if n.Enabled() {
		n.queue = make(chan string, defaultQueueSize)
		n.done = make(chan struct{})
		go n.worker()
	}

	return n
}

// Enabled reports whether both bot token and target chat ID are configured.
func (n *TelegramNotifier) Enabled() bool {
	return n != nil && n.botToken != "" && n.chatID != ""
}

// SendHTML queues an HTML-formatted message for asynchronous delivery.
// It never blocks the caller or returns transport errors to HTTP handlers.
func (n *TelegramNotifier) SendHTML(msg string) {
	if !n.Enabled() || strings.TrimSpace(msg) == "" {
		return
	}

	n.mu.RLock()
	defer n.mu.RUnlock()
	if n.closed || n.queue == nil {
		return
	}

	select {
	case n.queue <- msg:
	default:
		log.Printf("telegram notifier: queue full, dropping notification")
	}
}

// Close stops accepting new messages and waits for queued messages to flush
// until ctx expires.
func (n *TelegramNotifier) Close(ctx context.Context) {
	if !n.Enabled() {
		return
	}

	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return
	}
	n.closed = true
	close(n.queue)
	n.mu.Unlock()

	select {
	case <-n.done:
	case <-ctx.Done():
	}
}

func (n *TelegramNotifier) worker() {
	defer close(n.done)
	for msg := range n.queue {
		ctx, cancel := context.WithTimeout(context.Background(), defaultSendTimeout)
		if err := n.postMessage(ctx, msg); err != nil {
			log.Printf("telegram notifier: send failed: %v", err)
		}
		cancel()
	}
}

func (n *TelegramNotifier) postMessage(ctx context.Context, htmlText string) error {
	payload := sendMessageRequest{
		ChatID:                n.chatID,
		Text:                  htmlText,
		ParseMode:             "HTML",
		DisableWebPagePreview: true,
		MessageThreadID:       n.threadID,
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal payload: %w", err)
	}

	endpoint := fmt.Sprintf("%s/bot%s/sendMessage", n.baseURL, n.botToken)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := n.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("http post: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("telegram API status %d: %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))
	}

	return nil
}
