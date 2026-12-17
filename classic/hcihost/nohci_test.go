package hcihost_test

import (
	"errors"
	"testing"
	"time"

	"tinygo.org/x/bluetooth/classic"
	"tinygo.org/x/bluetooth/classic/hcihost"
)

func TestNoController(t *testing.T) {
	h := hcihost.New(nil, classic.MemKeys{})
	if err := h.Init(); !errors.Is(err, hcihost.ErrNoController) {
		t.Errorf("Init: got %v", err)
	}
	if err := h.SetScan(true, true); !errors.Is(err, hcihost.ErrNoController) {
		t.Errorf("SetScan: got %v", err)
	}
	if _, err := h.Inquiry(time.Second); !errors.Is(err, hcihost.ErrNoController) {
		t.Errorf("Inquiry: got %v", err)
	}
	if _, err := h.Connect(classic.Addr{}); !errors.Is(err, hcihost.ErrNoController) {
		t.Errorf("Connect: got %v", err)
	}
	if n := h.MaxSend(); n != 0 {
		t.Errorf("MaxSend: got %d", n)
	}
}
