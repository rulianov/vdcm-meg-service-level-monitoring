package tsdb

import (
	"log/slog"

	"vdcm-monitor/internal/platform/config"
)

// WriterConfig derives the write settings from the monitor configuration: the
// primary URL plus the extra instances, and the buffer bounds.
func WriterConfig(cfg config.Config, log *slog.Logger) Config {
	urls := append([]string{cfg.TSDBURL}, cfg.TSDBExtraURLs...)
	return Config{
		URLs:        urls,
		BufferBytes: int64(cfg.TSDBBufferMB) << 20,
		BufferAge:   cfg.TSDBBufferAge,
		Log:         log,
	}
}
