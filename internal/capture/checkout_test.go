package capture

import (
	"context"
	"errors"
	"testing"
)

// "No checkout here" is normal; a missing Git is not, and must be reported.
func TestMissingGitIsNotAMissingCheckout(t *testing.T) {
	dir := t.TempDir()
	if _, e := detect(context.Background(), dir); !errors.Is(e, errNoCheckout) {
		t.Fatal("plain folder:", e)
	}
	t.Setenv("PATH", t.TempDir())
	if _, e := detect(context.Background(), dir); e == nil || errors.Is(e, errNoCheckout) {
		t.Fatal("missing git:", e)
	}
}
