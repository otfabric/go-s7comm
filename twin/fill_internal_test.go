// SPDX-License-Identifier: MIT

package twin

import (
	"context"
	"errors"
	"net"
	"testing"

	"github.com/otfabric/go-s7comm/model"
	"github.com/otfabric/go-s7comm/server"
)

// A server that does not take the content is closed. New returns no twin then, so nobody else
// can do that.
func TestFillCloses(t *testing.T) {
	for name, tc := range map[string]struct {
		number   int
		identity model.DeviceInfo
		wrong    bool
	}{
		"a number that no data block has": {number: 65536, wrong: true},
		"a name that is too long":         {number: 1, identity: model.DeviceInfo{OrderNumber: "a name with more than twenty bytes"}, wrong: true},
		"all is fine":                     {number: 1},
	} {
		s, err := server.New(server.Config{})
		if err != nil {
			t.Fatal(err)
		}
		if err := (&maker{options: Options{Identity: tc.identity}}).fill(s, &program{content: server.Content{Areas: []server.AreaData{{Area: server.AreaDB, DB: tc.number, Data: []byte{1}}}}}); (err != nil) != tc.wrong {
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
