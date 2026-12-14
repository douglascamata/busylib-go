package busybar

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
)

type AppQueueOperationType string

const (
	AppQueueInstall AppQueueOperationType = "install"
	AppQueueRemove  AppQueueOperationType = "remove"
)

// AppQueueOperation describes an install or removal. Only install requests
// take a package URL (required) and a version (optional). Replies omit the URL.
type AppQueueOperation struct {
	Type    AppQueueOperationType `json:"type"`
	URL     string                `json:"url,omitempty"`
	Version string                `json:"version,omitempty"`
}

type AppQueueRequestItem struct {
	AppID     string            `json:"app_id"`
	Operation AppQueueOperation `json:"operation"`
}

// AppQueueAddResultItem reports acceptance, not completion. An accepted item
// has a non-nil ItemID (which can point to zero). Otherwise Error gives the
// reason, such as "queue_full", "timeout" or "skipped".
type AppQueueAddResultItem struct {
	AppID     string            `json:"app_id"`
	Operation AppQueueOperation `json:"operation"`
	ItemID    *uint32           `json:"item_id,omitempty"`
	Error     string            `json:"error,omitempty"`
}

type AppQueueAddResult struct {
	Result []AppQueueAddResultItem `json:"result"`
}

type AppQueueStatus string

const (
	AppQueuePending    AppQueueStatus = "pending"
	AppQueueInProgress AppQueueStatus = "in_progress"
)

type AppQueueDetail struct {
	Step     string  `json:"step"`
	Progress *uint32 `json:"progress,omitempty"` // 0–100, nil if unavailable
}

type AppQueueItem struct {
	ItemID    uint32            `json:"item_id"`
	AppID     string            `json:"app_id"`
	Operation AppQueueOperation `json:"operation"`
	Status    AppQueueStatus    `json:"status"`
	Detail    *AppQueueDetail   `json:"detail,omitempty"`
}

type AppQueueGetResult struct {
	Result []AppQueueItem `json:"result"`
}

// Only the new queue requires this syntax here. Older firmware also accepts
// IDs such as "app.test" on the existing control and settings endpoints.
var queueAppID = regexp.MustCompile(`^[a-z0-9_-]+(\.[a-z0-9_-]+){2,}$`)

func (item AppQueueRequestItem) validate() error {
	if len(item.AppID) > 63 || !queueAppID.MatchString(item.AppID) {
		return fmt.Errorf("invalid app ID %q", item.AppID)
	}
	op := item.Operation
	switch op.Type {
	case AppQueueInstall:
		if op.URL == "" {
			return errors.New("install requires a package URL")
		}
	case AppQueueRemove:
		if op.URL != "" || op.Version != "" {
			return errors.New("remove takes no URL or version")
		}
	default:
		return fmt.Errorf("unknown operation %q", op.Type)
	}
	return nil
}

// AppsQueueAdd submits 1–100 operations in order. Check every result even
// when err is nil. Firmware stops at the first enqueue failure and marks
// subsequent operations skipped. Start the state stream before calling this
// method to receive completion events, which may precede the HTTP response.
func (c *Client) AppsQueueAdd(ctx context.Context, operations []AppQueueRequestItem) (*AppQueueAddResult, error) {
	if len(operations) == 0 || len(operations) > 100 {
		return nil, errors.New("busybar: app queue requires 1–100 operations")
	}
	for i, item := range operations {
		if err := item.validate(); err != nil {
			return nil, fmt.Errorf("busybar: app queue operation %d: %w", i, err)
		}
	}
	req, err := jsonRequest(http.MethodPost, "/apps/queue", struct {
		Operations []AppQueueRequestItem `json:"operations"`
	}{operations})
	if err != nil {
		return nil, err
	}
	var out AppQueueAddResult
	return &out, c.do(ctx, req, &out)
}

// AppsQueueGet lists outstanding operations, oldest first. Completed items
// disappear from this list regardless of their outcome.
func (c *Client) AppsQueueGet(ctx context.Context) (*AppQueueGetResult, error) {
	var out AppQueueGetResult
	return &out, c.do(ctx, request{method: http.MethodGet, path: "/apps/queue"}, &out)
}

// AppsQueueCancel requests cancellation of one item. An operation already
// running can still finish. Check its state stream result for the outcome.
func (c *Client) AppsQueueCancel(ctx context.Context, itemID uint32) error {
	return c.cancelAppQueue(ctx, map[string]uint32{"item_id": itemID})
}

// AppsQueueCancelAll requests cancellation of all pending and current items.
func (c *Client) AppsQueueCancelAll(ctx context.Context) error {
	return c.cancelAppQueue(ctx, map[string]bool{"all": true})
}

func (c *Client) cancelAppQueue(ctx context.Context, body any) error {
	req, err := jsonRequest(http.MethodPost, "/apps/queue/cancel", body)
	if err != nil {
		return err
	}
	return c.do(ctx, req, nil)
}
