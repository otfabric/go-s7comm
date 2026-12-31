// SPDX-License-Identifier: MIT

package twin

import (
	"context"
	"errors"
	"net"
	"testing"

	"github.com/otfabric/go-s7comm/model"
	"github.com/otfabric/go-s7comm/project"
	"github.com/otfabric/go-s7comm/server"
)

// A server that does not take the content is closed. New returns no twin then, so nobody else
// can do that.
func TestFillCloses(t *testing.T) {
	for name, tc := range map[string]struct {
		c        content
		identity model.DeviceInfo
		wrong    bool
	}{
		"a number that no data block has": {c: content{blocks: []block{{layout: &project.Layout{Block: "A", Number: 65536}}}}, wrong: true},
		"a name that is too long":         {identity: model.DeviceInfo{OrderNumber: "a name with more than twenty bytes"}, wrong: true},
		"all is fine":                     {},
	} {
		s, err := server.New(server.Config{})
		if err != nil {
			t.Fatal(err)
		}
		if err := tc.c.fill(s, tc.identity, false); (err != nil) != tc.wrong {
			t.Errorf("%s: %v", name, err)
		}
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel() // one that is not closed ends with the context
		if err := s.Serve(ctx, ln); errors.Is(err, server.ErrServerClosed) != tc.wrong {
			t.Errorf("%s: serve: %v", name, err)
		}
		_ = s.Close()
	}
}
