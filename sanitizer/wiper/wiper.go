// SPDX-FileCopyrightText: Contributors to the IronCore project
// SPDX-License-Identifier: Apache-2.0

package wiper

import (
	"context"
	"time"

	"github.com/u-root/u-root/pkg/mount/block"
)

type Wiper interface {
	Name() string
	Wipe(ctx context.Context, disk *block.BlockDev) error
	Supports(disk *block.BlockDev) bool
	Deadline(disk *block.BlockDev) (time.Duration, error)
}

func Pick(d *block.BlockDev, wipers []Wiper) Wiper {
	for _, w := range wipers {
		if w.Supports(d) {
			return w
		}
	}
	return nil
}
