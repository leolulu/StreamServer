package transcode

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

func TestTransferWindow(t *testing.T) {
	var tr transferStats
	now := time.Unix(1000, 0)
	tr.add(now, 5000)
	tr.add(now.Add(-5*time.Second), 800)
	if total, bps := tr.snapshot(now.Add(time.Second)); total != 5800 || bps != 8000 {
		t.Fatal(total, bps)
	}
	if _, bps := tr.snapshot(now.Add(6 * time.Second)); bps != 0 {
		t.Fatal("old traffic retained")
	}
}

func TestFailureMessages(t *testing.T) {
	for _, err := range []error{errors.New("C:/sensitive/test.mkv"), context.DeadlineExceeded, errInvalidSegment, errSubtitle, os.ErrPermission} {
		if msg := failureReason(err); msg == "" || strings.Contains(msg, "sensitive") {
			t.Fatal(msg)
		}
	}
}
