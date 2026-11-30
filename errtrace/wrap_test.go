package errtrace

import (
	"errors"
	"testing"
)

func TestWrap_KeepsPercentSigns(t *testing.T) {
	const msg = "disk 100% full, need %d more"
	if got := Wrap(errors.New(msg)).Error(); got != msg {
		t.Errorf("got %q, want %q", got, msg)
	}
}
