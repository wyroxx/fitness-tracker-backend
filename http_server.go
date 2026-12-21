package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"time"
)

func runHTTPServer(ctx context.Context, server *http.Server, timeout time.Duration) error {
	listener, err := net.Listen("tcp", server.Addr)
	if err != nil {
		return err
	}
	return serveHTTP(ctx, server, listener, timeout)
}

// Shutdown closes the listener before it finishes draining connections. Keep
// Serve in a goroutine and wait for Shutdown here, so main cannot exit early.
func serveHTTP(ctx context.Context, server *http.Server, listener net.Listener, timeout time.Duration) error {
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	select {
	case err := <-served:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		shutdownContext, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		err := server.Shutdown(shutdownContext)
		if err != nil {
			_ = server.Close()
		} // Cancel remaining request contexts on timeout.
		<-served
		return err
	}
}
