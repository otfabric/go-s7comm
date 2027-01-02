// SPDX-License-Identifier: MIT

package plus_test

import (
	"github.com/otfabric/go-s7comm/plus"
	"github.com/otfabric/go-s7comm/plus/internal/report"
)

func init() { plus.Report = report.Run }
