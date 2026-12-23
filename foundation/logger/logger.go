package logger

import (
	"log/slog"
	"os"
	"path/filepath"
)

func New() *slog.Logger {
	handler := slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level:     slog.LevelInfo,
		AddSource: true,
		ReplaceAttr: func(_ []string, attr slog.Attr) slog.Attr {
			if attr.Key == slog.SourceKey {
				if source, ok := attr.Value.Any().(*slog.Source); ok && source.File != "" {
					source.File = filepath.Base(source.File)
				}
			}
			return attr
		},
	})

	return slog.New(handler)
}
