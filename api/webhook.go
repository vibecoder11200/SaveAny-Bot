package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/charmbracelet/log"
)

// validateWebhookURL accepts only absolute http(s) URLs. The destination is
// additionally checked at dial time, after DNS resolution, so a hostname
// cannot point the bot at its own network.
func validateWebhookURL(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid webhook url: %w", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return fmt.Errorf("webhook url must be http or https")
	}
	if parsed.Host == "" {
		return fmt.Errorf("webhook url has no host")
	}
	return nil
}

// forbiddenWebhookIP reports addresses a task webhook must never reach:
// loopback, private, link-local (including cloud metadata), multicast and
// unspecified ranges. The API token is an integration credential, not a
// licence to probe the operator's network.
func forbiddenWebhookIP(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() ||
		ip.IsMulticast() || ip.IsUnspecified()
}

var webhookClient = func() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = (&net.Dialer{
		Timeout: 10 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			ip := net.ParseIP(host)
			if ip == nil || forbiddenWebhookIP(ip) {
				return fmt.Errorf("webhook destination %s is not allowed", host)
			}
			return nil
		},
	}).DialContext
	return &http.Client{
		Timeout: 30 * time.Second,
		Transport: transport,
		// A redirect can bounce an allowed first hop into a forbidden one.
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}()

// sanitizeWebhook drops a URL that cannot be sent; the task is still created.
func sanitizeWebhook(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if err := validateWebhookURL(raw); err != nil {
		log.Warnf("Ignoring task webhook: %v", err)
		return ""
	}
	return raw
}

func SendWebhook(ctx context.Context, payload *WebhookPayload) {
	if payload == nil || payload.TaskID == "" {
		return
	}

	info, ok := GetTask(payload.TaskID)
	if !ok || info.Webhook == "" {
		return
	}

	webhookURL := info.Webhook
	if err := validateWebhookURL(webhookURL); err != nil {
		log.Default().Warnf("Skipping task webhook: %v", err)
		return
	}

	go func() {
		var logger *log.Logger
		if ctx != nil {
			logger = log.FromContext(ctx).With("task_id", payload.TaskID)
		} else {
			logger = log.Default().With("task_id", payload.TaskID)
		}
		if ctx == nil {
			ctx = context.Background()
		}

		payloadBytes, err := json.Marshal(payload)
		if err != nil {
			logger.Errorf("Failed to marshal webhook payload: %v", err)
			return
		}

		// 重试 3 次, 指数退避 (100ms/400ms/1.6s)
		const maxAttempts = 3
		const requestTimeout = 30 * time.Second
		backoff := 100 * time.Millisecond
		for i := range maxAttempts {
			reqCtx, cancel := context.WithTimeout(ctx, requestTimeout)
			req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, webhookURL, bytes.NewBuffer(payloadBytes))
			if err != nil {
				cancel()
				logger.Errorf("Failed to create webhook request: %v", err)
				return
			}

			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("User-Agent", "SaveAny-Bot/1.0")

			resp, err := webhookClient.Do(req)
			cancel()
			if err != nil {
				logger.Warnf("Webhook request failed (attempt %d/%d): %v", i+1, maxAttempts, err)
				if i < maxAttempts-1 {
					time.Sleep(backoff)
				}
				backoff *= 4
				continue
			}
			resp.Body.Close()

			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				logger.Debugf("Webhook sent successfully: %s", webhookURL)
				return
			}

			logger.Warnf("Webhook returned non-2xx status (attempt %d/%d): %d", i+1, maxAttempts, resp.StatusCode)
			if i < maxAttempts-1 {
				time.Sleep(backoff)
			}
			backoff *= 4
		}

		logger.Errorf("Failed to send webhook after %d attempts", maxAttempts)
	}()
}

func CreateWebhookPayload(taskID string, taskType string, status TaskStatus, storageID uint, storage, path string, err error) *WebhookPayload {
	payload := &WebhookPayload{
		TaskID:      taskID,
		Type:        taskType,
		Status:      status,
		StorageID:   storageID,
		StorageName: storage,
		Path:        path,
	}

	if status.IsTerminal() && status != TaskStatusCancelled {
		now := time.Now()
		payload.CompletedAt = &now
	}

	if err != nil {
		payload.Error = err.Error()
	}

	return payload
}
