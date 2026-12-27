package checkout

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	p "github.com/mehtadhruv2104/blinkit-festive-sale/internal/platform"
)

// errRejected means inventory answered "no", as opposed to being unreachable.
var errRejected = errors.New("inventory rejected the request")

type inventoryClient struct {
	base string
	http *http.Client
}

func newInventoryClient(base string) *inventoryClient {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.MaxIdleConnsPerHost = 200
	return &inventoryClient{base, &http.Client{Timeout: 3 * time.Second, Transport: t}}
}

// call is safe to retry: every inventory transition is idempotent.
func (c *inventoryClient) call(ctx context.Context, reservation, action string, body any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "POST",
		c.base+"/internal/reservations/"+reservation+"/"+action, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("X-Internal-Token", p.InternalToken())
	req.Header.Set("X-Request-ID", p.RequestID(ctx))
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case 200:
		return nil
	case 404, 409:
		return errRejected
	}
	return fmt.Errorf("inventory returned %d", res.StatusCode)
}
