package adapters

import "time"

func newTicker(fps int) *time.Ticker { return time.NewTicker(time.Second / time.Duration(fps)) }
