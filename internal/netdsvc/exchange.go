//go:build !router

package netdsvc

import (
	"bufio"
	"context"
	"encoding/json"
	"time"

	"nmb/internal/clock"
)

// exchange sends one request line to netd and decodes its one answer line into out; a
// {"refused":…} answer is ErrRefused. bound is the whole exchange's deadline.
func exchange(ctx context.Context, dial Dial, clk clock.Clock, bound time.Duration, req []byte, out any) error {
	c, err := dial(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(clk.Wall().Add(bound))
	if _, err := c.Write(append(req, '\n')); err != nil {
		return err
	}
	line, err := bufio.NewReaderSize(c, responseMax+1).ReadSlice('\n')
	if err != nil {
		return err
	}
	var r struct {
		Refused string `json:"refused"`
	}
	if err := json.Unmarshal(line, &r); err != nil {
		return err
	}
	if r.Refused != "" {
		return ErrRefused
	}
	return json.Unmarshal(line, out)
}
