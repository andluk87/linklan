package tunnel

import (
	"context"
	"errors"
	"net"
	"os"
	"runtime"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

type readTestAdapter struct {
	reading chan struct{}
	closed  chan struct{}
}

func (a *readTestAdapter) Read([]byte) (int, error) {
	if a.reading != nil {
		close(a.reading)
		<-a.closed
	}
	return 0, errors.New("adapter unavailable")
}
func (a *readTestAdapter) Write([]byte) error { return nil }
func (a *readTestAdapter) Close() error       { close(a.closed); return nil }

func TestReadFailureEndsSessionOnce(t *testing.T) {
	for _, mode := range []string{"adapter", "udp", "both", "shutdown"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			a := &readTestAdapter{closed: make(chan struct{})}
			var notices atomic.Int32
			// A zero-value UDPConn fails reads without opening a network socket.
			e := &Engine{ctx: ctx, cancel: cancel, adapter: a, conn: &net.UDPConn{},
				OnStatus: func(string) { notices.Add(1) }}
			if mode == "shutdown" {
				a.reading = make(chan struct{})
			}
			if mode != "udp" {
				e.wg.Go(e.readAdapter)
			}
			if mode == "udp" || mode == "both" {
				e.wg.Go(e.receive)
			}
			if mode == "shutdown" {
				<-a.reading
				cancel()
			}
			select {
			case <-e.Done():
			case <-time.After(time.Second):
				t.Fatal("reader exited without ending the session")
			}
			closed := make(chan struct{})
			go func() { e.Close(); e.Close(); close(closed) }()
			select {
			case <-closed:
			case <-time.After(time.Second):
				t.Fatal("shutdown blocked while waiting for readers")
			}
			want := int32(1)
			if mode == "shutdown" {
				want = 0
			}
			if got := notices.Load(); got != want {
				t.Errorf("got %d read failures, want %d", got, want)
			}
		})
	}
}

func TestDatagramErrorsAreRecoverable(t *testing.T) {
	codes := []syscall.Errno{syscall.EMSGSIZE, syscall.ECONNRESET, syscall.ENETRESET, syscall.ECONNREFUSED}
	if runtime.GOOS == "windows" {
		// WSAEMSGSIZE, WSAECONNRESET, WSAENETRESET, WSAECONNREFUSED.
		codes = []syscall.Errno{10040, 10054, 10052, 10061}
	}
	for _, code := range codes {
		err := &net.OpError{Op: "read", Net: "udp", Err: os.NewSyscallError("recvfrom", code)}
		if !datagramError(err) {
			t.Errorf("cannot keep reading after %v", err)
		}
	}
	if datagramError(net.ErrClosed) {
		t.Fatal("a closed socket must terminate the session")
	}
}
