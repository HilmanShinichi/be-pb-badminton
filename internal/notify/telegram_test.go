package notify

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func TestTelegramNotifierDisabledWhenUnconfigured(t *testing.T) {
	cases := []struct {
		name   string
		token  string
		chatID string
	}{
		{name: "both empty", token: "", chatID: ""},
		{name: "missing chat id", token: "123:abc", chatID: ""},
		{name: "missing token", token: "", chatID: "-100123"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			n := newTelegram("https://api.telegram.org", tc.token, tc.chatID, "")
			if n.Enabled() {
				t.Fatalf("expected notifier to be disabled")
			}
			n.SendHTML("hello")
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			n.Close(ctx)
		})
	}
}

func TestTelegramNotifierSendHTML(t *testing.T) {
	var (
		mu       sync.Mutex
		gotPath  string
		gotBody  sendMessageRequest
		received = make(chan struct{}, 1)
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotPath = r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":1}}`))
		select {
		case received <- struct{}{}:
		default:
		}
	}))
	defer srv.Close()

	n := newTelegram(srv.URL, "999:token", "-10042", "17")
	if !n.Enabled() {
		t.Fatalf("expected notifier to be enabled")
	}

	n.SendHTML("<b>Player Joined</b>")

	select {
	case <-received:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for telegram request")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	n.Close(ctx)

	mu.Lock()
	defer mu.Unlock()
	if gotPath != "/bot999:token/sendMessage" {
		t.Fatalf("unexpected path: %s", gotPath)
	}
	if gotBody.ChatID != "-10042" {
		t.Fatalf("unexpected chat_id: %s", gotBody.ChatID)
	}
	if gotBody.ParseMode != "HTML" {
		t.Fatalf("unexpected parse_mode: %s", gotBody.ParseMode)
	}
	if !gotBody.DisableWebPagePreview {
		t.Fatalf("expected disable_web_page_preview=true")
	}
	if gotBody.MessageThreadID == nil || *gotBody.MessageThreadID != 17 {
		t.Fatalf("expected message_thread_id=17, got %v", gotBody.MessageThreadID)
	}
	if gotBody.Text != "<b>Player Joined</b>" {
		t.Fatalf("unexpected text: %s", gotBody.Text)
	}
}

func TestTelegramNotifierHandlesErrorResponse(t *testing.T) {
	done := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"ok":false,"description":"Bad Request: chat not found"}`))
		select {
		case done <- struct{}{}:
		default:
		}
	}))
	defer srv.Close()

	n := newTelegram(srv.URL, "999:token", "-10042", "")
	n.SendHTML("hello")

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for telegram request")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	n.Close(ctx)
}
