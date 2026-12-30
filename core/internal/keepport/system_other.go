// FenOsa · 2026-12-30 · GPL-3.0

//go:build !darwin && !windows

package keepport

import (
	"errors"

	"github.com/sagernet/sing/common/control"
)

const isPossible = false

func besideOthers() control.Func { return nil }

func takenPorts() (map[uint16]bool, error) { return nil, errors.ErrUnsupported }
