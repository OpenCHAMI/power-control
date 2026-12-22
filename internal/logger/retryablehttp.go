package logger

import (
	"context"
	"log/slog"

	"github.com/hashicorp/go-retryablehttp"
	"github.com/sirupsen/logrus"
	logrusslog "github.com/sirupsen/logrus/hooks/slog"
)

// NewRetryableHTTPLogger returns a logger for retryablehttp.Client.Logger that
// writes to l, so the client's per-request logging honors LOG_LEVEL instead of
// always printing. Long values, such as SMD query URLs, are truncated.
func NewRetryableHTTPLogger(l logrus.FieldLogger) retryablehttp.LeveledLogger {
	// WithFields yields an Entry whether l is a *logrus.Logger or *logrus.Entry.
	entry := l.WithFields(nil)
	attrs := make([]slog.Attr, 0, len(entry.Data))
	for k, v := range entry.Data {
		attrs = append(attrs, slog.Any(k, v))
	}
	handler := logrusslog.NewHandler(entry.Logger, &logrusslog.HandlerOptions{
		// Report retryablehttp as the caller rather than the slog handler.
		AddSource: entry.Logger.ReportCaller,
	})
	return slog.New(truncatingHandler{handler.WithAttrs(attrs)})
}

// truncatingHandler shortens long attribute values before passing records on.
type truncatingHandler struct{ slog.Handler }

func (h truncatingHandler) Handle(ctx context.Context, r slog.Record) error {
	out := slog.NewRecord(r.Time, r.Level, r.Message, r.PC)
	r.Attrs(func(a slog.Attr) bool {
		if s := a.Value.String(); len(s) > maxValueLen {
			a.Value = slog.StringValue(Truncate(s))
		}
		out.AddAttrs(a)
		return true
	})
	return h.Handler.Handle(ctx, out)
}
