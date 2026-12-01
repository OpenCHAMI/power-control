package logger

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/sirupsen/logrus"
)

func newTestLogger(level logrus.Level) (*logrus.Logger, *bytes.Buffer) {
	buf := &bytes.Buffer{}
	l := logrus.New()
	l.SetOutput(buf)
	l.SetLevel(level)
	l.SetFormatter(&logrus.TextFormatter{DisableTimestamp: true})
	return l, buf
}

func TestRetryableHTTPLoggerHonorsLevel(t *testing.T) {
	l, buf := newTestLogger(logrus.ErrorLevel)
	// Components pass a *logrus.Entry (via WithField), cmd passes *logrus.Logger.
	for _, fl := range []logrus.FieldLogger{l, l.WithField("component", "test")} {
		buf.Reset()
		r := NewRetryableHTTPLogger(fl)

		r.Debug("performing request", "method", "GET", "url", "http://smd/hsm/v2/State/Components")
		r.Info("info")
		r.Warn("warn")
		if buf.Len() != 0 {
			t.Fatalf("%T: expected no output below error level, got %q", fl, buf.String())
		}

		r.Error("request failed", "error", errors.New("boom"), "method", "GET")
		out := buf.String()
		if !strings.Contains(out, "request failed") || !strings.Contains(out, "error=boom") ||
			!strings.Contains(out, "method=GET") {
			t.Fatalf("%T: unexpected error output: %q", fl, out)
		}
		if _, ok := fl.(*logrus.Entry); ok && !strings.Contains(out, "component=test") {
			t.Fatalf("entry fields were lost: %q", out)
		}
	}
}

func TestRetryableHTTPLoggerTruncatesLongValues(t *testing.T) {
	l, buf := newTestLogger(logrus.DebugLevel)
	longURL := "http://smd/hsm/v2/Inventory/ComponentEndpoints?" + strings.Repeat("id=x1000c0s0b0n0&", 1000)
	// Mirrors retryablehttp's "request failed" and "retrying request" fields,
	// whose useful detail follows the embedded URL.
	NewRetryableHTTPLogger(l).Debug("retrying request",
		"error", errors.New("Get \""+longURL+"\": connection refused"),
		"request", "GET "+longURL+" (status: 503)")

	out := buf.String()
	if strings.Contains(out, longURL) {
		t.Fatal("long URL was not truncated")
	}
	if strings.Count(out, "bytes omitted)") != 2 {
		t.Fatalf("expected both fields truncated, got %q", out)
	}
	for _, want := range []string{"http://smd/hsm/v2/Inventory", "connection refused", "(status: 503)"} {
		if !strings.Contains(out, want) {
			t.Errorf("truncated output lost %q: %q", want, out)
		}
	}
	if len(out) > 2*maxValueLen+200 {
		t.Fatalf("output too long: %d bytes", len(out))
	}
}
