package proxy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"
)

const (
	// MaxConnections is the number of connections that one server serves at a time.
	MaxConnections = 32

	acceptPause = 100 * time.Millisecond
	stopTimeout = 2 * time.Second
)

// ErrStopTimeout means that a connection did not end in time. Its listener is closed.
var ErrStopTimeout = errors.New("proxy: a connection is still open after the stop")

// Server is a running listener with its connections.
type Server struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// handler serves one connection until it ends. The caller closes the connection, also
// when ctx ends.
type handler func(ctx context.Context, conn net.Conn)

// start takes over the listener. It runs until Stop or the end of ctx.
func start(ctx context.Context, listener net.Listener, console Console, handle handler) *Server {
	ctx, cancel := context.WithCancel(ctx)
	s := &Server{cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(s.done)
		defer cancel()
		accept(ctx, listener, console, handle)
	}()
	return s
}

// Stop closes the listener and all connections, and waits for their goroutines. It takes
// at most two seconds, and then returns ErrStopTimeout. It is safe in each state, from
// several goroutines and more than once.
func (s *Server) Stop() error {
	s.cancel()
	select {
	case <-s.done:
		return nil
	case <-time.After(stopTimeout):
		return ErrStopTimeout
	}
}

// closeAtEnd closes the listener when ctx ends, which wakes a blocked Accept. The returned
// function closes it in every other case, and returns only when it is closed.
func closeAtEnd(ctx context.Context, listener net.Listener) func() {
	closed := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(closed)
		closeQuietly(listener)
	})
	return func() {
		if stop() {
			closeQuietly(listener)
			return
		}
		<-closed
	}
}

// accept serves connections until the listener closes, and waits for all of them. A
// failure to accept, such as too many open files, does not end the loop.
func accept(ctx context.Context, listener net.Listener, console Console, handle handler) {
	var open sync.WaitGroup
	defer open.Wait()
	defer closeAtEnd(ctx, listener)()
	slots := make(chan struct{}, MaxConnections)
	for failed := false; ; {
		conn, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			if !failed { // one line for a series of failures
				log(ctx, console, fmt.Sprintf("[ERROR] Cannot accept a connection: %v", err))
			}
			failed = true
			pause(ctx, acceptPause)
			continue
		}
		failed = false
		select {
		case slots <- struct{}{}:
			open.Go(func() {
				defer func() { <-slots }()
				serve(ctx, conn, console, handle)
			})
		default:
			log(ctx, console, fmt.Sprintf("[WARN] More than %d connections, closing the new one", MaxConnections))
			closeQuietly(conn)
		}
	}
}

func pause(ctx context.Context, wait time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(wait):
	}
}

// serve owns one connection. A panic ends only this connection: the process must live to
// remove the CA from the computer.
func serve(ctx context.Context, conn net.Conn, console Console, handle handler) {
	defer func() {
		if recover() != nil {
			log(ctx, console, "[ERROR] A connection ended because of a defect in this program")
		}
	}()
	defer closeQuietly(conn)
	defer context.AfterFunc(ctx, func() { closeQuietly(conn) })()
	handle(ctx, conn)
}

// closeQuietly ends something whose data does not matter any more. A second close fails,
// and nobody can act on that.
func closeQuietly(c interface{ Close() error }) {
	_ = c.Close()
}
