// SPDX-License-Identifier: MIT

package client

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/otfabric/go-s7comm/model"
)

// PollReport is one poll in which something changed.
type PollReport struct {
	Time time.Time // when the values had been read
	// Results holds one result per item, in order, as of ReadItems. It is the
	// receiver's.
	Results []*ReadResult
	// Changed holds the indexes of the items that changed since the report
	// before, in order; every item in the first report.
	Changed []int
}

// Poll reads the items every interval, the first time at once, and calls report
// when an item changed: its data, or whether and how it could be read. It
// returns the error of ctx when that ends, or ErrClosed after Close.
//
// This is polling by the application, not a subscription in the PLC: a value
// that changes and changes back between two polls is not seen. A poll that takes
// longer than the interval delays the next one; polls are never made up for.
//
// While there is no connection each poll makes at most one attempt to get one,
// at the times that Reconnect allows, and every item is reported once as not
// read. It is reported again when it can be read, also with the same value, so
// that every gap is seen. Timeouts and other failures of the transport count as
// the same state.
//
// report runs on the goroutine of the call, between two polls. It can call Do.
func (s *Session) Poll(ctx context.Context, items []model.Item, interval time.Duration, report func(PollReport)) error {
	switch {
	case interval <= 0:
		return &ValidationError{Message: fmt.Sprintf("poll interval %v", interval)}
	case report == nil:
		return &ValidationError{Message: "poll without a function to report to"}
	case len(items) == 0:
		return &ValidationError{Message: "poll of no items"}
	}
	for i, it := range items {
		if err := validateItem(i, it); err != nil {
			return err
		}
	}
	items = slices.Clone(items)
	last := make([]*ReadResult, len(items))
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		results, err := s.pollOnce(ctx, items)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if s.ctx.Err() != nil {
			return ErrClosed
		}
		if err != nil {
			return err
		}
		var changed []int
		for i, r := range results {
			if samePolled(last[i], r) {
				continue
			}
			changed = append(changed, i)
			last[i] = &ReadResult{Status: r.Status, ReturnCode: r.ReturnCode, Data: bytes.Clone(r.Data)}
		}
		if len(changed) > 0 {
			report(PollReport{Time: time.Now(), Results: results, Changed: changed})
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			return ctx.Err()
		case <-s.ctx.Done():
			return ErrClosed
		}
	}
}

// pollOnce reads the items. Without a connection every result has failed; an
// error is one that no further poll would change.
func (s *Session) pollOnce(ctx context.Context, items []model.Item) (results []*ReadResult, err error) {
	err = s.do(ctx, false, func(c *Client) (err error) {
		results, err = c.ReadItems(ctx, items)
		return err
	})
	if err == nil {
		return results, nil
	}
	if _, invalid := errors.AsType[*ValidationError](err); invalid || errors.Is(err, ErrNotAllowed) || errors.Is(err, ErrInDialer) {
		return nil, err
	}
	results = make([]*ReadResult, len(items))
	for i, it := range items {
		results[i] = newFailedReadResult(it.Size(), err)
		results[i].Status = ReadStatusTransportErr // whatever refused the connection
	}
	return results, nil
}

// samePolled reports whether an item is as it was.
func samePolled(a, b *ReadResult) bool {
	if a == nil {
		return false
	}
	return pollStatus(a.Status) == pollStatus(b.Status) && a.ReturnCode == b.ReturnCode && bytes.Equal(a.Data, b.Data)
}

func pollStatus(s ReadStatus) ReadStatus {
	if s == ReadStatusTimeout {
		return ReadStatusTransportErr
	}
	return s
}
