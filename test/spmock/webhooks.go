package spmock

import (
	"io"
	"net/http"
	"sync"
)

// Webhook receiver endpoint, which follows the SharePoint subscription validation handshake
const (
	WebhookHost = "webhooks.contoso.com"
	WebhookURL  = "https://" + WebhookHost + "/api/notify"
)

// WebhookReceiver records notifications delivered to WebhookURL
type WebhookReceiver struct {
	mu            sync.Mutex
	notifications [][]byte
}

// Notifications returns payloads delivered to the webhook receiver
func (wr *WebhookReceiver) Notifications() [][]byte {
	wr.mu.Lock()
	defer wr.mu.Unlock()
	return append([][]byte(nil), wr.notifications...)
}

func (wr *WebhookReceiver) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Subscription validation: echo the token back in plain text within 5 seconds
	if token := r.URL.Query().Get("validationtoken"); token != "" {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, token)
		return
	}
	body, _ := io.ReadAll(r.Body)
	wr.mu.Lock()
	wr.notifications = append(wr.notifications, body)
	wr.mu.Unlock()
	w.WriteHeader(http.StatusOK)
}
