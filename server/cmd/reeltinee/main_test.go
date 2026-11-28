package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// A listen error stops everything on ctx and waits for background work
// before returning (and so before the caller closes the database).
// Review finding 7.
func TestServeListenErrorStopsFirst(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	var stoppedFirst atomic.Bool
	done := make(chan struct{})
	go func() {
		<-ctx.Done()
		time.Sleep(50 * time.Millisecond) // an index run winding down
		stoppedFirst.Store(true)
		close(done)
	}()
	want := errors.New("address in use")
	err := serve(ctx, stop, quiet, &http.Server{}, func() (net.Listener, error) { return nil, want },
		done, budget{server: time.Second, background: 5 * time.Second})
	if !errors.Is(err, want) {
		t.Fatalf("err = %v", err)
	}
	if !stoppedFirst.Load() {
		t.Fatal("serve returned before background work stopped")
	}
}

// Requests get a context cancelled at shutdown (BaseContext), and the
// background wait has its own budget, not what Shutdown left over.
func TestServeShutdown(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	started := make(chan struct{})
	var sawCancel atomic.Bool
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/stream" {
			close(started)
			<-r.Context().Done()
			sawCancel.Store(true)
			return
		}
		// A request that ignores its context and outlasts the server budget.
		close(started)
		time.Sleep(300 * time.Millisecond)
	})}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	background := make(chan struct{})
	var bgClosed atomic.Bool
	go func() {
		<-ctx.Done()
		time.Sleep(500 * time.Millisecond)
		bgClosed.Store(true)
		close(background)
	}()
	res := make(chan error, 1)
	go func() {
		res <- serve(ctx, stop, quiet, srv, func() (net.Listener, error) { return ln, nil },
			background, budget{server: 100 * time.Millisecond, background: 5 * time.Second})
	}()
	go http.Get("http://" + ln.Addr().String() + "/stream")
	<-started
	stop()
	select {
	case err := <-res:
		if err != nil {
			t.Fatalf("serve: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("serve did not return")
	}
	if !sawCancel.Load() {
		t.Error("the request's context was not cancelled at shutdown")
	}
	if !bgClosed.Load() {
		t.Error("serve returned before background work stopped")
	}

	// Shutdown overrunning its budget leaves the background wait its own.
	ctx2, stop2 := context.WithCancel(context.Background())
	defer stop2()
	started = make(chan struct{})
	ln2, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	background2 := make(chan struct{})
	var bg2Closed atomic.Bool
	go func() {
		<-ctx2.Done()
		time.Sleep(600 * time.Millisecond)
		bg2Closed.Store(true)
		close(background2)
	}()
	srv2 := &http.Server{Handler: srv.Handler}
	res2 := make(chan error, 1)
	go func() {
		res2 <- serve(ctx2, stop2, quiet, srv2, func() (net.Listener, error) { return ln2, nil },
			background2, budget{server: 100 * time.Millisecond, background: 5 * time.Second})
	}()
	go http.Get("http://" + ln2.Addr().String() + "/slow")
	<-started
	stop2()
	if err := <-res2; err != nil {
		t.Fatalf("serve: %v", err)
	}
	if !bg2Closed.Load() {
		t.Error("the background wait shared Shutdown's budget")
	}
}
